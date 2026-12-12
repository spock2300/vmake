package config

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestPublishConfigFailureRetryAndIdenticalBytes(t *testing.T) {
	root := t.TempDir()
	r, path, err := LoadResolvedProjectWithOverride(root, "")
	if err != nil {
		t.Fatal(err)
	}
	s := NewSession(SessionInput{Resolved: r})
	s.SetDescription("draft")
	if err := Save(path, newConfigFile()); err != nil {
		t.Fatal(err)
	}
	var conflict *ConfigConflict
	if _, err := s.Commit(PublishFile); !errors.As(err, &conflict) || !s.HasChanges() || s.Resolved() != r {
		t.Fatalf("implicit default creation: %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Commit(func(*ResolvedProjectConfig) error { return os.ErrPermission }); !errors.Is(err, os.ErrPermission) || !s.HasChanges() {
		t.Fatalf("publication failure: %v", err)
	}
	if _, err := s.Commit(PublishFile); err != nil || s.HasChanges() {
		t.Fatalf("retry: %v dirty=%v", err, s.HasChanges())
	}
	stamp := time.Unix(1700000000, 0)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if err := Save(filepath.Join(root, "configs", "other.json"), newConfigFile()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Commit(PublishFile); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path); err != nil || !info.ModTime().Equal(stamp) {
		t.Fatalf("identical rewrite: %v %v", info, err)
	}
	s.SetDescription("updated")
	if _, err := s.Commit(PublishFile); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatalf("permissions: %v %v", info, err)
	}
	fresh, _, err := LoadResolvedProjectWithOverride(root, "")
	if err != nil || fresh.Digest() != s.Resolved().Digest() || fresh.Leaf.Description != "updated" {
		t.Fatalf("fresh config: %v, %v", fresh, err)
	}
}

func TestConfigDependencyRetarget(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "configs")
	for _, name := range []string{"one", "two"} {
		if err := Save(filepath.Join(dir, name+".json"), newConfigFile()); err != nil {
			t.Fatal(err)
		}
	}
	alias := filepath.Join(dir, "alias.json")
	if err := os.Symlink("one.json", alias); err != nil {
		t.Skip(err)
	}
	r, _, err := LoadResolvedProjectWithOverride(root, "alias")
	if err != nil {
		t.Fatal(err)
	}
	s := NewSession(SessionInput{Resolved: r})
	s.SetDescription("draft")
	if err := os.Remove(alias); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("two.json", alias); err != nil {
		t.Fatal(err)
	}
	var conflict *ConfigConflict
	if _, err := s.Commit(PublishFile); !errors.As(err, &conflict) || conflict.Path != alias {
		t.Fatalf("retarget: %v", err)
	}
}

func TestReplaceConfigCleansUpOnError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "default.json")
	if err := os.WriteFile(path, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := replaceConfig(path, []byte("new"), 0600, func() error { return os.ErrExist }); !errors.Is(err, os.ErrExist) {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "old" {
		t.Fatalf("%q %v", data, err)
	}
	if err := replaceConfig(filepath.Join(dir, "missing", "x"), nil, 0600, func() error { return nil }); err == nil {
		t.Fatal("created in absent parent")
	}
	if err := os.Mkdir(filepath.Join(dir, "blocked"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := replaceConfig(filepath.Join(dir, "blocked"), nil, 0600, func() error { return nil }); err == nil {
		t.Fatal("replaced directory")
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 2 {
		t.Fatalf("temporary residue: %v %v", files, err)
	}
}
