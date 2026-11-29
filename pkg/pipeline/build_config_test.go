package pipeline

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/buildscript"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/resolver"
)

func localSource(name string) *buildscript.Source {
	rel := strings.TrimPrefix(name, "//")
	src := buildscript.NewSource(name, "/p/"+rel+"/build.go", "/p/"+rel, api.SourceLocal)
	src.Container = api.LocalContainerID
	src.RelPath = rel
	return src
}

func localNode(name string, deps ...string) *resolver.PackageNode {
	rel := strings.TrimPrefix(name, "//")
	return &resolver.PackageNode{
		ID:        name,
		Container: api.LocalContainerID,
		RelPath:   rel,
		Kind:      resolver.SourceKindLocal,
		Source:    localSource(name),
		Pkg:       api.NewPackage(),
		Deps:      deps,
	}
}

func remoteNode(name string, deps ...string) *resolver.PackageNode {
	src := buildscript.NewSource(name, "/p/"+name+"/build.go", "/p/"+name, api.SourceRemote)
	container := name
	if repoName, _, ok := api.SplitPackageRef(name); ok {
		container = repoName
	}
	return &resolver.PackageNode{
		ID:        name,
		Container: container,
		Kind:      resolver.SourceKindRegistry,
		Source:    src,
		Pkg:       api.NewPackage(),
		Deps:      deps,
	}
}

func TestCollectNeededEmptyGraph(t *testing.T) {
	graph := &resolver.Graph{Packages: map[string]*resolver.PackageNode{}}
	needed, err := computeReachable(graph)
	if err != nil {
		t.Fatal(err)
	}
	if len(needed) != 0 {
		t.Errorf("empty graph should produce empty needed, got %v", needed)
	}
}

func TestCollectNeededSingleRootExplicit(t *testing.T) {
	root := localNode("//app")
	lib := localNode("//lib")
	graph := &resolver.Graph{
		Roots: []string{"//app"},
		Packages: map[string]*resolver.PackageNode{
			"//app": root,
			"//lib": lib,
		},
	}
	needed, err := computeReachable(graph)
	if err != nil {
		t.Fatal(err)
	}
	if len(needed) != 1 {
		t.Fatalf("with explicit root, only root should be seed: got %v", needed)
	}
	if !needed["//app"] {
		t.Error("//app should be the seed")
	}
}

func TestCollectNeededBFSFromRoot(t *testing.T) {
	root := localNode("//app", "//lib")
	lib := localNode("//lib", "official/remote-pkg")
	remote := remoteNode("official/remote-pkg")
	graph := &resolver.Graph{
		Roots: []string{"//app"},
		Packages: map[string]*resolver.PackageNode{
			"//app":               root,
			"//lib":               lib,
			"official/remote-pkg": remote,
		},
	}
	needed, err := computeReachable(graph)
	if err != nil {
		t.Fatal(err)
	}
	if !needed["//app"] || !needed["//lib"] || !needed["official/remote-pkg"] {
		t.Errorf("BFS should reach all deps: got %v", needed)
	}
}

func TestCollectNeededExcludesUnreachable(t *testing.T) {
	root := localNode("//app")
	orphan := localNode("//orphan")
	graph := &resolver.Graph{
		Roots: []string{"//app"},
		Packages: map[string]*resolver.PackageNode{
			"//app":    root,
			"//orphan": orphan,
		},
	}
	needed, err := computeReachable(graph)
	if err != nil {
		t.Fatal(err)
	}
	if needed["//orphan"] {
		t.Error("orphan (no one depends on it) should not be needed")
	}
	if !needed["//app"] {
		t.Error("root should be needed")
	}
}

func TestCollectNeededLibraryOnlyStillPulledInViaBFS(t *testing.T) {
	consumer := localNode("//app", "//lib")
	consumer.Pkg.OnRequire(func(ctx *api.RequireContext) {})
	libraryOnly := localNode("//lib")
	graph := &resolver.Graph{
		Packages: map[string]*resolver.PackageNode{
			"//app": consumer,
			"//lib": libraryOnly,
		},
	}
	needed, err := computeReachable(graph)
	if err != nil {
		t.Fatal(err)
	}
	if !needed["//app"] {
		t.Error("consumer with requires should be needed")
	}
	if !needed["//lib"] {
		t.Error("library-only package reachable via BFS should still be needed")
	}
}

func TestCollectNeededMultipleManifestRoots(t *testing.T) {
	r1 := localNode("//app1")
	r2 := localNode("//app2")
	graph := &resolver.Graph{
		Roots: []string{"//app1", "//app2"},
		Packages: map[string]*resolver.PackageNode{
			"//app1": r1,
			"//app2": r2,
		},
	}
	needed, err := computeReachable(graph)
	if err != nil {
		t.Fatalf("multiple manifest roots should succeed: %v", err)
	}
	if !needed["//app1"] || !needed["//app2"] {
		t.Fatalf("needed = %v, want both //app1 and //app2", needed)
	}
}

func emptyConfig() *config.ConfigFile {
	return &config.ConfigFile{
		Version: config.ConfigVersion,
		Global:  &config.GlobalConfig{Options: map[string]any{}},
		Entries: map[string]*config.EntryConfig{},
	}
}

func setupKConfigTest(t *testing.T, dir string) (*RuntimeContext, map[string]*api.PkgDirs, map[string]bool) {
	t.Helper()
	r := resolver.NewResolver(nil, t.TempDir())
	r.Graph().Order = []string{"p"}
	r.Graph().Packages["p"] = &resolver.PackageNode{ID: "p"}

	ctx := &RuntimeContext{
		Resolver:    r,
		Config:      emptyConfig(),
		allKConfigs: map[string][]*api.KConfigEntry{},
	}
	pkgDirs := map[string]*api.PkgDirs{"p": {SourceDir: dir}}
	needed := map[string]bool{"p": true}
	return ctx, pkgDirs, needed
}

func TestRestoreKConfigFilesNoEntrySkips(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, ".config")
	_ = os.WriteFile(configPath, []byte("preexisting"), 0644)

	ctx, pkgDirs, needed := setupKConfigTest(t, dir)
	ctx.allKConfigs["p"] = []*api.KConfigEntry{
		(&api.KConfigEntry{}).SetConfigPath(".config").SetSrcDir(dir),
	}

	if err := restoreKConfigFiles(ctx, pkgDirs, needed); err != nil {
		t.Fatalf("restoreKConfigFiles: %v", err)
	}

	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("preexisting .config should NOT be deleted when no config.json entry: %v", err)
	}
	if string(data) != "preexisting" {
		t.Errorf("file content = %q, want preexisting", string(data))
	}
}

func TestRestoreKConfigFilesEmptyKConfigDeletes(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, ".config")
	_ = os.WriteFile(configPath, []byte("preexisting"), 0644)

	ctx, pkgDirs, needed := setupKConfigTest(t, dir)
	ctx.allKConfigs["p"] = []*api.KConfigEntry{
		(&api.KConfigEntry{}).SetConfigPath(".config").SetSrcDir(dir),
	}
	config.SetEntry(ctx.Config, "p", &config.EntryConfig{KConfig: ""})

	if err := restoreKConfigFiles(ctx, pkgDirs, needed); err != nil {
		t.Fatalf("restoreKConfigFiles: %v", err)
	}

	if _, err := os.Stat(configPath); !os.IsNotExist(err) {
		t.Errorf(".config should be deleted when entry exists with empty kconfig: %v", err)
	}
}

func TestRestoreKConfigFilesWritesWhenChanged(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, ".config")

	ctx, pkgDirs, needed := setupKConfigTest(t, dir)
	ctx.allKConfigs["p"] = []*api.KConfigEntry{
		(&api.KConfigEntry{}).SetConfigPath(".config").SetSrcDir(dir),
	}
	config.SetEntry(ctx.Config, "p", &config.EntryConfig{KConfig: "CONFIG_NEW=y\n"})

	if err := restoreKConfigFiles(ctx, pkgDirs, needed); err != nil {
		t.Fatalf("restoreKConfigFiles: %v", err)
	}

	data, _ := os.ReadFile(configPath)
	if string(data) != "CONFIG_NEW=y\n" {
		t.Errorf("written content = %q, want CONFIG_NEW=y", string(data))
	}
}

func TestRestoreKConfigFilesSkipsWhenContentMatches(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, ".config")
	_ = os.WriteFile(configPath, []byte("CONFIG_SAME=y\n"), 0644)
	info, _ := os.Stat(configPath)
	origMtime := info.ModTime()

	ctx, pkgDirs, needed := setupKConfigTest(t, dir)
	ctx.allKConfigs["p"] = []*api.KConfigEntry{
		(&api.KConfigEntry{}).SetConfigPath(".config").SetSrcDir(dir),
	}
	config.SetEntry(ctx.Config, "p", &config.EntryConfig{KConfig: "CONFIG_SAME=y\n"})

	if err := restoreKConfigFiles(ctx, pkgDirs, needed); err != nil {
		t.Fatal(err)
	}

	newInfo, _ := os.Stat(configPath)
	if !newInfo.ModTime().Equal(origMtime) {
		t.Errorf("file was rewritten; mtime should be preserved to avoid stamp invalidation")
	}
}

func TestRestoreKConfigFilesAppliesPatches(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, ".config")

	ctx, pkgDirs, needed := setupKConfigTest(t, dir)
	ctx.allKConfigs["p"] = []*api.KConfigEntry{
		(&api.KConfigEntry{}).
			SetConfigPath(".config").
			SetSrcDir(dir).
			SetKConfigPatches(map[string]string{"CONFIG_OLD=n": "CONFIG_OLD=y"}),
	}
	config.SetEntry(ctx.Config, "p", &config.EntryConfig{KConfig: "CONFIG_OLD=n\n"})

	if err := restoreKConfigFiles(ctx, pkgDirs, needed); err != nil {
		t.Fatal(err)
	}

	data, _ := os.ReadFile(configPath)
	if string(data) != "CONFIG_OLD=y\n" {
		t.Errorf("patched content = %q, want CONFIG_OLD=y", string(data))
	}
	if _, err := os.Stat(configPath + ".tmp"); !os.IsNotExist(err) {
		t.Errorf("temporary file should not remain, stat err = %v", err)
	}
}

func TestResolveModePrecedence(t *testing.T) {
	cfg := &config.ConfigFile{Global: &config.GlobalConfig{Mode: "release"}}
	tests := []struct {
		flagVal   string
		configVal string
		want      string
	}{
		{"", "", api.ModeDebug},
		{"release", "", "release"},
		{"debug", "release", "debug"},
	}
	for _, tt := range tests {
		cfg.Global.Mode = tt.configVal
		got := ResolveMode(cfg, tt.flagVal)
		if got != tt.want {
			t.Errorf("ResolveMode(flag=%q, config=%q) = %q, want %q",
				tt.flagVal, tt.configVal, got, tt.want)
		}
	}
}

func TestResolveToolchainNamePrecedence(t *testing.T) {
	cfg := &config.ConfigFile{Global: &config.GlobalConfig{Toolchain: "arm-gcc"}}
	got := ResolveToolchainName(cfg, "explicit-tc", "")
	if got != "explicit-tc" {
		t.Errorf("flag should win: got %q", got)
	}

	got = ResolveToolchainName(cfg, "", "")
	if got != "arm-gcc" {
		t.Errorf("config should be fallback: got %q", got)
	}

	cfg.Global.Toolchain = ""
	got = ResolveToolchainName(cfg, "", "chip-tc")
	if got != "chip-tc" {
		t.Errorf("chip fallback should be used: got %q", got)
	}

	got = ResolveToolchainName(cfg, "", "")
	if got != "host" {
		t.Errorf("default should be host: got %q", got)
	}
}

func TestResolveWithDefault(t *testing.T) {
	tests := []struct {
		flag, cfgVal, def string
		want              string
	}{
		{"flag", "cfg", "def", "flag"},
		{"", "cfg", "def", "cfg"},
		{"", "", "def", "def"},
	}
	for _, tt := range tests {
		got := resolveWithDefault(tt.flag, tt.cfgVal, tt.def)
		if got != tt.want {
			t.Errorf("resolveWithDefault(%q,%q,%q) = %q, want %q",
				tt.flag, tt.cfgVal, tt.def, got, tt.want)
		}
	}
}

func TestMakeLocalPkgDirsLayout(t *testing.T) {
	layout, err := layoutFor(layoutInput{
		Local:     true,
		SourceDir: "/script",
		CCKey:     "/usr/bin/gcc@13",
		Mode:      "debug",
		Options:   map[string]any{"x": 1},
		Facts:     LayoutFacts{FlagsHash: "gh"},
		Ready:     true,
	})
	if err != nil {
		t.Fatal(err)
	}
	dirs := &layout.Dirs
	if dirs.SourceDir != "/script" {
		t.Errorf("SourceDir = %q", dirs.SourceDir)
	}
	if dirs.InstallDir != "" {
		t.Errorf("local pkgs should not have InstallDir, got %q", dirs.InstallDir)
	}
	if !stringsContains(dirs.BuildDir, filepath.FromSlash("/script/build/")) {
		t.Errorf("BuildDir should be under /script/build/: got %q", dirs.BuildDir)
	}
}

func TestMakeRemotePkgDirsLayout(t *testing.T) {
	material := LayoutFacts{Version: "1.0.0", Commit: "c0ffee", FlagsHash: "gh"}
	layout, err := layoutFor(layoutInput{
		PkgRoot: "/vd",
		CCKey:   "/usr/bin/gcc@13",
		Mode:    "release",
		Options: map[string]any{"x": 1},
		Facts:   material,
		Ready:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	dirs := &layout.Dirs
	if want := filepath.Join("/vd", "src"); dirs.SourceDir != want {
		t.Errorf("SourceDir = %q, want %q", dirs.SourceDir, want)
	}
	if !stringsContains(dirs.BuildDir, filepath.FromSlash("/vd/out/")) {
		t.Errorf("BuildDir should be under /vd/out/: got %q", dirs.BuildDir)
	}
	if !stringsContains(dirs.InstallDir, filepath.FromSlash("/vd/out/")) {
		t.Errorf("InstallDir should be under /vd/out/: got %q", dirs.InstallDir)
	}
	if dirs.InstallDir == "" {
		t.Error("remote pkg should have InstallDir")
	}
	member, err := layoutFor(layoutInput{
		PkgRoot: "/vd",
		Member:  "nested/member",
		CCKey:   "/usr/bin/gcc@13",
		Mode:    "release",
		Options: map[string]any{"x": 1},
		Facts:   material,
		Ready:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join("/vd", "src", "nested", "member"); member.Dirs.SourceDir != want {
		t.Errorf("member SourceDir = %q, want %q", member.Dirs.SourceDir, want)
	}
}

func TestCollectAllPkgOptionsFiltersByNeeded(t *testing.T) {
	cfg := emptyConfig()
	config.SetEntry(cfg, "needed", &config.EntryConfig{Options: map[string]any{"x": 1}})
	config.SetEntry(cfg, "unneeded", &config.EntryConfig{Options: map[string]any{"y": 2}})

	ctx := &RuntimeContext{Config: cfg}
	ctx.Resolver = resolver.NewResolver(nil, t.TempDir())
	ctx.Resolver.Graph().Order = []string{"needed", "unneeded"}

	needed := map[string]bool{"needed": true}
	got := collectAllPkgOptions(ctx, needed)
	if _, exists := got["needed"]; !exists {
		t.Error("needed package missing")
	}
	if _, exists := got["unneeded"]; exists {
		t.Error("unneeded package should be filtered out")
	}
}

func stringsContains(s, sub string) bool {
	return len(s) >= len(sub) && sortStringSearch(s, sub)
}

func sortStringSearch(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestRestoreKConfigFilesKeepsPatchedMtime(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, ".config")

	ctx, pkgDirs, needed := setupKConfigTest(t, dir)
	ctx.allKConfigs["p"] = []*api.KConfigEntry{
		(&api.KConfigEntry{}).
			SetConfigPath(".config").
			SetSrcDir(dir).
			SetKConfigPatches(map[string]string{"CONFIG_OLD=n": "CONFIG_OLD=y"}),
	}
	config.SetEntry(ctx.Config, "p", &config.EntryConfig{KConfig: "CONFIG_OLD=n\n"})

	if err := restoreKConfigFiles(ctx, pkgDirs, needed); err != nil {
		t.Fatal(err)
	}
	first, err := os.Stat(configPath)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond)
	if err := restoreKConfigFiles(ctx, pkgDirs, needed); err != nil {
		t.Fatal(err)
	}
	second, err := os.Stat(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if !first.ModTime().Equal(second.ModTime()) {
		t.Fatalf("patched file rewritten: %v -> %v", first.ModTime(), second.ModTime())
	}
}
