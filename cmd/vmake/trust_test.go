package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spock2300/vmake/internal/truststore"
	"github.com/spock2300/vmake/pkg/buildscript"
	"github.com/spock2300/vmake/pkg/plugin"
	repoPkg "github.com/spock2300/vmake/pkg/repo"
)

const trustTestOrigin = "https://example.invalid/testrepo.git"

func setupTrustRepo(t *testing.T) (string, string) {
	t.Helper()
	tmp := t.TempDir()
	cloneDir := filepath.Join(tmp, "repos", "testrepo")
	if err := os.MkdirAll(cloneDir, 0755); err != nil {
		t.Fatal(err)
	}
	runGitLine(t, cloneDir, "init", "-q", "-b", "master")
	runGitLine(t, cloneDir, "config", "user.email", "test@example.com")
	runGitLine(t, cloneDir, "config", "user.name", "test")
	if err := os.WriteFile(filepath.Join(cloneDir, "wrapper.txt"), []byte("v1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGitLine(t, cloneDir, "add", "-A")
	runGitLine(t, cloneDir, "commit", "-q", "-m", "v1")
	runGitLine(t, cloneDir, "remote", "add", "origin", trustTestOrigin)

	origVmakeDir := vmakeDir
	vmakeDir = tmp
	t.Cleanup(func() { vmakeDir = origVmakeDir })

	commit, err := repoPkg.GetCurrentCommit(cloneDir)
	if err != nil {
		t.Fatal(err)
	}
	return tmp, commit
}

func runGitLine(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func useTrustVmakeDir(t *testing.T) string {
	t.Helper()
	previous := vmakeDir
	vmakeDir = t.TempDir()
	t.Cleanup(func() { vmakeDir = previous })
	return vmakeDir
}

func initTrustExtensionRepo(t *testing.T, dir, origin string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	runGitLine(t, dir, "init", "-q", "-b", "master")
	runGitLine(t, dir, "remote", "add", "origin", origin)
}

func writeTrustTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func setupTrustUpdatableRepo(t *testing.T, cloneDir string) (string, string) {
	t.Helper()
	root := t.TempDir()
	origin := filepath.Join(root, "origin.git")
	work := filepath.Join(root, "work")
	runGitLine(t, root, "init", "-q", "--bare", origin)
	if err := os.MkdirAll(work, 0755); err != nil {
		t.Fatal(err)
	}
	runGitLine(t, work, "init", "-q", "-b", "master")
	runGitLine(t, work, "config", "user.email", "test@example.com")
	runGitLine(t, work, "config", "user.name", "test")
	writeTrustTestFile(t, filepath.Join(work, "wrapper.txt"), "v1\n")
	runGitLine(t, work, "add", "-A")
	runGitLine(t, work, "commit", "-q", "-m", "v1")
	runGitLine(t, work, "remote", "add", "origin", origin)
	runGitLine(t, work, "push", "-q", "-u", "origin", "master")
	runGitLine(t, origin, "symbolic-ref", "HEAD", "refs/heads/master")
	if err := os.MkdirAll(filepath.Dir(cloneDir), 0755); err != nil {
		t.Fatal(err)
	}
	runGitLine(t, filepath.Dir(cloneDir), "clone", "-q", origin, cloneDir)
	return work, origin
}

func TestRemoteScriptTrustCheckerTrustsRepository(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	t.Setenv("VMAKE_TRUST_ALL", "")
	_, commit := setupTrustRepo(t)
	if err := testApp(t).addTrustedRepo("testrepo"); err != nil {
		t.Fatal(err)
	}
	base := buildscript.Source{Name: "testrepo/pkg", Repo: "testrepo", Commit: commit, Remote: true}
	if err := testApp(t).remoteScriptTrustChecker(base); err != nil {
		t.Fatalf("trusted repository rejected: %v", err)
	}
	changed := base
	changed.Commit = strings.Repeat("0", len(commit))
	if err := testApp(t).remoteScriptTrustChecker(changed); err != nil {
		t.Fatalf("repository trust did not cover a new commit: %v", err)
	}
	missing := base
	missing.Commit = ""
	if err := testApp(t).remoteScriptTrustChecker(missing); err != nil {
		t.Fatalf("repository trust required a commit: %v", err)
	}
	if trusted, err := repoScriptTrusted("other"); err == nil || trusted {
		t.Fatalf("missing repository result = %v, %v; want error", trusted, err)
	}
}

func TestAddAndRemoveTrustedRepo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	tmp, _ := setupTrustRepo(t)
	if err := testApp(t).addTrustedRepo("testrepo"); err != nil {
		t.Fatal(err)
	}
	store, err := openTrustStore()
	if err != nil {
		t.Fatal(err)
	}
	ok, err := store.Verify(trustKindRepo, "testrepo", trustTestOrigin)
	if err != nil || !ok {
		t.Fatalf("trust record missing: %v, %v", ok, err)
	}
	runGitLine(t, filepath.Join(tmp, "repos", "testrepo"), "commit", "--allow-empty", "-q", "-m", "v2")
	if trusted, err := repoScriptTrusted("testrepo"); err != nil || !trusted {
		t.Fatalf("trust did not survive a new commit: %v, %v", trusted, err)
	}
	if err := removeTrustedRepo("testrepo"); err != nil {
		t.Fatal(err)
	}
	ok, err = store.Verify(trustKindRepo, "testrepo", trustTestOrigin)
	if err != nil || ok {
		t.Fatalf("trust record survived removal: %v, %v", ok, err)
	}
}

func TestRepoTrustUsesOriginURL(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	tmp, _ := setupTrustRepo(t)
	t.Setenv("VMAKE_TRUST_ALL", "")
	const origin = "https://example.invalid/testrepo.git"
	const changed = "https://evil.invalid/testrepo.git"
	cloneDir := filepath.Join(tmp, "repos", "testrepo")
	runGitLine(t, cloneDir, "remote", "set-url", "origin", origin)

	if err := testApp(t).addTrustedRepo("testrepo"); err != nil {
		t.Fatal(err)
	}
	got, err := repoPkg.NewRepoManager(getReposDir()).URL("testrepo")
	if err != nil {
		t.Fatal(err)
	}
	if got != origin {
		t.Fatalf("RepoManager.URL = %q, want %q", got, origin)
	}
	store, err := openTrustStore()
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := store.Verify(trustKindRepo, "testrepo", origin); err != nil || !ok {
		t.Fatalf("origin-bound trust missing: %v, %v", ok, err)
	}
	if ok, err := store.Verify(trustKindRepo, "testrepo", changed); err != nil || ok {
		t.Fatalf("trust matched a different origin: %v, %v", ok, err)
	}
	if trusted, err := repoScriptTrusted("testrepo"); err != nil || !trusted {
		t.Fatalf("origin-bound repository not trusted: %v, %v", trusted, err)
	}
	runGitLine(t, cloneDir, "remote", "set-url", "origin", changed)
	if trusted, err := repoScriptTrusted("testrepo"); err != nil || trusted {
		t.Fatalf("trust survived an origin change: %v, %v", trusted, err)
	}
}

func TestCheckScriptTrustRedactsMalformedOriginCredentials(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	tmp, _ := setupTrustRepo(t)
	t.Setenv("VMAKE_TRUST_ALL", "")
	src := buildscript.Source{Name: "testrepo/pkg", Repo: "testrepo", Remote: true}
	for i, tc := range []struct {
		raw     string
		secrets []string
	}{
		{"alice:secret@example.invalid/repo.git", []string{"alice", "secret"}},
		{"user:secret@host:org/repo@foo.git", []string{"user", "secret"}},
		{"//alice:secret@host/repo", []string{"alice", "secret"}},
		{"https//alice:secret@example.invalid/repo.git", []string{"alice", "secret"}},
		{"http:/leakuser:super-secret@127.0.0.1:1/repo.git", []string{"leakuser", "super-secret"}},
		{"http:///leakuser:super-secret@127.0.0.1:1/repo.git", []string{"leakuser", "super-secret"}},
		{"@leakuser:super-secret@127.0.0.1:1/repo.git", []string{"leakuser", "super-secret"}},
		{"foo//leakuser@host/path", []string{"leakuser"}},
		{"//leakuser:super-secret@Host/repo.git", []string{"leakuser", "super-secret"}},
	} {
		cloneDir := filepath.Join(tmp, "repos", "testrepo")
		runGitLine(t, cloneDir, "remote", "set-url", "origin", tc.raw)
		err := testApp(t).checkScriptTrust(src, true)
		if err == nil {
			t.Fatalf("case%d checkScriptTrust unexpectedly succeeded", i)
		}
		for _, secret := range tc.secrets {
			if strings.Contains(err.Error(), secret) {
				t.Fatalf("case%d trust error leaked %q: %v", i, secret, err)
			}
		}
		if !strings.Contains(err.Error(), "--url") {
			t.Fatalf("case%d trust error missing --url guidance: %v", i, err)
		}
		err = testApp(t).remoteScriptTrustChecker(src)
		if err == nil {
			t.Fatalf("case%d remoteScriptTrustChecker unexpectedly succeeded", i)
		}
		for _, secret := range tc.secrets {
			if strings.Contains(err.Error(), secret) {
				t.Fatalf("case%d checker error leaked %q: %v", i, secret, err)
			}
		}
	}
}

func TestRepoTrustWithoutOriginRejected(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	tmp, _ := setupTrustRepo(t)
	t.Setenv("VMAKE_TRUST_ALL", "")
	cloneDir := filepath.Join(tmp, "repos", "testrepo")
	runGitLine(t, cloneDir, "remote", "remove", "origin")
	if err := testApp(t).addTrustedRepo("testrepo"); err == nil || !strings.Contains(err.Error(), "--url") {
		t.Fatalf("origin-less repo trust error = %v, want --url guidance", err)
	}
	if trusted, err := repoScriptTrusted("testrepo"); err == nil || trusted {
		t.Fatalf("origin-less repository result = %v, %v; want error", trusted, err)
	}
	runGitLine(t, cloneDir, "remote", "add", "origin", "https://evil.invalid/testrepo.git")
	if trusted, err := repoScriptTrusted("testrepo"); err != nil || trusted {
		t.Fatalf("origin-less trust was recorded: %v, %v", trusted, err)
	}
}

func TestRepoTrustExplicitEmptyURLErrors(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	setupTrustRepo(t)
	t.Setenv("VMAKE_TRUST_ALL", "")
	if err := testApp(t).addTrustedRepoWithURL("testrepo", ""); err == nil || !strings.Contains(err.Error(), "--url") {
		t.Fatalf("addTrustedRepoWithURL empty URL error = %v, want --url guidance", err)
	}
	stdout, stderr, code := runCLI(t, "", "", nil, "repo", "trust", "testrepo", "--url", "")
	if code == 0 || !strings.Contains(stdout+stderr, "--url") {
		t.Fatalf("repo trust --url '' exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

func TestRepoUpdateKeepsTrust(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	tmp := useTrustVmakeDir(t)
	t.Setenv("VMAKE_TRUST_ALL", "")
	cloneDir := filepath.Join(tmp, "repos", "testrepo")
	work, _ := setupTrustUpdatableRepo(t, cloneDir)
	if err := testApp(t).addTrustedRepo("testrepo"); err != nil {
		t.Fatal(err)
	}
	writeTrustTestFile(t, filepath.Join(work, "wrapper.txt"), "v2\n")
	runGitLine(t, work, "add", "-A")
	runGitLine(t, work, "commit", "-q", "-m", "v2")
	runGitLine(t, work, "push", "-q", "origin", "master")
	before, err := repoPkg.GetCurrentCommit(cloneDir)
	if err != nil {
		t.Fatal(err)
	}
	mgr := repoPkg.NewRepoManager(getReposDir())
	lock, err := mgr.Lock("testrepo", true)
	if err != nil {
		t.Fatal(err)
	}
	updateErr := mgr.UpdateLocked("testrepo")
	lock.Release()
	if updateErr != nil {
		t.Fatal(updateErr)
	}
	after, err := repoPkg.GetCurrentCommit(cloneDir)
	if err != nil {
		t.Fatal(err)
	}
	if after == before {
		t.Fatal("repository update did not fetch the new commit")
	}
	if trusted, err := repoScriptTrusted("testrepo"); err != nil || !trusted {
		t.Fatalf("trust revoked by repository update: %v, %v", trusted, err)
	}
}

func TestDepsRefreshReposKeepsTrust(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	tmp := useTrustVmakeDir(t)
	t.Setenv("VMAKE_TRUST_ALL", "")
	cloneDir := filepath.Join(tmp, "repos", "testrepo")
	work, _ := setupTrustUpdatableRepo(t, cloneDir)
	if err := testApp(t).addTrustedRepo("testrepo"); err != nil {
		t.Fatal(err)
	}
	writeTrustTestFile(t, filepath.Join(work, "wrapper.txt"), "v2\n")
	runGitLine(t, work, "add", "-A")
	runGitLine(t, work, "commit", "-q", "-m", "v2")
	runGitLine(t, work, "push", "-q", "origin", "master")
	before, err := repoPkg.GetCurrentCommit(cloneDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := refreshRegistryReposForUpdate(nil); err != nil {
		t.Fatal(err)
	}
	after, err := repoPkg.GetCurrentCommit(cloneDir)
	if err != nil {
		t.Fatal(err)
	}
	if after == before {
		t.Fatal("deps refresh did not fetch the new commit")
	}
	if trusted, err := repoScriptTrusted("testrepo"); err != nil || !trusted {
		t.Fatalf("trust revoked by deps refresh: %v, %v", trusted, err)
	}
}

func TestNativeRepoTrustWithoutCommit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	setupTrustRepo(t)
	const template = "https://git.example.com/{name}.git"
	nativeDir := filepath.Join(vmakeDir, "repos", "native")
	if err := os.MkdirAll(nativeDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := repoPkg.SaveNativeConfig(nativeDir, template); err != nil {
		t.Fatal(err)
	}
	if err := testApp(t).addTrustedRepo("native"); err != nil {
		t.Fatalf("native repository trust failed without a commit: %v", err)
	}
	store, err := openTrustStore()
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := store.Verify(trustKindRepo, "native", template); err != nil || !ok {
		t.Fatalf("native trust record missing: %v, %v", ok, err)
	}
	if trusted, err := repoScriptTrusted("native"); err != nil || !trusted {
		t.Fatalf("native repository not trusted: %v, %v", trusted, err)
	}
	src := buildscript.Source{Name: "native/pkg", Repo: "native", Remote: true}
	if err := testApp(t).remoteScriptTrustChecker(src); err != nil {
		t.Fatalf("native repository checker rejected trust: %v", err)
	}
	const changed = "https://other.example.com/{name}.git"
	if err := repoPkg.SaveNativeConfig(nativeDir, changed); err != nil {
		t.Fatal(err)
	}
	if trusted, err := repoScriptTrusted("native"); err != nil || trusted {
		t.Fatalf("native trust survived a template change: %v, %v", trusted, err)
	}
}

func TestExtensionTrustDoesNotRequireCommitOrClean(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	tmp := useTrustVmakeDir(t)
	t.Setenv("VMAKE_TRUST_ALL", "")

	extDir := filepath.Join(tmp, "extensions", "ext")
	if err := os.MkdirAll(extDir, 0755); err != nil {
		t.Fatal(err)
	}
	runGitLine(t, extDir, "init", "-q", "-b", "master")
	const origin = "https://example.invalid/ext.git"
	const changed = "https://evil.invalid/ext.git"
	runGitLine(t, extDir, "remote", "add", "origin", origin)

	if err := testApp(t).trustExtension("ext"); err != nil {
		t.Fatalf("trust extension without a commit or clean worktree: %v", err)
	}
	store, err := openTrustStore()
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := store.Verify(trustKindExtension, "ext", origin); err != nil || !ok {
		t.Fatalf("extension origin trust missing: %v, %v", ok, err)
	}
	if trusted, err := extensionTrusted("ext"); err != nil || !trusted {
		t.Fatalf("trusted extension result = %v, %v", trusted, err)
	}
	writeTrustTestFile(t, filepath.Join(extDir, "dirty.go"), "package main\n")
	if trusted, err := extensionTrusted("ext"); err != nil || !trusted {
		t.Fatalf("dirty extension lost trust: %v, %v", trusted, err)
	}
	runGitLine(t, extDir, "remote", "set-url", "origin", changed)
	if trusted, err := extensionTrusted("ext"); err != nil || trusted {
		t.Fatalf("extension trust survived an origin change: %v, %v", trusted, err)
	}
}

func TestExtensionUpdateKeepsTrust(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	tmp := useTrustVmakeDir(t)
	t.Setenv("VMAKE_TRUST_ALL", "")
	cloneDir := filepath.Join(tmp, "extensions", "ext")
	work, _ := setupTrustUpdatableRepo(t, cloneDir)
	if err := testApp(t).trustExtension("ext"); err != nil {
		t.Fatal(err)
	}
	writeTrustTestFile(t, filepath.Join(work, "wrapper.txt"), "v2\n")
	runGitLine(t, work, "add", "-A")
	runGitLine(t, work, "commit", "-q", "-m", "v2")
	runGitLine(t, work, "push", "-q", "origin", "master")
	before, err := plugin.NewManager(vmakeDir).Commit("ext")
	if err != nil {
		t.Fatal(err)
	}
	if err := updateExtensionRepo(plugin.NewManager(vmakeDir), "ext"); err != nil {
		t.Fatal(err)
	}
	after, err := plugin.NewManager(vmakeDir).Commit("ext")
	if err != nil {
		t.Fatal(err)
	}
	if after == before {
		t.Fatal("extension update did not fetch the new commit")
	}
	if trusted, err := extensionTrusted("ext"); err != nil || !trusted {
		t.Fatalf("trust revoked by extension update: %v, %v", trusted, err)
	}
}

func TestExtensionUntrustRevokesTrust(t *testing.T) {
	tmp := useTrustVmakeDir(t)
	t.Setenv("VMAKE_TRUST_ALL", "")
	const origin = "https://example.invalid/ext.git"
	initTrustExtensionRepo(t, filepath.Join(tmp, "extensions", "ext"), origin)
	if err := testApp(t).trustExtension("ext"); err != nil {
		t.Fatal(err)
	}
	if err := revokeExtension("ext"); err != nil {
		t.Fatal(err)
	}
	store, err := openTrustStore()
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := store.Verify(trustKindExtension, "ext", origin); err != nil || ok {
		t.Fatalf("extension trust survived untrust: %v, %v", ok, err)
	}
}

func TestExtensionRemoveRevokesTrust(t *testing.T) {
	tmp := useTrustVmakeDir(t)
	t.Setenv("VMAKE_TRUST_ALL", "")
	const origin = "https://example.invalid/ext.git"
	initTrustExtensionRepo(t, filepath.Join(tmp, "extensions", "ext"), origin)
	if err := testApp(t).trustExtension("ext"); err != nil {
		t.Fatal(err)
	}
	if err := removeExtensionRepo("ext"); err != nil {
		t.Fatal(err)
	}
	store, err := openTrustStore()
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := store.Verify(trustKindExtension, "ext", origin); err != nil || ok {
		t.Fatalf("extension trust survived removal: %v, %v", ok, err)
	}
}

func TestTrustStoreCorruptionFailsClosed(t *testing.T) {
	setupTrustRepo(t)
	path := filepath.Join(vmakeDir, "trust.json")
	if err := os.WriteFile(path, []byte(`{"version":2,"records":`), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := openTrustStore(); err == nil {
		t.Fatal("corrupt trust store was accepted")
	}
	if err := testApp(t).remoteScriptTrustChecker(buildscript.Source{Repo: "testrepo", Remote: true}); err == nil {
		t.Fatal("trust checker accepted a corrupt store")
	}
}

func TestTrustStoreUsesStrictSchema(t *testing.T) {
	setupTrustRepo(t)
	path := filepath.Join(vmakeDir, "trust.json")
	if err := os.WriteFile(path, []byte(`{"version":2,"records":{},"extra":true}`), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := truststore.Open(path); err == nil {
		t.Fatal("trust store accepted an unknown field")
	}
}

func TestManifestDeclaredRepoTrustBoundToURL(t *testing.T) {
	setupTrustRepo(t)
	urlA := "https://atomgit.com/henlin/{name}"
	urlB := "https://evil.invalid/henlin/{name}"
	srcA := buildscript.Source{Repo: "hl", RepoURL: urlA, Remote: true}
	srcB := buildscript.Source{Repo: "hl", RepoURL: urlB, Remote: true}

	if err := testApp(t).remoteScriptTrustChecker(srcA); err == nil || !strings.Contains(err.Error(), "--url") {
		t.Fatalf("untrusted manifest repo error = %v, want --url guidance", err)
	}
	if err := testApp(t).addTrustedRepoWithURL("hl", urlA); err != nil {
		t.Fatalf("addTrustedRepoWithURL: %v", err)
	}
	if err := testApp(t).remoteScriptTrustChecker(srcA); err != nil {
		t.Fatalf("trusted manifest repo rejected: %v", err)
	}
	if err := testApp(t).remoteScriptTrustChecker(srcB); err == nil {
		t.Fatal("trust bound to urlA must NOT accept urlB")
	}
}

func TestExtensionTrustFailsClosedWithoutOrigin(t *testing.T) {
	tmp := useTrustVmakeDir(t)
	t.Setenv("VMAKE_TRUST_ALL", "")
	plain := filepath.Join(tmp, "extensions", "plain")
	if err := os.MkdirAll(plain, 0755); err != nil {
		t.Fatal(err)
	}
	if trusted, err := extensionTrusted("plain"); err == nil || trusted {
		t.Fatalf("non-git extension result = %v, %v; want error", trusted, err)
	}
	if err := testApp(t).trustExtension("plain"); err == nil {
		t.Fatal("trustExtension accepted a non-git extension")
	}
	norigin := filepath.Join(tmp, "extensions", "norigin")
	if err := os.MkdirAll(norigin, 0755); err != nil {
		t.Fatal(err)
	}
	runGitLine(t, norigin, "init", "-q", "-b", "master")
	if trusted, err := extensionTrusted("norigin"); err == nil || trusted {
		t.Fatalf("origin-less extension result = %v, %v; want error", trusted, err)
	}
	if err := testApp(t).trustExtension("norigin"); err == nil || !strings.Contains(err.Error(), "origin") {
		t.Fatalf("trustExtension origin-less error = %v", err)
	}
	store, err := openTrustStore()
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := store.Verify(trustKindExtension, "norigin", ""); err != nil || ok {
		t.Fatalf("origin-less extension recorded trust: %v, %v", ok, err)
	}
	const origin = "https://example.invalid/ext.git"
	runGitLine(t, norigin, "remote", "add", "origin", origin)
	if err := testApp(t).trustExtension("norigin"); err != nil {
		t.Fatalf("trustExtension with origin: %v", err)
	}
	if trusted, err := extensionTrusted("norigin"); err != nil || !trusted {
		t.Fatalf("trusted extension result = %v, %v", trusted, err)
	}
	runGitLine(t, norigin, "remote", "remove", "origin")
	if trusted, err := extensionTrusted("norigin"); err == nil || trusted {
		t.Fatalf("origin removal result = %v, %v; want error", trusted, err)
	}
}

func TestIncompleteOrLegacyTrustStoreFailsClosed(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	setupTrustRepo(t)
	t.Setenv("VMAKE_TRUST_ALL", "")
	path := filepath.Join(vmakeDir, "trust.json")
	for _, tc := range []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "empty_url_record",
			raw:  `{"version":2,"records":{"repo:testrepo":{"kind":"repo","name":"testrepo","trustedAt":"2026-10-18T00:00:00Z"}}}`,
			want: `has an incomplete record "repo:testrepo"`,
		},
		{
			name: "unsupported_v1",
			raw:  `{"version":1,"records":{}}`,
			want: `unsupported version 1`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(path, []byte(tc.raw), 0644); err != nil {
				t.Fatal(err)
			}
			src := buildscript.Source{Name: "testrepo/pkg", Repo: "testrepo", Remote: true}
			err := testApp(t).remoteScriptTrustChecker(src)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("trust error = %v, want %q", err, tc.want)
			}
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.raw {
				t.Fatalf("trust file was rewritten:\n%s", got)
			}
		})
	}
}

func TestTrustAllRequiresIsolatedVmakeHome(t *testing.T) {
	t.Setenv("VMAKE_TRUST_ALL", "1")
	src := buildscript.Source{Repo: "repo", Remote: true}
	home := t.TempDir()
	t.Setenv("HOME", home)
	defaultDir := filepath.Join(home, ".vmake")
	if err := os.MkdirAll(defaultDir, 0755); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		home string
		want bool
	}{
		{"unset", "", false},
		{"relative", "relative-vmake-home", false},
		{"default", defaultDir, false},
		{"missing", filepath.Join(t.TempDir(), "missing"), false},
		{"isolated", t.TempDir(), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("VMAKE_HOME", tc.home)
			app, _, stderr := newTestApp(runEnv{})
			err1 := app.checkScriptTrust(src, false)
			err2 := app.checkScriptTrust(src, false)
			if tc.want {
				if err1 != nil || err2 != nil {
					t.Fatalf("isolated VMAKE_HOME trust check = %v, %v", err1, err2)
				}
				if !strings.Contains(stderr.String(), "bypasses repository trust; test/CI only") {
					t.Fatalf("missing trust-all warning: %q", stderr.String())
				}
				if n := strings.Count(stderr.String(), "bypasses repository trust; test/CI only"); n != 1 {
					t.Fatalf("trust-all warning count = %d, stderr=%q", n, stderr.String())
				}
			} else {
				if err1 == nil || err2 == nil {
					t.Fatalf("unsafe VMAKE_HOME %q trust check succeeded", tc.home)
				}
				if !strings.Contains(err1.Error(), "VMAKE_HOME") {
					t.Fatalf("error missing VMAKE_HOME guidance: %v", err1)
				}
			}
		})
	}
}

func TestVmakeHomeIsolatesStorageDefaults(t *testing.T) {
	home := t.TempDir()
	iso := t.TempDir()
	override := t.TempDir()
	cacheDir := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("VMAKE_HOME", "")
	t.Setenv("VMAKE_CACHE", "")
	previousDir := vmakeDir
	t.Cleanup(func() { vmakeDir = previousDir })

	newTestApp(runEnv{})
	defaultRoot := filepath.Join(home, ".vmake")
	check := func(label, root, cache string) {
		t.Helper()
		if vmakeDir != root || getReposDir() != filepath.Join(root, "repos") ||
			getExtensionsDir() != filepath.Join(root, "extensions") ||
			getToolchainsDir() != filepath.Join(root, "toolchains") ||
			trustStorePath() != filepath.Join(root, "trust.json") ||
			getCacheDir() != cache {
			t.Fatalf("%s: vmakeDir=%q repos=%q extensions=%q toolchains=%q trust=%q cache=%q", label, vmakeDir, getReposDir(), getExtensionsDir(), getToolchainsDir(), trustStorePath(), getCacheDir())
		}
	}
	check("default", defaultRoot, filepath.Join(defaultRoot, "cache"))

	t.Setenv("VMAKE_HOME", iso)
	newTestApp(runEnv{})
	check("VMAKE_HOME", iso, filepath.Join(iso, "cache"))

	t.Setenv("VMAKE_CACHE", cacheDir)
	newTestApp(runEnv{})
	check("VMAKE_CACHE override", iso, cacheDir)

	newTestApp(runEnv{VmakeDir: override})
	check("runEnv override", override, cacheDir)
}

func stripTrustAllWarningOutput(output string) string {
	lines := strings.Split(output, "\n")
	filtered := lines[:0]
	for _, line := range lines {
		if strings.HasPrefix(line, "WARNING: VMAKE_TRUST_ALL=1 bypasses repository trust; test/CI only") {
			continue
		}
		filtered = append(filtered, line)
	}
	return strings.Join(filtered, "\n")
}
