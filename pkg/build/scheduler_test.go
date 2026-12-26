package build

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/toolchain"
)

func TestCollectDepArtifactsMissingNonVoidArtifact(t *testing.T) {
	lib := makeTargetWithDeps("lib").SetKind(api.TargetStatic)
	app := makeTargetWithDeps("app", "lib")

	graph, err := NewBuildGraph(makeTargets("p", app, lib), nil)
	if err != nil {
		t.Fatalf("NewBuildGraph: %v", err)
	}

	s := &Scheduler{
		ctx:      context.Background(),
		graph:    graph,
		packages: map[string]PackageSpec{"p": {Info: &PkgInfo{PkgDirs: api.PkgDirs{SourceDir: t.TempDir(), BuildDir: t.TempDir()}}}},
	}

	appNode, err := graph.GetNode("p:app")
	if err != nil {
		t.Fatal(err)
	}

	if _, err := s.collectDepArtifacts(appNode); err == nil || !strings.Contains(err.Error(), "dependency artifact missing") {
		t.Fatalf("collectDepArtifacts err = %v, want missing-artifact error", err)
	}
}

func TestDependencyUsesPublishedPlacement(t *testing.T) {
	lib := makeTargetWithDeps("lib").SetKind(api.TargetStatic)
	app := makeTargetWithDeps("app", "lib").SetKind(api.TargetBinary)
	g, err := NewBuildGraph(makeTargets("p", app, lib), nil)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "published.a")
	if err := os.WriteFile(path, []byte("archive"), 0644); err != nil {
		t.Fatal(err)
	}
	s := &Scheduler{graph: g, ctx: context.Background(), session: NewSession(context.Background()), packages: map[string]PackageSpec{"p": {Info: &PkgInfo{PkgDirs: api.PkgDirs{SourceDir: dir, BuildDir: dir}}}}}
	s.session.recordTarget(targetOutcome{FullName: "p:lib", Placement: ArtifactPlacement{OutputPath: path}})
	node, err := g.GetNode("p:app")
	if err != nil {
		t.Fatal(err)
	}
	deps, err := s.collectDepArtifacts(node)
	if err != nil || len(deps.artifacts) != 1 || deps.artifacts[0] != path {
		t.Fatalf("dependency = %+v, %v", deps, err)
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
		AddPublicIncludes("include").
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
	s := makeTestScheduler(testSchedulerSpec{
		Graph:     graph,
		Toolchain: &toolchain.Toolchain{},
		Tools:     &ResolvedTools{},
		Packages: map[string]PackageSpec{
			"//leaf": {Layout: &PackageLayout{Dirs: api.PkgDirs{SourceDir: leafDir, BuildDir: leafDir}, BuildKey: "k", Ready: true}},
			"//mid":  {Layout: &PackageLayout{Dirs: api.PkgDirs{SourceDir: midDir, BuildDir: midDir}, BuildKey: "k", Ready: true}},
			"//app":  {Layout: &PackageLayout{Dirs: api.PkgDirs{SourceDir: appDir, BuildDir: appDir}, BuildKey: "k", Ready: true}},
		},
		GlobalFlags: &[4][]string{},
	})

	wantMid := placementOutput(t, mid, s.pkgInfo("//mid"), s.targetOS("//mid"))
	if err := os.MkdirAll(filepath.Dir(wantMid), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wantMid, []byte("arch"), 0644); err != nil {
		t.Fatal(err)
	}
	wantLeaf := placementOutput(t, leaf, s.pkgInfo("//leaf"), s.targetOS("//leaf"))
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
	var allowed []string
	for _, inc := range resolved.AllowedPublicIncludes {
		allowed = append(allowed, inc.path)
	}
	wantIncludes := []string{filepath.Join(midDir, "include"), filepath.Join(leafDir, "include")}
	if !slices.Equal(resolved.AllIncludes, wantIncludes) || !slices.Equal(allowed, wantIncludes) {
		t.Fatalf("compile includes %v, audited includes %v, want %v", resolved.AllIncludes, allowed, wantIncludes)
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

func TestBuildCallbackCannotReplacePackageDefinition(t *testing.T) {
	pkg := api.BindNewTestPackage("p", "").AddRequires("//a")
	gen := makeTargetWithDeps("gen").SetKind(api.TargetVoid).SetBuildFunc(func(act *api.ActionContext) error {
		if act.PackageName() != "p" {
			t.Fatalf("missing callback package: %s", act.PackageName())
		}
		*act = api.ActionContext{}
		return nil
	})
	graph, err := NewBuildGraph(makeTargets("p", gen), nil)
	if err != nil {
		t.Fatal(err)
	}
	s := makeTestScheduler(testSchedulerSpec{Graph: graph, Toolchain: &toolchain.Toolchain{}, Tools: &ResolvedTools{}, Packages: map[string]PackageSpec{"p": {Pkg: pkg, Layout: &PackageLayout{Dirs: api.PkgDirs{SourceDir: t.TempDir(), BuildDir: t.TempDir()}, Ready: true}}}, GlobalFlags: &[4][]string{}})
	if err := s.Build("p:gen"); err != nil {
		t.Fatal(err)
	}
	if got := api.BindPackageRequiresObject(pkg).Get(); len(got) != 1 || got[0].Name != "//a" {
		t.Fatal(got)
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
		AddOutputs(api.BindBuildDirToken() + "/out.txt").
		SetBuildFunc(func(*api.ActionContext) error {
			runs++
			data, err := os.ReadFile(filepath.Join(dir, "in.txt"))
			if err != nil {
				return err
			}
			outPath := filepath.Join(buildDir, "out.txt")
			if err := os.MkdirAll(filepath.Dir(outPath), 0755); err != nil {
				return err
			}
			return os.WriteFile(outPath, data, 0644)
		})

	graph, err := NewBuildGraph(makeTargets("p", gen), nil)
	if err != nil {
		t.Fatal(err)
	}
	pkg := api.BindNewTestPackage("p", "")
	runOnce := func() error {
		s := makeTestScheduler(testSchedulerSpec{
			Graph:     graph,
			Toolchain: &toolchain.Toolchain{},
			Tools:     &ResolvedTools{},
			Packages: map[string]PackageSpec{
				"p": {Pkg: pkg, Layout: &PackageLayout{Dirs: api.PkgDirs{SourceDir: dir, BuildDir: buildDir}, BuildKey: "k", Ready: true}},
			},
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
		SetBuildFunc(func(*api.ActionContext) error {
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
		AddInputs(api.BindTargetOutputTokenPrefix() + "//p:producer#mid)").
		AddOutputs(consumerOut).
		SetBuildFunc(func(*api.ActionContext) error {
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
	pkg := api.BindNewTestPackage("//p", "")
	runAll := func() error {
		s := makeTestScheduler(testSchedulerSpec{
			Graph:     graph,
			Toolchain: &toolchain.Toolchain{},
			Tools:     &ResolvedTools{},
			Packages: map[string]PackageSpec{
				"//p": {Pkg: pkg, Layout: &PackageLayout{Dirs: api.PkgDirs{SourceDir: dir, BuildDir: buildDir}, BuildKey: "k", Ready: true}},
			},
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
		AddOutputs(api.BindBuildDirToken() + "/out.txt").
		SetBuildFunc(func(*api.ActionContext) error {
			runs++
			outPath := filepath.Join(buildDir, "out.txt")
			if err := os.MkdirAll(filepath.Dir(outPath), 0755); err != nil {
				return err
			}
			return os.WriteFile(outPath, []byte("ok"), 0644)
		})

	graph, err := NewBuildGraph(makeTargets("p", gen), nil)
	if err != nil {
		t.Fatal(err)
	}
	pkg := api.BindNewTestPackage("p", "")
	_ = api.BindInitScriptPackage(pkg, "", "", "digest-1", nil, nil)

	runOnce := func() error {
		s := makeTestScheduler(testSchedulerSpec{
			Graph:     graph,
			Toolchain: &toolchain.Toolchain{},
			Tools:     &ResolvedTools{},
			Packages: map[string]PackageSpec{
				"p": {Pkg: pkg, Layout: &PackageLayout{Dirs: api.PkgDirs{SourceDir: dir, BuildDir: buildDir}, BuildKey: "k", Ready: true}},
			},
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
	_ = api.BindInitScriptPackage(pkg, "", "", "digest-2", nil, nil)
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
			AddOutputs(api.BindBuildDirToken()+"/nested/deep/out.txt").
			AddActionInput("version", ver).
			AddActionInput("tags", []string{"a", "b"}).
			SetBuildFunc(func(*api.ActionContext) error {
				runs++
				// Intentionally do NOT call os.MkdirAll; scheduler must create parent dirs.
				outPath := filepath.Join(buildDir, "nested", "deep", "out.txt")
				return os.WriteFile(outPath, []byte(ver), 0644)
			})
	}

	pkg := api.BindNewTestPackage("p", "")
	_ = api.BindInitScriptPackage(pkg, "", "", "digest-1", nil, nil)

	runOnce := func(ver string) error {
		graph, err := NewBuildGraph(makeTargets("p", makeGen(ver)), nil)
		if err != nil {
			return err
		}
		s := makeTestScheduler(testSchedulerSpec{
			Graph:     graph,
			Toolchain: &toolchain.Toolchain{},
			Tools:     &ResolvedTools{},
			Packages: map[string]PackageSpec{
				"p": {Pkg: pkg, Layout: &PackageLayout{Dirs: api.PkgDirs{SourceDir: dir, BuildDir: buildDir}, BuildKey: "k", Ready: true}},
			},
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
		packages: map[string]PackageSpec{
			"//dep":     {Info: &PkgInfo{PkgDirs: api.PkgDirs{InstallDir: installDir}}},
			"//wrapper": {Info: &PkgInfo{PkgDirs: api.PkgDirs{InstallDir: wrapperDir}}},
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

func TestCollectDepArtifactsGroupingVoidForwardsLinkArtifacts(t *testing.T) {
	leaf := makeTargetWithDeps("leaf").SetKind(api.TargetStatic)
	implA := makeTargetWithDeps("impl_a", "//leaf:leaf").SetKind(api.TargetStatic).AddPublicDefines("IMPL_A=1")
	implB := makeTargetWithDeps("impl_b").SetKind(api.TargetStatic).AddPublicDefines("IMPL_B=1")
	wrapped := makeTargetWithDeps("wrapped").
		SetKind(api.TargetVoid).
		AddProvidedLibs("wrapped").
		SetBuildFunc(func(*api.ActionContext) error { return nil })
	innerGroup := makeTargetWithDeps("inner", "//impl_a:impl_a", "//wrapped:wrapped").
		SetKind(api.TargetVoid).
		AddPublicIncludes("include").
		AddPublicDefines("INNER=1")
	outerGroup := makeTargetWithDeps("outer", "//inner:inner", "//impl_b:impl_b", "//impl_a:impl_a").
		SetKind(api.TargetVoid).
		AddPublicDefines("OUTER=1")
	nonLinkableGroup := makeTargetWithDeps("blocked", "//impl_b:impl_b").
		SetKind(api.TargetVoid).
		SetLinkable(false).
		AddPublicDefines("BLOCKED=1")
	nonGroupingVoid := makeTargetWithDeps("runner", "//impl_b:impl_b").
		SetKind(api.TargetVoid).
		SetBuildFunc(func(*api.ActionContext) error { return nil })

	app := makeTargetWithDeps("app", "//outer:outer").SetKind(api.TargetBinary)
	appBlocked := makeTargetWithDeps("app_blocked", "//blocked:blocked").SetKind(api.TargetBinary)
	appRunner := makeTargetWithDeps("app_runner", "//runner:runner").SetKind(api.TargetBinary)

	targets := map[string]map[string]*api.Target{
		"//leaf":        {"leaf": leaf},
		"//impl_a":      {"impl_a": implA},
		"//impl_b":      {"impl_b": implB},
		"//wrapped":     {"wrapped": wrapped},
		"//inner":       {"inner": innerGroup},
		"//outer":       {"outer": outerGroup},
		"//blocked":     {"blocked": nonLinkableGroup},
		"//runner":      {"runner": nonGroupingVoid},
		"//app":         {"app": app},
		"//app_blocked": {"app_blocked": appBlocked},
		"//app_runner":  {"app_runner": appRunner},
	}
	graph, err := NewBuildGraph(targets, nil)
	if err != nil {
		t.Fatalf("NewBuildGraph: %v", err)
	}

	leafDir := t.TempDir()
	implADir := t.TempDir()
	implBDir := t.TempDir()
	wrappedInstall := t.TempDir()
	innerDir := t.TempDir()
	outerDir := t.TempDir()
	blockedDir := t.TempDir()
	runnerDir := t.TempDir()
	appDir := t.TempDir()

	s := makeTestScheduler(testSchedulerSpec{
		Graph:     graph,
		Toolchain: &toolchain.Toolchain{},
		Tools:     &ResolvedTools{},
		Packages: testPackageSpecsFromLayouts(map[string]*PackageLayout{
			"//leaf":        {Dirs: api.PkgDirs{SourceDir: leafDir, BuildDir: leafDir}, BuildKey: "k", Ready: true},
			"//impl_a":      {Dirs: api.PkgDirs{SourceDir: implADir, BuildDir: implADir}, BuildKey: "k", Ready: true},
			"//impl_b":      {Dirs: api.PkgDirs{SourceDir: implBDir, BuildDir: implBDir}, BuildKey: "k", Ready: true},
			"//wrapped":     {Dirs: api.PkgDirs{SourceDir: wrappedInstall, InstallDir: wrappedInstall}, BuildKey: "k", Ready: true},
			"//inner":       {Dirs: api.PkgDirs{SourceDir: innerDir, BuildDir: innerDir}, BuildKey: "k", Ready: true},
			"//outer":       {Dirs: api.PkgDirs{SourceDir: outerDir, BuildDir: outerDir}, BuildKey: "k", Ready: true},
			"//blocked":     {Dirs: api.PkgDirs{SourceDir: blockedDir, BuildDir: blockedDir}, BuildKey: "k", Ready: true},
			"//runner":      {Dirs: api.PkgDirs{SourceDir: runnerDir, BuildDir: runnerDir}, BuildKey: "k", Ready: true},
			"//app":         {Dirs: api.PkgDirs{SourceDir: appDir, BuildDir: appDir}, BuildKey: "k", Ready: true},
			"//app_blocked": {Dirs: api.PkgDirs{SourceDir: appDir, BuildDir: appDir}, BuildKey: "k", Ready: true},
			"//app_runner":  {Dirs: api.PkgDirs{SourceDir: appDir, BuildDir: appDir}, BuildKey: "k", Ready: true},
		}),
		GlobalFlags: &[4][]string{},
	})

	wantLeaf := placementOutput(t, leaf, s.pkgInfo("//leaf"), s.targetOS("//leaf"))
	wantImplA := placementOutput(t, implA, s.pkgInfo("//impl_a"), s.targetOS("//impl_a"))
	wantImplB := placementOutput(t, implB, s.pkgInfo("//impl_b"), s.targetOS("//impl_b"))
	for _, p := range []string{wantLeaf, wantImplA, wantImplB} {
		if err := os.WriteFile(p, []byte("archive"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	appNode, err := graph.GetNode("//app:app")
	if err != nil {
		t.Fatal(err)
	}
	deps, err := s.collectDepArtifacts(appNode)
	if err != nil {
		t.Fatalf("collectDepArtifacts(app): %v", err)
	}
	wantArtifacts := []string{wantImplA, wantImplB}
	if !reflect.DeepEqual(deps.artifacts, wantArtifacts) {
		t.Fatalf("app artifacts = %v, want %v (DFS order, deduplicated, stops at concrete static lib)", deps.artifacts, wantArtifacts)
	}
	if !reflect.DeepEqual(deps.voidLdFlags, []string{"-lwrapped"}) {
		t.Fatalf("app voidLdFlags = %v, want [-lwrapped]", deps.voidLdFlags)
	}
	wantIncludes := []string{
		filepath.Join(innerDir, "include"),
		filepath.Join(wrappedInstall, "include"),
	}
	if !reflect.DeepEqual(deps.includes, wantIncludes) {
		t.Fatalf("app includes = %v, want %v", deps.includes, wantIncludes)
	}
	for _, def := range []string{"OUTER=1", "INNER=1", "IMPL_A=1", "IMPL_B=1"} {
		found := false
		for _, got := range deps.defines {
			if got == def {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("app defines = %v, missing %q", deps.defines, def)
		}
	}

	blockedNode, err := graph.GetNode("//app_blocked:app_blocked")
	if err != nil {
		t.Fatal(err)
	}
	blockedDeps, err := s.collectDepArtifacts(blockedNode)
	if err != nil {
		t.Fatalf("collectDepArtifacts(app_blocked): %v", err)
	}
	if len(blockedDeps.artifacts) != 0 {
		t.Fatalf("app_blocked artifacts = %v, want empty when grouping TargetVoid has SetLinkable(false)", blockedDeps.artifacts)
	}
	if !reflect.DeepEqual(blockedDeps.defines, []string{"BLOCKED=1", "IMPL_B=1"}) {
		t.Fatalf("app_blocked defines = %v, want [BLOCKED=1 IMPL_B=1]", blockedDeps.defines)
	}

	runnerNode, err := graph.GetNode("//app_runner:app_runner")
	if err != nil {
		t.Fatal(err)
	}
	runnerDeps, err := s.collectDepArtifacts(runnerNode)
	if err != nil {
		t.Fatalf("collectDepArtifacts(app_runner): %v", err)
	}
	if len(runnerDeps.artifacts) != 0 {
		t.Fatalf("app_runner artifacts = %v, want empty for non-grouping TargetVoid with BuildFunc", runnerDeps.artifacts)
	}
}

func TestCollectDepArtifactsGroupingVoidRespectsHostBoundaryAndCXXLink(t *testing.T) {
	cxxDir := t.TempDir()
	hostDir := t.TempDir()
	groupDir := t.TempDir()
	appDir := t.TempDir()

	if err := os.WriteFile(filepath.Join(cxxDir, "impl.cpp"), []byte("extern \"C\" int f() { return 1; }\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "main.c"), []byte("int f(void); int main(void) { return f(); }\n"), 0644); err != nil {
		t.Fatal(err)
	}

	cxxLib := makeTargetWithDeps("cxxlib").SetKind(api.TargetStatic).AddFiles("impl.cpp")
	hostLib := makeTargetWithDeps("hostlib").SetKind(api.TargetStatic)
	hostGroup := makeTargetWithDeps("hgroup", "//hostlib:hostlib").SetKind(api.TargetVoid)
	cxxGroup := makeTargetWithDeps("cgroup", "//cxxlib:cxxlib").SetKind(api.TargetVoid)
	blockedGroup := makeTargetWithDeps("bgroup", "//cxxlib:cxxlib").SetKind(api.TargetVoid).SetLinkable(false)
	app := makeTargetWithDeps("app", "//cgroup:cgroup", "//hgroup:hgroup").SetKind(api.TargetBinary).AddFiles("main.c")
	appBlocked := makeTargetWithDeps("app_blocked", "//bgroup:bgroup").SetKind(api.TargetBinary).AddFiles("main.c")

	pkgMeta := map[string]PkgBuildMeta{
		"//hostlib": {Host: true},
		"//hgroup":  {Host: true},
	}
	targets := map[string]map[string]*api.Target{
		"//cxxlib":      {"cxxlib": cxxLib},
		"//hostlib":     {"hostlib": hostLib},
		"//hgroup":      {"hgroup": hostGroup},
		"//cgroup":      {"cgroup": cxxGroup},
		"//bgroup":      {"bgroup": blockedGroup},
		"//app":         {"app": app},
		"//app_blocked": {"app_blocked": appBlocked},
	}
	graph, err := NewBuildGraph(targets, pkgMeta)
	if err != nil {
		t.Fatalf("NewBuildGraph: %v", err)
	}

	s := makeTestScheduler(testSchedulerSpec{
		Graph:     graph,
		Toolchain: &toolchain.Toolchain{},
		Tools:     &ResolvedTools{},
		Packages: testPackageSpecsFromLayouts(map[string]*PackageLayout{
			"//cxxlib":      {Dirs: api.PkgDirs{SourceDir: cxxDir, BuildDir: cxxDir}, BuildKey: "k", Ready: true},
			"//hostlib":     {Dirs: api.PkgDirs{SourceDir: hostDir, BuildDir: hostDir}, BuildKey: "k", Ready: true},
			"//hgroup":      {Dirs: api.PkgDirs{SourceDir: hostDir, BuildDir: hostDir}, BuildKey: "k", Ready: true},
			"//cgroup":      {Dirs: api.PkgDirs{SourceDir: groupDir, BuildDir: groupDir}, BuildKey: "k", Ready: true},
			"//bgroup":      {Dirs: api.PkgDirs{SourceDir: groupDir, BuildDir: groupDir}, BuildKey: "k", Ready: true},
			"//app":         {Dirs: api.PkgDirs{SourceDir: appDir, BuildDir: appDir}, BuildKey: "k", Ready: true},
			"//app_blocked": {Dirs: api.PkgDirs{SourceDir: appDir, BuildDir: appDir}, BuildKey: "k", Ready: true},
		}),
		GlobalFlags: &[4][]string{},
	})

	wantCXX := placementOutput(t, cxxLib, s.pkgInfo("//cxxlib"), s.targetOS("//cxxlib"))
	wantHost := placementOutput(t, hostLib, s.pkgInfo("//hostlib"), s.targetOS("//hostlib"))
	for _, p := range []string{wantCXX, wantHost} {
		if err := os.WriteFile(p, []byte("archive"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	appNode, err := graph.GetNode("//app:app")
	if err != nil {
		t.Fatal(err)
	}
	deps, err := s.collectDepArtifacts(appNode)
	if err != nil {
		t.Fatalf("collectDepArtifacts(app): %v", err)
	}
	if !reflect.DeepEqual(deps.artifacts, []string{wantCXX}) {
		t.Fatalf("app artifacts = %v, want [%s] (host group must be isolated)", deps.artifacts, wantCXX)
	}

	needsCXX, err := s.needsCXXLink(appNode, []string{filepath.Join(appDir, "main.c")})
	if err != nil {
		t.Fatalf("needsCXXLink(app): %v", err)
	}
	if !needsCXX {
		t.Fatal("needsCXXLink(app) = false, want true through grouping TargetVoid")
	}

	blockedNode, err := graph.GetNode("//app_blocked:app_blocked")
	if err != nil {
		t.Fatal(err)
	}
	needsCXXBlocked, err := s.needsCXXLink(blockedNode, []string{filepath.Join(appDir, "main.c")})
	if err != nil {
		t.Fatalf("needsCXXLink(app_blocked): %v", err)
	}
	if needsCXXBlocked {
		t.Fatal("needsCXXLink(app_blocked) = true, want false when grouping TargetVoid has SetLinkable(false)")
	}
}

func TestNeedsCXXLinkGroupingVoidVisitedUnderStaticBeforeBinary(t *testing.T) {
	cxxDir := t.TempDir()
	cLibDir := t.TempDir()
	groupDir := t.TempDir()
	appDir := t.TempDir()

	if err := os.WriteFile(filepath.Join(cxxDir, "impl.cpp"), []byte("extern \"C\" int f() { return 1; }\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cLibDir, "mid.c"), []byte("int mid(void) { return 2; }\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "main.c"), []byte("int main(void) { return 0; }\n"), 0644); err != nil {
		t.Fatal(err)
	}

	cxxLib := makeTargetWithDeps("cxxlib").SetKind(api.TargetStatic).AddFiles("impl.cpp")
	grp := makeTargetWithDeps("grp", "//cxxlib:cxxlib").SetKind(api.TargetVoid)
	mid := makeTargetWithDeps("mid", "//grp:grp").SetKind(api.TargetStatic).AddFiles("mid.c")
	app := makeTargetWithDeps("app", "//mid:mid", "//grp:grp").SetKind(api.TargetBinary).AddFiles("main.c")

	graph, err := NewBuildGraph(map[string]map[string]*api.Target{
		"//cxxlib": {"cxxlib": cxxLib},
		"//grp":    {"grp": grp},
		"//mid":    {"mid": mid},
		"//app":    {"app": app},
	}, nil)
	if err != nil {
		t.Fatalf("NewBuildGraph: %v", err)
	}

	s := makeTestScheduler(testSchedulerSpec{
		Graph:     graph,
		Toolchain: &toolchain.Toolchain{},
		Tools:     &ResolvedTools{},
		Packages: testPackageSpecsFromLayouts(map[string]*PackageLayout{
			"//cxxlib": {Dirs: api.PkgDirs{SourceDir: cxxDir, BuildDir: cxxDir}, BuildKey: "k", Ready: true},
			"//grp":    {Dirs: api.PkgDirs{SourceDir: groupDir, BuildDir: groupDir}, BuildKey: "k", Ready: true},
			"//mid":    {Dirs: api.PkgDirs{SourceDir: cLibDir, BuildDir: cLibDir}, BuildKey: "k", Ready: true},
			"//app":    {Dirs: api.PkgDirs{SourceDir: appDir, BuildDir: appDir}, BuildKey: "k", Ready: true},
		}),
		GlobalFlags: &[4][]string{},
	})

	appNode, err := graph.GetNode("//app:app")
	if err != nil {
		t.Fatal(err)
	}
	needsCXX, err := s.needsCXXLink(appNode, []string{filepath.Join(appDir, "main.c")})
	if err != nil {
		t.Fatalf("needsCXXLink(app): %v", err)
	}
	if !needsCXX {
		t.Fatal("needsCXXLink(app) = false, want true even when grouping TargetVoid was first visited via TargetStatic")
	}
}

func TestBuildAllLinksThroughGroupingVoidTarget(t *testing.T) {
	root := t.TempDir()
	writeTestFiles(t, root, map[string]string{
		"impl/impl.c":           "int impl_value(void) { return 42; }\n",
		"iface/include/iface.h": "int impl_value(void);\n",
		"app/main.c":            "#include \"iface.h\"\nint main(void) { return impl_value() == 42 ? 0 : 1; }\n",
	})

	pkgDirs := map[string]string{
		"//impl":  filepath.Join(root, "impl"),
		"//iface": filepath.Join(root, "iface"),
		"//app":   filepath.Join(root, "app"),
	}
	pkgMeta := map[string]PkgBuildMeta{
		"//impl":  {Container: "//", VisPath: "@local/impl"},
		"//iface": {Container: "//", VisPath: "@local/iface", Deps: []string{"//impl"}},
		"//app":   {Container: "//", VisPath: "@local/app", Deps: []string{"//iface"}},
	}
	targets := map[string]map[string]*api.Target{
		"//impl": {
			"impl": api.NewTargetRegistry().Target("impl").
				SetKind(api.TargetStatic).
				AddFiles("impl.c"),
		},
		"//iface": {
			"iface": api.NewTargetRegistry().Target("iface").
				SetKind(api.TargetVoid).
				AddPublicIncludes("include").
				AddDeps("//impl:impl"),
		},
		"//app": {
			"app": api.NewTargetRegistry().Target("app").
				SetKind(api.TargetBinary).
				AddFiles("main.c").
				AddDeps("//iface:iface"),
		},
	}

	if err := makeTestSchedulerForRoot(t, root, targets, pkgMeta, pkgDirs).BuildAll(); err != nil {
		t.Fatalf("BuildAll through grouping TargetVoid failed: %v", err)
	}
}
