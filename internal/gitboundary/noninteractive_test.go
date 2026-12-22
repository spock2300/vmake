//go:build !windows

package gitboundary

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	iexec "github.com/spock2300/vmake/internal/exec"
)

func writeFakeGit(t *testing.T, dir string) string {
	t.Helper()
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0755); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
printf '%s\n' "$@" > "$FAKE_GIT_ARGS"
env > "$FAKE_GIT_ENV"
exit 0
`
	path := filepath.Join(bin, "git")
	if err := os.WriteFile(path, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	return bin
}

func TestGitRunNonInteractiveContract(t *testing.T) {
	root := t.TempDir()
	bin := writeFakeGit(t, root)
	argsLog := filepath.Join(root, "args.log")
	envLog := filepath.Join(root, "env.log")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_GIT_ARGS", argsLog)
	t.Setenv("FAKE_GIT_ENV", envLog)
	for key, value := range map[string]string{
		"GIT_TERMINAL_PROMPT":   "1",
		"SSH_ASKPASS_REQUIRE":   "force",
		"GIT_ASKPASS":           "/bad/askpass",
		"SSH_ASKPASS":           "/bad/ssh-askpass",
		"GIT_CONFIG":            "/bad/config",
		"GIT_CONFIG_COUNT":      "2",
		"GIT_CONFIG_KEY_0":      "credential.helper",
		"GIT_CONFIG_VALUE_0":    "/bad/helper",
		"GIT_CONFIG_KEY_10":     "core.askPass",
		"GIT_CONFIG_VALUE_10":   "/bad/askpass",
		"GIT_CONFIG_GLOBAL":     "/kept/global",
		"GIT_CONFIG_SYSTEM":     "/kept/system",
		"GIT_CONFIG_NOSYSTEM":   "1",
		"GIT_CONFIG_PARAMETERS": "'core.askPass=/bad'",
	} {
		t.Setenv(key, value)
	}
	run := func(mode string) (args, env string) {
		t.Helper()
		t.Setenv("VMAKE_GIT_NONINTERACTIVE", mode)
		_ = os.Remove(argsLog)
		_ = os.Remove(envLog)
		if _, err := Run([]string{"ls-remote", "https://example.invalid/repo.git"}, iexec.RunOptions{Dir: root, Quiet: true}); err != nil {
			t.Fatalf("mode %q run: %v", mode, err)
		}
		argsData, err := os.ReadFile(argsLog)
		if err != nil {
			t.Fatal(err)
		}
		envData, err := os.ReadFile(envLog)
		if err != nil {
			t.Fatal(err)
		}
		return string(argsData), string(envData)
	}

	args, env := run("1")
	for _, want := range []string{"credential.helper=", "core.askPass=", "credential.interactive=false", "ls-remote", "https://example.invalid/repo.git"} {
		if !strings.Contains(args, want) {
			t.Fatalf("opt-in args missing %q:\n%s", want, args)
		}
	}
	if strings.Contains(args, "credential.interactive=never") {
		t.Fatalf("opt-in args used credential.interactive=never:\n%s", args)
	}
	for _, want := range []string{
		"GIT_TERMINAL_PROMPT=0",
		"SSH_ASKPASS_REQUIRE=never",
		"GIT_CONFIG_GLOBAL=/kept/global",
		"GIT_CONFIG_SYSTEM=/kept/system",
		"GIT_CONFIG_NOSYSTEM=1",
	} {
		if !strings.Contains(env, want) {
			t.Fatalf("opt-in env missing %q:\n%s", want, env)
		}
	}
	for _, unwanted := range []string{
		"GIT_ASKPASS=", "SSH_ASKPASS=", "GIT_CONFIG_COUNT=", "GIT_CONFIG_KEY_0=", "GIT_CONFIG_VALUE_0=",
		"GIT_CONFIG_KEY_10=", "GIT_CONFIG_VALUE_10=", "GIT_CONFIG_PARAMETERS=",
	} {
		if strings.Contains(env, unwanted) {
			t.Fatalf("opt-in env retained %q:\n%s", unwanted, env)
		}
	}

	args, env = run("0")
	for _, unwanted := range []string{"credential.helper=", "core.askPass=", "credential.interactive=false"} {
		if strings.Contains(args, unwanted) {
			t.Fatalf("default args unexpectedly contain %q:\n%s", unwanted, args)
		}
	}
	for _, want := range []string{
		"GIT_TERMINAL_PROMPT=1",
		"SSH_ASKPASS_REQUIRE=force",
		"GIT_ASKPASS=/bad/askpass",
		"SSH_ASKPASS=/bad/ssh-askpass",
		"GIT_CONFIG_GLOBAL=/kept/global",
	} {
		if !strings.Contains(env, want) {
			t.Fatalf("default env missing %q:\n%s", want, env)
		}
	}
	for _, unwanted := range []string{"GIT_CONFIG_COUNT=", "GIT_CONFIG_KEY_0=", "GIT_CONFIG_VALUE_0=", "GIT_CONFIG_PARAMETERS="} {
		if strings.Contains(env, unwanted) {
			t.Fatalf("default env retained config injection %q:\n%s", unwanted, env)
		}
	}
}

func TestGitRunNonInteractiveSkipsHelpersAndAskpass(t *testing.T) {
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not on PATH")
	}
	root := t.TempDir()
	helperMarker := filepath.Join(root, "helper-ran")
	askpassMarker := filepath.Join(root, "askpass-ran")
	helper := filepath.Join(root, "helper.sh")
	askpass := filepath.Join(root, "askpass.sh")
	if err := os.WriteFile(helper, []byte(fmt.Sprintf("#!/bin/sh\nprintf x >> '%s'\nexit 0\n", helperMarker)), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(askpass, []byte(fmt.Sprintf("#!/bin/sh\nprintf x >> '%s'\nprintf 'user\\npass\\n'\n", askpassMarker)), 0755); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(root, "gitconfig")
	if err := os.WriteFile(config, []byte(fmt.Sprintf("[credential]\n\thelper = !'%s'\n[core]\n\taskPass = '%s'\n", helper, askpass)), 0644); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("WWW-Authenticate", `Basic realm="vmake-test"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()
	url := server.URL + "/repo.git"

	t.Setenv("PATH", filepath.Dir(gitPath)+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GIT_CONFIG_GLOBAL", config)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_ASKPASS", askpass)
	t.Setenv("SSH_ASKPASS", askpass)
	t.Setenv("SSH_ASKPASS_REQUIRE", "force")
	t.Setenv("GIT_TERMINAL_PROMPT", "0")
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "credential.helper")
	t.Setenv("GIT_CONFIG_VALUE_0", helper)
	t.Setenv("VMAKE_GIT_NONINTERACTIVE", "1")
	resolve := func() (time.Duration, error) {
		start := time.Now()
		_, err := Run([]string{"ls-remote", url}, iexec.RunOptions{Quiet: true, Timeout: 10 * time.Second})
		return time.Since(start), err
	}
	elapsed, err := resolve()
	if err == nil {
		t.Fatal("opt-in ls-remote against 401 server unexpectedly succeeded")
	}
	if elapsed > 5*time.Second {
		t.Fatalf("opt-in ls-remote did not fail fast: %s (%v)", elapsed, err)
	}
	if _, statErr := os.Stat(helperMarker); !os.IsNotExist(statErr) {
		t.Fatalf("opt-in executed credential helper: %v", statErr)
	}
	if _, statErr := os.Stat(askpassMarker); !os.IsNotExist(statErr) {
		t.Fatalf("opt-in executed askpass: %v", statErr)
	}

	t.Setenv("VMAKE_GIT_NONINTERACTIVE", "0")
	if _, err := Run([]string{"ls-remote", url}, iexec.RunOptions{Quiet: true, Timeout: 10 * time.Second}); err == nil {
		// Existing behavior is not asserted to fail the same way; the helper marker proves it ran.
		t.Log("default ls-remote unexpectedly succeeded")
	}
	if _, statErr := os.Stat(helperMarker); statErr != nil {
		t.Fatalf("default behavior stopped executing credential helper: %v", statErr)
	}
}
