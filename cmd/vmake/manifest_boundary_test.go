package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spock2300/vmake/internal/gitcmd"
	"github.com/spock2300/vmake/internal/jsonio"
	"github.com/spock2300/vmake/pkg/pipeline"
)

func manifestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", gitcmd.Args(args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func enclosingRepo(t *testing.T, root string) (string, string, func()) {
	t.Helper()
	outer, origin := filepath.Join(root, "outer"), filepath.Join(root, "origin.git")
	manifestGit(t, root, "init", "--bare", "-q", origin)
	head := createDepsTestGitRepo(t, outer, map[string]string{"staged": "base", "unstaged": "base"}, "v2.1.0")
	manifestGit(t, outer, "remote", "add", "origin", origin)
	writeExtensionFile(t, filepath.Join(outer, "staged"), "staged edit")
	manifestGit(t, outer, "add", "staged")
	writeExtensionFile(t, filepath.Join(outer, "unstaged"), "unstaged edit")
	read := func(name string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(outer, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	index := read(".git/index")
	return outer, head, func() {
		t.Helper()
		if branch := manifestGit(t, outer, "branch", "--show-current"); branch != "main" {
			t.Errorf("enclosing branch changed: %q", branch)
		}
		if got := manifestGit(t, outer, "rev-parse", "HEAD"); got != head {
			t.Errorf("enclosing HEAD changed: %s -> %s", head, got)
		}
		if read(".git/index") != index || manifestGit(t, outer, "show", ":staged") != "staged edit" || manifestGit(t, outer, "show", ":unstaged") != "base" {
			t.Error("enclosing index changed")
		}
		if read("staged") != "staged edit" || read("unstaged") != "unstaged edit" {
			t.Error("enclosing tracked edits lost")
		}
	}
}

func TestManifestDoesNotTouchEnclosingRepo(t *testing.T) {
	root := canonicalTempDir(t)
	outer, head, untouched := enclosingRepo(t, root)
	project, state := filepath.Join(outer, "project"), filepath.Join(root, "state")
	writeManifestPathModule(t, project, state)
	sub := filepath.Join(project, "modules")
	run := func(cwd, wantError string, args ...string) {
		t.Helper()
		cmd := newSubprocess(t, "TestExtensionBootstrapChild", cwd, []string{"VMAKE_TEST_EXT_DIR=" + state, "VMAKE_TRUST_ALL=1"}, args...)
		for i, kv := range cmd.Env {
			if strings.HasPrefix(kv, "GIT_CEILING_DIRECTORIES=") {
				cmd.Env[i] = "GIT_CEILING_DIRECTORIES=" + root
			}
		}
		probe := exec.Command("git", gitcmd.Args("rev-parse", "--show-toplevel")...)
		probe.Dir, probe.Env = sub, cmd.Env
		if got, err := probe.CombinedOutput(); err != nil || filepath.FromSlash(strings.TrimSpace(string(got))) != outer {
			t.Fatalf("unbounded discovery = %q (%v), want disposable enclosing repo %q", got, err, outer)
		}
		out, err := cmd.CombinedOutput()
		untouched()
		if wantError == "" && err != nil || wantError != "" && (err == nil || !strings.Contains(string(out), wantError)) {
			t.Fatalf("%v in %s: %v, want %q: %s", args, cwd, err, wantError, out)
		}
	}
	run(root, "", "-C", project, "build", "-i", "-y", "--toolchain", "healthy")
	path := filepath.Join(project, "install", "manifest.json")
	mf, err := pipeline.LoadInstallManifest(path)
	if err != nil {
		t.Fatal(err)
	}
	entries := map[string]installManifestEntry{}
	for _, entry := range mf.Packages {
		entries[entry.Name] = entry
	}
	if e := entries["//"]; e.Version != "unknown" || e.Ref != "unknown" || e.Path != "." {
		t.Fatalf("local entry inherited enclosing Git provenance: %+v", e)
	}
	if e := entries["fixture/math"]; e.Ref != "local-path" || e.Path != "modules/math" {
		t.Fatalf("path module entry = %+v", e)
	}
	run(sub, "", "build", "--manifest", path, "-y", "--toolchain", "healthy")
	run(root, "", "-C", project, "manifest", "checkout", path)
	for i := range mf.Packages {
		if mf.Packages[i].Name == "//" {
			mf.Packages[i].Ref = head
		}
	}
	forged := filepath.Join(root, "old-manifest.json")
	if err := jsonio.Save(forged, mf); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(project, "install", "keep")
	writeExtensionFile(t, sentinel, "previous installation")
	run(root, "enclosing repository", "-C", project, "build", "--manifest", forged, "-i", "-y", "--toolchain", "healthy")
	if data, err := os.ReadFile(sentinel); err != nil || string(data) != "previous installation" {
		t.Fatalf("refused restore changed install prefix: %q, %v", data, err)
	}
	run(sub, "enclosing repository", "manifest", "checkout", forged)

	link := filepath.Join(outer, "other")
	writeExtensionFile(t, filepath.Join(link, "README"), "fixture")
	run(project, "independent Git worktree root", "pkg", "link", "fixture/math", link)
	createDepsTestGitRepo(t, link, nil, "")
	run(project, "", "pkg", "link", "fixture/math", link)
	run(project, "", "pkg", "unlink", "fixture/math")

	nested := filepath.Join(project, "nested")
	nestedHead := createDepsTestGitRepo(t, nested, map[string]string{"build.go": "package main\n", "data": "original"}, "")
	commitDepsTestGitRepo(t, nested, map[string]string{"data": "changed"}, "")
	mf.Packages = []installManifestEntry{{Name: "//nested", Source: "local", Ref: nestedHead, Path: "nested"}}
	if err := jsonio.Save(forged, mf); err != nil {
		t.Fatal(err)
	}
	run(sub, "", "manifest", "checkout", forged)
	if got := manifestGit(t, nested, "rev-parse", "HEAD"); got != nestedHead {
		t.Fatalf("nested worktree HEAD = %q, want %q", got, nestedHead)
	}
}
