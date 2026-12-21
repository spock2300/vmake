package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/repo"
)

type visibilitySentinelFixture struct {
	project string
	state   string
	cache   string
}

type treeSnapshot map[string]string

type treeDifference struct {
	added   []string
	removed []string
	changed []string
}

func snapshotTree(t *testing.T, root string) treeSnapshot {
	t.Helper()
	snap := make(treeSnapshot)
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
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
		rel = filepath.ToSlash(rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		if d.IsDir() {
			snap[rel+"/"] = "dir"
			return nil
		}
		if info.Mode()&os.ModeSymlink != 0 {
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			snap[rel] = "link:" + target
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		snap[rel] = fmt.Sprintf("file:%s:%o", hex.EncodeToString(sum[:]), info.Mode().Perm())
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return snap
}

func diffTreeSnapshots(before, after treeSnapshot) treeDifference {
	var diff treeDifference
	for path, old := range before {
		next, ok := after[path]
		if !ok {
			diff.removed = append(diff.removed, path)
			continue
		}
		if next != old {
			diff.changed = append(diff.changed, path)
		}
	}
	for path := range after {
		if _, ok := before[path]; !ok {
			diff.added = append(diff.added, path)
		}
	}
	slices.Sort(diff.added)
	slices.Sort(diff.removed)
	slices.Sort(diff.changed)
	return diff
}

func assertTreeUnchanged(t *testing.T, label string, before, after treeSnapshot, allowAdded, allowRemoved []string) {
	t.Helper()
	diff := diffTreeSnapshots(before, after)
	slices.Sort(allowAdded)
	slices.Sort(allowRemoved)
	if len(diff.changed) != 0 {
		t.Fatalf("%s changed during rejected visibility preflight: %v", label, diff.changed)
	}
	if !slices.Equal(diff.added, allowAdded) {
		t.Fatalf("%s added %v, want only residual %v", label, diff.added, allowAdded)
	}
	if !slices.Equal(diff.removed, allowRemoved) {
		t.Fatalf("%s removed %v, want only residual %v", label, diff.removed, allowRemoved)
	}
}

func writeVisibilitySentinelBuild(t *testing.T, project string, seedReports bool) {
	t.Helper()
	writeProjectFile(t, filepath.Join(project, "build", "compile_commands.json"), `[{"directory":"/sentinel","file":"sentinel.c","command":"cc -c sentinel.c"}]`+"\n")
	writeProjectFile(t, filepath.Join(project, "build", "0123456789abcdef", "old.o"), "old product bytes")
	writeProjectFile(t, filepath.Join(project, "build", "sentinel-product.o"), "root product bytes")
	if seedReports {
		writeProjectFile(t, filepath.Join(project, "build", "vmake-build.json"), `{"schemaVersion":2,"buildId":"previous-build","status":"succeeded","command":"build"}`+"\n")
		writeProjectFile(t, filepath.Join(project, "build", "vmake-test.json"), `{"schemaVersion":2,"buildId":"previous-test","status":"succeeded","command":"test"}`+"\n")
	}
}

func makePackageVisibilitySentinel(t *testing.T, seedBuild, seedReports bool) visibilitySentinelFixture {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	root := canonicalTempDir(t)
	project := filepath.Join(root, "project")
	state := filepath.Join(root, "state")
	cache := filepath.Join(root, "cache")
	for _, dir := range []string{state, cache} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	upstream := filepath.Join(root, "upstream", "lib")
	createDepsTestGitRepo(t, upstream, map[string]string{
		"lib.c": "int lib(void) { return 1; }\n",
	}, "v1.0.0")
	writeProjectFile(t, filepath.Join(project, ".gitignore"), "sentinel-ignore\n.vmake_deps/\n")

	writeProjectFile(t, filepath.Join(project, "vmake.json"), `{
  "roots": ["//app"],
  "visibility": {
    "default": "deny",
    "rules": [
      {"name": "app-allow", "from": ["//app"], "allow": ["//lib"]}
    ]
  }
}`)
	writeProjectFile(t, filepath.Join(project, "configs", "default.json"), `{"version":"1"}`)
	writeProjectFile(t, filepath.Join(project, "app", "build.go"), `package main
import (
	"os"
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	p.AddRequires("//lib", "//bad")
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("app").SetKind(api.TargetVoid).SetBuildFunc(func(*api.Package) error {
			return os.WriteFile("compiled_marker.txt", []byte("ran"), 0644)
		})
	})
	p.OnClean(func(c *api.CleanContext) {
		_ = os.WriteFile("clean_marker.txt", []byte("cleaned"), 0644)
	})
}`)
	writeProjectFile(t, filepath.Join(project, "bad", "build.go"), `package main
import (
	"os"
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("bad").SetKind(api.TargetVoid).SetBuildFunc(func(*api.Package) error {
			return os.WriteFile("compiled_marker.txt", []byte("ran"), 0644)
		})
	})
}`)
	writeProjectFile(t, filepath.Join(project, "lib", "fix.patch"), "--- a/lib.c\n+++ b/lib.c\n@@ -1 +1,2 @@\n int lib(void) { return 1; }\n+/* patched */\n")
	writeProjectFile(t, filepath.Join(project, "lib", "build.go"), fmt.Sprintf(`package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnPackage(func(p *api.Package) {
		p.SetGit(%q)
		p.AddPatches("fix.patch")
	})
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("lib").SetKind(api.TargetStatic).AddFiles("lib.c")
	})
}`, filepath.ToSlash(upstream)))
	if seedBuild {
		writeVisibilitySentinelBuild(t, project, seedReports)
	}
	return visibilitySentinelFixture{project: project, state: state, cache: cache}
}

func makeTargetVisibilitySentinel(t *testing.T, withSetGit, seedBuild bool) visibilitySentinelFixture {
	t.Helper()
	root := canonicalTempDir(t)
	project := filepath.Join(root, "project")
	state := filepath.Join(root, "state")
	cache := filepath.Join(root, "cache")
	for _, dir := range []string{state, cache} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	appRequires := `p.AddRequires("//core")`
	writeProjectFile(t, filepath.Join(project, ".gitignore"), "sentinel-ignore\n.vmake_deps/\n")
	if withSetGit {
		if _, err := exec.LookPath("git"); err != nil {
			t.Skip("git not on PATH")
		}
		upstream := filepath.Join(root, "upstream", "lib")
		createDepsTestGitRepo(t, upstream, map[string]string{
			"lib.c": "int lib(void) { return 1; }\n",
		}, "v1.0.0")
		appRequires = `p.AddRequires("//core", "//lib")`
		writeProjectFile(t, filepath.Join(project, "lib", "fix.patch"), "--- a/lib.c\n+++ b/lib.c\n@@ -1 +1,2 @@\n int lib(void) { return 1; }\n+/* patched */\n")
		writeProjectFile(t, filepath.Join(project, "lib", "build.go"), fmt.Sprintf(`package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnPackage(func(p *api.Package) {
		p.SetGit(%q)
		p.AddPatches("fix.patch")
	})
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("lib").SetKind(api.TargetStatic).AddFiles("lib.c")
	})
}`, filepath.ToSlash(upstream)))
	}
	writeProjectFile(t, filepath.Join(project, "vmake.json"), `{
  "roots": ["//app"],
  "visibility": {
    "default": "deny",
    "rules": [
      {"name": "app-layer", "from": ["//app"], "allow": ["//core", "//lib"]},
      {"name": "core-layer", "from": ["//core"], "allow": ["//hal"]}
    ]
  }
}`)
	writeProjectFile(t, filepath.Join(project, "configs", "default.json"), `{"version":"1"}`)
	writeProjectFile(t, filepath.Join(project, "app", "test.c"), "int main(void) { return 0; }\n")
	writeProjectFile(t, filepath.Join(project, "app", "build.go"), `package main
import (
	"os"
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	`+appRequires+`
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("app").SetKind(api.TargetVoid).AddDeps("//hal:hal").SetBuildFunc(func(*api.Package) error {
			return os.WriteFile("compiled_marker.txt", []byte("ran"), 0644)
		})
		c.Target("app_test").SetKind(api.TargetBinary).SetTest(true).AddFiles("test.c")
	})
	p.OnClean(func(c *api.CleanContext) {
		_ = os.WriteFile("clean_marker.txt", []byte("cleaned"), 0644)
	})
}`)
	writeProjectFile(t, filepath.Join(project, "core", "build.go"), `package main
import (
	"os"
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	p.AddRequires("//hal")
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("core").SetKind(api.TargetVoid).AddDeps("//hal:hal").SetBuildFunc(func(*api.Package) error {
			return os.WriteFile("compiled_marker.txt", []byte("ran"), 0644)
		})
	})
}`)
	writeProjectFile(t, filepath.Join(project, "hal", "h.c"), "int hal(void) { return 1; }\n")
	writeProjectFile(t, filepath.Join(project, "hal", "build.go"), `package main
import (
	"os"
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("hal").SetKind(api.TargetStatic).AddFiles("h.c")
		c.Target("hal_void").SetKind(api.TargetVoid).SetBuildFunc(func(*api.Package) error {
			return os.WriteFile("compiled_marker.txt", []byte("ran"), 0644)
		})
	})
}`)
	if seedBuild {
		writeVisibilitySentinelBuild(t, project, false)
	}
	return visibilitySentinelFixture{project: project, state: state, cache: cache}
}

func (f visibilitySentinelFixture) run(t *testing.T, args ...string) (string, string, int) {
	t.Helper()
	env := []string{
		"VMAKE_CACHE=" + f.cache,
		"VMAKE_TRUST_ALL=0",
	}
	return runCLI(t, f.project, f.state, env, args...)
}

func lockResidualAdded(before treeSnapshot) []string {
	if _, exists := before[".vmake/"]; exists {
		return nil
	}
	return []string{".vmake/", ".vmake/_locks/", ".vmake/_locks/project.lock"}
}

func cacheLockResidual() []string {
	return []string{"_locks/", "_locks/lifecycle.lock"}
}

func assertNoCompiledArtifacts(t *testing.T, project string, markers ...string) {
	t.Helper()
	for _, rel := range markers {
		if _, err := os.Stat(filepath.Join(project, filepath.FromSlash(rel))); !os.IsNotExist(err) {
			t.Fatalf("compiled marker %s exists after rejected visibility preflight: %v", rel, err)
		}
	}
	if _, err := os.Stat(filepath.Join(project, "install")); !os.IsNotExist(err) {
		t.Fatalf("install output exists after rejected visibility preflight: %v", err)
	}
}

func assertNoLockOrMaterializedSources(t *testing.T, project string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(project, ".vmake", "vmake.lock")); !os.IsNotExist(err) {
		t.Fatalf("vmake.lock exists after rejected visibility preflight: %v", err)
	}
	if _, err := os.Stat(filepath.Join(project, ".vmake_deps")); !os.IsNotExist(err) {
		t.Fatalf("source dependency tree exists after rejected visibility preflight: %v", err)
	}
}

func assertVisibilityErrorOutput(t *testing.T, stdout, stderr string, code int, wantSubstrings ...string) {
	t.Helper()
	if code == 0 {
		t.Fatalf("visibility rejection exited 0: %s%s", stdout, stderr)
	}
	if !strings.Contains(stderr, "VMAKE_E_VISIBILITY") && !strings.Contains(stdout, "VMAKE_E_VISIBILITY") {
		t.Fatalf("missing VMAKE_E_VISIBILITY: stdout=%s stderr=%s", stdout, stderr)
	}
	for _, want := range wantSubstrings {
		if !strings.Contains(stderr, want) {
			t.Fatalf("stderr missing %q:\n%s", want, stderr)
		}
	}
}

func TestVisibilityPackageRejectionHasNoSideEffects(t *testing.T) {
	const wantViolation = `VMAKE_E_VISIBILITY: //app -> //bad not allowed by visibility rule "app-allow" (allow)`
	for _, tc := range []struct {
		name        string
		command     string
		seedReports bool
	}{
		{name: "build", command: "build", seedReports: true},
		{name: "rebuild", command: "rebuild", seedReports: true},
		{name: "test", command: "test", seedReports: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := makePackageVisibilitySentinel(t, true, tc.seedReports)
			projectBefore := snapshotTree(t, f.project)
			stateBefore := snapshotTree(t, f.state)
			cacheBefore := snapshotTree(t, f.cache)
			compileCommandsBefore, err := os.ReadFile(filepath.Join(f.project, "build", "compile_commands.json"))
			if err != nil {
				t.Fatal(err)
			}
			stdout, stderr, code := f.run(t, tc.command)
			assertVisibilityErrorOutput(t, stdout, stderr, code, wantViolation)

			compileCommandsAfter, err := os.ReadFile(filepath.Join(f.project, "build", "compile_commands.json"))
			if err != nil {
				t.Fatalf("compile_commands.json removed on %s visibility rejection: %v", tc.command, err)
			}
			if string(compileCommandsAfter) != string(compileCommandsBefore) {
				t.Fatalf("compile_commands.json changed on %s visibility rejection", tc.command)
			}
			allowedAdded := lockResidualAdded(projectBefore)
			if tc.command == "rebuild" {
				allowedAdded = append(allowedAdded, "app/clean_marker.txt")
				if _, err := os.Stat(filepath.Join(f.project, "app", "clean_marker.txt")); err != nil {
					t.Fatalf("rebuild clean ran without OnClean marker: %v", err)
				}
			} else if _, err := os.Stat(filepath.Join(f.project, "app", "clean_marker.txt")); !os.IsNotExist(err) {
				t.Fatalf("%s visibility rejection unexpectedly ran OnClean: %v", tc.command, err)
			}
			assertTreeUnchanged(t, "project", projectBefore, snapshotTree(t, f.project), allowedAdded, nil)
			assertTreeUnchanged(t, "state", stateBefore, snapshotTree(t, f.state), nil, nil)
			assertTreeUnchanged(t, "cache", cacheBefore, snapshotTree(t, f.cache), cacheLockResidual(), nil)
			assertNoLockOrMaterializedSources(t, f.project)
			assertNoCompiledArtifacts(t, f.project, "app/compiled_marker.txt", "bad/compiled_marker.txt")
			if tc.seedReports {
				if _, err := os.Stat(filepath.Join(f.project, "build", "vmake-build.json")); err != nil {
					t.Fatalf("previous build report rewritten or removed: %v", err)
				}
				if _, err := os.Stat(filepath.Join(f.project, "build", "vmake-test.json")); err != nil {
					t.Fatalf("previous test report rewritten or removed: %v", err)
				}
			} else {
				for _, report := range []string{"vmake-build.json", "vmake-test.json"} {
					if _, err := os.Stat(filepath.Join(f.project, "build", report)); !os.IsNotExist(err) {
						t.Fatalf("visibility rejection created %s: %v", report, err)
					}
				}
			}
		})
	}
}

func TestVisibilityTargetRejectionHasNoSideEffects(t *testing.T) {
	const wantViolation = `VMAKE_E_VISIBILITY: //app -> //hal not allowed by visibility rule "app-layer" (allow) (via //app:app -> //hal:hal)`
	for _, tc := range []struct {
		name    string
		command string
	}{
		{name: "build", command: "build"},
		{name: "rebuild", command: "rebuild"},
		{name: "test", command: "test"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := makeTargetVisibilitySentinel(t, false, true)
			projectBefore := snapshotTree(t, f.project)
			stateBefore := snapshotTree(t, f.state)
			cacheBefore := snapshotTree(t, f.cache)
			compileCommandsBefore, err := os.ReadFile(filepath.Join(f.project, "build", "compile_commands.json"))
			if err != nil {
				t.Fatal(err)
			}
			stdout, stderr, code := f.run(t, tc.command)
			assertVisibilityErrorOutput(t, stdout, stderr, code, wantViolation)
			if !strings.Contains(stdout, "Executing OnBuild...") {
				t.Fatalf("target-level preflight did not record allowed OnBuild execution:\n%s", stdout)
			}

			compileCommandsAfter, err := os.ReadFile(filepath.Join(f.project, "build", "compile_commands.json"))
			if err != nil {
				t.Fatalf("compile_commands.json removed on %s visibility rejection: %v", tc.command, err)
			}
			if string(compileCommandsAfter) != string(compileCommandsBefore) {
				t.Fatalf("compile_commands.json changed on %s visibility rejection", tc.command)
			}
			allowedAdded := lockResidualAdded(projectBefore)
			if tc.command == "rebuild" {
				allowedAdded = append(allowedAdded, "app/clean_marker.txt")
				if _, err := os.Stat(filepath.Join(f.project, "app", "clean_marker.txt")); err != nil {
					t.Fatalf("rebuild clean ran without OnClean marker: %v", err)
				}
			} else if _, err := os.Stat(filepath.Join(f.project, "app", "clean_marker.txt")); !os.IsNotExist(err) {
				t.Fatalf("%s visibility rejection unexpectedly ran OnClean: %v", tc.command, err)
			}
			assertTreeUnchanged(t, "project", projectBefore, snapshotTree(t, f.project), allowedAdded, nil)
			assertTreeUnchanged(t, "state", stateBefore, snapshotTree(t, f.state), nil, nil)
			assertTreeUnchanged(t, "cache", cacheBefore, snapshotTree(t, f.cache), cacheLockResidual(), nil)
			assertNoLockOrMaterializedSources(t, f.project)
			assertNoCompiledArtifacts(t, f.project, "app/compiled_marker.txt", "core/compiled_marker.txt", "hal/compiled_marker.txt")
			for _, report := range []string{"vmake-build.json", "vmake-test.json"} {
				if _, err := os.Stat(filepath.Join(f.project, "build", report)); !os.IsNotExist(err) {
					t.Fatalf("visibility rejection created %s: %v", report, err)
				}
			}
		})
	}

	t.Run("target_setgit_defers_lock_and_build_side_effects", func(t *testing.T) {
		f := makeTargetVisibilitySentinel(t, true, true)
		projectBefore := snapshotTree(t, f.project)
		cacheBefore := snapshotTree(t, f.cache)
		compileCommandsBefore, err := os.ReadFile(filepath.Join(f.project, "build", "compile_commands.json"))
		if err != nil {
			t.Fatal(err)
		}
		stdout, stderr, code := f.run(t, "build")
		assertVisibilityErrorOutput(t, stdout, stderr, code, wantViolation)
		if !strings.Contains(stdout, "Executing OnBuild...") {
			t.Fatalf("target-level preflight did not record allowed OnBuild execution:\n%s", stdout)
		}
		// Target normalization needs the declared layout, so SetGit source
		// preparation may materialize under .vmake_deps before the check; the
		// lockfile and build side effects must still be deferred.
		if _, err := os.Stat(filepath.Join(f.project, ".vmake_deps", "src", filepath.FromSlash(repo.CanonicalSourceKey("//lib")), "src")); err != nil {
			t.Fatalf("expected allowed target-level SetGit materialization: %v", err)
		}
		if _, err := os.Stat(filepath.Join(f.project, ".vmake", "vmake.lock")); !os.IsNotExist(err) {
			t.Fatalf("target-level visibility rejection wrote vmake.lock: %v", err)
		}
		compileCommandsAfter, err := os.ReadFile(filepath.Join(f.project, "build", "compile_commands.json"))
		if err != nil || string(compileCommandsAfter) != string(compileCommandsBefore) {
			t.Fatalf("compile_commands.json changed: %v", err)
		}
		projectAfter := snapshotTree(t, f.project)
		diff := diffTreeSnapshots(projectBefore, projectAfter)
		if len(diff.changed) != 0 || !slices.Equal(diff.removed, []string(nil)) {
			t.Fatalf("target-level rejection changed/removed files: changed=%v removed=%v", diff.changed, diff.removed)
		}
		var unexpected []string
		for _, path := range diff.added {
			switch {
			case path == ".vmake/" || path == ".vmake/_locks/" || path == ".vmake/_locks/project.lock":
			case strings.HasPrefix(path, ".vmake_deps/"):
			default:
				unexpected = append(unexpected, path)
			}
		}
		if len(unexpected) != 0 {
			t.Fatalf("target-level rejection added unexpected paths: %v", unexpected)
		}
		if len(diffTreeSnapshots(cacheBefore, snapshotTree(t, f.cache)).removed) != 0 {
			t.Fatalf("target-level rejection removed cache entries")
		}
		assertNoCompiledArtifacts(t, f.project, "app/compiled_marker.txt", "core/compiled_marker.txt", "hal/compiled_marker.txt")
		for _, report := range []string{"vmake-build.json", "vmake-test.json"} {
			if _, err := os.Stat(filepath.Join(f.project, "build", report)); !os.IsNotExist(err) {
				t.Fatalf("visibility rejection created %s: %v", report, err)
			}
		}
	})
}

func TestVisibilityRejectionDoesNotCreateBuildDirectory(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	for _, tc := range []struct {
		name    string
		command string
		target  bool
	}{
		{name: "build_package", command: "build"},
		{name: "rebuild_package", command: "rebuild"},
		{name: "test_package", command: "test"},
		{name: "build_target", command: "build", target: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var f visibilitySentinelFixture
			if tc.target {
				f = makeTargetVisibilitySentinel(t, false, false)
			} else {
				f = makePackageVisibilitySentinel(t, false, false)
			}
			before := snapshotTree(t, f.project)
			stdout, stderr, code := f.run(t, tc.command)
			if code == 0 || (!strings.Contains(stdout, "VMAKE_E_VISIBILITY") && !strings.Contains(stderr, "VMAKE_E_VISIBILITY")) {
				t.Fatalf("visibility rejection failed: code=%d out=%s err=%s", code, stdout, stderr)
			}
			if _, err := os.Stat(filepath.Join(f.project, "build")); !os.IsNotExist(err) {
				t.Fatalf("visibility rejection created build/: %v", err)
			}
			allowedAdded := lockResidualAdded(before)
			if tc.command == "rebuild" {
				allowedAdded = append(allowedAdded, "app/clean_marker.txt")
			}
			assertTreeUnchanged(t, "project", before, snapshotTree(t, f.project), allowedAdded, nil)
			assertNoLockOrMaterializedSources(t, f.project)
		})
	}
}

func TestVisibilityMultiUnitRejectionKeepsSortedViolations(t *testing.T) {
	root := canonicalTempDir(t)
	project := filepath.Join(root, "project")
	state := filepath.Join(root, "state")
	cache := filepath.Join(root, "cache")
	for _, dir := range []string{state, cache} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	writeProjectFile(t, filepath.Join(project, ".gitignore"), "sentinel-ignore\n.vmake_deps/\n")
	writeProjectFile(t, filepath.Join(project, "vmake.json"), `{
  "visibility": {
    "default": "deny",
    "rules": [
      {"name": "rule-z", "from": ["//pack", "//b"], "allow": ["//allowed"]},
      {"name": "rule-a", "from": ["//pack"], "deny": ["//secret"]}
    ]
  }
}`)
	writeProjectFile(t, filepath.Join(project, "configs", "default.json"), `{
  "version": "1",
  "units": {
    "z_unit": {"root": "//pack"},
    "a_unit": {"root": "//b"},
    "boot": {"root": "//secret"}
  }
}`)
	writeProjectFile(t, filepath.Join(project, "secret", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("img").SetKind(api.TargetVoid).AddOutputs("boot.bin")
	})
}`)
	writeProjectFile(t, filepath.Join(project, "b", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddRequires("//secret")
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("b").SetKind(api.TargetVoid)
	})
}`)
	writeProjectFile(t, filepath.Join(project, "pack", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddRequires("//secret")
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("pack").SetKind(api.TargetVoid)
	})
}`)
	projectBefore := snapshotTree(t, project)
	for _, command := range []string{"build", "test"} {
		t.Run(command, func(t *testing.T) {
			stdout, stderr, code := runCLI(t, project, state, []string{"VMAKE_CACHE=" + cache, "VMAKE_TRUST_ALL=0"}, command)
			assertVisibilityErrorOutput(t, stdout, stderr, code)
			wantOrder := []string{
				`[a_unit] VMAKE_E_VISIBILITY: //b -> //secret not allowed by visibility rule "rule-z" (allow)`,
				`[z_unit] VMAKE_E_VISIBILITY: //pack -> //secret denied by visibility rule "rule-a" (deny)`,
				`[z_unit] VMAKE_E_VISIBILITY: //pack -> //secret not allowed by visibility rule "rule-z" (allow)`,
			}
			last := -1
			for _, want := range wantOrder {
				idx := strings.Index(stderr, want)
				if idx < 0 {
					t.Fatalf("stderr missing sorted violation %q:\n%s", want, stderr)
				}
				if idx <= last {
					t.Fatalf("violations not in sorted order (%q at %d after %d):\n%s", want, idx, last, stderr)
				}
				last = idx
			}
			if _, err := os.Stat(filepath.Join(project, "build")); !os.IsNotExist(err) {
				t.Fatalf("%s visibility rejection created build/: %v", command, err)
			}
			if _, err := os.Stat(filepath.Join(project, ".vmake", "vmake.lock")); !os.IsNotExist(err) {
				t.Fatalf("%s visibility rejection wrote lockfile: %v", command, err)
			}
			assertTreeUnchanged(t, "project", projectBefore, snapshotTree(t, project), lockResidualAdded(projectBefore), nil)
		})
	}
}
