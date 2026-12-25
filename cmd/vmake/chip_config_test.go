package main

import (
	"path/filepath"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/tui"
)

func chipSaveProject(t *testing.T, base *config.ConfigFile) *RuntimeContext {
	t.Helper()
	root := t.TempDir()
	if err := config.Save(filepath.Join(root, "configs", "default.json"), base); err != nil {
		t.Fatal(err)
	}
	r, path, err := config.LoadResolvedProjectWithOverride(root, "")
	if err != nil {
		t.Fatal(err)
	}
	return &RuntimeContext{WorkDir: root, Config: r.Units[0].Config, ConfigPath: path, ResolvedConfig: r}
}

func TestSaveConfigResultClearsDerivedChipGlobals(t *testing.T) {
	base := &config.ConfigFile{
		Version: config.ConfigVersion,
		Global: &config.GlobalConfig{
			Toolchain: "old-toolchain",
			Options: map[string]any{
				api.TargetOSOptionName:     "old-os",
				api.TargetTripleOptionName: "old-triple",
				api.ChipOptionName:         "old-chip",
			},
		},
	}
	ctx := chipSaveProject(t, base)
	path := ctx.ConfigPath
	sess := config.NewSession(config.SessionSpec{
		Resolved: ctx.ResolvedConfig,
		Catalog: &config.Catalog{
			ChipProfiles: map[string]api.ChipProfile{
				"chip-b": {Name: "chip-b", PreferredToolchain: "chip-toolchain", TargetOS: "none", TargetTriple: "chip-triple"},
			},
		},
	})
	u := sess.Active()
	u.Set("", api.OptimizationOptionName, "2")
	u.Set("", api.ChipOptionName, "chip-b")
	u.Revert("", api.ToolchainOptionName)
	u.Revert("", api.TargetOSOptionName)
	u.Revert("", api.TargetTripleOptionName)

	result := &tui.ConfigResult{Saved: true, Session: sess}
	if err := saveConfigResult(ctx, result); err != nil {
		t.Fatal(err)
	}
	saved, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Global.Toolchain != "" {
		t.Errorf("derived toolchain was pinned: %q", saved.Global.Toolchain)
	}
	if _, ok := saved.Global.Options[api.TargetOSOptionName]; ok {
		t.Error("derived target_os was pinned")
	}
	if _, ok := saved.Global.Options[api.TargetTripleOptionName]; ok {
		t.Error("derived target_triple was pinned")
	}
	if got := saved.Global.Options[api.ChipOptionName]; got != "chip-b" {
		t.Errorf("chip = %v, want chip-b", got)
	}
}

func TestSaveConfigResultKeepsExplicitChipTargets(t *testing.T) {
	ctx := chipSaveProject(t, &config.ConfigFile{Version: config.ConfigVersion})
	path := ctx.ConfigPath
	sess := config.NewSession(config.SessionSpec{Resolved: ctx.ResolvedConfig})
	u := sess.Active()
	u.Set("", api.ChipOptionName, "chip-a")
	u.Set("", api.TargetOSOptionName, "none")
	u.Set("", api.TargetTripleOptionName, "riscv32-unknown-elf")

	result := &tui.ConfigResult{Saved: true, Session: sess}
	if err := saveConfigResult(ctx, result); err != nil {
		t.Fatal(err)
	}
	saved, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := saved.Global.Options[api.TargetOSOptionName]; got != "none" {
		t.Errorf("explicit target_os = %v", got)
	}
	if got := saved.Global.Options[api.TargetTripleOptionName]; got != "riscv32-unknown-elf" {
		t.Errorf("explicit target_triple = %v", got)
	}
}

func TestSaveConfigResultWritesExplicitToolchain(t *testing.T) {
	ctx := chipSaveProject(t, &config.ConfigFile{Version: config.ConfigVersion})
	path := ctx.ConfigPath
	sess := config.NewSession(config.SessionSpec{Resolved: ctx.ResolvedConfig})
	u := sess.Active()
	u.Set("", api.ToolchainOptionName, "explicit-toolchain")
	u.Set("", api.ChipOptionName, "chip-a")

	result := &tui.ConfigResult{Saved: true, Session: sess}
	if err := saveConfigResult(ctx, result); err != nil {
		t.Fatal(err)
	}
	saved, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Global.Toolchain != "explicit-toolchain" {
		t.Errorf("explicit toolchain = %q", saved.Global.Toolchain)
	}
}
