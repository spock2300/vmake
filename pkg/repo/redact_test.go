package repo

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	vlog "github.com/spock2300/vmake/pkg/log"
)

func TestRedactURL(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"", ""},
		{"https://example.invalid/repo.git", "https://example.invalid/repo.git"},
		{"https://alice:super-secret@example.invalid/repo.git", "https://example.invalid/repo.git"},
		{"https://token@github.com/org/repo", "https://github.com/org/repo"},
		{"ssh://git@Host:2222/x/y.git", "ssh://Host:2222/x/y.git"},
		{"https://user:pass@[2001:db8::1]:8443/repo", "https://[2001:db8::1]:8443/repo"},
		{"https://user:p@ss@host/repo", "https://host/repo"},
		{"https://user:pass@host", "https://host"},
		{"://user:pass@host/x", "://host/x"},
		{"http://user:pass@host/path@foo", "http://host/path@foo"},
		{"git@github.com:user/repo.git", "github.com:user/repo.git"},
		{"user:pass@host:path/repo.git", "host:path/repo.git"},
		{"user@[::1]:repo", "[::1]:repo"},
		{"/tmp/lib@V1", "/tmp/lib@V1"},
		{"/data/user@host/repo", "/data/user@host/repo"},
		{"/tmp/foo@bar:baz", "/tmp/foo@bar:baz"},
		{"./lib@v1", "./lib@v1"},
		{"relative/path@tag", "relative/path@tag"},
		{"lib@v1", "lib@v1"},
		{`C:\repo\lib@V1`, `C:\repo\lib@V1`},
		{"C:/repo/lib@V1", "C:/repo/lib@V1"},
		{"file:///tmp/user@host/repo", "file:///tmp/user@host/repo"},
		{"user@host", "user@host"},
	}
	for _, tt := range cases {
		if got := RedactURL(tt.raw); got != tt.want {
			t.Errorf("RedactURL(%q) = %q, want %q", tt.raw, got, tt.want)
		}
	}
}

func TestNormalizeCacheURLRedactsCredentials(t *testing.T) {
	same := []string{
		"https://alice:super-secret@GitHub.com/foo/bar.git",
		"https://bob:other-secret@github.com/foo/bar/",
		"https://github.com/foo/bar.git",
	}
	want := "https://github.com/foo/bar"
	for _, raw := range same {
		if got := normalizeCacheURL(raw); got != want {
			t.Errorf("normalizeCacheURL(%q) = %q, want %q", raw, got, want)
		}
	}
	if got := normalizeCacheURL("git@GitHub.com:User/Repo.git"); got != "github.com:User/Repo" {
		t.Errorf("normalizeCacheURL(scp) = %q", got)
	}
	if got := normalizeCacheURL("ssh://git@Host:2222/x/y.git"); got != "ssh://host:2222/x/y" {
		t.Errorf("normalizeCacheURL(ssh) = %q", got)
	}
	if got := normalizeCacheURL("/data/user@host/repo.git"); got != "/data/user@host/repo.git" {
		t.Errorf("normalizeCacheURL(local) = %q", got)
	}
}

func TestObjectCacheRedactsCredentialsInMetadataAndList(t *testing.T) {
	requireGit(t)
	cache := t.TempDir()
	c := NewObjectCache(cache)
	token1 := "https://alice:super-secret@example.invalid/repo.git"
	token2 := "https://bob:other-secret@example.invalid/repo/"
	if c.RepoDir(token1) != c.RepoDir(token2) {
		t.Fatalf("tokens map to different cache dirs: %q vs %q", c.RepoDir(token1), c.RepoDir(token2))
	}
	repoDir, meta, _, err := c.ensureRepo(context.Background(), normalizeCacheURL(token1), token1)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.saveMeta(repoDir, meta); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(repoDir, "vmake-cache.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"alice", "super-secret", "bob", "other-secret"} {
		if strings.Contains(string(data), secret) {
			t.Fatalf("vmake-cache.json leaked %q: %s", secret, data)
		}
	}
	if meta2, dir2, ok := c.lookup(token2); !ok || dir2 != repoDir || meta2.URL == "" || strings.Contains(meta2.URL, "bob") {
		t.Fatalf("token2 lookup = %+v, %q, %v", meta2, dir2, ok)
	}
	entries, err := c.List()
	if err != nil || len(entries) != 1 {
		t.Fatalf("List = %+v, %v", entries, err)
	}
	if entries[0].URL != "https://example.invalid/repo.git" {
		t.Fatalf("List URL = %q", entries[0].URL)
	}

	// A legacy metadata entry carrying credentials must not be echoed back.
	legacy := map[string]any{
		"layout":     objectCacheLayout,
		"url":        token1,
		"commits":    map[string]any{},
		"refCommits": map[string]any{},
	}
	legacyData, _ := json.Marshal(legacy)
	if err := os.WriteFile(filepath.Join(repoDir, "vmake-cache.json"), legacyData, 0644); err != nil {
		t.Fatal(err)
	}
	entries, err = c.List()
	if err != nil || len(entries) != 1 {
		t.Fatalf("List legacy = %+v, %v", entries, err)
	}
	if strings.Contains(entries[0].URL, "alice") || strings.Contains(entries[0].URL, "super-secret") {
		t.Fatalf("List echoed legacy credentials: %q", entries[0].URL)
	}
	meta2, _, ok := c.lookup(token2)
	if !ok || strings.Contains(meta2.URL, "alice") || strings.Contains(meta2.URL, "super-secret") {
		t.Fatalf("lookup echoed legacy credentials: %+v, %v", meta2, ok)
	}
}

func TestObjectCacheRemoveErrorsRedactCredentials(t *testing.T) {
	c := NewObjectCache(t.TempDir())
	tokenURL := "https://alice:super-secret@example.invalid/repo.git"
	if _, _, _, err := c.ensureRepo(context.Background(), normalizeCacheURL(tokenURL), tokenURL); err != nil {
		t.Fatal(err)
	}
	repoDir := c.RepoDir(tokenURL)
	meta := newCacheMeta("https://carol:leaked@elsewhere.invalid/repo")
	metaData, _ := json.Marshal(meta)
	if err := os.WriteFile(filepath.Join(repoDir, "vmake-cache.json"), metaData, 0644); err != nil {
		t.Fatal(err)
	}
	err := c.Remove(tokenURL)
	if err == nil {
		t.Fatal("Remove accepted mismatched metadata")
	}
	for _, secret := range []string{"alice", "super-secret", "carol", "leaked"} {
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("Remove error leaked %q: %v", secret, err)
		}
	}
	missing := c.Remove("https://dave:top-secret@other.invalid/repo")
	if missing == nil {
		t.Fatal("Remove accepted unknown namespace")
	}
	for _, secret := range []string{"dave", "top-secret"} {
		if strings.Contains(missing.Error(), secret) {
			t.Fatalf("missing error leaked %q: %v", secret, missing)
		}
	}
}

func TestGitErrorAndLogsRedactCredentials(t *testing.T) {
	requireGit(t)
	t.Setenv("VMAKE_GIT_TIMEOUT", "5")
	tokenURL := "https://alice:super-secret@127.0.0.1:1/repo.git"
	_, err := ListRemoteTagsContext(context.Background(), []string{tokenURL})
	if err == nil {
		t.Fatal("ListRemoteTagsContext unexpectedly succeeded")
	}
	assertNoSecrets(t, "error", err.Error(), "alice", "super-secret")

	var buf bytes.Buffer
	vlog.SetOutput(&buf)
	vlog.SetLevel(vlog.VeryVerbose)
	t.Cleanup(func() {
		vlog.SetOutput(nil)
		vlog.SetLevel(vlog.Normal)
	})
	cloneErr := CloneContext(context.Background(), tokenURL, filepath.Join(t.TempDir(), "clone"))
	if cloneErr == nil {
		t.Fatal("Clone unexpectedly succeeded")
	}
	assertNoSecrets(t, "clone error", cloneErr.Error(), "alice", "super-secret")
	assertNoSecrets(t, "verbose log", buf.String(), "alice", "super-secret")

	buf.Reset()
	vlog.SetLevel(vlog.Normal)
	m := NewSourceManager(t.TempDir(), t.TempDir())
	resolveErr := fmt.Errorf("resolve failed for %s", tokenURL)
	m.transport.ResolveRemoteRef = func(ctx context.Context, urls []string, ref string) (string, string, error) {
		return "", "", resolveErr
	}
	_, err = m.EnsureSource(SourceRequest{Key: "native/sample", URLs: []string{tokenURL}, Ref: "v1.0.0"})
	if err == nil {
		t.Fatal("EnsureSource unexpectedly succeeded")
	}
	assertNoSecrets(t, "source error", err.Error(), "alice", "super-secret")
	assertNoSecrets(t, "source log", buf.String(), "alice", "super-secret")

	buf.Reset()
	commit := strings.Repeat("a", 40)
	m.transport.ResolveRemoteRef = func(ctx context.Context, urls []string, ref string) (string, string, error) {
		return commit, "refs/tags/v1.0.0", nil
	}
	m.transport.FetchShallowRef = func(ctx context.Context, url, dir, localRef, commit string) (string, error) {
		return "", fmt.Errorf("fetch failed from %s", url)
	}
	m.transport.FetchShallowCommit = nil
	_, err = m.EnsureSource(SourceRequest{Key: "native/sample", URLs: []string{tokenURL}, Ref: "v1.0.0"})
	if err == nil {
		t.Fatal("EnsureSource materialize unexpectedly succeeded")
	}
	assertNoSecrets(t, "materialize error", err.Error(), "alice", "super-secret")
	assertNoSecrets(t, "materialize log", buf.String(), "alice", "super-secret")

	buf.Reset()
	oc := NewObjectCache(t.TempDir())
	if err := oc.EnsureCommit(context.Background(), tokenURL, strings.Repeat("0", 40)); err == nil {
		t.Fatal("EnsureCommit unexpectedly succeeded")
	} else {
		assertNoSecrets(t, "cache error", err.Error(), "alice", "super-secret")
	}
	assertNoSecrets(t, "cache log", buf.String(), "alice", "super-secret")
}

func assertNoSecrets(t *testing.T, label, text string, secrets ...string) {
	t.Helper()
	for _, secret := range secrets {
		if strings.Contains(text, secret) {
			t.Fatalf("%s leaked %q: %s", label, secret, text)
		}
	}
}
