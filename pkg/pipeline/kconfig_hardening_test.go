package pipeline

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unsafe"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
)

func setRawKConfigPath(t *testing.T, entry *api.KConfigEntry, path string) {
	t.Helper()
	field := reflect.ValueOf(entry).Elem().FieldByName("configPath")
	reflect.NewAt(field.Type(), unsafe.Pointer(field.UnsafeAddr())).Elem().SetString(path)
}

func TestRestoreKConfigFilesRejectsBypassedConfigPath(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(root, "outside.config")
	if err := os.WriteFile(outside, []byte("KEEP"), 0o600); err != nil {
		t.Fatal(err)
	}
	entry := (&api.KConfigEntry{}).SetSrcDir(src)
	setRawKConfigPath(t, entry, "../outside.config")
	ctx, pkgDirs, needed := setupKConfigTest(t, src)
	ctx.facts().kconfigs["p"] = []*api.KConfigEntry{entry}
	config.SetEntry(ctx.Config, "p", &config.EntryConfig{KConfig: "CONFIG_NEW=y\n"})
	err := restoreKConfigFiles(ctx, pkgDirs, needed)
	if err == nil || !strings.Contains(err.Error(), "SrcDir") {
		t.Fatalf("restoreKConfigFiles err = %v, want SrcDir containment", err)
	}
	data, err := os.ReadFile(outside)
	if err != nil || string(data) != "KEEP" {
		t.Fatalf("outside file changed: %q, %v", data, err)
	}
}

func TestRestoreKConfigRejectsEscapedPath(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src")
	outsideDir := filepath.Join(root, "outside")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(outsideDir, "outside.config")
	if err := os.WriteFile(outside, []byte("KEEP"), 0o600); err != nil {
		t.Fatal(err)
	}
	entry := (&api.KConfigEntry{}).SetSrcDir(src).SetConfigPath(".config")
	claim := testKConfigClaim(t, "a", "//app", entry, &config.EntryConfig{KConfig: "CONFIG_NEW=y\n"})
	if err := restoreKConfig(outside, claim); err == nil || !strings.Contains(err.Error(), "SrcDir") {
		t.Fatalf("restore outside err = %v, want SrcDir containment", err)
	}
	link := filepath.Join(src, "link.config")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlinks are unavailable: %v", err)
	}
	if err := restoreKConfig(link, claim); err == nil || !strings.Contains(err.Error(), "SrcDir") {
		t.Fatalf("restore symlink err = %v, want SrcDir containment", err)
	}
	if data, err := os.ReadFile(outside); err != nil || string(data) != "KEEP" {
		t.Fatalf("outside file changed: %q, %v", data, err)
	}
	escapedEntry := (&api.KConfigEntry{}).SetSrcDir(src).SetConfigPath("link.config")
	ctx, pkgDirs, needed := setupKConfigTest(t, src)
	ctx.facts().kconfigs["p"] = []*api.KConfigEntry{escapedEntry}
	config.SetEntry(ctx.Config, "p", &config.EntryConfig{KConfig: "CONFIG_NEW=y\n"})
	if err := restoreKConfigFiles(ctx, pkgDirs, needed); err == nil || !strings.Contains(err.Error(), "SrcDir") {
		t.Fatalf("restoreKConfigFiles err = %v, want SrcDir containment", err)
	}
	if data, err := os.ReadFile(outside); err != nil || string(data) != "KEEP" {
		t.Fatalf("outside file changed after plan restore: %q, %v", data, err)
	}
}
