package kconfig

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func writeKConfigFile(t *testing.T, dir, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "Kconfig"), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestShellDisabledByDefault(t *testing.T) {
	dir := t.TempDir()
	writeKConfigFile(t, dir, "$(shell,touch executed; echo hi)\n")
	_, err := Load(Inputs{Repo: dir, AllowShell: false})
	if err == nil {
		t.Fatal("Load succeeded with $(shell,...) disabled")
	}
	for _, want := range []string{"disabled by default", "SetAllowShell", "$(shell,", "Kconfig:1"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %v, want %q", err, want)
		}
	}
	if _, statErr := os.Stat(filepath.Join(dir, "executed")); !os.IsNotExist(statErr) {
		t.Fatal("disabled $(shell,...) executed its command")
	}
}

func TestShellFailureReportsExitAndStderrWithoutCaching(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX sh fixture")
	}
	dir := t.TempDir()
	writeKConfigFile(t, dir, "$(shell,echo boom >&2; exit 7)\n")
	_, err := Load(Inputs{Repo: dir, AllowShell: true, ShellTimeout: time.Second})
	if err == nil {
		t.Fatal("Load succeeded for a nonzero shell command")
	}
	for _, want := range []string{"exit status 7", "boom", "echo boom"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %v, want %q", err, want)
		}
	}

	m := &Model{
		in:         Inputs{Repo: dir, AllowShell: true, ShellTimeout: time.Second},
		shellCache: map[string]string{},
	}
	flag := filepath.Join(dir, "flag")
	command := fmt.Sprintf("if [ -f %q ]; then printf ok; else echo nope >&2; exit 7; fi", filepath.ToSlash(flag))
	pos := sourcePos{file: filepath.Join(dir, "Kconfig"), line: 1}
	if _, err := m.shell([]string{command}, pos); err == nil || !strings.Contains(err.Error(), "exit status 7") || !strings.Contains(err.Error(), "nope") {
		t.Fatalf("failed shell error = %v", err)
	}
	if _, ok := m.shellCache[command]; ok {
		t.Fatal("failed shell command was cached")
	}
	if err := os.WriteFile(flag, []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := m.shell([]string{command}, pos)
	if err != nil || out != "ok" {
		t.Fatalf("retry shell = %q, %v", out, err)
	}
	if m.shellCache[command] != "ok" {
		t.Fatalf("successful shell result not cached: %v", m.shellCache)
	}
	if err := os.Remove(flag); err != nil {
		t.Fatal(err)
	}
	if out, err := m.shell([]string{command}, pos); err != nil || out != "ok" {
		t.Fatalf("cached shell = %q, %v", out, err)
	}
}

func TestShellTimeout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX sh fixture")
	}
	dir := t.TempDir()
	writeKConfigFile(t, dir, "$(shell,sleep 5)\n")
	start := time.Now()
	_, err := Load(Inputs{Repo: dir, AllowShell: true, ShellTimeout: 100 * time.Millisecond})
	elapsed := time.Since(start)
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "timeout") {
		t.Fatalf("timeout error = %v", err)
	}
	if !strings.Contains(err.Error(), "100ms") {
		t.Errorf("timeout error does not report the duration: %v", err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("timed out shell returned after %s", elapsed)
	}
}

func TestShellMissingShReturnsActionableError(t *testing.T) {
	dir := t.TempDir()
	writeKConfigFile(t, dir, "$(shell,echo hi)\n")
	t.Setenv("PATH", "")
	_, err := Load(Inputs{Repo: dir, AllowShell: true, ShellTimeout: time.Second})
	if err == nil {
		t.Fatal("Load succeeded without sh on PATH")
	}
	msg := strings.ToLower(err.Error())
	if !strings.Contains(msg, "posix") || !strings.Contains(msg, "sh") || !strings.Contains(msg, "path") {
		t.Fatalf("missing sh error = %v", err)
	}
}

func TestShellEnvironmentIsMinimalAndExplicit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX sh fixture")
	}
	t.Setenv("VMAKE_KCONFIG_SECRET", "leak")
	dir := t.TempDir()
	writeKConfigFile(t, dir, `config SECRET
	string "secret"
	default '$(shell,printf "%s" "$VMAKE_KCONFIG_SECRET")'

config FOO
	string "foo"
	default '$(shell,printf "%s" "$FOO")'

config VAR
	string "var"
	default "$(VAR)"

config DIRECT
	string "direct"
	default "$(VMAKE_KCONFIG_SECRET)"
`)
	m, err := Load(Inputs{
		Repo:       dir,
		Env:        map[string]string{"FOO": "bar", "VAR": "explicit"},
		AllowShell: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	got := m.Resolved()
	for name, want := range map[string]string{
		"SECRET": "",
		"FOO":    "bar",
		"VAR":    "explicit",
		"DIRECT": "leak",
	} {
		if got[name] != want {
			t.Errorf("%s = %q, want %q", name, got[name], want)
		}
	}
}

func TestShellSuccessNormalizesAndCaches(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX sh fixture")
	}
	dir := t.TempDir()
	writeKConfigFile(t, dir, `COUNT := $(shell,printf x >> ran; printf 'a\r\nb\n\n')
X := $(COUNT)
Y := $(shell,printf x >> ran; printf 'a\r\nb\n\n')
config S
	string "s"
	default "$(X)"
`)
	m, err := Load(Inputs{Repo: dir, AllowShell: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Resolved()["S"]; got != "a b" {
		t.Fatalf("normalized shell output = %q, want %q", got, "a b")
	}
	data, err := os.ReadFile(filepath.Join(dir, "ran"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "x" {
		t.Fatalf("identical successful shell command ran %q times, want once", data)
	}
}
