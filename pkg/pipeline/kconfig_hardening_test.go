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
