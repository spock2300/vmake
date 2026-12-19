package pipeline

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	vlog "github.com/spock2300/vmake/pkg/log"
)

func TestImportManifestIntoLockRedactsURLCredentials(t *testing.T) {
	var buf bytes.Buffer
	vlog.SetOutput(&buf)
	vlog.SetLevel(vlog.Normal)
	t.Cleanup(func() {
		vlog.SetOutput(nil)
		vlog.SetLevel(vlog.Normal)
	})
	dir := t.TempDir()
	mf := &InstallManifest{
		Packages: []InstallManifestEntry{{
			Name:   "vendor/pkg",
			Source: "registry",
			URL:    "https://alice:super-secret@127.0.0.1:1/repo.git",
			Ref:    "v1.0.0",
		}},
	}
	err := ImportManifestIntoLock(context.Background(), dir, filepath.Join(dir, ".vmake", "vmake.lock"), mf)
	if err == nil {
		t.Fatal("ImportManifestIntoLock unexpectedly succeeded")
	}
	for _, secret := range []string{"alice", "super-secret"} {
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("error leaked %q: %v", secret, err)
		}
		if strings.Contains(buf.String(), secret) {
			t.Fatalf("log leaked %q: %s", secret, buf.String())
		}
	}
}
