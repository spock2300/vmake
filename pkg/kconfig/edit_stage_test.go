package kconfig

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
)

func TestPlanRestoreAndMerge(t *testing.T) {
	dir := t.TempDir()
	entry := (&api.KConfigEntry{}).SetSrcDir(dir).SetKConfigPatches(map[string]string{"CONFIG_A=n": "CONFIG_A=y"})
	claim, err := NewClaim(ClaimOptions{
		Entry:     entry,
		Unit:      "app",
		Package:   "//app",
		SourceDir: dir,
		Intent:    Intent{Text: "CONFIG_A=n\n"},
	})
	if err != nil {
		t.Fatal(err)
	}
	plan := NewPlan()
	if err := plan.Add(claim); err != nil {
		t.Fatal(err)
	}
	cloned := plan.Clone()
	if err := cloned.Merge(plan); err != nil || cloned.Len() != 1 {
		t.Fatalf("merge = %v, len = %d", err, cloned.Len())
	}
	restoredCount := 0
	if err := plan.Restore(func(pkg string, size int) {
		if pkg != "//app" || size == 0 {
			t.Fatalf("restored %s (%d)", pkg, size)
		}
		restoredCount++
	}); err != nil {
		t.Fatal(err)
	}
	if restoredCount != 1 {
		t.Fatalf("restoredCount = %d, want 1", restoredCount)
	}
	if err := plan.Restore(func(string, int) { restoredCount++ }); err != nil || restoredCount != 1 {
		t.Fatalf("second restore rewrote identical file: count=%d err=%v", restoredCount, err)
	}
	data, err := os.ReadFile(filepath.Join(dir, ".config"))
	if err != nil || string(data) != "CONFIG_A=y\n" {
		t.Fatalf("restored file = %q, %v", data, err)
	}
}

func TestStageEditAndExternalEditor(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture")
	}
	root := t.TempDir()
	dir := filepath.Join(root, "pkg")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "custom.config")
	if err := os.WriteFile(path, []byte("ORIG=y\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	makeBin := filepath.Join(t.TempDir(), "fake-make")
	if err := os.WriteFile(makeBin, []byte("#!/bin/sh\nprintf 'PRESET=y\\n' > \"$KCONFIG_CONFIG\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	resolve := func() (string, error) { return makeBin, nil }

	entry := (&api.KConfigEntry{}).SetSrcDir(dir).SetConfigPath("custom.config").AddPreset("board_defconfig")
	text, err := GenerateProtectedPreset(root, entry, dir, StageInput{Preset: "board_defconfig", ForcePreset: true}, resolve)
	if err != nil || text != "PRESET=y\n" {
		t.Fatalf("GenerateProtectedPreset = %q, %v", text, err)
	}
	if disk, err := os.ReadFile(path); err != nil || string(disk) != "ORIG=y\n" {
		t.Fatalf("disk changed after protected preset: %q, %v", disk, err)
	}

	cmd, err := MenuconfigCommand(&api.KConfigEntry{}, dir, resolve)
	if err != nil || !slices.Equal(cmd.Args, []string{makeBin, "menuconfig"}) {
		t.Fatalf("default MenuconfigCommand = %v, %v", cmd, err)
	}

	editEntry := (&api.KConfigEntry{}).SetSrcDir(dir).SetConfigPath("custom.config").SetMenuconfigCmd("sh", "-c", `
read line
printf '%s' "$line"
printf 'EDITED=y\n' > "$KCONFIG_CONFIG"
`)
	ed, err := NewExternalEditor(root, editEntry, dir, StageInput{Text: "DRAFT=y\n"}, resolve)
	if err != nil {
		t.Fatal(err)
	}
	var out, errBuf bytes.Buffer
	ed.SetStdin(strings.NewReader("ok\n"))
	ed.SetStdout(&out)
	ed.SetStderr(&errBuf)
	if err := ed.Run(); err != nil || out.String() != "ok" || ed.Text() != "EDITED=y\n" {
		t.Fatalf("ExternalEditor.Run = %v, out=%q, text=%q", err, out.String(), ed.Text())
	}
	if disk, err := os.ReadFile(path); err != nil || string(disk) != "ORIG=y\n" {
		t.Fatalf("disk not restored after ExternalEditor: %q, %v", disk, err)
	}
}
