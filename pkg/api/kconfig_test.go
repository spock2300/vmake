package api

import (
	"strings"
	"testing"
	"time"
)

func TestEnsureConfigDelegatesToRuntimeCallback(t *testing.T) {
	ctx := NewBuildContext("fw", nil)
	if BindNewActionContext(ctx, "", "").EnsureConfig(t.TempDir()) {
		t.Fatal("nil callback should return false")
	}

	calledDir := ""
	testBindBuildRuntime(ctx, BindPhaseFacts{
		EnsureConfig: func(srcDir string, runMake func(dir string, extraEnv map[string]string, args ...string) error) (bool, error) {
			calledDir = srcDir
			return true, nil
		},
	})
	dir := t.TempDir()
	act := BindNewActionContext(ctx, dir, dir)
	if !act.EnsureConfig(dir) {
		t.Fatal("expected EnsureConfig to return true from callback")
	}
	if calledDir != dir {
		t.Fatalf("calledDir = %q, want %q", calledDir, dir)
	}
}

func TestKConfigEntryShellOptionsAndClone(t *testing.T) {
	entry := (&KConfigEntry{}).SetAllowShell(true).SetShellTimeout(2 * time.Second)
	spec := BindKConfigSpec(entry)
	if !spec.AllowShell {
		t.Error("AllowShell = false after SetAllowShell(true)")
	}
	if spec.ShellTimeout != 2*time.Second {
		t.Errorf("ShellTimeout = %s, want 2s", spec.ShellTimeout)
	}
	clone := BindCloneKConfigs([]*KConfigEntry{entry})[0]
	cloneSpec := BindKConfigSpec(clone)
	if !cloneSpec.AllowShell || cloneSpec.ShellTimeout != 2*time.Second {
		t.Errorf("clone lost shell options: allow=%v timeout=%s", cloneSpec.AllowShell, cloneSpec.ShellTimeout)
	}
	clone.SetAllowShell(false).SetShellTimeout(time.Second)
	spec = BindKConfigSpec(entry)
	if !spec.AllowShell || spec.ShellTimeout != 2*time.Second {
		t.Error("clone mutation changed the original entry")
	}
	defaults := &KConfigEntry{}
	defSpec := BindKConfigSpec(defaults)
	if defSpec.AllowShell {
		t.Error("AllowShell default = true, want false")
	}
	if defSpec.ShellTimeout != 30*time.Second {
		t.Errorf("ShellTimeout default = %s, want 30s", defSpec.ShellTimeout)
	}
	for _, timeout := range []time.Duration{0, -time.Second} {
		defaults.SetShellTimeout(timeout)
		if got := BindKConfigSpec(defaults).ShellTimeout; got != 30*time.Second {
			t.Errorf("ShellTimeout after SetShellTimeout(%s) = %s, want 30s", timeout, got)
		}
	}
}

func TestSetConfigPathAcceptsLocalRelativePaths(t *testing.T) {
	for raw, want := range map[string]string{
		"":                "",
		".config":         ".config",
		".other":          ".other",
		"custom.config":   "custom.config",
		"blocked/.config": "blocked/.config",
		"nested//./cfg":   "nested/cfg",
	} {
		entry := NewConfigContextWithPackage("strictpkg", NewPackage()).KConfig("cfg")
		entry.SetConfigPath(raw)
		if got := BindKConfigSpec(entry).ConfigPath; got != want {
			t.Errorf("SetConfigPath(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestSetConfigPathRejectsInvalidPaths(t *testing.T) {
	invalid := []string{
		"../outside", "../../outside", "a/../b", "/abs", "C:\\x", "C:/x", "C:x",
		"a\\b", "\\\\server\\share", "//server/share", "bad\x00name", "a\nb", "a\tb", ".", "..",
	}
	for _, raw := range invalid {
		t.Run(raw, func(t *testing.T) {
			entry := NewConfigContextWithPackage("strictpkg", NewPackage()).KConfig("cfg")
			entry.SetConfigPath(".config")
			expectBuildScriptError(t, func() { entry.SetConfigPath(raw) }, "SetConfigPath")
			if got := BindKConfigSpec(entry).ConfigPath; got != ".config" {
				t.Errorf("rejected path changed ConfigPath to %q", got)
			}
		})
	}
}

func TestSetConfigPathScriptErrorMentionsSrcDir(t *testing.T) {
	entry := NewConfigContextWithPackage("strictpkg", NewPackage()).KConfig("cfg")
	defer func() {
		r := recover()
		err, ok := r.(*BuildScriptError)
		if !ok {
			t.Fatalf("panic = %T %v, want *BuildScriptError", r, r)
		}
		if !strings.Contains(err.Error(), "SrcDir") {
			t.Errorf("error = %v, want SrcDir containment", err)
		}
	}()
	entry.SetConfigPath("../outside")
	t.Fatal("expected SetConfigPath panic")
}

func TestSetSrcDirStillAllowsParent(t *testing.T) {
	entry := (&KConfigEntry{}).SetSrcDir("..")
	if got := BindKConfigSpec(entry).SrcDir; got != ".." {
		t.Errorf("SrcDir = %q, want ..", got)
	}
}
