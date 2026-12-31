package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
	"github.com/spock2300/vmake/pkg/buildreport"
	"github.com/spock2300/vmake/pkg/buildscript"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/pipeline"
	"github.com/spock2300/vmake/pkg/resolver"
	"github.com/spock2300/vmake/pkg/toolchain"
)

func TestCleanPackagesRemovesOnlyActiveBuildDirectory(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "build.go")
	if err := os.WriteFile(path, []byte("package main\n"), 0644); err != nil {
		t.Fatal(err)
	}
	host, err := toolchain.GetManager().GetToolchain("host")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := build.ResolveTools(host, api.Platform{}); err != nil {
		t.Skipf("host tools unavailable: %v", err)
	}
	pkg := api.BindNewTestPackage("//", root)
	r := resolver.NewResolver(nil, filepath.Join(root, ".vmake_deps"))
	r.Graph().Packages["//"] = resolver.NewPackageNode("//", api.LocalContainerID, "", resolver.SourceKindLocal, buildscript.NewSource("//", path, root, false), pkg)
	r.Graph().Order = []string{"//"}
	r.Graph().Roots = []string{"//"}
	ctx := &RuntimeContext{
		WorkDir:  root,
		Resolver: r, DepGraph: r.Graph(),
		Config: &config.ConfigFile{Global: &config.GlobalConfig{Toolchain: "host"}},
		Paths:  &pipeline.Paths{ProjectDir: root, DepsDir: filepath.Join(root, ".vmake_deps"), CacheDir: filepath.Join(root, "cache")},
	}
	insp, err := pipeline.InspectWithOptions(ctx, pipeline.InspectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	view, ok := insp.Package("//")
	if !ok || view.Skipped {
		t.Fatal("inspection does not report //")
	}
	active := view.Dirs.BuildDir
	decoy := filepath.Join(root, "build", "other-configuration")
	for _, dir := range []string{active, decoy} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "artifact.o"), []byte("data"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := pipeline.RunCleanUnits(ctx, pipeline.CleanOptions{ProjectOpened: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(active); !os.IsNotExist(err) {
		t.Fatalf("active build directory survived clean: %v", err)
	}
	if _, err := os.Stat(decoy); err != nil {
		t.Fatalf("clean removed an unrelated build directory: %v", err)
	}
}

func TestCleanPackagesKeepsOtherConfigurationsWhenActiveMissing(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "build.go")
	if err := os.WriteFile(path, []byte("package main\n"), 0644); err != nil {
		t.Fatal(err)
	}
	host, err := toolchain.GetManager().GetToolchain("host")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := build.ResolveTools(host, api.Platform{}); err != nil {
		t.Skipf("host tools unavailable: %v", err)
	}
	pkg := api.BindNewTestPackage("//", root)
	r := resolver.NewResolver(nil, filepath.Join(root, ".vmake_deps"))
	r.Graph().Packages["//"] = resolver.NewPackageNode("//", api.LocalContainerID, "", resolver.SourceKindLocal, buildscript.NewSource("//", path, root, false), pkg)
	r.Graph().Order = []string{"//"}
	r.Graph().Roots = []string{"//"}
	ctx := &RuntimeContext{
		WorkDir:  root,
		Resolver: r, DepGraph: r.Graph(),
		Config: &config.ConfigFile{Global: &config.GlobalConfig{Toolchain: "host"}},
		Paths:  &pipeline.Paths{ProjectDir: root, DepsDir: filepath.Join(root, ".vmake_deps"), CacheDir: filepath.Join(root, "cache")},
	}
	decoy := filepath.Join(root, "build", "other-configuration")
	if err := os.MkdirAll(decoy, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(decoy, "artifact.o"), []byte("data"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := pipeline.RunCleanUnits(ctx, pipeline.CleanOptions{ProjectOpened: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(decoy); err != nil {
		t.Fatalf("clean removed a build directory for another configuration: %v", err)
	}
}

func TestCleanPackagesSkipsUnresolvedPackageToolchain(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "build.go")
	if err := os.WriteFile(path, []byte("package main\n"), 0644); err != nil {
		t.Fatal(err)
	}
	host, err := toolchain.GetManager().GetToolchain("host")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := build.ResolveTools(host, api.Platform{}); err != nil {
		t.Skipf("host tools unavailable: %v", err)
	}
	otherDir := filepath.Join(root, "other")
	if err := os.MkdirAll(otherDir, 0755); err != nil {
		t.Fatal(err)
	}
	otherPath := filepath.Join(otherDir, "build.go")
	if err := os.WriteFile(otherPath, []byte("package main\n"), 0644); err != nil {
		t.Fatal(err)
	}
	app := api.BindNewTestPackage("//", root)
	other := api.BindNewTestPackage("//other", otherDir)
	r := resolver.NewResolver(nil, filepath.Join(root, ".vmake_deps"))
	r.Graph().Packages["//"] = resolver.NewPackageNode("//", api.LocalContainerID, "", resolver.SourceKindLocal, buildscript.NewSource("//", path, root, false), app)
	r.Graph().Packages["//other"] = resolver.NewPackageNode("//other", api.LocalContainerID, "other", resolver.SourceKindLocal, buildscript.NewSource("//other", otherPath, otherDir, false), other)
	r.Graph().Order = []string{"//", "//other"}
	r.Graph().Roots = []string{"//"}
	ctx := &RuntimeContext{
		WorkDir:  root,
		Resolver: r, DepGraph: r.Graph(),
		Config: &config.ConfigFile{Global: &config.GlobalConfig{Toolchain: "host"}},
		Paths:  &pipeline.Paths{ProjectDir: root, DepsDir: filepath.Join(root, ".vmake_deps"), CacheDir: filepath.Join(root, "cache")},
	}
	config.SetEntry(ctx.Config, "//other", &config.EntryConfig{Options: map[string]any{api.ToolchainOptionName: "clean-missing-toolchain"}})
	if _, err := pipeline.InspectWithOptions(ctx, pipeline.InspectOptions{}); err == nil {
		t.Fatal("strict inspection accepted an unresolved package toolchain")
	}
	insp, err := pipeline.InspectWithOptions(ctx, pipeline.InspectOptions{SkipUnresolvedPackages: true})
	if err != nil {
		t.Fatal(err)
	}
	view, ok := insp.Package("//")
	if !ok || view.Skipped {
		t.Fatal("inspection does not report //")
	}
	active := view.Dirs.BuildDir
	otherDecoy := filepath.Join(build.LocalBuildBase(root, "//other"), "0123456789abcdef")
	for _, dir := range []string{active, otherDecoy} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "artifact.o"), []byte("data"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := pipeline.RunCleanUnits(ctx, pipeline.CleanOptions{ProjectOpened: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(active); !os.IsNotExist(err) {
		t.Fatalf("active build directory survived clean: %v", err)
	}
	if _, err := os.Stat(otherDecoy); err != nil {
		t.Fatalf("clean removed a directory of a package with an unresolved toolchain: %v", err)
	}
}

func TestCleanHooksRecoverScriptError(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "build.go")
	if err := os.WriteFile(path, []byte("package main\n"), 0644); err != nil {
		t.Fatal(err)
	}
	host, err := toolchain.GetManager().GetToolchain("host")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := build.ResolveTools(host, api.Platform{}); err != nil {
		t.Skipf("host tools unavailable: %v", err)
	}
	tcName := "clean-" + filepath.Base(filepath.Dir(root))
	copyTC := *host
	copyTC.Name = tcName
	tc := &copyTC
	if err := toolchain.GetManager().RegisterToolchain(tcName, tc); err != nil {
		t.Fatal(err)
	}
	pkg := api.BindNewTestPackage("//", root)
	pkg.OnClean(func(ctx *api.CleanContext) { ctx.String("undeclared") })
	r := resolver.NewResolver(nil, root)
	r.Graph().Packages["//"] = resolver.NewPackageNode("//", api.LocalContainerID, "", resolver.SourceKindLocal, buildscript.NewSource("//", path, root, false), pkg)
	r.Graph().Order = []string{"//"}
	r.Graph().Roots = []string{"//"}
	ctx := &RuntimeContext{Resolver: r, DepGraph: r.Graph(), Config: &config.ConfigFile{Global: &config.GlobalConfig{Toolchain: tcName}}, Paths: &pipeline.Paths{ProjectDir: root}}
	err = pipeline.ExecuteCleanHooks(ctx, false, true, true)
	var scriptErr *api.BuildScriptError
	if !errors.As(err, &scriptErr) {
		t.Fatalf("OnClean error was not returned: %v", err)
	}
}

func TestValidPkgRefComponent(t *testing.T) {
	for _, good := range []string{"official", "zlib", "a.b", "x-y_1"} {
		if !validPkgRefComponent(good) {
			t.Errorf("validPkgRefComponent(%q) = false", good)
		}
	}
	for _, bad := range []string{"", ".", "..", "a/b", `a\b`, "/abs"} {
		if validPkgRefComponent(bad) {
			t.Errorf("validPkgRefComponent(%q) = true", bad)
		}
	}
}

func TestCleanHooksWithoutFilterRunForUnneededPackages(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "build.go")
	if err := os.WriteFile(path, []byte("package main\n"), 0644); err != nil {
		t.Fatal(err)
	}
	host, err := toolchain.GetManager().GetToolchain("host")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := build.ResolveTools(host, api.Platform{}); err != nil {
		t.Skipf("host tools unavailable: %v", err)
	}
	marker := filepath.Join(root, "unneeded-cleaned")
	app := api.BindNewTestPackage("//", root)
	unneeded := api.BindNewTestPackage("//unneeded", root)
	unneeded.OnClean(func(*api.CleanContext) {
		_ = os.WriteFile(marker, []byte("cleaned"), 0644)
	})
	r := resolver.NewResolver(nil, filepath.Join(root, ".vmake_deps"))
	r.Graph().Packages["//"] = resolver.NewPackageNode("//", api.LocalContainerID, "", resolver.SourceKindLocal, buildscript.NewSource("//", path, root, false), app)
	r.Graph().Packages["//unneeded"] = resolver.NewPackageNode("//unneeded", api.LocalContainerID, "unneeded", resolver.SourceKindLocal, buildscript.NewSource("//unneeded", path, root, false), unneeded)
	r.Graph().Order = []string{"//", "//unneeded"}
	r.Graph().Roots = []string{"//"}
	ctx := &RuntimeContext{
		Resolver: r, DepGraph: r.Graph(),
		Config: &config.ConfigFile{Global: &config.GlobalConfig{Toolchain: "host"}},
		Paths:  &pipeline.Paths{ProjectDir: root, DepsDir: filepath.Join(root, ".vmake_deps"), CacheDir: filepath.Join(root, "cache")},
	}
	if err := pipeline.ExecuteCleanHooks(ctx, false, true, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("unneeded package OnClean did not run: %v", err)
	}
}

func buildKeyDirectories(t *testing.T, project string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(project, "build"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatal(err)
	}
	var dirs []string
	for _, entry := range entries {
		if entry.IsDir() && !strings.HasPrefix(entry.Name(), ".") {
			dirs = append(dirs, entry.Name())
		}
	}
	return dirs
}

func TestCleanReportsRemainingConfigurationsAndRemovesCompileDatabase(t *testing.T) {
	project := writeBuildReportProject(t, "int main(void) { return 0; }\n")
	if _, stderr, code := runBuildCommand(t, project, "build"); code != 0 {
		t.Fatalf("debug build exit = %d, stderr = %q", code, stderr)
	}
	if _, stderr, code := runBuildCommand(t, project, "build", "--set", "optimization=2", "--set", "assertions=off"); code != 0 {
		t.Fatalf("release build exit = %d, stderr = %q", code, stderr)
	}
	database := filepath.Join(project, "build", "compile_commands.json")
	if _, err := os.Stat(database); err != nil {
		t.Fatalf("compile database missing before clean: %v", err)
	}
	before := buildKeyDirectories(t, project)
	if len(before) != 2 {
		t.Fatalf("build key directories before clean = %v, want two configurations", before)
	}

	stdout, stderr, code := runBuildCommand(t, project, "clean")
	if code != 0 {
		t.Fatalf("clean exit = %d, stderr = %q", code, stderr)
	}
	if strings.Count(stdout, "Note:") != 1 || !strings.Contains(stdout, "Note: 1 build director(ies) for other configurations remain") {
		t.Fatalf("clean note missing or duplicated:\n%s", stdout)
	}
	if !strings.Contains(stdout, "'vmake clean --all' or 'vmake distclean'") {
		t.Fatalf("clean note lacks the removal suggestion:\n%s", stdout)
	}
	if after := buildKeyDirectories(t, project); len(after) != 1 || (after[0] != before[0] && after[0] != before[1]) {
		t.Fatalf("clean removed or invented other-configuration keys: before %v, after %v", before, after)
	}
	if _, err := os.Stat(database); !os.IsNotExist(err) {
		t.Fatalf("stale compile database survived clean: %v", err)
	}
	if _, err := os.Stat(buildreport.ReportPath(project)); !os.IsNotExist(err) {
		t.Fatalf("build report survived clean: %v", err)
	}

	stdout, stderr, code = runBuildCommand(t, project, "clean", "--all")
	if code != 0 {
		t.Fatalf("clean --all exit = %d, stderr = %q", code, stderr)
	}
	if strings.Contains(stdout, "Note:") {
		t.Fatalf("clean --all still warned about remaining configurations:\n%s", stdout)
	}
	if after := buildKeyDirectories(t, project); len(after) != 0 {
		t.Fatalf("clean --all left build key directories: %v", after)
	}
}

func TestRemainingBuildDirectoriesCountsOtherConfigurations(t *testing.T) {
	root := t.TempDir()
	newLocalNode := func(dir, name string) *resolver.PackageNode {
		t.Helper()
		path := filepath.Join(dir, "build.go")
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("package main\n"), 0644); err != nil {
			t.Fatal(err)
		}
		return resolver.NewPackageNode(name, api.LocalContainerID, strings.TrimPrefix(name, "//"), resolver.SourceKindLocal, buildscript.NewSource(name, path, dir, false), api.BindNewTestPackage(name, dir))
	}
	appDir, extraDir := filepath.Join(root, "app"), filepath.Join(root, "extra")
	r := resolver.NewResolver(nil, filepath.Join(root, ".vmake_deps"))
	r.Graph().Packages["//app"] = newLocalNode(appDir, "//app")
	r.Graph().Packages["//extra"] = newLocalNode(extraDir, "//extra")
	r.Graph().Order = []string{"//app", "//extra"}
	ctx := &RuntimeContext{Resolver: r, DepGraph: r.Graph()}
	appBase := build.LocalBuildBase(root, "//app")
	extraBase := build.LocalBuildBase(root, "//extra")
	dirs := map[string]*api.PkgDirs{
		"//app": {RecipeDir: appDir, BuildDir: filepath.Join(appBase, "0123456789abcdef")},
	}
	for _, dir := range []string{
		filepath.Join(appBase, "0123456789abcdef"),
		filepath.Join(appBase, "fedcba9876543210"),
		filepath.Join(appBase, "notes"),
		filepath.Join(extraBase, "1111111111111111"),
	} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	if got := pipeline.RemainingBuildDirectories(ctx, func(name string) *api.PkgDirs { return dirs[name] }); got != 2 {
		t.Fatalf("remaining build directories = %d, want 2", got)
	}
}

func TestCleanRemovesBuildAndTestReports(t *testing.T) {
	for _, command := range []string{"clean", "distclean"} {
		t.Run(command, func(t *testing.T) {
			project := writeTestCommandProject(t, passingTestSource)
			buildReportSnapshot := buildAndSnapshotBuildReport(t, project)
			if stdout, stderr, code := runBuildCommand(t, project, "test"); code != 0 {
				t.Fatalf("test exit = %d, stderr = %q\n%s", code, stderr, stdout)
			}
			if _, err := os.Stat(buildreport.TestReportPath(project)); err != nil {
				t.Fatalf("test report missing before clean: %v", err)
			}
			assertReportUnchanged(t, buildreport.ReportPath(project), buildReportSnapshot)
			stdout, stderr, code := runBuildCommand(t, project, command)
			if code != 0 {
				t.Fatalf("%s exit = %d, stderr = %q\n%s", command, code, stderr, stdout)
			}
			for _, path := range []string{buildreport.ReportPath(project), buildreport.TestReportPath(project)} {
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Fatalf("%s survived %s: %v", path, command, err)
				}
			}
		})
	}
}
