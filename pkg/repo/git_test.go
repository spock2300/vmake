package repo

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/spock2300/vmake/internal/fs"
	"github.com/spock2300/vmake/internal/gitboundary"
)

func TestManagedGitDoesNotReadEnclosingWorktree(t *testing.T) {
	outer := writePatchableSource(t)
	runGit(t, outer, "tag", "v1")
	dir := filepath.Join(outer, "missing-checkout")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if got, err := GetCurrentCommit(dir); err == nil || got != "" {
		t.Errorf("missing worktree HEAD = %q, %v", got, err)
	}
	if tag, _ := DescribeTagContext(t.Context(), dir); tag != "" {
		t.Errorf("missing worktree inherited tag %q", tag)
	}
	if got := GitRevParse(dir); got != "unknown" {
		t.Errorf("missing worktree ref = %q", got)
	}

	other := writePatchableSource(t)
	want := commitFile(t, other, "extra", "independent", "independent")
	gitDir := filepath.Join(outer, ".git")
	t.Setenv("GIT_DIR", gitDir)
	t.Setenv("GIT_WORK_TREE", outer)
	t.Setenv("GIT_COMMON_DIR", gitDir)
	t.Setenv("GIT_INDEX_FILE", filepath.Join(gitDir, "index"))
	t.Setenv("GIT_OBJECT_DIRECTORY", filepath.Join(gitDir, "objects"))
	t.Setenv("GIT_ALTERNATE_OBJECT_DIRECTORIES", filepath.Join(gitDir, "objects"))
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "core.worktree")
	t.Setenv("GIT_CONFIG_VALUE_0", outer)
	if got, err := GetCurrentCommit(other); err != nil || got != want {
		t.Fatalf("independent HEAD = %q, %v; want %q", got, err, want)
	}
}

func TestGitProjectCeilingPreservesInheritedPaths(t *testing.T) {
	root := t.TempDir()
	inherited := t.TempDir() + string(filepath.ListSeparator) + t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", inherited)
	if got := gitboundary.Ceiling(filepath.Join(root, "project")); got != root+string(filepath.ListSeparator)+inherited {
		t.Fatalf("Git ceiling = %q", got)
	}
}

func TestCheckoutProjectWorktree(t *testing.T) {
	outer := writePatchableSource(t)
	outerHead := gitOutput(t, outer, "rev-parse", "HEAD")
	project := filepath.Join(outer, "project")
	sub := filepath.Join(project, "pkg")
	if err := os.MkdirAll(sub, 0755); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := gitboundary.GitProjectTopLevel(t.Context(), sub, project); err != nil || ok {
		t.Fatalf("unexpected enclosing worktree: %v, %v", ok, err)
	}
	if err := CheckoutProjectWorktree(t.Context(), sub, outerHead, project); err == nil {
		t.Fatal("enclosing checkout succeeded")
	}
	if fs.SymlinksSupported() {
		escape := filepath.Join(project, "escape")
		if err := os.Symlink(outer, escape); err != nil {
			t.Fatal(err)
		}
		if err := CheckoutProjectWorktree(t.Context(), escape, outerHead, project); err == nil {
			t.Fatal("checkout through an escaping alias succeeded")
		}
	}
	runGit(t, sub, "init", "-q")
	runGit(t, sub, "config", "user.email", "test@example.invalid")
	runGit(t, sub, "config", "user.name", "test")
	first := commitFile(t, sub, "data", "one", "one")
	second := commitFile(t, sub, "data", "two", "two")
	if err := os.WriteFile(filepath.Join(sub, "data"), []byte("dirty"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, ref := range []string{"data", "--orphan", "missing"} {
		if err := CheckoutProjectWorktree(t.Context(), sub, ref, project); err == nil {
			t.Errorf("invalid ref %q succeeded", ref)
		}
	}
	if data, err := os.ReadFile(filepath.Join(sub, "data")); err != nil || string(data) != "dirty" || gitOutput(t, sub, "rev-parse", "HEAD") != second {
		t.Fatalf("invalid ref changed worktree: %q, %v", data, err)
	}
	if fs.SymlinksSupported() {
		alias := filepath.Join(project, "alias")
		if err := os.Symlink(sub, alias); err != nil {
			t.Fatal(err)
		}
		sub = alias
	}
	t.Run("locator environment", func(t *testing.T) {
		t.Setenv("GIT_DIR", filepath.Join(outer, ".git"))
		t.Setenv("GIT_INDEX_FILE", filepath.Join(outer, ".git", "index"))
		t.Setenv("GIT_WORK_TREE", outer)
		if err := CheckoutProjectWorktree(t.Context(), sub, first, project); err != nil {
			t.Fatal(err)
		}
	})
	if gitOutput(t, sub, "rev-parse", "HEAD") != first || gitOutput(t, outer, "rev-parse", "HEAD") != outerHead {
		t.Fatal("checkout did not affect only the nested worktree")
	}
}

func TestProjectRejectsSharedEnclosingGitDirectory(t *testing.T) {
	outer := writePatchableSource(t)
	project := filepath.Join(outer, "project")
	if err := os.Mkdir(project, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, ".git"), []byte("gitdir: ../.git\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if got, err := GetCurrentCommit(project); err == nil || got != "" {
		t.Fatalf("project reused enclosing HEAD and index through .git: %s, %v", got, err)
	}
	linked := filepath.Join(outer, "linked")
	runGit(t, outer, "worktree", "add", "--detach", "-q", linked)
	gitDir := gitOutput(t, linked, "rev-parse", "--absolute-git-dir")
	pointer, err := filepath.Rel(project, gitDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, ".git"), []byte("gitdir: "+pointer+"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if got, err := GetCurrentCommit(project); err == nil || got != "" {
		t.Fatalf("project reused an unrelated worktree Git directory: %s, %v", got, err)
	}
	if got, err := GetCurrentCommit(linked); err != nil || got != gitOutput(t, linked, "rev-parse", "HEAD") {
		t.Fatalf("valid linked worktree: %s, %v", got, err)
	}
	child := writePatchableSource(t)
	runGit(t, outer, "-c", "protocol.file.allow=always", "submodule", "add", "-q", RepoFileURL(child), "dep")
	if got, err := GetCurrentCommit(filepath.Join(outer, "dep")); err != nil || got != gitOutput(t, child, "rev-parse", "HEAD") {
		t.Fatalf("valid submodule: %s, %v", got, err)
	}
}

func TestDirExists_WithGitSubdir(t *testing.T) {
	dir := t.TempDir()
	gitDir := filepath.Join(dir, ".git")
	if err := os.Mkdir(gitDir, 0755); err != nil {
		t.Fatal(err)
	}
	if !dirExists(gitDir) {
		t.Errorf("dirExists(%q) = false, want true", gitDir)
	}
	if !dirExists(filepath.Join(dir, ".git")) {
		t.Errorf("dirExists(filepath.Join(%q, \".git\")) = false, want true", dir)
	}
}

func TestDirExists_Missing(t *testing.T) {
	dir := t.TempDir()
	if dirExists(filepath.Join(dir, ".git")) {
		t.Errorf("dirExists for nonexistent .git should be false")
	}
}

func TestNetworkGitOptionsTerminalPromptUnchanged(t *testing.T) {
	for _, mode := range []string{"", "0", "1"} {
		t.Setenv("VMAKE_GIT_NONINTERACTIVE", mode)
		opts := networkGitOptions(context.Background(), "")
		if opts.Env["GIT_TERMINAL_PROMPT"] != "0" {
			t.Fatalf("mode %q networkGitOptions GIT_TERMINAL_PROMPT = %q, want 0", mode, opts.Env["GIT_TERMINAL_PROMPT"])
		}
	}
}

func TestGitNetworkTimeoutOverride(t *testing.T) {
	t.Setenv("VMAKE_GIT_TIMEOUT", "77")
	if got := gitNetworkTimeout(); got != 77*time.Second {
		t.Fatalf("VMAKE_GIT_TIMEOUT = %s, want 77s", got)
	}
	t.Setenv("VMAKE_GIT_TIMEOUT", "not-a-number")
	if got := gitNetworkTimeout(); got != 30*time.Minute {
		t.Fatalf("invalid VMAKE_GIT_TIMEOUT = %s, want default 30m", got)
	}
	t.Setenv("VMAKE_GIT_TIMEOUT", "")
	if got := gitNetworkTimeout(); got != 30*time.Minute {
		t.Fatalf("default timeout = %s, want 30m", got)
	}
}
