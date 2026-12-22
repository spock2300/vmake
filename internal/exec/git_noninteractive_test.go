//go:build !windows

package exec

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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
env > "$ENV_LOG"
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
	env, err := os.ReadFile(envLog)
	if err != nil {
		t.Fatal(err)
	}
	text := string(env)
	for _, want := range []string{"GIT_TERMINAL_PROMPT=0", "SSH_ASKPASS_REQUIRE=never"} {
		if !strings.Contains(text, want) {
			t.Fatalf("env missing %q:\n%s", want, text)
		}
	}
	for _, unwanted := range []string{"GIT_ASKPASS=", "SSH_ASKPASS=", "GIT_CONFIG_COUNT=", "GIT_CONFIG_KEY_0=", "GIT_CONFIG_VALUE_0="} {
		if strings.Contains(text, unwanted) {
			t.Fatalf("env retained %q:\n%s", unwanted, text)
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
