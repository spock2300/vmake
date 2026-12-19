package pipeline

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/buildscript"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/resolver"
)

func touchFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestCleanDirectoryUtilities(t *testing.T) {
	root := t.TempDir()
	key := "0123456789abcdef"
	buildBase := filepath.Join(root, "pkg", "build")
	touchFile(t, filepath.Join(buildBase, key, "art.o"), "obj")
	touchFile(t, filepath.Join(buildBase, "not-a-key", "keep"), "keep")
	touchFile(t, filepath.Join(buildBase, "file"), "file")
	CleanAllBuildDirs(filepath.Join(root, "pkg"), "//pkg")
	if _, err := os.Stat(filepath.Join(buildBase, key)); !os.IsNotExist(err) {
		t.Fatalf("key build dir survived: %v", err)
	}
	if _, err := os.Stat(filepath.Join(buildBase, "not-a-key", "keep")); err != nil {
		t.Fatalf("non-key directory removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(buildBase, "file")); err != nil {
		t.Fatalf("non-directory entry removed: %v", err)
	}
	CleanAllBuildDirs(filepath.Join(root, "missing"), "//missing")

	if !CleanDir(filepath.Join(root, "pkg"), "//pkg", "pkg") {
		t.Fatal("CleanDir reported false for existing dir")
	}
	if CleanDir(filepath.Join(root, "missing"), "//missing", "missing") {
		t.Fatal("CleanDir reported true for missing dir")
	}
	touchFile(t, filepath.Join(root, "remove-file"), "x")
	RemoveIfExists(filepath.Join(root, "remove-file"), "", "remove-file", false)
	if _, err := os.Stat(filepath.Join(root, "remove-file")); !os.IsNotExist(err) {
		t.Fatalf("RemoveIfExists file survived: %v", err)
	}
	RemoveIfExists(filepath.Join(root, "missing"), "//pkg", "missing", false)
	touchFile(t, filepath.Join(root, "dir-remove", "a"), "a")
	RemoveIfExists(filepath.Join(root, "dir-remove"), "//pkg", "dir-remove", true)
	if _, err := os.Stat(filepath.Join(root, "dir-remove")); !os.IsNotExist(err) {
		t.Fatalf("RemoveIfExists dir survived: %v", err)
	}

	outDir := filepath.Join(root, "out")
	touchFile(t, filepath.Join(outDir, "owner", "keydir", "bin"), "bin")
	touchFile(t, filepath.Join(outDir, ".hidden", "keydir", "bin"), "bin")
	touchFile(t, filepath.Join(outDir, "owner", ".hidden", "bin"), "bin")
	if err := os.WriteFile(filepath.Join(outDir, "file"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	CleanOutputDirs(outDir, "//pkg")
	if _, err := os.Stat(filepath.Join(outDir, "owner", "keydir")); !os.IsNotExist(err) {
		t.Fatalf("output build dir survived: %v", err)
	}
	if _, err := os.Stat(filepath.Join(outDir, ".hidden", "keydir")); err != nil {
		t.Fatalf("hidden output owner removed: %v", err)
	}
	CleanOutputDirs(filepath.Join(root, "missing-out"), "//pkg")

	if got := localPackageIDForRel("."); got != "//" {
		t.Fatalf("localPackageIDForRel(.) = %q", got)
	}
	if got := localPackageIDForRel(filepath.Join("a", "b")); got != "//a/b" {
		t.Fatalf("localPackageIDForRel(a/b) = %q", got)
	}
}

func TestScanPackagesAndCollectCleanEntries(t *testing.T) {
	root := t.TempDir()
	touchFile(t, filepath.Join(root, "build.go"), "package main\n")
	touchFile(t, filepath.Join(root, "pkgA", "build.go"), "package main\n")
	touchFile(t, filepath.Join(root, "pkgB", "sub", "build.go"), "package main\n")
	for _, skip := range []string{"build", "install", ".git", ".vmake", ".vmake_deps", "out", "node_modules"} {
		touchFile(t, filepath.Join(root, skip, "build.go"), "package main\n")
	}
	entries, err := ScanPackages(root)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, e := range entries {
		got[e.Name] = e.Dir
	}
	for name, rel := range map[string]string{"//": ".", "//pkgA": "pkgA", "//pkgB/sub": filepath.Join("pkgB", "sub")} {
		if got[name] != filepath.Join(root, rel) {
			t.Errorf("entry %s = %q, want %q (all=%v)", name, got[name], filepath.Join(root, rel), entries)
		}
	}
	if len(got) != 3 {
		t.Fatalf("scan entries = %v", got)
	}

	r := resolver.NewResolver(nil, filepath.Join(root, ".vmake_deps"))
	local := &resolver.PackageNode{
		ID: "//pkgA", Container: api.LocalContainerID, RelPath: "pkgA", Kind: resolver.SourceKindLocal,
		Source: buildscript.NewSource("//pkgA", filepath.Join(root, "pkgA", "build.go"), filepath.Join(root, "pkgA"), api.SourceLocal),
		Pkg:    api.NewPackage(),
	}
	remote := &resolver.PackageNode{
		ID: "repo/mod", Container: "repo", RelPath: "mod", Kind: resolver.SourceKindNative,
		Source: buildscript.NewSource("repo/mod", filepath.Join(root, "remote", "build.go"), filepath.Join(root, "remote"), api.SourceRemote),
		Pkg:    api.NewPackage(),
	}
	r.Graph().Order = []string{"//pkgA", "repo/mod"}
	r.Graph().Packages["//pkgA"] = local
	r.Graph().Packages["repo/mod"] = remote
	ctx := &RuntimeContext{Resolver: r, DepGraph: r.Graph()}
	selected := CollectCleanEntries(ctx)
	if len(selected) != 1 || selected[0].Name != "//pkgA" {
		t.Fatalf("CollectCleanEntries = %+v", selected)
	}
}

func TestRemainingBuildDirectoriesAndStaleDatabase(t *testing.T) {
	root := t.TempDir()
	localDir := filepath.Join(root, "pkgA")
	remoteBuild := filepath.Join(root, ".vmake_deps", "out", "owner", "keyA", "build")
	activeLocalKey := "1111111111111111"
	staleLocalKey := "2222222222222222"
	activeRemoteKey := "3333333333333333"
	staleRemoteKey := "4444444444444444"
	touchFile(t, filepath.Join(localDir, "build", activeLocalKey, "x"), "x")
	touchFile(t, filepath.Join(localDir, "build", staleLocalKey, "x"), "x")
	touchFile(t, filepath.Join(root, ".vmake_deps", "out", "owner", activeRemoteKey, "build", "x"), "x")
	touchFile(t, filepath.Join(root, ".vmake_deps", "out", "owner", staleRemoteKey, "build", "x"), "x")
	_ = remoteBuild

	local := &resolver.PackageNode{
		ID: "//pkgA", Container: api.LocalContainerID, RelPath: "pkgA", Kind: resolver.SourceKindLocal,
		Source: buildscript.NewSource("//pkgA", filepath.Join(localDir, "build.go"), localDir, api.SourceLocal),
		Pkg:    api.NewPackage(),
	}
	remote := &resolver.PackageNode{
		ID: "repo/mod", Container: "repo", Kind: resolver.SourceKindNative,
		Source: buildscript.NewSource("repo/mod", filepath.Join(root, "remote", "build.go"), filepath.Join(root, "remote"), api.SourceRemote),
		Pkg:    api.NewPackage(),
	}
	src := &resolver.PackageNode{ID: "//nosource", Container: api.LocalContainerID, RelPath: "nosource", Kind: resolver.SourceKindLocal, Pkg: api.NewPackage()}
	r := resolver.NewResolver(nil, filepath.Join(root, ".vmake_deps"))
	r.Graph().Order = []string{"//pkgA", "repo/mod", "//nosource"}
	r.Graph().Packages["//pkgA"] = local
	r.Graph().Packages["repo/mod"] = remote
	r.Graph().Packages["//nosource"] = src
	ctx := &RuntimeContext{Resolver: r, DepGraph: r.Graph(), Paths: &Paths{ProjectDir: root}}
	remaining := RemainingBuildDirectories(ctx, func(name string) *api.PkgDirs {
		switch name {
		case "//pkgA":
			return &api.PkgDirs{BuildDir: filepath.Join(localDir, "build", activeLocalKey)}
		case "repo/mod":
			return &api.PkgDirs{BuildDir: filepath.Join(root, ".vmake_deps", "out", "owner", activeRemoteKey, "build")}
		}
		return nil
	})
	if remaining != 2 {
		t.Fatalf("RemainingBuildDirectories = %d, want 2", remaining)
	}
	if got := RemainingBuildDirectories(ctx, nil); got != 2 {
		t.Fatalf("RemainingBuildDirectories without active remote dirs = %d, want 2", got)
	}
	compileDB := filepath.Join(root, "build", "compile_commands.json")
	touchFile(t, compileDB, "[]")
	RemoveStaleCompileDatabase(ctx)
	if _, err := os.Stat(compileDB); !os.IsNotExist(err) {
		t.Fatalf("stale compile database survived: %v", err)
	}
	RemoveStaleCompileDatabase(nil)
	RemoveStaleCompileDatabase(&RuntimeContext{})

	CleanPackages([]PkgCleanEntry{{Dir: localDir, Name: "//pkgA"}}, ctx, false)
}

func TestCleanPackagesInspectionAndAllPackages(t *testing.T) {
	root := t.TempDir()
	pkgDir := filepath.Join(root, "pkgA")
	touchFile(t, filepath.Join(pkgDir, "build.go"), "package main\n")
	key := "5555555555555555"
	touchFile(t, filepath.Join(pkgDir, "build", key, "obj.o"), "obj")
	touchFile(t, filepath.Join(root, "vmake.json"), `{"roots":["//nested"]}`)
	touchFile(t, filepath.Join(root, "nested", "build.go"), "package main\n")
	touchFile(t, filepath.Join(root, "nested", "vmake.json"), `{}`)
	touchFile(t, filepath.Join(root, "nested", "build", key, "keep"), "keep")
	ctx := &RuntimeContext{WorkDir: root, Paths: &Paths{ProjectDir: root, DepsDir: filepath.Join(root, ".vmake_deps"), CacheDir: filepath.Join(root, "cache")}}
	if err := RunClean(ctx, true, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(pkgDir, "build", key)); !os.IsNotExist(err) {
		t.Fatalf("clean --all kept package build dir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "nested", "build", key, "keep")); !os.IsNotExist(err) {
		t.Fatalf("clean --all kept nested package build dir: %v", err)
	}
}

func TestRunCleanUnitsValidationAndActiveClean(t *testing.T) {
	if err := RunClean(nil, false, false); err == nil || !strings.Contains(err.Error(), "project configuration is unavailable") {
		t.Fatalf("RunClean without project = %v", err)
	}
	if err := RunCleanUnits(nil, true, true, []string{"app"}); err == nil || !strings.Contains(err.Error(), "--unit cannot be combined with --all") {
		t.Fatalf("clean --all --unit = %v", err)
	}

	skipWithoutHostTools(t)
	s := sessionFixture(t)
	s.ctx.WorkDir = s.ctx.Paths.ProjectDir
	if err := RunCleanUnits(s.ctx, true, false, []string{"app"}); err != ErrUnitFilterSingleUnit {
		t.Fatalf("single-unit --unit clean = %v", err)
	}
	app := s.ctx.DepGraph.Packages["//app"]
	buildDir := ""
	touchFile(t, filepath.Join(s.ctx.Paths.ProjectDir, "build", "compile_commands.json"), "[]")
	cleanCalled := false
	app.Pkg.OnClean(func(ctx *api.CleanContext) {
		cleanCalled = true
		buildDir = ctx.BuildDir()
		touchFile(t, filepath.Join(buildDir, "stale.o"), "stale")
	})
	app.Pkg.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetVoid).SetDefault(true)
	})
	s.ctx.DepGraph.Packages["//dep"].Pkg.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("dep").SetKind(api.TargetVoid).SetDefault(true)
	})
	if err := RunCleanUnits(s.ctx, true, false, nil); err != nil {
		t.Fatal(err)
	}
	if !cleanCalled {
		t.Fatal("RunCleanUnits did not execute OnClean")
	}
	if _, err := os.Stat(buildDir); !os.IsNotExist(err) {
		t.Fatalf("active build dir survived clean: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.ctx.Paths.ProjectDir, "build", "compile_commands.json")); !os.IsNotExist(err) {
		t.Fatalf("compile database survived clean: %v", err)
	}

	multiCtx := &RuntimeContext{
		WorkDir:        s.ctx.Paths.ProjectDir,
		Resolver:       s.ctx.Resolver,
		DepGraph:       s.ctx.DepGraph,
		Paths:          s.ctx.Paths,
		ResolvedConfig: &config.ResolvedProjectConfig{MultiUnit: true, UnitOrder: []string{"app"}, UnitMap: map[string]*config.ResolvedUnit{"app": {Name: "app", Config: emptyConfig()}}},
	}
	if err := RunCleanUnits(multiCtx, true, false, []string{"missing"}); err == nil || !strings.Contains(err.Error(), "unknown build unit") {
		t.Fatalf("unknown unit clean = %v", err)
	}
}

func TestExecuteCleanHooksAndEvalHook(t *testing.T) {
	skipWithoutHostTools(t)
	s := sessionFixture(t)
	s.ctx.WorkDir = s.ctx.Paths.ProjectDir
	cleanCalls := 0
	s.ctx.DepGraph.Packages["//app"].Pkg.OnClean(func(ctx *api.CleanContext) { cleanCalls++ })
	if err := ExecuteCleanHooks(s.ctx, true, true, false); err != nil {
		t.Fatal(err)
	}
	if cleanCalls != 1 {
		t.Fatalf("ExecuteCleanHooks calls = %d", cleanCalls)
	}
	// A clean hook failure is reported with context.
	s.ctx.DepGraph.Packages["//app"].Pkg.OnClean(func(ctx *api.CleanContext) { panic("clean boom") })
	if err := ExecuteCleanHooks(s.ctx, true, true, false); err == nil || !strings.Contains(err.Error(), "OnClean") {
		t.Fatalf("failing ExecuteCleanHooks = %v", err)
	}
}
