package config

import "testing"

func TestCommitSnapshotAppliesKConfigText(t *testing.T) {
	base := newConfigFile()
	cfg, err := CommitSnapshot(base, CommitSnapshotInput{
		KConfigText: map[string]string{"linux": "CONFIG_NET=y\n"},
	}, nil)
	if err != nil {
		t.Fatalf("CommitSnapshot: %v", err)
	}
	entry := GetEntry(cfg, "linux")
	if entry.KConfig != "CONFIG_NET=y\n" {
		t.Fatalf("kconfig = %q", entry.KConfig)
	}
}

func TestCommitSnapshotKConfigTextWinsOverPresetChange(t *testing.T) {
	base := newConfigFile()
	SetEntry(base, "linux", &EntryConfig{KConfig: "OLD=y\n", SelectedPreset: "old"})
	cfg, err := CommitSnapshot(base, CommitSnapshotInput{
		PresetValues: map[string]string{"linux": "new"},
		KConfigText:  map[string]string{"linux": "CONFIG_NEW=y\n"},
	}, nil)
	if err != nil {
		t.Fatalf("CommitSnapshot: %v", err)
	}
	entry := GetEntry(cfg, "linux")
	if entry.KConfig != "CONFIG_NEW=y\n" {
		t.Fatalf("kconfig = %q, want rendered text", entry.KConfig)
	}
	if entry.SelectedPreset != "new" {
		t.Fatalf("selected preset = %q, want new", entry.SelectedPreset)
	}
}
