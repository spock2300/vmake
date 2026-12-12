package kconfig

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestProtectedEditRestoresFile(t *testing.T) {
	for _, kind := range []string{"missing", "regular", "symlink", "removed", "error", "empty"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, ".config")
			stamp := time.Unix(1700000000, 0)
			if kind == "symlink" {
				if err := os.Symlink("original", path); err != nil {
					t.Skip(err)
				}
			}
			if kind != "missing" {
				if err := os.WriteFile(path, []byte("old"), 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.Chtimes(path, stamp, stamp); err != nil {
					t.Fatal(err)
				}
			}
			text, err := Edit(root, path, func() error {
				if CheckRecovery(root) == nil {
					t.Fatal("no durable record before edit")
				}
				if kind == "removed" {
					return os.Remove(path)
				}
				if kind == "empty" {
					return os.Truncate(path, 0)
				}
				if err := os.WriteFile(path, []byte("new"), 0644); err != nil {
					return err
				}
				if kind == "error" {
					return os.ErrPermission
				}
				return nil
			})
			fail := kind == "error" || kind == "empty" || kind == "removed"
			if fail != (err != nil) || !fail && text != "new" || fail && text != "" {
				t.Fatalf("result %q, %v", text, err)
			}
			if err := CheckRecovery(root); err != nil {
				t.Fatal(err)
			}
			if kind == "missing" {
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Fatal(err)
				}
				return
			}
			if kind == "symlink" {
				if link, err := os.Readlink(path); err != nil || link != "original" {
					t.Fatal(link, err)
				}
			}
			if data, err := os.ReadFile(path); err != nil || string(data) != "old" {
				t.Fatal(string(data), err)
			}
			if info, err := os.Stat(path); err != nil || !info.ModTime().Equal(stamp) || runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
				t.Fatalf("stat %v %v", info, err)
			}
		})
	}
}

func TestInterruptedKConfigEdit(t *testing.T) {
	if root := os.Getenv("VMAKE_TEST_KCONFIG_INTERRUPT"); root != "" {
		path := filepath.Join(root, ".config")
		_, err := Edit(root, path, func() error {
			if err := os.WriteFile(path, []byte("partial"), 0600); err != nil {
				return err
			}
			p, err := os.FindProcess(os.Getpid())
			if err != nil {
				return err
			}
			return p.Kill()
		})
		t.Fatal(err)
	}
	root := t.TempDir()
	path := filepath.Join(root, ".config")
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestInterruptedKConfigEdit$")
	cmd.Env = append(os.Environ(), "VMAKE_TEST_KCONFIG_INTERRUPT="+root)
	if err := cmd.Run(); err == nil {
		t.Fatal("expected killed process")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "partial" {
		t.Fatal(string(got), err)
	}
	if err := os.WriteFile(path, []byte("external"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, corrupt := range []bool{false, true} {
		if corrupt {
			if err := os.WriteFile(editRecord(root), []byte("bad"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := Edit(root, path, func() error { t.Fatal("ran editor"); return nil }); err == nil || !strings.Contains(err.Error(), "restore manually") {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != "external" {
			t.Fatal(string(got), err)
		}
	}
}

func TestChangedAfterCaptureKeepsBothFiles(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, ".config")
	b, err := readOriginal(root, path)
	if err != nil {
		t.Fatal(err)
	}
	record, err := b.save()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("editor"), 0600); err != nil {
		t.Fatal(err)
	}
	result, err := b.capture()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("external"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := b.restore(record, result); err == nil || CheckRecovery(root) == nil {
		t.Fatal("lost recovery record")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "external" {
		t.Fatal(string(data), err)
	}
}

func TestProtectedEditKeepsRecordOnRestoreFailure(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, ".config")
	result, err := Edit(root, path, func() error {
		if err := os.Mkdir(path, 0700); err != nil {
			return err
		}
		return os.ErrPermission
	})
	if result != "" || !errors.Is(err, os.ErrPermission) || !strings.Contains(err.Error(), "restore") || CheckRecovery(root) == nil {
		t.Fatalf("%q %v", result, err)
	}
}
