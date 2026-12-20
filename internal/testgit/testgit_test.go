package testgit

import (
	"os"
	"path/filepath"
	"testing"
)

func TestExternalTempRootRejectsGitFileAndDirectoryAncestors(t *testing.T) {
	base := filepath.Join(t.TempDir(), "outer")
	dir := filepath.Join(base, "tmp")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", dir)
	t.Setenv("TMP", dir)
	t.Setenv("TEMP", dir)
	if got, err := ExternalTempRoot(); err != nil || got == "" {
		t.Fatalf("clean temp root = %q, %v", got, err)
	}
	marker := filepath.Join(base, ".git")
	if err := os.WriteFile(marker, []byte("gitdir: /elsewhere\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := ExternalTempRoot(); err == nil {
		t.Fatal("accepted a linked-worktree .git file ancestor")
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(marker, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := ExternalTempRoot(); err == nil {
		t.Fatal("accepted a .git directory ancestor")
	}
}
