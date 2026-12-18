package main

import (
	"path/filepath"
	"testing"

	"github.com/spock2300/vmake/internal/testgit"
)

// canonicalTempDir returns a temp dir with symlinks resolved. On macOS
// t.TempDir() returns /var/... while vmake canonicalizes the same directory to
// /private/var/..., so path-comparing tests must start from the canonical form.
func canonicalTempDir(t *testing.T) string {
	t.Helper()
	if _, err := testgit.ExternalTempRoot(); err != nil {
		t.Fatal(err)
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}
