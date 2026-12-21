package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
	"github.com/spock2300/vmake/pkg/pipeline"
	"github.com/spock2300/vmake/pkg/repo"
	"github.com/spock2300/vmake/pkg/toolchain"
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
		{name: "test", command: "test", seedReports: true},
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
			reportBytesBefore := map[string][]byte{}
			if tc.seedReports {
				for _, name := range []string{"vmake-build.json", "vmake-test.json"} {
					data, err := os.ReadFile(filepath.Join(f.project, "build", name))
					if err != nil {
						t.Fatal(err)
					}
					reportBytesBefore[name] = data
				}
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
			for name, want := range reportBytesBefore {
				got, err := os.ReadFile(filepath.Join(f.project, "build", name))
				if err != nil || !bytes.Equal(got, want) {
					t.Fatalf("previous %s report changed on %s visibility rejection: %v", name, tc.command, err)
				}
			}
			if !tc.seedReports {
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
		cacheDiff := diffTreeSnapshots(cacheBefore, snapshotTree(t, f.cache))
		if len(cacheDiff.removed) != 0 || len(cacheDiff.changed) != 0 {
			t.Fatalf("target-level rejection changed/removed cache entries: changed=%v removed=%v", cacheDiff.changed, cacheDiff.removed)
		}
		var unexpectedCache []string
		sawObjectCache := false
		for _, path := range cacheDiff.added {
			switch {
			case strings.HasPrefix(path, "_locks/"):
			case strings.HasPrefix(path, "git/"):
				if strings.HasSuffix(path, "/vmake-cache.json") {
					sawObjectCache = true
				}
			default:
				unexpectedCache = append(unexpectedCache, path)
			}
		}
		if len(unexpectedCache) != 0 {
			t.Fatalf("target-level rejection added unexpected cache entries: %v", unexpectedCache)
		}
		if !sawObjectCache {
			t.Fatalf("target-level SetGit preparation did not populate the object cache: added=%v", cacheDiff.added)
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
			// Multi-violation console output keeps the baseline concise single-line
			// contract; sorted per-violation details are asserted through structured
			// diagnostics in TestVisibilityMultiUnitCrossUnitTargetOutputAndDeterministicSort.
			const wantSummary = `VMAKE_E_VISIBILITY: found 3 visibility violation(s):`
			if stderr != "Error: "+wantSummary+"\n" {
				t.Fatalf("%s stderr = %q, want concise single-line Error summary", command, stderr)
			}
			failedSummary := "Build failed: "
			if command == "test" {
				failedSummary = "Tests failed: "
			}
			if !strings.Contains(stdout, failedSummary+wantSummary) {
				t.Fatalf("%s stdout missing %s%q:\n%s", command, failedSummary, wantSummary, stdout)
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

func requireHostVisibilityCompiler(t *testing.T) {
	t.Helper()
	host, err := toolchain.GetManager().GetToolchain("host")
	if err != nil {
		t.Skipf("host toolchain unavailable: %v", err)
	}
	if _, err := build.ResolveTools(host, api.Platform{}); err != nil {
		t.Skipf("host tools unavailable: %v", err)
	}
}

func TestInvalidInstallPrefixFailsBeforePrepareBuild(t *testing.T) {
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
	writeProjectFile(t, filepath.Join(project, "vmake.json"), `{"roots":["//app"]}`)
	writeProjectFile(t, filepath.Join(project, "configs", "default.json"), `{"version":"1"}`)
	writeProjectFile(t, filepath.Join(project, "app", "build.go"), `package main
import (
	"os"
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	p.AddRequires("//lib")
	p.OnBuild(func(c *api.BuildContext) {
		_ = os.WriteFile("onbuild_marker.txt", []byte("ran"), 0644)
		c.Target("app").SetKind(api.TargetVoid).SetBuildFunc(func(*api.Package) error { return nil })
	})
}`)
	writeProjectFile(t, filepath.Join(project, "lib", "build.go"), fmt.Sprintf(`package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnPackage(func(p *api.Package) { p.SetGit(%q) })
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("lib").SetKind(api.TargetStatic).AddFiles("lib.c")
	})
}`, filepath.ToSlash(upstream)))
	prefix := string(filepath.Separator)
	if volume := filepath.VolumeName(project); volume != "" {
		prefix = volume + string(filepath.Separator)
	}
	validationErr := pipeline.ValidateInstallPrefix(prefix, project)
	if validationErr == nil {
		t.Skipf("filesystem root prefix %q is unexpectedly valid", prefix)
	}
	wantErr := validationErr.Error()
	stdout, stderr, code := runCLI(t, project, state, []string{"VMAKE_CACHE=" + cache, "VMAKE_TRUST_ALL=0"}, "build", "-i", "--prefix", prefix)
	if code != 1 {
		t.Fatalf("invalid prefix exit = %d, want 1: stdout=%s stderr=%s", code, stdout, stderr)
	}
	if strings.TrimSuffix(stderr, "\n") != "Error: "+wantErr {
		t.Fatalf("stderr = %q, want concise Error %q", stderr, wantErr)
	}
	if !strings.Contains(stdout, "Build failed: "+wantErr) {
		t.Fatalf("stdout missing Build failed %q:\n%s", wantErr, stdout)
	}
	if _, err := os.Stat(filepath.Join(project, "app", "onbuild_marker.txt")); !os.IsNotExist(err) {
		t.Fatalf("invalid prefix executed OnBuild before failing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(project, ".vmake_deps")); !os.IsNotExist(err) {
		t.Fatalf("invalid prefix materialized sources before failing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(project, ".vmake", "vmake.lock")); !os.IsNotExist(err) {
		t.Fatalf("invalid prefix wrote lockfile before failing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(project, "build", "compile_commands.json")); !os.IsNotExist(err) {
		t.Fatalf("invalid prefix created compile_commands.json: %v", err)
	}
	report := loadBuildReport(t, project)
	configData, err := os.ReadFile(filepath.Join(project, "configs", "default.json"))
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(configData)
	if report.Status != "failed" || !strings.Contains(report.Error, "refusing to clean filesystem root") ||
		report.ConfigFile != "configs/default.json" || report.ConfigSHA256 != hex.EncodeToString(digest[:]) ||
		report.Toolchain != "host" || report.Optimization != "0" || len(report.Global) == 0 {
		t.Fatalf("invalid prefix report lost configuration identity: %+v", report)
	}
}

func TestVisibilityRejectedRebuildCleansActiveBuildDirectoryResidual(t *testing.T) {
	requireHostVisibilityCompiler(t)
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
    "rules": [{"name": "root-allow", "from": ["//"], "allow": ["//lib"]}]
  }
}`)
	writeProjectFile(t, filepath.Join(project, "configs", "default.json"), `{"version":"1"}`)
	writeProjectFile(t, filepath.Join(project, "main.c"), "int main(void) { return 0; }\n")
	writeProjectFile(t, filepath.Join(project, "lib", "lib.c"), "int lib(void);\nint lib(void) { return 1; }\n")
	writeProjectFile(t, filepath.Join(project, "lib", "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("lib").SetKind(api.TargetStatic).AddFiles("lib.c")
	})
}`)
	writeProjectFile(t, filepath.Join(project, "build.go"), `package main
import (
	"os"
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	p.AddRequires("//lib")
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("app").SetKind(api.TargetBinary).AddFiles("main.c").AddDeps("//lib:lib")
	})
	p.OnClean(func(c *api.CleanContext) {
		_ = os.WriteFile("clean_marker.txt", []byte("cleaned"), 0644)
	})
}`)
	env := []string{"VMAKE_CACHE=" + cache, "VMAKE_TRUST_ALL=0"}
	if out, stderr, code := runCLI(t, project, state, env, "build"); code != 0 {
		t.Fatalf("initial build failed: exit=%d out=%s err=%s", code, out, stderr)
	}
	report := loadBuildReport(t, project)
	buildRoot := filepath.Join(project, "build")
	var output string
	for _, target := range report.Targets {
		for _, candidate := range target.Outputs {
			if strings.HasPrefix(candidate, buildRoot+string(filepath.Separator)) {
				output = candidate
				break
			}
		}
		if output != "" {
			break
		}
	}
	if output == "" {
		t.Fatalf("initial build report has no output under %s: %+v", buildRoot, report.Targets)
	}
	activeDir := filepath.Dir(output)
	sentinel := filepath.Join(activeDir, "active-builddir-sentinel.o")
	writeProjectFile(t, sentinel, "old active build output")
	read := func(path string) []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	compileCommands := read(filepath.Join(project, "build", "compile_commands.json"))
	buildReport := read(filepath.Join(project, "build", "vmake-build.json"))
	lockPath := filepath.Join(project, ".vmake", "vmake.lock")
	lockData, lockErr := os.ReadFile(lockPath)
	if lockErr != nil && !os.IsNotExist(lockErr) {
		t.Fatal(lockErr)
	}
	writeProjectFile(t, filepath.Join(project, "vmake.json"), `{
  "visibility": {
    "default": "deny",
    "rules": [{"name": "root-deny", "from": ["//"], "allow": []}]
  }
}`)
	stdout, stderr, code := runCLI(t, project, state, env, "rebuild")
	if code != 1 {
		t.Fatalf("rejected rebuild exit = %d, want 1: out=%s err=%s", code, stdout, stderr)
	}
	assertVisibilityErrorOutput(t, stdout, stderr, code)
	if _, err := os.Stat(filepath.Join(project, "clean_marker.txt")); err != nil {
		t.Fatalf("rejected rebuild did not run OnClean clean residual: %v", err)
	}
	if _, err := os.Stat(activeDir); !os.IsNotExist(err) {
		t.Fatalf("rejected rebuild did not clean old active BuildDir %s: %v", activeDir, err)
	}
	for path, want := range map[string][]byte{
		filepath.Join(project, "build", "compile_commands.json"): compileCommands,
		filepath.Join(project, "build", "vmake-build.json"):      buildReport,
	} {
		if got := read(path); !bytes.Equal(got, want) {
			t.Fatalf("%s changed on rejected rebuild", path)
		}
	}
	lockAfter, lockErrAfter := os.ReadFile(lockPath)
	if lockErrAfter != nil && !os.IsNotExist(lockErrAfter) {
		t.Fatal(lockErrAfter)
	}
	if (lockErr == nil) != (lockErrAfter == nil) || !bytes.Equal(lockData, lockAfter) {
		t.Fatalf("vmake.lock changed on rejected rebuild: before=%q after=%q", lockData, lockAfter)
	}
	if _, err := os.Stat(filepath.Join(project, "build", "vmake-test.json")); !os.IsNotExist(err) {
		t.Fatalf("rejected rebuild wrote test report: %v", err)
	}
}
