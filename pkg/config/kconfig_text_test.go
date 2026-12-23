package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestKConfigClearedEntriesRoundTrip(t *testing.T) {
	base := newConfigFile()
	base.HasUnitsField = true
	base.Units = map[string]*UnitConfig{"app": {ClearedFields: map[string]bool{"entries": true}}}
	s := NewSession(SessionInput{MultiUnit: true, BaseLeaf: base, Scopes: []WorkbenchScope{{Name: "app"}}})
	s.Active().SetKConfigText("linux", "CONFIG_NEW=y")
	out, err := s.Commit(nil)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(out)
	if err != nil || !strings.Contains(string(data), "CONFIG_NEW=y") {
		t.Fatalf("lost Kconfig %s: %v", data, err)
	}
}

func TestKConfigWritePreservesMaskedSiblings(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "configs"), 0o755); err != nil {
		t.Fatal(err)
	}
	parentJSON := `{"version":"1","units":{"app":{"root":"//","entries":{"linux":{"selected_preset":"base","options":{"enabled":true}},"sibling":{"kconfig":"hidden"}}}}}`
	if err := os.WriteFile(filepath.Join(dir, "configs", "parent.json"), []byte(parentJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	base := newConfigFile()
	base.Extends = "parent"
	base.HasUnitsField = true
	base.Units = map[string]*UnitConfig{"app": {ClearedFields: map[string]bool{"entries": true}}}
	r, err := ResolveProjectConfig(dir, filepath.Join(dir, "configs", "leaf.json"), base)
	if err != nil {
		t.Fatal(err)
	}
	u := r.UnitMap["app"]
	s := NewSession(SessionInput{MultiUnit: true, Resolved: r, BaseLeaf: base, Scopes: []WorkbenchScope{{Name: "app", LeafConfig: u.Leaf, Inherited: u.Inherited}}})
	s.Active().Clear("linux", "extra")
	if s.Active().IsModified("linux", "extra") || s.HasChanges() {
		t.Error("clearing absent option marked it modified")
	}
	s.Active().Set("aaa", "added", true)
	s.Active().Set("linux", "added", true)
	s.Active().SetKConfigText("linux", "new")
	if s.Active().IsModified("linux", "extra") {
		t.Error("unrelated option marked modified")
	}
	if s.TotalModifiedCount() != 3 {
		t.Fatal(s.Changes())
	}
	draft := s.Active().MergedDraftConfig()
	if draft.Entries["sibling"] != nil || len(draft.Entries["linux"].Options) != 1 {
		t.Errorf("preview leaked masked entries: %+v", draft.Entries["linux"])
	}
	if _, err := s.Commit(nil); err != nil {
		t.Fatal(err)
	}
	after := s.Resolved().UnitMap["app"].Config.Entries
	if after["sibling"] != nil || after["linux"].SelectedPreset != "" || len(after["linux"].Options) != 1 || after["linux"].Options["added"] != true || after["linux"].KConfig != "new" {
		t.Fatalf("mask leaked: %+v %+v", after["linux"], after["sibling"])
	}
}

func TestToolchainEditPreservesGlobalOptionsMask(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "configs"), 0o755); err != nil {
		t.Fatal(err)
	}
	parentJSON := `{"version":"1","units":{"app":{"root":"//","global":{"toolchain":"host"}}}}`
	if err := os.WriteFile(filepath.Join(dir, "configs", "parent.json"), []byte(parentJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	base := newConfigFile()
	base.Extends = "parent"
	base.HasUnitsField = true
	base.Units = map[string]*UnitConfig{"app": {Global: &GlobalConfig{ClearedFields: map[string]bool{"options": true}}}}
	r, err := ResolveProjectConfig(dir, filepath.Join(dir, "configs", "leaf.json"), base)
	if err != nil {
		t.Fatal(err)
	}
	u := r.UnitMap["app"]
	s := NewSession(SessionInput{MultiUnit: true, Resolved: r, BaseLeaf: base, Scopes: []WorkbenchScope{{Name: "app", LeafConfig: u.Leaf, Inherited: u.Inherited}}})
	s.Active().Set("", "toolchain", "arm")
	out, err := s.Commit(nil)
	if err != nil {
		t.Fatal(err)
	}
	g := out.Units["app"].Global
	if g.Toolchain != "arm" || !g.ClearedFields["options"] {
		t.Fatalf("toolchain-only edit removed options mask: %+v", g)
	}
}

func TestMaskedGlobalSiblingSurvivesFirstEdit(t *testing.T) {
	for _, whole := range []bool{false, true} {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, "configs"), 0o755); err != nil {
			t.Fatal(err)
		}
		parentJSON := `{"version":"1","units":{"app":{"root":"//","global":{"toolchain":"hidden","options":{"assertions":"off"}}}}}`
		if err := os.WriteFile(filepath.Join(dir, "configs", "parent.json"), []byte(parentJSON), 0o644); err != nil {
			t.Fatal(err)
		}
		base := newConfigFile()
		base.Extends = "parent"
		base.HasUnitsField = true
		app := &UnitConfig{}
		base.Units = map[string]*UnitConfig{"app": app}
		if whole {
			app.ClearedFields = map[string]bool{"global": true}
		} else {
			app.Global = &GlobalConfig{ClearedFields: map[string]bool{"options": true}}
		}
		r, err := ResolveProjectConfig(dir, filepath.Join(dir, "configs", "leaf.json"), base)
		if err != nil {
			t.Fatal(err)
		}
		u := r.UnitMap["app"]
		s := NewSession(SessionInput{MultiUnit: true, Resolved: r, BaseLeaf: base, Scopes: []WorkbenchScope{{Name: "app", LeafConfig: u.Leaf, Inherited: u.Inherited}}})
		s.Active().Set("", "debug_info", true)
		if s.TotalModifiedCount() != 1 || s.Active().IsModified("", "assertions") {
			t.Fatal(s.Changes())
		}
		if _, err := s.Commit(nil); err != nil {
			t.Fatal(err)
		}
		g := s.Resolved().UnitMap["app"].Config.Global
		if g.Options["assertions"] != nil || g.Options["debug_info"] != true || (g.Toolchain == "hidden") == whole {
			t.Errorf("whole=%v global=%+v", whole, g)
		}
	}
}

func TestClearedPresetDoesNotForceInheritedChoice(t *testing.T) {
	u := testSingleSession(singleSessionInput{BaseLeaf: newConfigFile()}).Active()
	u.initialPresets["linux"] = "default"
	u.inheritedCfg.Entries["linux"] = &EntryConfig{SelectedPreset: "inherited"}
	u.origLeaf.Entries["linux"] = &EntryConfig{ClearedFields: map[string]bool{"selected_preset": true}}
	if u.KConfigInput("linux").ForcePreset {
		t.Fatal("cleared inherited preset forced generation")
	}
}

func TestSessionCommitAppliesKConfigText(t *testing.T) {
	base := newConfigFile()
	s := testSingleSession(singleSessionInput{BaseLeaf: base})
	s.Active().SetKConfigText("linux", "CONFIG_NET=y\n")
	cfg, err := s.Commit(nil)
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}
	entry := GetEntry(cfg, "linux")
	if entry.KConfig != "CONFIG_NET=y\n" {
		t.Fatalf("kconfig = %q", entry.KConfig)
	}
}

func TestSessionCommitKConfigTextWinsOverPresetChange(t *testing.T) {
	base := newConfigFile()
	SetEntry(base, "linux", &EntryConfig{KConfig: "OLD=y\n", SelectedPreset: "old"})
	s := testSingleSession(singleSessionInput{BaseLeaf: base})
	u := s.Active()
	u.SelectPreset("linux", "new")
	u.SetKConfigText("linux", "CONFIG_NEW=y\n")
	cfg, err := s.Commit(nil)
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}
	entry := GetEntry(cfg, "linux")
	if entry.KConfig != "CONFIG_NEW=y\n" {
		t.Fatalf("kconfig = %q, want rendered text", entry.KConfig)
	}
	if entry.SelectedPreset != "new" {
		t.Fatalf("selected preset = %q, want new", entry.SelectedPreset)
	}
}
