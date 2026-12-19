package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/repo"
)

func TestConfirmCacheRemovalRejectsNonTTY(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "stdin")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if ok, err := testApp(t).confirmCacheRemoval("https://example.invalid/repo", f); ok || err == nil {
		t.Fatalf("non-TTY confirmation = %v, %v; want false, error", ok, err)
	}
}

func TestCacheListRedactsCredentials(t *testing.T) {
	cacheDir := t.TempDir()
	t.Setenv("VMAKE_CACHE", cacheDir)
	t.Setenv("VMAKE_HOME", t.TempDir())
	tokenURL := "https://alice:super-secret@example.invalid/repo.git"
	oc := repo.NewObjectCache(cacheDir)
	repoDir := oc.RepoDir(tokenURL)
	if err := os.MkdirAll(repoDir, 0755); err != nil {
		t.Fatal(err)
	}
	meta := `{"layout":1,"url":"https://alice:super-secret@example.invalid/repo.git","refCommits":{},"commits":{"` + strings.Repeat("a", 40) + `":{"fetchedAt":"2026-01-01T00:00:00Z"}}}`
	if err := os.WriteFile(filepath.Join(repoDir, "vmake-cache.json"), []byte(meta), 0644); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := run([]string{"cache", "list"}, &stdout, &stderr, runEnv{}); code != 0 {
		t.Fatalf("cache list exit %d: %s", code, stderr.String())
	}
	combined := stdout.String() + stderr.String()
	for _, secret := range []string{"alice", "super-secret"} {
		if strings.Contains(combined, secret) {
			t.Fatalf("cache list leaked %q: %s", secret, combined)
		}
	}
	if !strings.Contains(stdout.String(), "https://example.invalid/repo.git") {
		t.Fatalf("cache list missing redacted URL: %s", stdout.String())
	}
}
