package buildscript

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestModuleFSReadsModuleAndRejectsOutside(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "helper.go"), []byte("package helper\n"), 0644); err != nil {
		t.Fatal(err)
	}
	gopath := filepath.Join(t.TempDir(), "gopath")
	prefix := filepath.Join(gopath, "src", "example.com", "app")
	fsys := moduleFS{prefix: prefix, root: root}

	data, err := fs.ReadFile(fsys, filepath.Join(prefix, "helper.go"))
	if err != nil || string(data) != "package helper\n" {
		t.Fatalf("module read = %q, %v", data, err)
	}
	if _, err := fs.Stat(fsys, filepath.Join(prefix, "missing.go")); err == nil {
		t.Fatal("missing module file was accepted")
	}
	if _, err := fs.ReadFile(fsys, filepath.Join(root, "helper.go")); err == nil {
		t.Fatal("path outside the virtual GOPATH was accepted")
	}
}

func TestModuleFSRejectsEscape(t *testing.T) {
	root := t.TempDir()
	prefix := filepath.Join(t.TempDir(), "gopath", "src", "example.com", "app")
	fsys := moduleFS{prefix: prefix, root: root}
	if _, err := fsys.Open(filepath.Join(prefix, "..", "outside.go")); err == nil {
		t.Fatal("parent path was accepted")
	}
}

func TestWhitelistModuleFS(t *testing.T) {
	gopath := filepath.Join(t.TempDir(), "gopath")
	sdkRoot := t.TempDir()
	pubDir := filepath.Join(sdkRoot, "buildlib", "pub")
	privDir := filepath.Join(sdkRoot, "buildlib", "priv")
	vendorDir := filepath.Join(sdkRoot, "vendor", "other")
	for _, d := range []string{pubDir, privDir, vendorDir} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(pubDir, "b.go"), []byte("package pub\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pubDir, "a.go"), []byte("package pub\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pubDir, "ignored_test.go"), []byte("package pub\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(privDir, "priv.go"), []byte("package priv\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vendorDir, "v.go"), []byte("package other\n"), 0644); err != nil {
		t.Fatal(err)
	}

	fsys := newWhitelistModuleFS(gopath, map[string]allowedScriptPkg{
		"acme/sdk/buildlib/pub": {
			Dir:        pubDir,
			ModuleRoot: sdkRoot,
			Files:      []string{"b.go", "a.go"},
		},
	})

	pubVirtual := filepath.Join(gopath, "src", "acme", "sdk", "buildlib", "pub")
	if info, err := fs.Stat(fsys, pubVirtual); err != nil || !info.IsDir() {
		t.Fatalf("Stat(allowed pkg dir) = (%v, %v), want dir", info, err)
	}
	entries, err := fs.ReadDir(fsys, pubVirtual)
	if err != nil {
		t.Fatalf("ReadDir(allowed pkg dir): %v", err)
	}
	if len(entries) != 2 || entries[0].Name() != "a.go" || entries[1].Name() != "b.go" {
		t.Fatalf("ReadDir entries = %v, want sorted [a.go b.go]", entries)
	}
	if data, err := fs.ReadFile(fsys, filepath.Join(pubVirtual, "a.go")); err != nil || string(data) != "package pub\n" {
		t.Fatalf("ReadFile(a.go) = (%q, %v)", data, err)
	}
	// File not in allowed list (e.g. _test.go or non-matching build tag) must return fs.ErrNotExist.
	if _, err := fs.ReadFile(fsys, filepath.Join(pubVirtual, "ignored_test.go")); !os.IsNotExist(err) {
		t.Fatalf("ReadFile(unlisted file) err = %v, want ErrNotExist", err)
	}
	// Unlisted package must return fs.ErrNotExist.
	if _, err := fs.Stat(fsys, filepath.Join(gopath, "src", "acme", "sdk", "buildlib", "priv")); !os.IsNotExist(err) {
		t.Fatalf("Stat(unlisted pkg) err = %v, want ErrNotExist", err)
	}
	// Any vendor probe must return fs.ErrNotExist.
	if _, err := fs.Stat(fsys, filepath.Join(gopath, "src", "acme", "sdk", "vendor")); !os.IsNotExist(err) {
		t.Fatalf("Stat(vendor) err = %v, want ErrNotExist", err)
	}
	if _, err := fs.Stat(fsys, filepath.Join(pubVirtual, "vendor", "other")); !os.IsNotExist(err) {
		t.Fatalf("Stat(nested vendor) err = %v, want ErrNotExist", err)
	}
	// Symlink escaping ModuleRoot must be rejected.
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "escape.go")
	if err := os.WriteFile(outsideFile, []byte("package pub\n"), 0644); err != nil {
		t.Fatal(err)
	}
	linkFile := filepath.Join(pubDir, "escape.go")
	if err := os.Symlink(outsideFile, linkFile); err == nil {
		fsysEsc := newWhitelistModuleFS(gopath, map[string]allowedScriptPkg{
			"acme/sdk/buildlib/pub": {
				Dir:        pubDir,
				ModuleRoot: sdkRoot,
				Files:      []string{"escape.go"},
			},
		})
		if _, err := fs.ReadFile(fsysEsc, filepath.Join(pubVirtual, "escape.go")); err == nil {
			t.Fatal("symlink escaping module root was accepted")
		}
	}
}
