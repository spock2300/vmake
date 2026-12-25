package pipeline

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/buildscript"
	"github.com/spock2300/vmake/pkg/lockfile"
	"github.com/spock2300/vmake/pkg/resolver"
)

func addNativeMemberNode(s *buildPhaseState, containerID, rel, dir string) *resolver.PackageNode {
	name := containerID
	if rel != "" {
		name = containerID + "/" + rel
	}
	if s.ctx.DepGraph.Containers[containerID] == nil {
		s.ctx.DepGraph.Containers[containerID] = &resolver.ContainerNode{
			ID:      containerID,
			Repo:    strings.SplitN(containerID, "/", 2)[0],
			Kind:    resolver.SourceKindNative,
			Dir:     dir,
			Version: "1.0.0",
			Commit:  "resolved-commit",
		}
	}
	src := buildscript.NewSource(name, filepath.Join(dir, "build.go"), dir, api.SourceRemote)
	src.Container = containerID
	src.RelPath = rel
	node := resolver.NewPackageNode(name, containerID, rel, resolver.SourceKindNative, src, api.NewPackage().SetName(name))
	s.ctx.DepGraph.Packages[name] = node
	s.ctx.DepGraph.Order = append(s.ctx.DepGraph.Order, name)
	return node
}

func TestComputeDepOutputResolvesIntraContainerRef(t *testing.T) {
	s := sessionFixture(t)
	s.allTargets = make(map[string]map[string]*api.Target)
	containerID := "native/root"
	tool := "native/root/tool"
	lib := "native/root/lib"
	toolDir := filepath.Join(canonicalTempDir(t), "tool")
	libDir := filepath.Join(canonicalTempDir(t), "lib")
	addNativeMemberNode(s, containerID, "tool", toolDir)
	addNativeMemberNode(s, containerID, "lib", libDir)
	s.needed[tool] = true
	s.needed[lib] = true
	s.pkgDirs[tool] = &api.PkgDirs{SourceDir: toolDir, BuildDir: filepath.Join(canonicalTempDir(t), "tool-out")}
	s.pkgDirs[lib] = &api.PkgDirs{SourceDir: libDir, BuildDir: filepath.Join(canonicalTempDir(t), "lib-out")}
	target := api.NewTargetRegistry().Target("utils").SetKind(api.TargetStatic)
	s.allTargets[lib] = map[string]*api.Target{"utils": target}

	want := filepath.Join(s.pkgDirs[lib].BuildDir,
		api.TargetFilename(api.TargetStatic, "utils", s.cfg.Platform.OSOrHost()))
	if got := s.computeDepOutput(tool, "//lib:utils"); got != want {
		t.Fatalf("intra-container target ref = %q, want %q", got, want)
	}
	if got := s.computeDepOutput(tool, lib+":utils"); got != want {
		t.Fatalf("full target ref = %q, want %q", got, want)
	}
	if got := s.computeDepOutput(tool, "//lib"); got != want {
		t.Fatalf("intra-container bare ref = %q, want %q", got, want)
	}
	if got := s.computeDepOutput(tool, "//missing:utils"); got != "" {
		t.Fatalf("missing package = %q, want empty", got)
	}
	if got := s.computeDepOutput(tool, "//lib:missing"); got != "" {
		t.Fatalf("missing target = %q, want empty", got)
	}
}

func TestComputeDepOutputSamePkgAndSingleOutputVoid(t *testing.T) {
	s := sessionFixture(t)
	s.allTargets = make(map[string]map[string]*api.Target)
	appDir := canonicalTempDir(t)
	appBuild := filepath.Join(canonicalTempDir(t), "app-out")
	s.pkgDirs["//app"] = &api.PkgDirs{SourceDir: appDir, BuildDir: appBuild}

	buildCtx := api.NewBuildContext("//app", nil)
	buildCtx.Target("core").SetKind(api.TargetStatic)
	buildCtx.Target("gen_one").SetKind(api.TargetVoid).AddNamedOutput("hdr", filepath.Join(appBuild, "gen.h"))
	buildCtx.Target("gen_two").SetKind(api.TargetVoid).AddOutputs(filepath.Join(appBuild, "a"), filepath.Join(appBuild, "b"))
	buildCtx.Target("gen_zero").SetKind(api.TargetVoid)

	wantCore := filepath.Join(appBuild, api.TargetFilename(api.TargetStatic, "core", s.cfg.Platform.OSOrHost()))
	if got := s.computeDepOutputFor("//app", buildCtx, ":core"); got != wantCore {
		t.Fatalf("same-pkg :core = %q, want %q", got, wantCore)
	}
	if got := s.computeDepOutputFor("//app", buildCtx, "core"); got != wantCore {
		t.Fatalf("same-pkg core = %q, want %q", got, wantCore)
	}
	wantGen := filepath.Join(appBuild, "gen.h")
	if got := s.computeDepOutputFor("//app", buildCtx, ":gen_one"); got != wantGen {
		t.Fatalf("single-output void :gen_one = %q, want %q", got, wantGen)
	}
	if got := s.computeDepOutputFor("//app", buildCtx, ":gen_two"); got != "" {
		t.Fatalf("multi-output void :gen_two = %q, want empty", got)
	}
	if got := s.computeDepOutputFor("//app", buildCtx, ":gen_zero"); got != "" {
		t.Fatalf("zero-output void :gen_zero = %q, want empty", got)
	}
	if got := s.computeDepOutputFor("//app", buildCtx, ":missing"); got != "" {
		t.Fatalf("missing same-pkg target = %q, want empty", got)
	}
	if got := s.computeDepBuildDirFor("//app", buildCtx, ":gen_zero"); got != appBuild {
		t.Fatalf("zero-output void DepBuildDir :gen_zero = %q, want %q", got, appBuild)
	}
}

func TestTargetOutputBuildAndDryRun(t *testing.T) {
	s := sessionFixture(t)
	s.allTargets = make(map[string]map[string]*api.Target)
	depBuild := filepath.Join(canonicalTempDir(t), "dep-out")
	appBuild := filepath.Join(canonicalTempDir(t), "app-out")
	s.pkgDirs["//dep"] = &api.PkgDirs{SourceDir: canonicalTempDir(t), BuildDir: depBuild}
	s.pkgDirs["//app"] = &api.PkgDirs{SourceDir: canonicalTempDir(t), BuildDir: appBuild}
	s.ctx.DepGraph.Packages["//app"].Deps = []string{"//dep"}

	depBin := api.NewTargetRegistry().Target("fw").SetKind(api.TargetBinary).AddPostLinkBin().AddPostLinkHex()
	depVoid := api.NewTargetRegistry().Target("tool").SetKind(api.TargetVoid).AddNamedOutput("exe", filepath.Join(depBuild, "tool.bin"))
	depMulti := api.NewTargetRegistry().Target("multi").SetKind(api.TargetVoid).
		AddNamedOutput("a", filepath.Join(depBuild, "a.out")).
		AddNamedOutput("b", filepath.Join(depBuild, "b.out"))
	depZero := api.NewTargetRegistry().Target("zero").SetKind(api.TargetVoid)
	s.allTargets["//dep"] = map[string]*api.Target{
		"fw":    depBin,
		"tool":  depVoid,
		"multi": depMulti,
		"zero":  depZero,
	}

	appCtx := api.NewBuildContext("//app", nil)
	appCtx.Target("local_app").SetKind(api.TargetBinary).AddPostLinkBin()
	appCtx.Target("local_void").SetKind(api.TargetVoid).AddNamedOutput("cfg", "$builddir/cfg.json")

	// Same-package primary + named post-link + named void output (expanding $builddir)
	wantLocal := filepath.Join(appBuild, api.TargetFilename(api.TargetBinary, "local_app", s.cfg.Platform.OSOrHost()))
	if got, err := s.resolveTargetOutput("//app", appCtx, nil, ":local_app", ""); err != nil || got != wantLocal {
		t.Fatalf("same-pkg :local_app = (%q, %v), want %q", got, err, wantLocal)
	}
	if got, err := s.resolveTargetOutput("//app", appCtx, nil, "local_app", ""); err != nil || got != wantLocal {
		t.Fatalf("same-pkg local_app = (%q, %v), want %q", got, err, wantLocal)
	}
	if got, err := s.resolveTargetOutput("//app", appCtx, nil, ":local_app", "bin"); err != nil || got != wantLocal+".bin" {
		t.Fatalf("same-pkg :local_app#bin = (%q, %v), want %q", got, err, wantLocal+".bin")
	}
	if got, err := s.resolveTargetOutput("//app", appCtx, nil, ":local_void", ""); err != nil || got != filepath.Join(appBuild, "cfg.json") {
		t.Fatalf("same-pkg single-output void = (%q, %v)", got, err)
	}
	if got, err := s.resolveTargetOutput("//app", appCtx, nil, ":local_void", "cfg"); err != nil || got != filepath.Join(appBuild, "cfg.json") {
		t.Fatalf("same-pkg named void = (%q, %v)", got, err)
	}

	// Cross-package primary + named post-link + single/multi/zero void
	wantDep := filepath.Join(depBuild, api.TargetFilename(api.TargetBinary, "fw", s.cfg.Platform.OSOrHost()))
	if got, err := s.resolveTargetOutput("//app", appCtx, nil, "//dep:fw", ""); err != nil || got != wantDep {
		t.Fatalf("cross-pkg //dep:fw = (%q, %v), want %q", got, err, wantDep)
	}
	if got, err := s.resolveTargetOutput("//app", appCtx, nil, "//dep:fw", "hex"); err != nil || got != wantDep+".hex" {
		t.Fatalf("cross-pkg //dep:fw#hex = (%q, %v), want %q", got, err, wantDep+".hex")
	}
	if got, err := s.resolveTargetOutput("//app", appCtx, nil, "//dep:tool", ""); err != nil || got != filepath.Join(depBuild, "tool.bin") {
		t.Fatalf("cross-pkg single void = (%q, %v)", got, err)
	}
	if got, err := s.resolveTargetOutput("//app", appCtx, nil, "//dep:multi", "b"); err != nil || got != filepath.Join(depBuild, "b.out") {
		t.Fatalf("cross-pkg named multi void = (%q, %v)", got, err)
	}

	// Error cases
	for _, tc := range []struct {
		desc string
		ref  string
		name string
	}{
		{"multi void without name", "//dep:multi", ""},
		{"zero void without name", "//dep:zero", ""},
		{"missing named output", "//dep:fw", "nope"},
		{"missing target", "//dep:nope", ""},
		{"undeclared same-pkg target", ":future", ""},
		{"not directly required", "//other:t", ""},
	} {
		if got, err := s.resolveTargetOutput("//app", appCtx, nil, tc.ref, tc.name); err == nil {
			t.Errorf("%s: got %q, want error", tc.desc, got)
		}
	}
}

func TestComputeDepPackageDirResolvesPackageDirectory(t *testing.T) {
	s := sessionFixture(t)
	app := s.ctx.DepGraph.Packages["//app"]
	s.ctx.activeDeps = nil
	localDir := filepath.Join(s.ctx.Paths.ProjectDir, "dep")
	if got := s.pkgDirs["//dep"].SourceDir; got != localDir {
		t.Fatalf("local fixture package dir = %q, want %q", got, localDir)
	}
	s.srcCodeDirs["//dep"] = filepath.Join(canonicalTempDir(t), "local-upstream")
	app.Deps = []string{"//dep"}
	if got := s.computeDepPackageDir("//app", "//dep"); got != localDir {
		t.Fatalf("local dependency package dir = %q, want %q", got, localDir)
	}
	if got := s.computeDepPackageDir("//app", "//dep:lib"); got != localDir {
		t.Fatalf("local dependency target ref package dir = %q, want %q", got, localDir)
	}
	if got := s.computeDepSrcDir("//app", "//dep"); got != s.srcCodeDirs["//dep"] {
		t.Fatalf("local dependency source dir = %q, want %q", got, s.srcCodeDirs["//dep"])
	}

	containerID := "native/root"
	lib := "native/root/lib"
	recipeDir := canonicalTempDir(t)
	upstreamDir := filepath.Join(canonicalTempDir(t), "upstream")
	addNativeMemberNode(s, containerID, "lib", recipeDir)
	s.pkgDirs[lib] = &api.PkgDirs{SourceDir: recipeDir, BuildDir: canonicalTempDir(t)}
	s.srcCodeDirs[lib] = upstreamDir
	app.Deps = append(app.Deps, lib)
	if got := s.computeDepPackageDir("//app", lib+":utils"); got != recipeDir {
		t.Fatalf("native dependency package dir = %q, want recipe dir %q", got, recipeDir)
	}
	if got := s.computeDepSrcDir("//app", lib); got != upstreamDir {
		t.Fatalf("native dependency source dir = %q, want upstream dir %q", got, upstreamDir)
	}

	registry := "official/zlib"
	registryDir := canonicalTempDir(t)
	registrySrc := buildscript.NewSource(registry, filepath.Join(registryDir, "build.go"), registryDir, api.SourceRemote)
	s.ctx.DepGraph.Packages[registry] = resolver.NewPackageNode(registry, "official", "zlib", resolver.SourceKindRegistry, registrySrc, api.NewPackage().SetName(registry))
	s.pkgDirs[registry] = &api.PkgDirs{SourceDir: registryDir, BuildDir: canonicalTempDir(t)}
	app.Deps = append(app.Deps, registry)
	if got := s.computeDepPackageDir("//app", registry); got != registryDir {
		t.Fatalf("registry dependency package dir = %q, want %q", got, registryDir)
	}

	func() {
		defer func() {
			if r := recover(); r != nil {
				if _, ok := r.(*api.BuildScriptError); !ok {
					t.Fatalf("non-direct dependency panic = %#v, want *api.BuildScriptError", r)
				}
				return
			}
			t.Fatal("non-direct dependency did not panic")
		}()
		app.Deps = []string{"//dep"}
		s.computeDepPackageDir("//app", registry)
	}()
}

func TestComputeDepSrcDirResolvesPackageSource(t *testing.T) {
	s := sessionFixture(t)
	containerID := "native/root"
	tool := "native/root/tool"
	lib := "native/root/lib"
	toolDir := filepath.Join(canonicalTempDir(t), "tool")
	libDir := filepath.Join(canonicalTempDir(t), "lib")
	addNativeMemberNode(s, containerID, "tool", toolDir)
	addNativeMemberNode(s, containerID, "lib", libDir)
	s.needed[tool] = true
	s.needed[lib] = true
	s.pkgDirs[tool] = &api.PkgDirs{SourceDir: toolDir, BuildDir: canonicalTempDir(t)}
	s.pkgDirs[lib] = &api.PkgDirs{SourceDir: libDir, BuildDir: canonicalTempDir(t)}
	upstream := filepath.Join(canonicalTempDir(t), "third_party", "lib", "src")
	s.srcCodeDirs[lib] = upstream

	if got := s.computeDepSrcDir(tool, "//lib"); got != upstream {
		t.Fatalf("intra-container package ref = %q, want %q", got, upstream)
	}
	if got := s.computeDepSrcDir(tool, lib+":utils"); got != upstream {
		t.Fatalf("full package ref = %q, want %q", got, upstream)
	}
	if got := s.computeDepSrcDir(tool, "//missing"); got != "" {
		t.Fatalf("missing package = %q, want empty", got)
	}
}

func TestApplyBuildContextConfigResolvesIntraContainerImports(t *testing.T) {
	s := sessionFixture(t)
	containerID := "native/root"
	tool := "native/root/tool"
	lib := "native/root/lib"
	toolNode := addNativeMemberNode(s, containerID, "tool", filepath.Join(canonicalTempDir(t), "tool"))
	libPkg := api.NewPackage().SetName(lib)
	cfgCtx := api.NewConfigContext(lib)
	cfgCtx.Option("feature").SetType(api.OptionBool).SetDefault(true)
	libBuildCtx := api.NewBuildContext(lib, map[string]any{"feature": true})
	libBuildCtx.SetOptions(cfgCtx.GetOptions())
	libSrc := buildscript.NewSource(lib, "build.go", canonicalTempDir(t), api.SourceRemote)
	libSrc.Container = containerID
	libSrc.RelPath = "lib"
	s.ctx.DepGraph.Packages[lib] = resolver.NewPackageNode(lib, containerID, "lib", resolver.SourceKindNative, libSrc, libPkg)
	allBuildCtxs := map[string]*api.BuildContext{lib: libBuildCtx}

	for _, defines := range []bool{false, true} {
		t.Run(map[bool]string{false: "header-only", true: "defines"}[defines], func(t *testing.T) {
			node := resolver.NewPackageNode(tool, containerID, "tool", resolver.SourceKindNative, toolNode.Source, api.NewPackage().SetName(tool))
			res, err := api.BindEvalBuild(api.BindBuildInput{Facts: testBuildFacts(t, node.Pkg, tool, "")})
			if err != nil {
				t.Fatalf("BindEvalBuild: %v", err)
			}
			buildCtx := res.Ctx
			target := buildCtx.Target("app").SetKind(api.TargetStatic)
			buildCtx.GenerateConfigHeader()
			if defines {
				buildCtx.GenerateConfigDefines()
			}
			buildCtx.ImportConfig("//lib")
			applyBuildContextConfig(buildCtx, node, s.ctx, tool, allBuildCtxs, true)

			if got := buildCtx.ImportConfigs(); !reflect.DeepEqual(got, []string{lib}) {
				t.Fatalf("import configs = %v, want [%s]", got, lib)
			}
			if defines {
				if got := target.Defines(); !reflect.DeepEqual(got, []string{"CONFIG_FEATURE=1"}) {
					t.Fatalf("defines = %v, want [CONFIG_FEATURE=1]", got)
				}
			} else if got := target.Defines(); len(got) != 0 {
				t.Fatalf("header-only path injected defines: %v", got)
			}
			if !buildCtx.GenConfigHeader() {
				t.Fatal("config header flag was not persisted")
			}
		})
	}
}

func TestWriteLockfileLocksContainerNotNonGitMember(t *testing.T) {
	s := sessionFixture(t)
	containerID, memberID := "native/root", "native/root/member"
	delete(s.ctx.DepGraph.Packages, "//app")
	delete(s.ctx.DepGraph.Packages, "//dep")
	s.ctx.DepGraph.Order = nil
	s.ctx.DepGraph.Containers[containerID] = &resolver.ContainerNode{
		ID:       containerID,
		Repo:     "native",
		Kind:     resolver.SourceKindNative,
		URL:      "https://example.invalid/root.git",
		Versions: map[string]string{"1.0.0": "v1.0.0"},
		Version:  "1.0.0",
		Commit:   "abc123",
	}
	addNativeMemberNode(s, containerID, "member", canonicalTempDir(t))
	s.needed = map[string]bool{memberID: true}
	s.containerVersions[containerID] = "1.0.0"
	s.containerCommits[containerID] = "abc123"
	s.ctx.LockPath = filepath.Join(canonicalTempDir(t), "vmake.lock")
	s.ctx.Lock = lockfile.New()
	s.ctx.Lock.SetSource(memberID, &lockfile.LockedSource{Version: "1.0.0", Commit: "stale"})

	if err := s.writeLockfile(); err != nil {
		t.Fatal(err)
	}
	locked, err := lockfile.Load(s.ctx.LockPath)
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := locked.GetContainer(containerID)
	if !ok || entry.Version != "1.0.0" || entry.Commit != "abc123" || entry.Source != "native" {
		t.Fatalf("container lock = %+v", entry)
	}
	if _, ok := locked.GetSource(memberID); ok {
		t.Fatal("non-SetGit container member must not be locked in sources")
	}
}

func TestPreparePackagesNestedNativeMember(t *testing.T) {
	s := sessionFixture(t)
	containerID, memberID, member := "native/root", "native/root/a/b", "a/b"
	tree := remoteTreeDir(s.ctx, containerID)
	packageRoot := filepath.Join(tree, "src", filepath.FromSlash(member))
	if err := writePipelineFile(packageRoot, "build.go"); err != nil {
		t.Fatal(err)
	}
	delete(s.ctx.DepGraph.Packages, "//app")
	delete(s.ctx.DepGraph.Packages, "//dep")
	s.ctx.DepGraph.Order = nil
	s.ctx.DepGraph.Containers[containerID] = &resolver.ContainerNode{
		ID:       containerID,
		Repo:     "native",
		Kind:     resolver.SourceKindNative,
		Dir:      filepath.Join(tree, "src"),
		URL:      "unused",
		Versions: map[string]string{"1.0.0": "v1.0.0"},
		Version:  "1.0.0",
		Commit:   "resolved-commit",
	}
	addNativeMemberNode(s, containerID, member, packageRoot)
	s.ctx.Pins = map[string]string{containerID: "1.0.0"}
	s.needed = map[string]bool{memberID: true}
	s.allPkgOptions[memberID] = nil
	s.containerVersions[containerID] = "1.0.0"
	s.containerCommits[containerID] = "resolved-commit"
	s.containerTrees[containerID] = filepath.Join(tree, "src")

	if err := s.preparePackages(&sourceDownloadLog{}); err != nil {
		t.Fatal(err)
	}
	if got := s.containerCommits[containerID]; got != "resolved-commit" {
		t.Fatalf("container commit = %q, want resolved-commit", got)
	}
	if got := s.containerTrees[containerID]; got != filepath.Join(tree, "src") {
		t.Fatalf("container tree = %q, want %q", got, filepath.Join(tree, "src"))
	}
	dirs := s.pkgDirs[memberID]
	if dirs == nil || dirs.SourceDir != packageRoot {
		t.Fatalf("member dirs = %+v, want source %s", dirs, packageRoot)
	}
	wantOut := s.ctx.sourceStore().OutputDir(memberID)
	if !strings.HasPrefix(dirs.BuildDir, wantOut+string(filepath.Separator)) {
		t.Fatalf("member BuildDir = %s, want under %s", dirs.BuildDir, wantOut)
	}
}

func TestRemoteOwnerAndMemberPathNested(t *testing.T) {
	r := resolver.NewResolver(nil, canonicalTempDir(t))
	src := buildscript.NewSource("native/root/a/b", "build.go", canonicalTempDir(t), api.SourceRemote)
	src.Container = "native/root"
	src.RelPath = "a/b"
	r.Graph().Packages["native/root/a/b"] = resolver.NewPackageNode("native/root/a/b", "native/root", "a/b", resolver.SourceKindNative, src, api.NewPackage())
	rootSrc := buildscript.NewSource("native/root", "build.go", canonicalTempDir(t), api.SourceRemote)
	rootSrc.Container = "native/root"
	r.Graph().Packages["native/root"] = resolver.NewPackageNode("native/root", "native/root", "", resolver.SourceKindNative, rootSrc, api.NewPackage())
	ctx := &RuntimeContext{Resolver: r, DepGraph: r.Graph(), Paths: &Paths{DepsDir: canonicalTempDir(t)}}

	if got := remoteOwnerName(ctx, "native/root/a/b"); got != "native/root" {
		t.Fatalf("owner = %q, want native/root", got)
	}
	if got := r.Graph().Packages["native/root/a/b"].RelPath; got != "a/b" {
		t.Fatalf("member = %q, want a/b", got)
	}
	if got := r.Graph().Packages["native/root"].RelPath; got != "" {
		t.Fatalf("root member = %q, want empty", got)
	}
}

func TestNeededContainersCollectsContainerWithoutRootPackage(t *testing.T) {
	s := sessionFixture(t)
	containerID, memberID := "native/root", "native/root/member"
	addNativeMemberNode(s, containerID, "member", canonicalTempDir(t))
	s.ctx.DepGraph.Roots = []string{"//app"}
	s.ctx.DepGraph.Packages["//app"].Deps = []string{memberID}

	needed, err := resolveNeeded(s.ctx, true, false)
	if err != nil {
		t.Fatalf("resolveNeeded failed for member without root package: %v", err)
	}
	if !needed[memberID] {
		t.Fatal("member was not marked needed")
	}
	containers := NeededContainers(s.ctx.DepGraph, needed)
	if !containers[containerID] || containers[api.LocalContainerID] {
		t.Fatalf("NeededContainers = %+v, want only external container %s", containers, containerID)
	}
}

func writePipelineFile(dir, name string) error {
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, name), []byte("package main\n"), 0644)
}
