//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeUpdateFakeTool(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(body), 0755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestUpdateUsesFakeGoAndListsVersions(t *testing.T) {
	bin := t.TempDir()
	log := filepath.Join(bin, "calls.log")
	writeUpdateFakeTool(t, bin, "go", "#!/bin/sh\nprintf 'go %s\\n' \"$*\" >> \"$UPDATE_FAKE_LOG\"\nexit ${UPDATE_FAKE_EXIT:-0}\n")
	writeUpdateFakeTool(t, bin, "git", "#!/bin/sh\nfor arg in \"$@\"; do\n if [ \"$arg\" = \"ls-remote\" ]; then\n  printf 'aaa\\trefs/tags/v1.0.0\\nbbb\\trefs/tags/v1.1.0\\nccc\\trefs/tags/v2.0.0\\n'\n  exit 0\n fi\ndone\nexit 1\n")
	dir := canonicalTempDir(t)
	state := canonicalTempDir(t)
	env := []string{"PATH=" + bin + ":" + os.Getenv("PATH"), "UPDATE_FAKE_LOG=" + log}

	stdout, stderr, code := runCLI(t, dir, state, env, "update", "v1.2.3")
	if code != 0 || !strings.Contains(stdout, "Installing vmake@v1.2.3") || !strings.Contains(stdout, "Update to v1.2.3 completed!") {
		t.Fatalf("explicit update exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	data, err := os.ReadFile(log)
	if err != nil || !strings.Contains(string(data), "go install github.com/spock2300/vmake/cmd/vmake@v1.2.3") {
		t.Fatalf("fake go calls = %q, %v", data, err)
	}

	stdout, stderr, code = runCLI(t, dir, state, env, "update")
	if code != 0 || !strings.Contains(stdout, "Selected latest: v2.0.0") {
		t.Fatalf("latest update exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	data, err = os.ReadFile(log)
	if err != nil || !strings.Contains(string(data), "go install github.com/spock2300/vmake/v2/cmd/vmake@v2.0.0") {
		t.Fatalf("fake go SIV v2 calls = %q, %v", data, err)
	}

	writeUpdateFakeTool(t, bin, "go", "#!/bin/sh\necho fake-go-failure >&2\nexit 1\n")
	_, stderr, code = runCLI(t, dir, state, env, "update", "v1.2.3")
	if code == 0 || !strings.Contains(stderr, "fake-go-failure") {
		t.Fatalf("failing update exit=%d stderr=%q", code, stderr)
	}

	_, stderr, code = runCLI(t, dir, state, env, "update", "   ")
	if code == 0 || !strings.Contains(stderr, "version argument must not be empty") {
		t.Fatalf("empty version update exit=%d stderr=%q", code, stderr)
	}

	writeUpdateFakeTool(t, bin, "git", "#!/bin/sh\nexit 1\n")
	_, stderr, code = runCLI(t, dir, state, env, "update")
	if code == 0 || !strings.Contains(stderr, "failed to list remote tags") {
		t.Fatalf("failed git update exit=%d stderr=%q", code, stderr)
	}

	writeUpdateFakeTool(t, bin, "git", "#!/bin/sh\nexit 0\n")
	_, stderr, code = runCLI(t, dir, state, env, "update")
	if code == 0 || !strings.Contains(stderr, "no published versions found") {
		t.Fatalf("empty tag update exit=%d stderr=%q", code, stderr)
	}

	if err := os.Remove(filepath.Join(bin, "git")); err != nil {
		t.Fatal(err)
	}
	noGitEnv := []string{"PATH=" + bin, "UPDATE_FAKE_LOG=" + log}
	_, stderr, code = runCLI(t, dir, state, noGitEnv, "update")
	if code == 0 || !strings.Contains(stderr, "git not found") {
		t.Fatalf("missing git update exit=%d stderr=%q", code, stderr)
	}
}
