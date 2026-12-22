//go:build !windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestDepsSyncAppliesNonInteractiveGitContract(t *testing.T) {
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not on PATH")
	}
	root := canonicalTempDir(t)
	upstream := filepath.Join(root, "upstreams", "libfoo")
	createDepsTestGitRepo(t, upstream, map[string]string{
		"build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {}
`,
	}, "v1.0.0")
	bin := filepath.Join(root, "bin")
	if err := os.MkdirAll(bin, 0755); err != nil {
		t.Fatal(err)
	}
	argsLog := filepath.Join(root, "git-args.log")
	envLog := filepath.Join(root, "git-env.log")
	globalConfig := filepath.Join(root, "gitconfig")
	if err := os.WriteFile(globalConfig, nil, 0644); err != nil {
		t.Fatal(err)
	}
	wrapper := `#!/bin/sh
{
  printf 'CALL\n'
  for arg in "$@"; do printf '%s\n' "$arg"; done
  printf 'END\n'
} >> "$GIT_NI_ARGS_LOG"
{
  env | grep -E '^(GIT_|SSH_)' | sort | tr '\n' ';'
  printf '\n'
} >> "$GIT_NI_ENV_LOG"
exec "$GIT_NI_REAL" "$@"
`
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(wrapper), 0755); err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(root, "project")
	writeExtensionFile(t, filepath.Join(project, "vmake.json"), `{
  "roots": ["//"],
  "modules": {"testnative/libfoo": ">=1.0.0"}
}`)
	writeExtensionFile(t, filepath.Join(project, "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) { p.AddRequires("testnative/libfoo") }
`)
	state := filepath.Join(root, "state")
	cache := filepath.Join(root, "cache")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GIT_NI_ARGS_LOG", argsLog)
	t.Setenv("GIT_NI_ENV_LOG", envLog)
	t.Setenv("GIT_NI_REAL", realGit)
	t.Setenv("VMAKE_GIT_NONINTERACTIVE", "1")
	t.Setenv("GIT_TERMINAL_PROMPT", "1")
	t.Setenv("SSH_ASKPASS_REQUIRE", "force")
	t.Setenv("GIT_ASKPASS", "/bad/askpass")
	t.Setenv("SSH_ASKPASS", "/bad/ssh-askpass")
	t.Setenv("GIT_CONFIG_KEY_0", "credential.helper")
	t.Setenv("GIT_CONFIG_VALUE_0", "/bad/helper")
	t.Setenv("GIT_CONFIG_GLOBAL", globalConfig)
	env := []string{
		"VMAKE_CACHE=" + cache,
		"VMAKE_TRUST_ALL=1",
	}
	if _, stderr, code := runSubprocess(t, project, state, env, "repo", "add", "--native", "testnative", filepath.ToSlash(filepath.Join(root, "upstreams"))+"/{name}"); code != 0 {
		t.Fatalf("repo add exit=%d stderr=%q", code, stderr)
	}
	_ = os.Remove(argsLog)
	_ = os.Remove(envLog)
	stdout, stderr, code := runSubprocess(t, project, state, env, "deps", "sync")
	if code != 0 {
		t.Fatalf("deps sync exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	argsData, err := os.ReadFile(argsLog)
	if err != nil {
		t.Fatal(err)
	}
	var calls [][]string
	var current []string
	inCall := false
	for _, line := range strings.Split(strings.TrimRight(string(argsData), "\n"), "\n") {
		switch line {
		case "CALL":
			inCall = true
			current = nil
		case "END":
			inCall = false
			calls = append(calls, current)
		default:
			if inCall {
				current = append(current, line)
			}
		}
	}
	if len(calls) == 0 {
		t.Fatal("deps sync launched no git subprocess")
	}
	sawRemote := false
	sawTransfer := false
	for _, call := range calls {
		joined := strings.Join(call, " ")
		for _, want := range []string{"credential.helper=", "core.askPass=", "credential.interactive=false"} {
			if !strings.Contains(joined, want) {
				t.Fatalf("git call missing %q: %v", want, call)
			}
		}
		if strings.Contains(joined, "credential.interactive=never") {
			t.Fatalf("git call used credential.interactive=never: %v", call)
		}
		if strings.Contains(joined, "ls-remote") {
			sawRemote = true
		}
		if strings.Contains(joined, "fetch") || strings.Contains(joined, "clone") {
			sawTransfer = true
		}
	}
	if !sawRemote || !sawTransfer {
		t.Fatalf("deps sync git calls missing remote/transfer coverage: %v", calls)
	}
	envData, err := os.ReadFile(envLog)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(envData)), "\n")
	if len(lines) != len(calls) {
		t.Fatalf("env log lines = %d, git calls = %d\n%s", len(lines), len(calls), envData)
	}
	for i, line := range lines {
		for _, want := range []string{"GIT_TERMINAL_PROMPT=0", "SSH_ASKPASS_REQUIRE=never"} {
			if !strings.Contains(line, want) {
				t.Fatalf("git call %d env missing %q: %s", i, want, line)
			}
		}
		for _, unwanted := range []string{"GIT_ASKPASS=", "SSH_ASKPASS=", "GIT_CONFIG_COUNT=", "GIT_CONFIG_KEY_0=", "GIT_CONFIG_VALUE_0="} {
			if strings.Contains(line, unwanted) {
				t.Fatalf("git call %d env retained %q: %s", i, unwanted, line)
			}
		}
		if !strings.Contains(line, "GIT_CONFIG_GLOBAL=") {
			t.Fatalf("git call %d env lost GIT_CONFIG_GLOBAL: %s", i, line)
		}
	}
}
