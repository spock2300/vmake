package config

import "testing"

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
