package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInitEditorUsesPublicModuleVersion(t *testing.T) {
	dir, state := t.TempDir(), t.TempDir()
	writeExtensionFile(t, filepath.Join(dir, "build.go"), "package main\n")
	before := editorModuleVersion
	defer func() { editorModuleVersion = before }()
	editorModuleVersion = "v1.2.3"
	_, stderr, code := runCLI(t, dir, state, []string{"HOME=" + state}, "init-editor")
	if code != 0 {
		t.Fatal(stderr)
	}
	mod, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil || !strings.Contains(string(mod), "require github.com/spock2300/vmake v1.2.3\n") {
		t.Fatalf("unexpected module: %s (%v)", mod, err)
	}
}
