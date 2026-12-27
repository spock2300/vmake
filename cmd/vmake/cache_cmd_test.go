package main

import (
	"bytes"
	"encoding/json"
	"fmt"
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
	// Tampered unredacted metadata is rejected without leaking credentials.
	unredacted := `{"layout":2,"url":"https://alice:super-secret@example.invalid/repo.git","refCommits":{},"commits":{"` + strings.Repeat("a", 40) + `":{"fetchedAt":"2026-01-01T00:00:00Z"}}}`
	if err := os.WriteFile(filepath.Join(repoDir, "vmake-cache.json"), []byte(unredacted), 0644); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := run([]string{"cache", "list"}, &stdout, &stderr, runEnv{}); code != 0 {
		t.Fatalf("cache list exit %d: %s", code, stderr.String())
	}
	for _, secret := range []string{"alice", "super-secret"} {
		if strings.Contains(stdout.String()+stderr.String(), secret) {
			t.Fatalf("cache list leaked %q", secret)
		}
	}
	// Properly redacted layout-2 metadata lists cleanly.
	meta := `{"layout":2,"url":"` + repo.RedactURL(tokenURL) + `","refCommits":{},"commits":{"` + strings.Repeat("a", 40) + `":{"fetchedAt":"2026-01-01T00:00:00Z"}}}`
	if err := os.WriteFile(filepath.Join(repoDir, "vmake-cache.json"), []byte(meta), 0644); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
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

func TestCacheListMalformedCredentialURLsDoNotLeak(t *testing.T) {
	cases := []struct {
		raw     string
		secrets []string
	}{
		{"alice:secret@example.invalid/repo.git", []string{"alice", "secret"}},
		{"user:secret@host:org/repo@foo.git", []string{"user", "secret"}},
		{"user:pass@host:path@tag", []string{"user", "pass"}},
		{"user:pass@host:path/with/@tag", []string{"user", "pass"}},
		{"//alice:secret@host/repo", []string{"alice", "secret"}},
		{"user:secret@host", []string{"user", "secret"}},
		{"https//alice:secret@example.invalid/repo.git", []string{"alice", "secret"}},
		{"http:/leakuser:super-secret@127.0.0.1:1/repo.git", []string{"leakuser", "super-secret"}},
		{"http:///leakuser:super-secret@127.0.0.1:1/repo.git", []string{"leakuser", "super-secret"}},
		{"@leakuser:super-secret@127.0.0.1:1/repo.git", []string{"leakuser", "super-secret"}},
		{"foo//leakuser@host/path", []string{"leakuser"}},
		{"//leakuser:super-secret@Host/repo.git", []string{"leakuser", "super-secret"}},
	}
	for i, tc := range cases {
		t.Run(fmt.Sprintf("case%d", i), func(t *testing.T) {
			cacheDir := t.TempDir()
			t.Setenv("VMAKE_CACHE", cacheDir)
			t.Setenv("VMAKE_HOME", t.TempDir())
			oc := repo.NewObjectCache(cacheDir)
			repoDir := oc.RepoDir(tc.raw)
			if err := os.MkdirAll(repoDir, 0755); err != nil {
				t.Fatal(err)
			}
			meta, err := json.Marshal(map[string]any{
				"layout":     2,
				"url":        repo.RedactURL(tc.raw),
				"refCommits": map[string]any{},
				"commits": map[string]any{
					strings.Repeat("a", 40): map[string]any{"fetchedAt": "2026-01-01T00:00:00Z"},
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(repoDir, "vmake-cache.json"), meta, 0644); err != nil {
				t.Fatal(err)
			}
			var stdout, stderr bytes.Buffer
			if code := run([]string{"cache", "list"}, &stdout, &stderr, runEnv{}); code != 0 {
				t.Fatalf("cache list exit %d: %s", code, stderr.String())
			}
			combined := stdout.String() + stderr.String()
			for _, secret := range tc.secrets {
				if strings.Contains(combined, secret) {
					t.Fatalf("cache list leaked %q: %s", secret, combined)
				}
			}
			want := repo.RedactURL(tc.raw)
			if !strings.Contains(stdout.String(), want) {
				t.Fatalf("cache list missing redacted URL %q: %s", want, stdout.String())
			}
		})
	}
}

func TestCacheRemoveYesAndValidation(t *testing.T) {
	cacheDir := canonicalTempDir(t)
	t.Setenv("VMAKE_CACHE", cacheDir)
	t.Setenv("VMAKE_HOME", canonicalTempDir(t))
	targetURL := "https://example.invalid/cache-target.git"
	oc := repo.NewObjectCache(cacheDir)
	repoDir := oc.RepoDir(targetURL)
	if err := os.MkdirAll(repoDir, 0755); err != nil {
		t.Fatal(err)
	}
	meta := `{"layout":2,"url":"` + targetURL + `","refCommits":{},"commits":{}}`
	if err := os.WriteFile(filepath.Join(repoDir, "vmake-cache.json"), []byte(meta), 0644); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := run([]string{"cache", "remove", "--yes", targetURL}, &stdout, &stderr, runEnv{}); code != 0 {
		t.Fatalf("cache remove --yes exit %d: %s%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "Removed cached repository") {
		t.Fatalf("cache remove output = %q", stdout.String())
	}
	if _, err := os.Stat(repoDir); !os.IsNotExist(err) {
		t.Fatalf("cache remove left %s: %v", repoDir, err)
	}

	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"cache", "remove", "--yes", "  "}, &stdout, &stderr, runEnv{}); code == 0 {
		t.Fatal("cache remove accepted an empty URL")
	}
	if !strings.Contains(stderr.String(), "non-empty URL") {
		t.Fatalf("empty URL error = %q", stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"cache", "remove", "--yes", "https://example.invalid/missing.git"}, &stdout, &stderr, runEnv{}); code == 0 {
		t.Fatal("cache remove accepted a missing namespace")
	}
	if !strings.Contains(stderr.String(), "not found") {
		t.Fatalf("missing cache error = %q", stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"cache", "list"}, &stdout, &stderr, runEnv{}); code != 0 {
		t.Fatalf("empty cache list exit %d: %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "No cached repositories") {
		t.Fatalf("empty cache list output = %q", stdout.String())
	}
}
