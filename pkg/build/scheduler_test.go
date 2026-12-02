package build

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/toolchain"
)

func TestCollectDepArtifactsMissingNonVoidArtifact(t *testing.T) {
	lib := makeTargetWithDeps("lib")
	lib.SetTest(true)
	app := makeTargetWithDeps("app", "lib")

	graph, err := NewBuildGraph(makeTargets("p", app, lib), nil)
	if err != nil {
		t.Fatalf("NewBuildGraph: %v", err)
	}

	s := &Scheduler{ctx: context.Background(),
		graph: graph,
		pkgs:  map[string]*PkgInfo{"p": {PkgDirs: api.PkgDirs{SourceDir: t.TempDir()}}},
	}

	appNode, err := graph.GetNode("p:app")
	if err != nil {
		t.Fatal(err)
	}

	if _, err := s.collectDepArtifacts(appNode); err == nil || !strings.Contains(err.Error(), "dependency artifact missing") {
		t.Fatalf("collectDepArtifacts err = %v, want missing-artifact error", err)
	}
}

func TestCollectDepArtifactsPublicAttributesAndLinkable(t *testing.T) {
	leaf := makeTargetWithDeps("leaf").
		SetKind(api.TargetStatic).
		SetLinkable(false).
		AddPublicIncludes("include").
		AddPublicDefines("LEAF_DEF=1").
		AddPublicCFlags("-Wleaf").
		AddPublicCxxFlags("-std=c++20").
		AddPublicLdFlags("-Wl,--leaf").
		AddPublicLinks("m")
	mid := makeTargetWithDeps("mid", "//leaf:leaf").
		SetKind(api.TargetStatic).
		AddPublicDefines("MID_DEF=1")
	app := makeTargetWithDeps("app", "//mid:mid", "//leaf:leaf").
		SetKind(api.TargetBinary).
		AddPublicDefines("APP_PUBLIC=1")

	targets := map[string]map[string]*api.Target{
		"//app":  {"app": app},
		"//mid":  {"mid": mid},
		"//leaf": {"leaf": leaf},
	}
	graph, err := NewBuildGraph(targets, nil)
	if err != nil {
		t.Fatalf("NewBuildGraph: %v", err)
	}

	leafDir := t.TempDir()
	midDir := t.TempDir()
	appDir := t.TempDir()
	s := newScheduler(schedulerConfig{
		Graph:     graph,
		Toolchain: &toolchain.Toolchain{},
		Tools:     &ResolvedTools{},
		Layouts: map[string]*PackageLayout{
			"//leaf": {Dirs: api.PkgDirs{SourceDir: leafDir, BuildDir: leafDir}, BuildKey: "k", Ready: true},
			"//mid":  {Dirs: api.PkgDirs{SourceDir: midDir, BuildDir: midDir}, BuildKey: "k", Ready: true},
			"//app":  {Dirs: api.PkgDirs{SourceDir: appDir, BuildDir: appDir}, BuildKey: "k", Ready: true},
		},
		GlobalFlags: &[4][]string{},
	})

	wantMid := PlacementFor(mid, s.pkgs["//mid"], s.targetOS("//mid")).OutputPath
	if err := os.MkdirAll(filepath.Dir(wantMid), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wantMid, []byte("arch"), 0644); err != nil {
		t.Fatal(err)
	}
	wantLeaf := PlacementFor(leaf, s.pkgs["//leaf"], s.targetOS("//leaf")).OutputPath
	if err := os.MkdirAll(filepath.Dir(wantLeaf), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wantLeaf, []byte("obj"), 0644); err != nil {
		t.Fatal(err)
	}

	appNode, err := graph.GetNode("//app:app")
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := s.resolveTarget(appNode)
	if err != nil {
		t.Fatalf("resolveTarget: %v", err)
	}
	if !reflect.DeepEqual(resolved.DepArtifacts, []string{wantMid}) {
		t.Fatalf("DepArtifacts = %v, want [%s] (leaf is SetLinkable(false))", resolved.DepArtifacts, wantMid)
	}
	if !reflect.DeepEqual(resolved.AllDefines, []string{"NDEBUG", "APP_PUBLIC=1", "MID_DEF=1", "LEAF_DEF=1"}) &&
		!reflect.DeepEqual(resolved.AllDefines, []string{"APP_PUBLIC=1", "MID_DEF=1", "LEAF_DEF=1"}) {
		t.Fatalf("AllDefines = %v", resolved.AllDefines)
	}
	if !reflect.DeepEqual(resolved.AllCFlags, []string{"-O0", "-g", "-Wleaf"}) {
		t.Fatalf("AllCFlags = %v", resolved.AllCFlags)
	}
	if !reflect.DeepEqual(resolved.AllCxxFlags, []string{"-O0", "-g", "-std=c++20"}) {
		t.Fatalf("AllCxxFlags = %v", resolved.AllCxxFlags)
	}
	if !reflect.DeepEqual(resolved.AllLdFlags, []string{"-Wl,--leaf"}) {
		t.Fatalf("AllLdFlags = %v", resolved.AllLdFlags)
	}
	if !reflect.DeepEqual(resolved.AllLinks, []string{"m"}) {
		t.Fatalf("AllLinks = %v", resolved.AllLinks)
	}
}

func TestTargetVoidIncrementalInputsOutputs(t *testing.T) {
	dir := t.TempDir()
	buildDir := filepath.Join(dir, "build")
	inFile := filepath.Join(dir, "in.txt")
	if err := os.WriteFile(inFile, []byte("v1"), 0644); err != nil {
		t.Fatal(err)
	}

	runs := 0
	gen := makeTargetWithDeps("gen").
		SetKind(api.TargetVoid).
		AddInputs("in.txt").
		AddOutputs(api.BuildDirToken + "/out.txt").
		SetBuildFunc(func(p *api.Package) error {
			runs++
			data, err := os.ReadFile(filepath.Join(p.SourceDir(), "in.txt"))
			if err != nil {
				return err
			}
			outPath := filepath.Join(p.BuildDir(), "out.txt")
			if err := os.MkdirAll(filepath.Dir(outPath), 0755); err != nil {
				return err
			}
			return os.WriteFile(outPath, data, 0644)
		})

	graph, err := NewBuildGraph(makeTargets("p", gen), nil)
	if err != nil {
		t.Fatal(err)
	}
	pkg := api.NewPackage().SetName("p")
	pkg.SetDirs(api.PkgDirs{SourceDir: dir, BuildDir: buildDir})
	runOnce := func() error {
		s := newScheduler(schedulerConfig{
			Graph:     graph,
			Toolchain: &toolchain.Toolchain{},
			Tools:     &ResolvedTools{},
			Layouts: map[string]*PackageLayout{
				"p": {Dirs: api.PkgDirs{SourceDir: dir, BuildDir: buildDir}, BuildKey: "k", Ready: true},
			},
			Packages:    map[string]*api.Package{"p": pkg},
			GlobalFlags: &[4][]string{},
		})
		return s.Build("p:gen")
	}

	if err := runOnce(); err != nil {
		t.Fatalf("first run: %v", err)
	}
	if runs != 1 {
		t.Fatalf("runs = %d, want 1", runs)
	}
	if err := runOnce(); err != nil {
		t.Fatalf("second run: %v", err)
	}
	if runs != 1 {
		t.Fatalf("runs after cached run = %d, want 1", runs)
	}
	if err := os.WriteFile(inFile, []byte("v2"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := runOnce(); err != nil {
		t.Fatalf("third run after input edit: %v", err)
	}
	if runs != 2 {
		t.Fatalf("runs after input change = %d, want 2", runs)
	}
}

func TestTargetVoidResolvesTargetOutputToken(t *testing.T) {
	dir := t.TempDir()
	buildDir := filepath.Join(dir, "build")
	inFile := filepath.Join(dir, "in.txt")
	if err := os.WriteFile(inFile, []byte("hello"), 0644); err != nil {
		t.Fatal(err)
	}

	producerOut := filepath.Join(buildDir, "stage", "mid.txt")
	consumerOut := filepath.Join(buildDir, "stage", "final.txt")
	consumerRuns := 0

	producer := makeTargetWithDeps("producer").
		SetKind(api.TargetVoid).
		AddInputs("in.txt").
		AddNamedOutput("mid", producerOut).
		SetBuildFunc(func(p *api.Package) error {
			data, err := os.ReadFile(inFile)
			if err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(producerOut), 0755); err != nil {
				return err
			}
			return os.WriteFile(producerOut, data, 0644)
		})

	consumer := makeTargetWithDeps("consumer", ":producer").
		SetKind(api.TargetVoid).
		AddInputs(api.TargetOutputTokenPrefix + "//p:producer#mid)").
		AddOutputs(consumerOut).
		SetBuildFunc(func(p *api.Package) error {
			consumerRuns++
			data, err := os.ReadFile(producerOut)
			if err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(consumerOut), 0755); err != nil {
				return err
			}
			return os.WriteFile(consumerOut, append(data, '!'), 0644)
		})

	graph, err := NewBuildGraph(makeTargets("//p", producer, consumer), nil)
	if err != nil {
		t.Fatal(err)
	}
	pkg := api.NewPackage().SetName("//p")
	pkg.SetDirs(api.PkgDirs{SourceDir: dir, BuildDir: buildDir})
	runAll := func() error {
		s := newScheduler(schedulerConfig{
			Graph:     graph,
			Toolchain: &toolchain.Toolchain{},
			Tools:     &ResolvedTools{},
			Layouts: map[string]*PackageLayout{
				"//p": {Dirs: api.PkgDirs{SourceDir: dir, BuildDir: buildDir}, BuildKey: "k", Ready: true},
			},
			Packages:    map[string]*api.Package{"//p": pkg},
			GlobalFlags: &[4][]string{},
		})
		return s.BuildAll()
	}

	if err := runAll(); err != nil {
		t.Fatalf("first run: %v", err)
	}
	if consumerRuns != 1 {
		t.Fatalf("consumerRuns = %d, want 1", consumerRuns)
	}
	if err := runAll(); err != nil {
		t.Fatalf("second run: %v", err)
	}
	if consumerRuns != 1 {
		t.Fatalf("consumerRuns after cached run = %d, want 1", consumerRuns)
	}
	if err := os.WriteFile(inFile, []byte("world"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := runAll(); err != nil {
		t.Fatalf("third run after upstream edit: %v", err)
	}
	if consumerRuns != 2 {
		t.Fatalf("consumerRuns after upstream edit = %d, want 2", consumerRuns)
	}
}

func TestTargetVoidIncrementalInvalidatesOnScriptDigestChange(t *testing.T) {
	dir := t.TempDir()
	buildDir := filepath.Join(dir, "build")
	inFile := filepath.Join(dir, "in.txt")
	if err := os.WriteFile(inFile, []byte("v1"), 0644); err != nil {
		t.Fatal(err)
	}

	runs := 0
	gen := makeTargetWithDeps("gen").
		SetKind(api.TargetVoid).
		AddInputs("in.txt").
		AddOutputs(api.BuildDirToken + "/out.txt").
		SetBuildFunc(func(p *api.Package) error {
			runs++
			outPath := filepath.Join(p.BuildDir(), "out.txt")
			if err := os.MkdirAll(filepath.Dir(outPath), 0755); err != nil {
				return err
			}
			return os.WriteFile(outPath, []byte("ok"), 0644)
		})

	graph, err := NewBuildGraph(makeTargets("p", gen), nil)
	if err != nil {
		t.Fatal(err)
	}
	pkg := api.NewPackage().SetName("p")
	pkg.SetDirs(api.PkgDirs{SourceDir: dir, BuildDir: buildDir})
	api.BindScriptDigest(pkg, "digest-1")

	runOnce := func() error {
		s := newScheduler(schedulerConfig{
			Graph:     graph,
			Toolchain: &toolchain.Toolchain{},
			Tools:     &ResolvedTools{},
			Layouts: map[string]*PackageLayout{
				"p": {Dirs: api.PkgDirs{SourceDir: dir, BuildDir: buildDir}, BuildKey: "k", Ready: true},
			},
			Packages:    map[string]*api.Package{"p": pkg},
			GlobalFlags: &[4][]string{},
		})
		return s.Build("p:gen")
	}

	if err := runOnce(); err != nil {
		t.Fatalf("first run: %v", err)
	}
	if runs != 1 {
		t.Fatalf("runs = %d, want 1", runs)
	}
	if err := runOnce(); err != nil {
		t.Fatalf("second run: %v", err)
	}
	if runs != 1 {
		t.Fatalf("runs after same digest = %d, want 1", runs)
	}
	api.BindScriptDigest(pkg, "digest-2")
	if err := runOnce(); err != nil {
		t.Fatalf("third run after script digest change: %v", err)
	}
	if runs != 2 {
		t.Fatalf("runs after script digest change = %d, want 2", runs)
	}
}

func TestTargetVoidIncrementalInvalidatesOnActionInputsAndAutoCreatesParentDirs(t *testing.T) {
	dir := t.TempDir()
	buildDir := filepath.Join(dir, "build")
	inFile := filepath.Join(dir, "in.txt")
	if err := os.WriteFile(inFile, []byte("v1"), 0644); err != nil {
		t.Fatal(err)
	}

	runs := 0
	makeGen := func(ver string) *api.Target {
		return makeTargetWithDeps("gen").
			SetKind(api.TargetVoid).
			AddInputs("in.txt").
			AddOutputs(api.BuildDirToken + "/nested/deep/out.txt").
			AddActionInput("version", ver).
			AddActionInput("tags", []string{"a", "b"}).
			SetBuildFunc(func(p *api.Package) error {
				runs++
				// Intentionally do NOT call os.MkdirAll; scheduler must create parent dirs.
				outPath := filepath.Join(p.BuildDir(), "nested", "deep", "out.txt")
				return os.WriteFile(outPath, []byte(ver), 0644)
			})
	}

	pkg := api.NewPackage().SetName("p")
	pkg.SetDirs(api.PkgDirs{SourceDir: dir, BuildDir: buildDir})
	api.BindScriptDigest(pkg, "digest-1")

	runOnce := func(ver string) error {
		graph, err := NewBuildGraph(makeTargets("p", makeGen(ver)), nil)
		if err != nil {
			return err
		}
		s := newScheduler(schedulerConfig{
			Graph:     graph,
			Toolchain: &toolchain.Toolchain{},
			Tools:     &ResolvedTools{},
			Layouts: map[string]*PackageLayout{
				"p": {Dirs: api.PkgDirs{SourceDir: dir, BuildDir: buildDir}, BuildKey: "k", Ready: true},
			},
			Packages:    map[string]*api.Package{"p": pkg},
			GlobalFlags: &[4][]string{},
		})
		return s.Build("p:gen")
	}

	if err := runOnce("1.0"); err != nil {
		t.Fatalf("first run: %v", err)
	}
	if runs != 1 {
		t.Fatalf("runs = %d, want 1", runs)
	}
	if err := runOnce("1.0"); err != nil {
		t.Fatalf("second run: %v", err)
	}
	if runs != 1 {
		t.Fatalf("runs after same action inputs = %d, want 1", runs)
	}
	if err := runOnce("2.0"); err != nil {
		t.Fatalf("third run after action input change: %v", err)
	}
	if runs != 2 {
		t.Fatalf("runs after action input change = %d, want 2", runs)
	}
	got, err := os.ReadFile(filepath.Join(buildDir, "nested", "deep", "out.txt"))
	if err != nil {
		t.Fatalf("read output: %v", err)
	}
	if string(got) != "2.0" {
		t.Fatalf("output content = %q, want %q", string(got), "2.0")
	}
}

func TestObjectPathIdentityAndReadableName(t *testing.T) {
	dir := t.TempDir()
	seen := make(map[string]bool)
	for _, test := range []struct{ target, source string }{
		{"p:one", "src/foo.c"},
		{"p:two", "src/foo.c"},
		{"p:one", "other/foo.c"},
		{"p:one", "src/foo.cpp"},
		{"p:one", "src/foo.S"},
	} {
		got, err := objectPath(test.target, test.source, dir)
		if err != nil {
			t.Fatal(err)
		}
		parts := strings.Split(filepath.ToSlash(got), "/")
		if len(parts) != 3 || parts[0] != "object" || len(parts[1]) != 16 || parts[2] != "foo.o" {
			t.Fatalf("unexpected object layout: %s", got)
		}
		if seen[got] {
			t.Fatalf("object path collision for %+v: %s", test, got)
		}
		seen[got] = true
		for _, equivalent := range []string{"./" + test.source, filepath.Join(dir, test.source)} {
			other, err := objectPath(test.target, equivalent, dir)
			if err != nil || other != got {
				t.Fatalf("source alias %s changed object path: %s, %v", equivalent, other, err)
			}
		}
	}
}

func TestObjectPathFitsWindowsPathBudget(t *testing.T) {
	const key = "832b0c71e43b7dbd" + "000000000000000000000000000000000000000000000000"
	buildDir := "C:/01_work/04_HL-~1/.vmake_deps/hl/hl-mcu-sdk/out/" +
		MemberDir("system/freertos/kernel") + "/" + KeyDir(key) + "/build"
	obj, err := objectPath("hl-mcu-sdk:system-freertos-kernel", buildDir+"/system/freertos/libc/src/aux_heap2.c", buildDir)
	if err != nil {
		t.Fatal(err)
	}
	if objDir := strings.SplitN(filepath.ToSlash(obj), "/", 3)[1]; len(objDir) != keyDirLen {
		t.Fatalf("object directory %q must stay a %d-hex projection", objDir, keyDirLen)
	}
	for _, path := range []string{
		filepath.Join(buildDir, obj),
		buildDir + "/staging/include/poll.h",
		buildDir + "/cmake/CMakeFiles/CMakeScratch/TryCompile-abc123/CMakeFiles/cmTC_abc123.dir/objects1.rsp",
	} {
		if len(path) >= 250 {
			t.Errorf("path is %d characters, want under 250: %s", len(path), path)
		}
	}
}

func TestCollectDepArtifactsVoidTargetWithoutProvidedLibs(t *testing.T) {
	vendor := makeTargetWithDeps("vendor").SetKind(api.TargetVoid)
	wrapped := makeTargetWithDeps("wrapped").SetKind(api.TargetVoid).AddProvidedLibs("wrapped")
	app := makeTargetWithDeps("app")
	app.AddDeps("//dep:vendor", "//wrapper:wrapped")

	graph, err := NewBuildGraph(map[string]map[string]*api.Target{
		"//app":     {"app": app},
		"//dep":     {"vendor": vendor},
		"//wrapper": {"wrapped": wrapped},
	}, nil)
	if err != nil {
		t.Fatalf("NewBuildGraph: %v", err)
	}

	installDir := t.TempDir()
	wrapperDir := t.TempDir()
	s := &Scheduler{
		ctx:   context.Background(),
		graph: graph,
		pkgs: map[string]*PkgInfo{
			"//dep":     {PkgDirs: api.PkgDirs{InstallDir: installDir}},
			"//wrapper": {PkgDirs: api.PkgDirs{InstallDir: wrapperDir}},
		},
	}
	appNode, err := graph.GetNode("//app:app")
	if err != nil {
		t.Fatal(err)
	}

	deps, err := s.collectDepArtifacts(appNode)
	if err != nil {
		t.Fatalf("collectDepArtifacts: %v", err)
	}
	if len(deps.artifacts) != 0 {
		t.Fatalf("void artifacts without lib = %v, want none", deps.artifacts)
	}
	if !reflect.DeepEqual(deps.voidLdFlags, []string{"-lwrapped"}) {
		t.Fatalf("void ldflags = %v, want [-lwrapped]", deps.voidLdFlags)
	}

	if err := os.MkdirAll(filepath.Join(installDir, "lib"), 0755); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(installDir, "lib", "libvendor.a")
	if err := os.WriteFile(archive, []byte("archive"), 0644); err != nil {
		t.Fatal(err)
	}
	deps, err = s.collectDepArtifacts(appNode)
	if err != nil {
		t.Fatalf("collectDepArtifacts: %v", err)
	}
	if !reflect.DeepEqual(deps.artifacts, []string{archive}) {
		t.Fatalf("void artifacts = %v, want [%s]", deps.artifacts, archive)
	}
}
