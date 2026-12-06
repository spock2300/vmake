package pipeline

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestLayoutForLinkedSourceOverride(t *testing.T) {
	outBase := filepath.Join(t.TempDir(), "deps", "out", "hl", "sdk__system-freertos-lwip")
	link := filepath.Join(t.TempDir(), "sdk")
	layout, err := layoutFor(layoutInput{
		SourceDir:  link,
		OutputBase: outBase,
		CCKey:      "cc",
		AxesKey:    "opt=0;dbg=on;assert=on",
		Facts:      LayoutFacts{Version: "1.0.0", Commit: "c"},
		Ready:      true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if layout.Dirs.SourceDir != link {
		t.Fatalf("SourceDir = %q, want %q", layout.Dirs.SourceDir, link)
	}
	if !isWithin(outBase, layout.Dirs.BuildDir) {
		t.Fatalf("BuildDir = %q, want under %s", layout.Dirs.BuildDir, outBase)
	}
}

func TestLayoutForLinkedSourceOverrideMemberIsFullPath(t *testing.T) {
	outBase := filepath.Join(t.TempDir(), "deps", "out", "hl", "sdk__member")
	link := filepath.Join(t.TempDir(), "sdk", "member")
	layout, err := layoutFor(layoutInput{
		SourceDir:  link,
		OutputBase: outBase,
		CCKey:      "cc",
		AxesKey:    "opt=0;dbg=on;assert=on",
		Facts:      LayoutFacts{Version: "1.0.0", Commit: "c"},
		Ready:      true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if layout.Dirs.SourceDir != link {
		t.Fatalf("SourceDir = %q, want %q", layout.Dirs.SourceDir, link)
	}
}

func isWithin(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
