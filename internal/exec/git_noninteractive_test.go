//go:build !windows

package exec

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

var nonInteractiveEnvKeys = []string{
	"GIT_TERMINAL_PROMPT",
	"SSH_ASKPASS_REQUIRE",
	"GIT_ASKPASS",
	"SSH_ASKPASS",
	"GIT_CONFIG_COUNT",
	"GIT_CONFIG_KEY_0",
	"GIT_CONFIG_VALUE_0",
}

func writeNonInteractiveFakeGit(t *testing.T) (string, string, string) {
	t.Helper()
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	if err := os.MkdirAll(bin, 0755); err != nil {
		t.Fatal(err)
	}
	argsLog := filepath.Join(root, "args.log")
	envLog := filepath.Join(root, "env.log")
	script := `#!/bin/sh
printf '%s\n' "$@" > "$ARGS_LOG"
: > "$ENV_LOG"
for key in GIT_TERMINAL_PROMPT SSH_ASKPASS_REQUIRE GIT_ASKPASS SSH_ASKPASS GIT_CONFIG_COUNT GIT_CONFIG_KEY_0 GIT_CONFIG_VALUE_0; do
	eval "is_set=\${$key+x}"
	if [ -n "$is_set" ]; then
		eval "value=\${$key}"
		printf '%s=%s\n' "$key" "$value" >> "$ENV_LOG"
	fi
done
exit 0
`
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ARGS_LOG", argsLog)
	t.Setenv("ENV_LOG", envLog)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("VMAKE_GIT_NONINTERACTIVE", "1")
	t.Setenv("GIT_TERMINAL_PROMPT", "1")
	t.Setenv("SSH_ASKPASS_REQUIRE", "force")
	t.Setenv("GIT_ASKPASS", "/bad/askpass")
	t.Setenv("SSH_ASKPASS", "/bad/ssh-askpass")
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "credential.helper")
	t.Setenv("GIT_CONFIG_VALUE_0", "/bad/helper")
	return argsLog, envLog, bin
}

func readRecordedNonInteractiveEnv(t *testing.T, envLog string) map[string]string {
	t.Helper()
	data, err := os.ReadFile(envLog)
	if err != nil {
		t.Fatal(err)
	}
	recorded := make(map[string]string)
	for _, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
		if line == "" {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			t.Fatalf("malformed recorded env line %q", line)
		}
		recorded[key] = value
	}
	return recorded
}

func assertNonInteractiveGitOutput(t *testing.T, argsLog, envLog string) {
	t.Helper()
	args, err := os.ReadFile(argsLog)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"-c", "credential.helper=", "core.askPass=", "credential.interactive=false", "ls-remote", "url"} {
		if !strings.Contains(string(args), want) {
			t.Fatalf("args missing %q:\n%s", want, args)
		}
	}
	if strings.Contains(string(args), "credential.interactive=never") {
		t.Fatalf("args used credential.interactive=never:\n%s", args)
	}
	env := readRecordedNonInteractiveEnv(t, envLog)
	for key, want := range map[string]string{
		"GIT_TERMINAL_PROMPT": "0",
		"SSH_ASKPASS_REQUIRE": "never",
	} {
		got, present := env[key]
		if !present || got != want {
			t.Fatalf("recorded env key %s = %q (present=%v), want %q; recorded keys: %v", key, got, present, want, slices.Sorted(maps.Keys(env)))
		}
	}
	for _, key := range []string{"GIT_ASKPASS", "SSH_ASKPASS", "GIT_CONFIG_COUNT", "GIT_CONFIG_KEY_0", "GIT_CONFIG_VALUE_0"} {
		if _, present := env[key]; present {
			t.Fatalf("recorded env retained key %q; recorded keys: %v", key, slices.Sorted(maps.Keys(env)))
		}
	}
	for key := range env {
		if !slices.Contains(nonInteractiveEnvKeys, key) {
			t.Fatalf("recorded env included unexpected key %q", key)
		}
	}
}

func TestRunWithOptionsInjectsNonInteractiveGitArgsAndEnvCentrally(t *testing.T) {
	argsLog, envLog, _ := writeNonInteractiveFakeGit(t)
	if _, err := RunWithOptions("git", []string{"ls-remote", "url"}, RunOptions{Quiet: true}); err != nil {
		t.Fatal(err)
	}
	assertNonInteractiveGitOutput(t, argsLog, envLog)
}

func TestCommandContextInjectsNonInteractiveGitArgsAndEnv(t *testing.T) {
	argsLog, envLog, _ := writeNonInteractiveFakeGit(t)
	cmd := CommandContext(context.Background(), "git", "ls-remote", "url")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	assertNonInteractiveGitOutput(t, argsLog, envLog)
}
