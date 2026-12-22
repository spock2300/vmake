//go:build !windows

package toolchain

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMaterializeToolchainAssetNonInteractiveContract(t *testing.T) {
	root := t.TempDir()
	repoDir := filepath.Join(root, "repo")
	archivePath := filepath.Join(repoDir, "assets", "toolchains", "a.zip")
	if err := os.MkdirAll(filepath.Dir(archivePath), 0755); err != nil {
		t.Fatal(err)
	}
	pointer := "version https://git-lfs.github.com/spec/v1\noid sha256:abc\nsize 3\n"
	if err := os.WriteFile(archivePath, []byte(pointer), 0644); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(root, "bin")
	if err := os.MkdirAll(bin, 0755); err != nil {
		t.Fatal(err)
	}
	argsLog := filepath.Join(root, "args.log")
	envLog := filepath.Join(root, "env.log")
	script := fmt.Sprintf(`#!/bin/sh
printf '%%s\n' "$@" > "$ARGS_LOG"
env > "$ENV_LOG"
printf 'real-archive' > '%s'
exit 0
`, archivePath)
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

	if err := materializeToolchainAsset(repoDir, archivePath, "a.zip"); err != nil {
		t.Fatal(err)
	}
	args, err := os.ReadFile(argsLog)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"credential.helper=", "core.askPass=", "credential.interactive=false", "lfs", "pull", "--include", "assets/toolchains/a.zip"} {
		if !strings.Contains(string(args), want) {
			t.Fatalf("toolchain LFS args missing %q:\n%s", want, args)
		}
	}
	env, err := os.ReadFile(envLog)
	if err != nil {
		t.Fatal(err)
	}
	text := string(env)
	for _, want := range []string{"GIT_TERMINAL_PROMPT=0", "SSH_ASKPASS_REQUIRE=never"} {
		if !strings.Contains(text, want) {
			t.Fatalf("toolchain LFS env missing %q:\n%s", want, text)
		}
	}
	for _, unwanted := range []string{"GIT_ASKPASS=", "SSH_ASKPASS=", "GIT_CONFIG_COUNT=", "GIT_CONFIG_KEY_0=", "GIT_CONFIG_VALUE_0="} {
		if strings.Contains(text, unwanted) {
			t.Fatalf("toolchain LFS env retained %q:\n%s", unwanted, text)
		}
	}
}
