package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSkillConfigLookupAndInstall(t *testing.T) {
	for path, commands := range map[string][]string{
		"skills/vmake/SKILL.md":                           {"vmake build -i -s @", "vmake config --set @"},
		"skills/vmake/references/options-and-flags.md":    {"vmake build -i -s @", "vmake config --set @"},
		"skills/vmake/examples/config-and-conditional.md": {"vmake build -i", "vmake config --set //app:"},
	} {
		raw, err := skillFS.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		text := string(raw)
		for _, command := range append(commands, "vmake inspect --no-targets") {
			if !strings.Contains(text, command) {
				t.Errorf("%s: missing example %s", path, command)
			}
		}
		if strings.Contains(text, "vmake query config ") {
			t.Errorf("%s: use the non-materializing option lookup example", path)
		}
	}
}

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
