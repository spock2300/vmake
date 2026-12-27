package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func setPathsTestVmakeDir(t *testing.T) {
	t.Helper()
	previous := vmakeDir
	vmakeDir = canonicalTempDir(t)
	t.Cleanup(func() { vmakeDir = previous })
}

func writePathsTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func makePathsTestDir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
}

func TestSearchProjectDirFromPackageSubdir(t *testing.T) {
	setPathsTestVmakeDir(t)
	root := canonicalTempDir(t)
	makePathsTestDir(t, filepath.Join(root, ".vmake"))
	writePathsTestFile(t, filepath.Join(root, "build.go"), "package main\n")
	writePathsTestFile(t, filepath.Join(root, "firmware", "build.go"), "package main\n")

	got, ok := searchProjectDir(filepath.Join(root, "firmware"))
	if !ok || got != root {
		t.Fatalf("searchProjectDir(firmware) = %q, %v; want %q, true", got, ok, root)
	}
}

func TestSearchProjectDirFromProjectRoot(t *testing.T) {
	setPathsTestVmakeDir(t)
	root := canonicalTempDir(t)
	makePathsTestDir(t, filepath.Join(root, ".vmake"))
	writePathsTestFile(t, filepath.Join(root, "build.go"), "package main\n")

	got, ok := searchProjectDir(root)
	if !ok || got != root {
		t.Fatalf("searchProjectDir(root) = %q, %v; want %q, true", got, ok, root)
	}
}

func TestSearchProjectDirNestedProjectWins(t *testing.T) {
	setPathsTestVmakeDir(t)
	outer := canonicalTempDir(t)
	makePathsTestDir(t, filepath.Join(outer, ".vmake"))
	writePathsTestFile(t, filepath.Join(outer, "build.go"), "package main\n")
	nested := filepath.Join(outer, "nested")
	makePathsTestDir(t, filepath.Join(nested, ".vmake"))
	writePathsTestFile(t, filepath.Join(nested, "build.go"), "package main\n")
	writePathsTestFile(t, filepath.Join(nested, "pkg", "build.go"), "package main\n")

	for _, dir := range []string{nested, filepath.Join(nested, "pkg")} {
		got, ok := searchProjectDir(dir)
		if !ok || got != nested {
			t.Errorf("searchProjectDir(%q) = %q, %v; want %q, true", dir, got, ok, nested)
		}
	}
}

func TestSearchProjectDirStandaloneBuildGo(t *testing.T) {
	setPathsTestVmakeDir(t)
	dir := canonicalTempDir(t)
	writePathsTestFile(t, filepath.Join(dir, "build.go"), "package main\n")

	got, ok := searchProjectDir(dir)
	if !ok || got != dir {
		t.Fatalf("searchProjectDir(standalone) = %q, %v; want %q, true", got, ok, dir)
	}
}

func TestSearchProjectDirNearestBuildGoWins(t *testing.T) {
	setPathsTestVmakeDir(t)
	dir := canonicalTempDir(t)
	writePathsTestFile(t, filepath.Join(dir, "build.go"), "package main\n")
	pkg := filepath.Join(dir, "pkg")
	writePathsTestFile(t, filepath.Join(pkg, "build.go"), "package main\n")

	got, ok := searchProjectDir(pkg)
	if !ok || got != pkg {
		t.Fatalf("searchProjectDir(pkg) = %q, %v; want %q, true", got, ok, pkg)
	}
}

func TestSearchProjectDirChildBuildGoAloneIsNotProjectRoot(t *testing.T) {
	setPathsTestVmakeDir(t)
	dir := canonicalTempDir(t)
	writePathsTestFile(t, filepath.Join(dir, "system", "build.go"), "package main\n")

	if got, ok := searchProjectDir(dir); ok {
		t.Fatalf("searchProjectDir(dir with only child build.go) = %q, true; want false without vmake.json or .vmake", got)
	}
	writePathsTestFile(t, filepath.Join(dir, "vmake.json"), `{"roots":["//system"]}`)
	if got, ok := searchProjectDir(dir); !ok || got != dir {
		t.Fatalf("searchProjectDir(dir with vmake.json) = %q, %v; want %q, true", got, ok, dir)
	}
}

func TestSearchProjectDirIgnoresContainerVmake(t *testing.T) {
	setPathsTestVmakeDir(t)

	t.Run("without_build_go", func(t *testing.T) {
		container := canonicalTempDir(t)
		makePathsTestDir(t, filepath.Join(container, ".vmake"))
		fixture := filepath.Join(container, "fixture")
		writePathsTestFile(t, filepath.Join(fixture, "build.go"), "package main\n")

		got, ok := searchProjectDir(fixture)
		if !ok || got != fixture {
			t.Fatalf("searchProjectDir(fixture) = %q, %v; want %q, true", got, ok, fixture)
		}
	})

	t.Run("with_only_child_build_go", func(t *testing.T) {
		container := canonicalTempDir(t)
		makePathsTestDir(t, filepath.Join(container, ".vmake"))
		fixture := filepath.Join(container, "fixture")
		writePathsTestFile(t, filepath.Join(fixture, "build.go"), "package main\n")
		writePathsTestFile(t, filepath.Join(container, "other", "build.go"), "package main\n")

		got, ok := searchProjectDir(fixture)
		if !ok || got != fixture {
			t.Fatalf("searchProjectDir(fixture) = %q, %v; want %q, true", got, ok, fixture)
		}
	})
}

func TestSearchProjectDirIgnoresGlobalVmakeDir(t *testing.T) {
	home := canonicalTempDir(t)
	previous := vmakeDir
	vmakeDir = filepath.Join(home, ".vmake")
	t.Cleanup(func() { vmakeDir = previous })
	makePathsTestDir(t, vmakeDir)

	if got, ok := searchProjectDir(home); ok {
		t.Fatalf("searchProjectDir(home) = %q, true; global .vmake must not be a project marker", got)
	}
}

func TestSearchProjectDirNone(t *testing.T) {
	setPathsTestVmakeDir(t)
	if got, ok := searchProjectDir(canonicalTempDir(t)); ok {
		t.Fatalf("searchProjectDir(empty dir) = %q, true; want false", got)
	}
}

func TestFindEnclosingProjectRoot(t *testing.T) {
	setPathsTestVmakeDir(t)

	t.Run("skips_start_marker", func(t *testing.T) {
		root := canonicalTempDir(t)
		makePathsTestDir(t, filepath.Join(root, ".git"))
		makePathsTestDir(t, filepath.Join(root, ".vmake"))
		writePathsTestFile(t, filepath.Join(root, "build.go"), "package main\n")
		pkg := filepath.Join(root, "firmware")
		makePathsTestDir(t, filepath.Join(pkg, ".vmake"))
		writePathsTestFile(t, filepath.Join(pkg, "build.go"), "package main\n")

		got, ok := findEnclosingProjectRoot(pkg)
		if !ok || got != root {
			t.Fatalf("findEnclosingProjectRoot(pkg) = %q, %v; want %q, true", got, ok, root)
		}
	})

	t.Run("build_go_fallback_without_git", func(t *testing.T) {
		root := canonicalTempDir(t)
		makePathsTestDir(t, filepath.Join(root, ".vmake"))
		writePathsTestFile(t, filepath.Join(root, "build.go"), "package main\n")
		pkg := filepath.Join(root, "firmware")
		makePathsTestDir(t, filepath.Join(pkg, ".vmake"))
		writePathsTestFile(t, filepath.Join(pkg, "build.go"), "package main\n")

		got, ok := findEnclosingProjectRoot(pkg)
		if !ok || got != root {
			t.Fatalf("findEnclosingProjectRoot(pkg) = %q, %v; want %q, true", got, ok, root)
		}
	})

	t.Run("none_from_project_root", func(t *testing.T) {
		root := canonicalTempDir(t)
		makePathsTestDir(t, filepath.Join(root, ".vmake"))
		writePathsTestFile(t, filepath.Join(root, "build.go"), "package main\n")

		if got, ok := findEnclosingProjectRoot(root); ok {
			t.Fatalf("findEnclosingProjectRoot(root) = %q, true; want false", got)
		}
	})

	t.Run("child_build_go_alone_is_not_enclosing", func(t *testing.T) {
		base := canonicalTempDir(t)
		root := filepath.Join(base, "project")
		makePathsTestDir(t, filepath.Join(root, ".vmake"))
		writePathsTestFile(t, filepath.Join(root, "build.go"), "package main\n")
		writePathsTestFile(t, filepath.Join(base, "sibling", "build.go"), "package main\n")

		if got, ok := findEnclosingProjectRoot(root); ok {
			t.Fatalf("findEnclosingProjectRoot(project) = %q, true; a sibling build.go is not an enclosing project", got)
		}
	})
}

func TestLoadResolveParamsUsesProjectRootFromPackageSubdir(t *testing.T) {
	arrangeResolveTestGlobals(t)
	root := canonicalTempDir(t)
	makePathsTestDir(t, filepath.Join(root, ".vmake"))
	writePathsTestFile(t, filepath.Join(root, "build.go"), "package main\n")
	sub := filepath.Join(root, "firmware")
	writePathsTestFile(t, filepath.Join(sub, "build.go"), "package main\n")
	t.Chdir(sub)

	app := testApp(t)
	params, err := app.loadResolveParamsAt(app.findProjectDir(), false, false, false, "")
	if err != nil {
		t.Fatalf("loadResolveParams: %v", err)
	}
	if params.WorkDir != root {
		t.Errorf("workDir = %q, want project root %q", params.WorkDir, root)
	}
	if params.Paths.ProjectDir != root {
		t.Errorf("ProjectDir = %q, want project root %q", params.Paths.ProjectDir, root)
	}
	if _, err := os.Stat(filepath.Join(sub, ".gitignore")); !os.IsNotExist(err) {
		t.Errorf("loadResolveParams wrote .gitignore in the package subdirectory: %v", err)
	}
}

func TestInspectFromPackageSubdirUsesProjectRoot(t *testing.T) {
	project := filepath.Join(canonicalTempDir(t), "project")
	makePathsTestDir(t, filepath.Join(project, ".vmake"))
	writePathsTestFile(t, filepath.Join(project, "vmake.json"), `{"roots":["//firmware"]}`)
	writePathsTestFile(t, filepath.Join(project, "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
}
`)
	packageDir := filepath.Join(project, "firmware")
	writePathsTestFile(t, filepath.Join(packageDir, "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.AddRequires("//system")
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetBinary).AddDeps("//system:system").AddFiles("src/*.c")
	})
}
`)
	writePathsTestFile(t, filepath.Join(project, "system", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("system").SetKind(api.TargetStatic).AddFiles("src/*.c")
	})
}
`)

	stdout, stderr, code := runInspectCommand(t, packageDir, "inspect")
	if code != 0 {
		t.Fatalf("inspect exit = %d, stderr = %s", code, stderr)
	}
	envelope := decodeInspectEnvelope(t, stdout)
	if envelope.Status != "ok" || envelope.Data == nil {
		t.Fatalf("envelope = %+v", envelope)
	}
	if envelope.Data.Root != project {
		t.Fatalf("inspect root = %q, want %q", envelope.Data.Root, project)
	}
	if !slices.Contains(envelope.Data.Roots, "//firmware") {
		t.Errorf("roots = %v, want //firmware", envelope.Data.Roots)
	}
	if !inspectPackageNamed(t, envelope.Data, "//system").Needed {
		t.Error("sibling package //system was not resolved from the project root")
	}
	if !inspectPackageNamed(t, envelope.Data, "//firmware").Needed {
		t.Error("//firmware package is not needed")
	}
	for _, name := range []string{".vmake", ".gitignore"} {
		if _, err := os.Stat(filepath.Join(packageDir, name)); !os.IsNotExist(err) {
			t.Errorf("inspect created %s in the package subdirectory: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(project, ".gitignore")); err != nil {
		t.Errorf("inspect did not initialize the project root: %v", err)
	}
}

func TestSearchProjectDirGitRootFallback(t *testing.T) {
	setPathsTestVmakeDir(t)
	root := canonicalTempDir(t)
	makePathsTestDir(t, filepath.Join(root, ".git"))
	writePathsTestFile(t, filepath.Join(root, "build.go"), "package main\n")
	writePathsTestFile(t, filepath.Join(root, "firmware", "build.go"), "package main\n")

	got, ok := searchProjectDir(filepath.Join(root, "firmware"))
	if !ok || got != root {
		t.Fatalf("searchProjectDir(firmware) = %q, %v; want git root %q, true", got, ok, root)
	}
}

func TestSearchProjectDirGitFileFallback(t *testing.T) {
	setPathsTestVmakeDir(t)
	root := canonicalTempDir(t)
	writePathsTestFile(t, filepath.Join(root, ".git"), "gitdir: elsewhere\n")
	writePathsTestFile(t, filepath.Join(root, "build.go"), "package main\n")
	writePathsTestFile(t, filepath.Join(root, "pkg", "build.go"), "package main\n")

	got, ok := searchProjectDir(filepath.Join(root, "pkg"))
	if !ok || got != root {
		t.Fatalf("searchProjectDir(pkg) = %q, %v; want git root %q, true", got, ok, root)
	}
}

func TestSearchProjectDirGitRootWithoutBuildGoIgnored(t *testing.T) {
	setPathsTestVmakeDir(t)
	root := canonicalTempDir(t)
	makePathsTestDir(t, filepath.Join(root, ".git"))
	fixture := filepath.Join(root, "test_data", "fixture")
	writePathsTestFile(t, filepath.Join(fixture, "build.go"), "package main\n")

	got, ok := searchProjectDir(fixture)
	if !ok || got != fixture {
		t.Fatalf("searchProjectDir(fixture) = %q, %v; want %q, true", got, ok, fixture)
	}
}

func TestSearchProjectDirNestedVmakeBeatsGitRoot(t *testing.T) {
	setPathsTestVmakeDir(t)
	root := canonicalTempDir(t)
	makePathsTestDir(t, filepath.Join(root, ".git"))
	writePathsTestFile(t, filepath.Join(root, "build.go"), "package main\n")
	nested := filepath.Join(root, "nested")
	makePathsTestDir(t, filepath.Join(nested, ".vmake"))
	writePathsTestFile(t, filepath.Join(nested, "build.go"), "package main\n")
	writePathsTestFile(t, filepath.Join(nested, "pkg", "build.go"), "package main\n")

	got, ok := searchProjectDir(filepath.Join(nested, "pkg"))
	if !ok || got != nested {
		t.Fatalf("searchProjectDir(nested/pkg) = %q, %v; want nested project %q, true", got, ok, nested)
	}
}

func TestLoadResolveParamsUsesProjectOverride(t *testing.T) {
	arrangeResolveTestGlobals(t)
	project := canonicalTempDir(t)
	makePathsTestDir(t, filepath.Join(project, ".vmake"))
	writePathsTestFile(t, filepath.Join(project, "build.go"), "package main\n")
	outside := canonicalTempDir(t)
	t.Chdir(outside)
	app := testApp(t)
	app.projectOverride = project

	params, err := app.loadResolveParamsAt(app.findProjectDir(), false, false, false, "")
	if err != nil {
		t.Fatalf("loadResolveParams: %v", err)
	}
	if params.WorkDir != project {
		t.Errorf("workDir = %q, want project override %q", params.WorkDir, project)
	}
	if params.Paths.ProjectDir != project {
		t.Errorf("ProjectDir = %q, want project override %q", params.Paths.ProjectDir, project)
	}
	if _, err := os.Stat(filepath.Join(outside, ".gitignore")); !os.IsNotExist(err) {
		t.Errorf("loadResolveParams initialized the invocation directory: %v", err)
	}
	if _, err := os.Stat(filepath.Join(project, ".gitignore")); err != nil {
		t.Errorf("loadResolveParams did not initialize the project override: %v", err)
	}
}

func TestFindProjectDirOverrideRelative(t *testing.T) {
	arrangeResolveTestGlobals(t)
	parent := canonicalTempDir(t)
	project := filepath.Join(parent, "工程 space")
	makePathsTestDir(t, filepath.Join(project, ".vmake"))
	writePathsTestFile(t, filepath.Join(project, "build.go"), "package main\n")
	t.Chdir(parent)
	app := testApp(t)
	app.projectOverride = "工程 space"

	if got := app.findProjectDir(); got != project {
		t.Fatalf("findProjectDir() = %q, want %q", got, project)
	}
	if got := app.findProjectDirSoft(); got != project {
		t.Fatalf("findProjectDirSoft() = %q, want %q", got, project)
	}
}

func TestProjectFlagRegistration(t *testing.T) {
	app := testApp(t)
	flag := app.root.PersistentFlags().Lookup("project")
	if flag == nil {
		t.Fatal("root command has no --project flag")
	}
	if flag.Shorthand != "C" {
		t.Errorf("--project shorthand = %q, want C", flag.Shorthand)
	}
	if !strings.Contains(generateCLIRef(app.root), "--project <value> -C") {
		t.Error("CLI reference is missing the --project flag")
	}
}

func TestInspectProjectOverrideFromOutside(t *testing.T) {
	project := filepath.Join(canonicalTempDir(t), "proj")
	writePathsTestFile(t, filepath.Join(project, "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetBinary)
	})
}
`)
	outside := canonicalTempDir(t)
	stdout, stderr, code := runInspectCommand(t, outside, "inspect", "--project", project)
	if code != 0 {
		t.Fatalf("inspect --project exit = %d, stderr = %q", code, stderr)
	}
	envelope := decodeInspectEnvelope(t, stdout)
	if envelope.Status != "ok" || envelope.Data == nil {
		t.Fatalf("envelope = %+v", envelope)
	}
	if envelope.Data.Root != project {
		t.Fatalf("inspect root = %q, want project override %q", envelope.Data.Root, project)
	}
	if _, err := os.Stat(filepath.Join(outside, ".vmake")); !os.IsNotExist(err) {
		t.Errorf("inspect initialized the invocation directory: %v", err)
	}
}

func TestInspectProjectOverrideRelative(t *testing.T) {
	parent := canonicalTempDir(t)
	project := filepath.Join(parent, "工程 space")
	writePathsTestFile(t, filepath.Join(project, "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetBinary)
	})
}
`)
	stdout, stderr, code := runInspectCommand(t, parent, "-C", "工程 space", "inspect")
	if code != 0 {
		t.Fatalf("inspect -C exit = %d, stderr = %q", code, stderr)
	}
	envelope := decodeInspectEnvelope(t, stdout)
	if envelope.Status != "ok" || envelope.Data == nil || envelope.Data.Root != project {
		t.Fatalf("envelope root = %+v, want %q", envelope.Data, project)
	}
}

func TestInspectProjectOverrideInvalid(t *testing.T) {
	outside := canonicalTempDir(t)
	empty := canonicalTempDir(t)
	file := filepath.Join(outside, "build.go.txt")
	writePathsTestFile(t, file, "not a directory\n")

	for _, test := range []struct {
		name string
		path string
		want string
	}{
		{"missing", filepath.Join(outside, "missing"), "does not exist"},
		{"empty", empty, "is not a vmake project"},
		{"file", file, "is not a directory"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, stderr, code := runInspectCommand(t, outside, "inspect", "--project", test.path)
			if code != 2 {
				t.Fatalf("inspect --project %s exit = %d, want 2 (stderr %q)", test.name, code, stderr)
			}
			if !strings.Contains(stderr, test.want) {
				t.Fatalf("stderr = %q, want %q", stderr, test.want)
			}
		})
	}
}

func TestInspectFromPackageSubdirUsesGitRoot(t *testing.T) {
	project := filepath.Join(canonicalTempDir(t), "project")
	makePathsTestDir(t, filepath.Join(project, ".git"))
	writePathsTestFile(t, filepath.Join(project, "vmake.json"), `{"roots":["//firmware"]}`)
	writePathsTestFile(t, filepath.Join(project, "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
}
`)
	packageDir := filepath.Join(project, "firmware")
	writePathsTestFile(t, filepath.Join(packageDir, "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.AddRequires("//system")
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetBinary).AddDeps("//system:system")
	})
}
`)
	writePathsTestFile(t, filepath.Join(project, "system", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("system").SetKind(api.TargetStatic)
	})
}
`)

	check := func(t *testing.T, wantRootInitialized bool) {
		t.Helper()
		stdout, stderr, code := runInspectCommand(t, packageDir, "inspect")
		if code != 0 {
			t.Fatalf("inspect exit = %d, stderr = %s", code, stderr)
		}
		envelope := decodeInspectEnvelope(t, stdout)
		if envelope.Status != "ok" || envelope.Data == nil {
			t.Fatalf("envelope = %+v", envelope)
		}
		if envelope.Data.Root != project {
			t.Fatalf("inspect root = %q, want git root %q", envelope.Data.Root, project)
		}
		if !slices.Contains(envelope.Data.Roots, "//firmware") {
			t.Errorf("roots = %v, want //firmware", envelope.Data.Roots)
		}
		if !inspectPackageNamed(t, envelope.Data, "//system").Needed {
			t.Error("sibling package //system was not resolved from the git root")
		}
		for _, name := range []string{".vmake", ".gitignore"} {
			if _, err := os.Stat(filepath.Join(packageDir, name)); !os.IsNotExist(err) {
				t.Errorf("inspect created %s in the package subdirectory: %v", name, err)
			}
		}
		if wantRootInitialized {
			if _, err := os.Stat(filepath.Join(project, ".vmake")); err != nil {
				t.Errorf("inspect did not initialize the git root: %v", err)
			}
			if _, err := os.Stat(filepath.Join(project, ".gitignore")); err != nil {
				t.Errorf("inspect did not initialize the git root: %v", err)
			}
		}
	}

	check(t, true)
	check(t, true)
}

const shadowedRootBuildGo = `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
}
`

const shadowedPackageBuildGo = `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
}
`

func writeShadowedProject(t *testing.T) (string, string) {
	t.Helper()
	root := canonicalTempDir(t)
	for _, dir := range []string{
		filepath.Join(root, ".git"),
		filepath.Join(root, ".vmake"),
		filepath.Join(root, "firmware", ".vmake"),
	} {
		makePathsTestDir(t, dir)
	}
	writePathsTestFile(t, filepath.Join(root, "build.go"), shadowedRootBuildGo)
	writePathsTestFile(t, filepath.Join(root, "configs", "default.json"), "{}\n")
	writePathsTestFile(t, filepath.Join(root, "firmware", "build.go"), shadowedPackageBuildGo)
	writePathsTestFile(t, filepath.Join(root, "firmware", "configs", "default.json"), "{}\n")
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	return resolved, filepath.Join(resolved, "firmware")
}

func shadowedTreeSnapshot(t *testing.T, root string) []string {
	t.Helper()
	var paths []string
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if path == root {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		paths = append(paths, rel)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(paths)
	return paths
}

func runShadowedRootCommand(t *testing.T, workDir string, args ...string) (string, string, int) {
	t.Helper()
	return runCLI(t, workDir, canonicalTempDir(t), []string{
		"VMAKE_CACHE=" + canonicalTempDir(t),
		"VMAKE_TRUST_ALL=1",
	}, args...)
}
func TestShadowedRootRejectsHardRootCommands(t *testing.T) {
	for _, command := range []string{"build", "inspect"} {
		t.Run(command, func(t *testing.T) {
			root, pkg := writeShadowedProject(t)
			before := shadowedTreeSnapshot(t, root)
			marker := filepath.Join(pkg, ".vmake")

			stdout, stderr, code := runShadowedRootCommand(t, pkg, command)
			if code != 2 {
				t.Fatalf("%s from %s exit = %d, want 2 (stdout %q, stderr %q)", command, pkg, code, stdout, stderr)
			}
			for _, want := range []string{
				"project root " + pkg + " has a .vmake marker shadowing the enclosing project " + root,
				"run vmake -C " + root + " ...",
				"remove " + marker,
			} {
				if !strings.Contains(stderr, want) {
					t.Errorf("%s stderr missing %q:\n%s", command, want, stderr)
				}
			}
			if stdout != "" {
				t.Errorf("%s wrote to stdout before rejecting the shadowed root:\n%s", command, stdout)
			}

			after := shadowedTreeSnapshot(t, root)
			if !slices.Equal(before, after) {
				t.Errorf("%s mutated the shadowed project tree:\nbefore %v\nafter  %v", command, before, after)
			}
			if _, err := os.Stat(marker); err != nil {
				t.Errorf("%s removed the nested marker: %v", command, err)
			}
		})
	}
}

func TestShadowedRootRejectsFromDescendant(t *testing.T) {
	root, pkg := writeShadowedProject(t)
	descendant := filepath.Join(pkg, "src")
	if err := os.MkdirAll(descendant, 0755); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code := runShadowedRootCommand(t, descendant, "build")
	if code != 2 {
		t.Fatalf("build from descendant exit = %d, want 2 (stdout %q, stderr %q)", code, stdout, stderr)
	}
	if !strings.Contains(stderr, "project root "+pkg+" has a .vmake marker shadowing the enclosing project "+root) {
		t.Fatalf("stderr = %q", stderr)
	}
}

func TestShadowedRootProjectOverrideResolvesEnclosingProject(t *testing.T) {
	root, pkg := writeShadowedProject(t)
	stdout, stderr, code := runShadowedRootCommand(t, pkg, "-C", "..", "inspect")
	if code != 0 {
		t.Fatalf("inspect -C .. exit = %d, stderr = %q", code, stderr)
	}
	envelope := decodeInspectEnvelope(t, stdout)
	if envelope.Status != "ok" || envelope.Data == nil {
		t.Fatalf("envelope = %+v", envelope)
	}
	if envelope.Data.Root != root {
		t.Fatalf("inspect root = %q, want enclosing project %q", envelope.Data.Root, root)
	}
}

func TestShadowedRootDoesNotAffectProjectRoot(t *testing.T) {
	root, _ := writeShadowedProject(t)
	stdout, stderr, code := runShadowedRootCommand(t, root, "build")
	if code != 0 {
		t.Fatalf("build from project root exit = %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	if strings.Contains(stderr, "shadowing the enclosing project") {
		t.Fatalf("build from the project root reported a shadowed root:\n%s", stderr)
	}
}

func TestShadowedRootExplicitNestedOverride(t *testing.T) {
	_, pkg := writeShadowedProject(t)
	stdout, stderr, code := runShadowedRootCommand(t, pkg, "-C", ".", "inspect")
	if code != 0 {
		t.Fatalf("inspect -C . from the nested project exit = %d, stderr = %q", code, stderr)
	}
	envelope := decodeInspectEnvelope(t, stdout)
	if envelope.Status != "ok" || envelope.Data == nil {
		t.Fatalf("envelope = %+v", envelope)
	}
	if envelope.Data.Root != pkg {
		t.Fatalf("inspect root = %q, want the explicitly selected nested project %q", envelope.Data.Root, pkg)
	}
}

func TestShadowedRootFreshCloneWithoutRootMarker(t *testing.T) {
	root := canonicalTempDir(t)
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0755); err != nil {
		t.Fatal(err)
	}
	writePathsTestFile(t, filepath.Join(root, "build.go"), shadowedRootBuildGo)
	writePathsTestFile(t, filepath.Join(root, "firmware", "build.go"), shadowedPackageBuildGo)
	makePathsTestDir(t, filepath.Join(root, "firmware", ".vmake"))
	writePathsTestFile(t, filepath.Join(root, "firmware", "configs", "default.json"), "{}\n")
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	pkg := filepath.Join(root, "firmware")

	stdout, stderr, code := runShadowedRootCommand(t, pkg, "inspect")
	if code != 2 {
		t.Fatalf("inspect from a fresh clone exit = %d, want 2 (stdout %q, stderr %q)", code, stdout, stderr)
	}
	if !strings.Contains(stderr, "shadowing the enclosing project "+root) {
		t.Fatalf("stderr does not name the git root %q:\n%s", root, stderr)
	}
	for _, path := range []string{filepath.Join(root, ".vmake"), filepath.Join(root, ".gitignore"), filepath.Join(pkg, ".gitignore")} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("rejected inspect created %s: %v", path, err)
		}
	}
}

func symlinkOrSkip(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
}

func TestFindProjectDirSoftCanonicalizesAlias(t *testing.T) {
	arrangeResolveTestGlobals(t)
	base := canonicalTempDir(t)
	project := filepath.Join(base, "real-project")
	writePathsTestFile(t, filepath.Join(project, "vmake.json"), `{"roots":["//"]}`)
	writePathsTestFile(t, filepath.Join(project, "build.go"), "package main\n")
	alias := filepath.Join(base, "alias-project")
	symlinkOrSkip(t, project, alias)

	t.Run("cwd_alias", func(t *testing.T) {
		arrangeResolveTestGlobals(t)
		t.Chdir(alias)
		if got := testApp(t).findProjectDirSoft(); got != project {
			t.Fatalf("findProjectDirSoft() from alias cwd = %q, want %q", got, project)
		}
	})

	t.Run("override_alias", func(t *testing.T) {
		arrangeResolveTestGlobals(t)
		t.Chdir(base)
		app := testApp(t)
		app.projectOverride = alias
		if got := app.findProjectDirSoft(); got != project {
			t.Fatalf("findProjectDirSoft() with alias override = %q, want %q", got, project)
		}
	})
}

func TestResolveProjectRootIgnoresGlobalVmakeDirViaAlias(t *testing.T) {
	base := canonicalTempDir(t)
	home := filepath.Join(base, "real-home")
	previous := vmakeDir
	vmakeDir = filepath.Join(home, ".vmake")
	t.Cleanup(func() { vmakeDir = previous })
	makePathsTestDir(t, vmakeDir)

	homeAlias := filepath.Join(base, "home-alias")
	symlinkOrSkip(t, home, homeAlias)

	if got, ok := searchProjectDir(homeAlias); ok {
		t.Fatalf("searchProjectDir(homeAlias) = %q, true; global .vmake via alias must not be a project marker", got)
	}
	if got, err := resolveProjectRootFrom(homeAlias, ""); err == nil {
		t.Fatalf("resolveProjectRootFrom(homeAlias) = %q, nil; global .vmake via alias must not be a project root", got)
	}
}

func TestResolveProjectRootFromSymlinkedPackageSubdir(t *testing.T) {
	arrangeResolveTestGlobals(t)
	base := canonicalTempDir(t)
	project := filepath.Join(base, "real-project")
	writePathsTestFile(t, filepath.Join(project, "vmake.json"), `{"roots":["//lib"]}`)
	writePathsTestFile(t, filepath.Join(project, "lib", "build.go"), "package main\n")

	subAlias := filepath.Join(base, "lib-alias")
	symlinkOrSkip(t, filepath.Join(project, "lib"), subAlias)

	got, err := resolveProjectRootFrom(subAlias, "")
	if err != nil {
		t.Fatalf("resolveProjectRootFrom(subAlias): %v", err)
	}
	if got != project {
		t.Fatalf("resolveProjectRootFrom(subAlias) = %q, want %q", got, project)
	}

	t.Chdir(subAlias)
	if got := testApp(t).findProjectDirSoft(); got != project {
		t.Fatalf("findProjectDirSoft() from symlinked package subdir = %q, want %q", got, project)
	}
}

func TestValidateProjectDirUsesCanonicalAncestry(t *testing.T) {
	arrangeResolveTestGlobals(t)
	base := canonicalTempDir(t)
	project := filepath.Join(base, "real-project")
	writePathsTestFile(t, filepath.Join(project, "vmake.json"), `{"roots":["//lib"]}`)
	writePathsTestFile(t, filepath.Join(project, "lib", "build.go"), "package main\n")

	subAlias := filepath.Join(base, "lib-alias")
	symlinkOrSkip(t, filepath.Join(project, "lib"), subAlias)
	if got, err := resolveProjectRootFrom("", subAlias); err == nil || !strings.Contains(err.Error(), "is a package inside project") {
		t.Fatalf("resolveProjectRootFrom(-C subAlias) = %q, %v; want package-inside-project error", got, err)
	}

	standalone := filepath.Join(base, "standalone")
	writePathsTestFile(t, filepath.Join(standalone, "build.go"), "package main\n")
	nestedLink := filepath.Join(project, "ext-link")
	symlinkOrSkip(t, standalone, nestedLink)
	got, err := resolveProjectRootFrom("", nestedLink)
	if err != nil {
		t.Fatalf("resolveProjectRootFrom(-C nestedLink) failed: %v", err)
	}
	if got != standalone {
		t.Fatalf("resolveProjectRootFrom(-C nestedLink) = %q, want %q", got, standalone)
	}
}
