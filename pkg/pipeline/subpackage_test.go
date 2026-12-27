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
	src := buildscript.NewSource(name, filepath.Join(dir, "build.go"), dir, true)
	src.Container = containerID
	src.RelPath = rel
	node := resolver.NewPackageNode(name, containerID, rel, resolver.SourceKindNative, src, api.BindNewTestPackage(name, ""))
	s.ctx.DepGraph.Packages[name] = node
	s.ctx.DepGraph.Order = append(s.ctx.DepGraph.Order, name)
	return node
}

func (s *declareStage) resolveTargetOutput(currentPkg string, currentCtx *api.BuildContext, callerTarget *api.Target, rawRef, outputName string) (string, error) {
	in := s.targetResolverInput(targetRefStrict, targetRefOpOutput, currentPkg, currentCtx, callerTarget, rawRef)
	in.OutputName = outputName
	res, err := resolveTargetReference(in)
	if err != nil {
		return "", err
	}
	return res.OutputPath, nil
}

func (s *declareStage) computeDepSourceDir(currentPkg, depRef string) string {
	return resolveDepSourceDir(s.rc.ctx, currentPkg, depRef, func(pkgName string, _ *resolver.PackageNode) string {
		if s.source.pkgDirs[pkgName] == nil {
			return ""
		}
		return s.source.effectiveSrcDir(pkgName)
	})
}

func TestTargetOutputBuildAndDryRun(t *testing.T) {
	s := sessionFixture(t)
	s.allTargets = make(map[string]map[string]*api.Target)
	depBuild := filepath.Join(canonicalTempDir(t), "dep-out")
	appBuild := filepath.Join(canonicalTempDir(t), "app-out")
	s.pkgDirs["//dep"] = &api.PkgDirs{RecipeDir: canonicalTempDir(t), BuildDir: depBuild}
	s.pkgDirs["//app"] = &api.PkgDirs{RecipeDir: canonicalTempDir(t), BuildDir: appBuild}
	s.ctx.DepGraph.Packages["//app"].Deps = []string{"//dep"}

	depBin := api.BindNewTestTarget("fw").SetKind(api.TargetBinary).AddPostLinkBin().AddPostLinkHex()
	depVoid := api.BindNewTestTarget("tool").SetKind(api.TargetVoid).AddNamedOutput("exe", filepath.Join(depBuild, "tool.bin"))
	depMulti := api.BindNewTestTarget("multi").SetKind(api.TargetVoid).
		AddNamedOutput("a", filepath.Join(depBuild, "a.out")).
		AddNamedOutput("b", filepath.Join(depBuild, "b.out"))
	depZero := api.BindNewTestTarget("zero").SetKind(api.TargetVoid)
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

	containerID := "native/root"
	tool := "native/root/tool"
	lib := "native/root/lib"
	toolNode := addNativeMemberNode(s, containerID, "tool", filepath.Join(canonicalTempDir(t), "tool"))
	addNativeMemberNode(s, containerID, "lib", filepath.Join(canonicalTempDir(t), "lib"))
	toolNode.Deps = []string{lib}
	libBuild := filepath.Join(canonicalTempDir(t), "lib-out")
	s.pkgDirs[tool] = &api.PkgDirs{RecipeDir: toolNode.Source.Dir, BuildDir: filepath.Join(canonicalTempDir(t), "tool-out")}
	s.pkgDirs[lib] = &api.PkgDirs{RecipeDir: canonicalTempDir(t), BuildDir: libBuild}
	s.allTargets[lib] = map[string]*api.Target{
		"utils": api.BindNewTestTarget("utils").SetKind(api.TargetStatic),
	}
	toolCtx := api.NewBuildContext(tool, nil)
	wantUtils := filepath.Join(libBuild, api.TargetFilename(api.TargetStatic, "utils", s.cfg.Platform.OSOrHost()))
	if got, err := s.resolveTargetOutput(tool, toolCtx, nil, "//lib:utils", ""); err != nil || got != wantUtils {
		t.Fatalf("intra-container //lib:utils = (%q, %v), want %q", got, err, wantUtils)
	}
	if got, err := s.resolveTargetOutput(tool, toolCtx, nil, lib+":utils", ""); err != nil || got != wantUtils {
		t.Fatalf("full ref %s:utils = (%q, %v), want %q", lib, got, err, wantUtils)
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

func TestComputeDepSourceDirResolvesPackageSourceAndValidatesDirectDeps(t *testing.T) {
	s := sessionFixture(t)
	app := s.ctx.DepGraph.Packages["//app"]
	s.ctx.activeDeps = nil
	localDir := filepath.Join(s.ctx.Paths.ProjectDir, "dep")
	if got := s.pkgDirs["//dep"].RecipeDir; got != localDir {
		t.Fatalf("local fixture package dir = %q, want %q", got, localDir)
	}
	s.sourceDirs["//dep"] = filepath.Join(canonicalTempDir(t), "local-upstream")
	app.Deps = []string{"//dep"}
	if got := s.computeDepSourceDir("//app", "//dep"); got != s.sourceDirs["//dep"] {
		t.Fatalf("local dependency source dir = %q, want %q", got, s.sourceDirs["//dep"])
	}
	if got := s.computeDepSourceDir("//app", "//dep:lib"); got != s.sourceDirs["//dep"] {
		t.Fatalf("local dependency target ref source dir = %q, want %q", got, s.sourceDirs["//dep"])
	}

	containerID := "native/root"
	tool := "native/root/tool"
	lib := "native/root/lib"
	toolDir := filepath.Join(canonicalTempDir(t), "tool")
	recipeDir := canonicalTempDir(t)
	upstreamDir := filepath.Join(canonicalTempDir(t), "upstream")
	toolNode := addNativeMemberNode(s, containerID, "tool", toolDir)
	addNativeMemberNode(s, containerID, "lib", recipeDir)
	toolNode.Deps = []string{lib}
	s.pkgDirs[tool] = &api.PkgDirs{RecipeDir: toolDir, BuildDir: canonicalTempDir(t)}
	s.pkgDirs[lib] = &api.PkgDirs{RecipeDir: recipeDir, BuildDir: canonicalTempDir(t)}
	s.sourceDirs[lib] = upstreamDir
	app.Deps = append(app.Deps, lib)
	if got := s.computeDepSourceDir("//app", lib); got != upstreamDir {
		t.Fatalf("native dependency source dir = %q, want upstream dir %q", got, upstreamDir)
	}
	if got := s.computeDepSourceDir(tool, "//lib"); got != upstreamDir {
		t.Fatalf("intra-container package ref = %q, want %q", got, upstreamDir)
	}
	if got := s.computeDepSourceDir(tool, lib+":utils"); got != upstreamDir {
		t.Fatalf("full package ref = %q, want %q", got, upstreamDir)
	}

	registry := "official/zlib"
	registryDir := canonicalTempDir(t)
	registryUpstream := filepath.Join(canonicalTempDir(t), "zlib-src")
	registrySrc := buildscript.NewSource(registry, filepath.Join(registryDir, "build.go"), registryDir, true)
	s.ctx.DepGraph.Packages[registry] = resolver.NewPackageNode(registry, "official", "zlib", resolver.SourceKindRegistry, registrySrc, api.BindNewTestPackage(registry, ""))
	s.pkgDirs[registry] = &api.PkgDirs{RecipeDir: registryDir, BuildDir: canonicalTempDir(t)}
	s.sourceDirs[registry] = registryUpstream
	app.Deps = append(app.Deps, registry)
	if got := s.computeDepSourceDir("//app", registry); got != registryUpstream {
		t.Fatalf("registry dependency source dir = %q, want %q", got, registryUpstream)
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
		s.computeDepSourceDir("//app", registry)
	}()
}

func TestApplyBuildContextConfigResolvesIntraContainerImports(t *testing.T) {
	s := sessionFixture(t)
	containerID := "native/root"
	tool := "native/root/tool"
	lib := "native/root/lib"
	toolNode := addNativeMemberNode(s, containerID, "tool", filepath.Join(canonicalTempDir(t), "tool"))
	libPkg := api.BindNewTestPackage(lib, "")
	cfgCtx := api.NewConfigContext(lib)
	cfgCtx.Option("feature").SetType(api.OptionBool).SetDefault(true)
	libBuildCtx := api.NewBuildContext(lib, map[string]any{"feature": true})
	api.BindSetBuildContextOptions(libBuildCtx, api.BindConfigOptions(cfgCtx))
	libSrc := buildscript.NewSource(lib, "build.go", canonicalTempDir(t), true)
	libSrc.Container = containerID
	libSrc.RelPath = "lib"
	s.ctx.DepGraph.Packages[lib] = resolver.NewPackageNode(lib, containerID, "lib", resolver.SourceKindNative, libSrc, libPkg)
	allBuildCtxs := map[string]*api.BuildContext{lib: libBuildCtx}

	for _, defines := range []bool{false, true} {
		t.Run(map[bool]string{false: "header-only", true: "defines"}[defines], func(t *testing.T) {
			node := resolver.NewPackageNode(tool, containerID, "tool", resolver.SourceKindNative, toolNode.Source, api.BindNewTestPackage(tool, ""))
			node.Pkg.OnBuild(func(buildCtx *api.BuildContext) {
				buildCtx.Target("app").SetKind(api.TargetStatic)
				if defines {
					buildCtx.GenerateConfigHeader()
					buildCtx.GenerateConfigDefines("//lib")
				} else {
					buildCtx.GenerateConfigHeader("//lib")
				}
			})
			res, err := api.BindEvalBuild(api.BindBuildInput{Facts: testBuildFacts(t, node.Pkg, tool, "")})
			if err != nil {
				t.Fatalf("BindEvalBuild: %v", err)
			}
			buildCtx := res.Ctx
			if err := applyBuildContextConfig(buildCtx, node, s.ctx, tool, allBuildCtxs, true); err != nil {
				t.Fatalf("applyBuildContextConfig: %v", err)
			}
			target := api.BindBuildContextTargets(buildCtx)["app"]

			if got := api.BindBuildContextImportConfigs(buildCtx); !reflect.DeepEqual(got, []string{lib}) {
				t.Fatalf("import configs = %v, want [%s]", got, lib)
			}
			if defines {
				if got := target.Defines(); !reflect.DeepEqual(got, []string{"CONFIG_FEATURE=1"}) {
					t.Fatalf("defines = %v, want [CONFIG_FEATURE=1]", got)
				}
			} else if got := target.Defines(); len(got) != 0 {
				t.Fatalf("header-only path injected defines: %v", got)
			}
			if !api.BindBuildContextGenConfigHeader(buildCtx) {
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
	if dirs == nil || dirs.RecipeDir != packageRoot {
		t.Fatalf("member dirs = %+v, want source %s", dirs, packageRoot)
	}
	wantOut := s.ctx.sourceStore().OutputDir(memberID)
	if !strings.HasPrefix(dirs.BuildDir, wantOut+string(filepath.Separator)) {
		t.Fatalf("member BuildDir = %s, want under %s", dirs.BuildDir, wantOut)
	}
}

func TestRemoteOwnerAndMemberPathNested(t *testing.T) {
	r := resolver.NewResolver(nil, canonicalTempDir(t))
	src := buildscript.NewSource("native/root/a/b", "build.go", canonicalTempDir(t), true)
	src.Container = "native/root"
	src.RelPath = "a/b"
	r.Graph().Packages["native/root/a/b"] = resolver.NewPackageNode("native/root/a/b", "native/root", "a/b", resolver.SourceKindNative, src, api.NewPackage())
	rootSrc := buildscript.NewSource("native/root", "build.go", canonicalTempDir(t), true)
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
