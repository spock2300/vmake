package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUnsupportedLockVersion(t *testing.T) {
	dir := canonicalTempDir(t)
	path := filepath.Join(dir, ".vmake", "vmake.lock")
	const incompatible = `{"lockfileVersion":999}`
	writeExtensionFile(t, path, incompatible)
	writeExtensionFile(t, filepath.Join(dir, "build.go"), `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {}`)
	for _, args := range [][]string{{"deps", "sync"}, {"build", "--locked"}} {
		_, stderr, code := runBuildCommand(t, dir, args...)
		if code == 0 || !strings.Contains(stderr, "unsupported lockfileVersion 999") || !strings.Contains(stderr, "move") || !strings.Contains(stderr, "then run 'vmake deps sync'") {
			t.Fatalf("%v: code %d: %s", args, code, stderr)
		}
	}
	artifact := filepath.Join(dir, "install", "bin", "app")
	writeExtensionFile(t, artifact, "output")
	if out, stderr, code := runBuildCommand(t, dir, "distclean"); code != 0 {
		t.Fatalf("distclean: %s %s", out, stderr)
	}
	if _, err := os.Stat(artifact); !os.IsNotExist(err) {
		t.Fatalf("install output not removed: %v", err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != incompatible {
		t.Fatalf("original lock changed: %s %v", b, err)
	}
	if err := os.Rename(path, path+".bak"); err != nil {
		t.Fatal(err)
	}
	if out, stderr, code := runBuildCommand(t, dir, "deps", "sync"); code != 0 {
		t.Fatalf("sync after moving incompatible lock: %s %s", out, stderr)
	}
}
