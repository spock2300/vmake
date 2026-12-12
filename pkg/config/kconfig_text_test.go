package config

import (
	"encoding/json"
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
