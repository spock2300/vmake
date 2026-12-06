package api

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEnsureConfigUsesDefaultConfigPath(t *testing.T) {
	ctx := NewBuildContext("fw", nil)
	BindBuildContextRuntime(ctx, BindRuntimeConfig{KConfigEntries: []*KConfigEntry{{}}})
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".config"), []byte("CONFIG_A=y\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if ctx.EnsureConfig(dir) {
		t.Fatal("existing .config should be reused")
	}
}

func TestEnsureConfigUsesCustomConfigPath(t *testing.T) {
	ctx := NewBuildContext("fw", nil)
	e := (&KConfigEntry{}).SetConfigPath("my.config")
	BindBuildContextRuntime(ctx, BindRuntimeConfig{KConfigEntries: []*KConfigEntry{e}})
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "my.config"), []byte("CONFIG_A=y\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if ctx.EnsureConfig(dir) {
		t.Fatal("existing custom config should be reused")
	}
}
