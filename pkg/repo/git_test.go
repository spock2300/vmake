package repo

import (
	"os"
	"path/filepath"
	"testing"
	"time"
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
	if got, err := GetCurrentCommit(other); err != nil || got != want {
		t.Fatalf("independent HEAD = %q, %v; want %q", got, err, want)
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
