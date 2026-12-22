//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUpdateGitListUsesNonInteractiveContract(t *testing.T) {
	root := canonicalTempDir(t)
	bin := filepath.Join(root, "bin")
	if err := os.MkdirAll(bin, 0755); err != nil {
		t.Fatal(err)
	}
	argsLog := filepath.Join(root, "args.log")
	envLog := filepath.Join(root, "env.log")
	script := `#!/bin/sh
printf '%s\n' "$@" > "$ARGS_LOG"
env > "$ENV_LOG"
printf 'aaa\trefs/tags/v1.0.0\nbbb\trefs/tags/v1.1.0\n'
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
	t.Setenv("GIT_ASKPASS", "/bad/askpass")
	t.Setenv("SSH_ASKPASS", "/bad/ssh-askpass")
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "credential.helper")
	t.Setenv("GIT_CONFIG_VALUE_0", "/bad/helper")
	t.Setenv("GIT_CONFIG_GLOBAL", "/kept/global")

	versions, err := listAvailableVersions()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(versions, " ") != "v1.0.0 v1.1.0" {
		t.Fatalf("versions = %v", versions)
	}
	args, err := os.ReadFile(argsLog)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"credential.helper=", "core.askPass=", "credential.interactive=false", "ls-remote", "--tags"} {
		if !strings.Contains(string(args), want) {
			t.Fatalf("update git args missing %q:\n%s", want, args)
		}
	}
	env, err := os.ReadFile(envLog)
	if err != nil {
		t.Fatal(err)
	}
	text := string(env)
	for _, want := range []string{"GIT_TERMINAL_PROMPT=0", "SSH_ASKPASS_REQUIRE=never", "GIT_CONFIG_GLOBAL=/kept/global"} {
		if !strings.Contains(text, want) {
			t.Fatalf("update git env missing %q:\n%s", want, text)
		}
	}
	for _, unwanted := range []string{"GIT_ASKPASS=", "SSH_ASKPASS=", "GIT_CONFIG_COUNT=", "GIT_CONFIG_KEY_0=", "GIT_CONFIG_VALUE_0="} {
		if strings.Contains(text, unwanted) {
			t.Fatalf("update git env retained %q:\n%s", unwanted, text)
		}
	}
}
