package fs

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReplaceFileFailurePreservesDestination(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "existing")
	if err := os.WriteFile(dst, []byte("original"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := ReplaceFile(filepath.Join(dir, "missing"), dst); err == nil {
		t.Fatal("replaced destination from missing file")
	}
	if data, err := os.ReadFile(dst); err != nil || string(data) != "original" {
		t.Fatalf("destination after failed replace = %q, err = %v", data, err)
	}
}
