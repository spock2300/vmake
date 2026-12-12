package kconfig

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/spock2300/vmake/internal/fs"
)

type editBackup struct {
	Project, Path, Target, Link string
	Exists                      bool
	Mode                        os.FileMode
	Modified                    time.Time
	Original                    []byte
	Digest                      string
}

func editRecord(root string) string { return filepath.Join(root, ".vmake", "_kconfig", "edit.json") }

func CheckRecovery(root string) error {
	if root == "" {
		return nil
	}
	name := editRecord(root)
	if _, err := os.Lstat(name); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	return fmt.Errorf("unfinished Kconfig edit: %s; stop the editor, compare the declared file with the backup, restore manually if needed, then move the record aside", name)
}

func readOriginal(root, path string) (editBackup, error) {
	b := editBackup{Project: root, Path: path}
	dir, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return b, err
	}
	b.Target = filepath.Join(dir, filepath.Base(path))
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return b, nil
	}
	if err != nil {
		return b, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		b.Link, err = os.Readlink(path)
		if err != nil {
			return b, err
		}
		b.Target, err = filepath.EvalSymlinks(path)
		if err != nil {
			return b, err
		}
		info, err = os.Stat(b.Target)
		if err != nil {
			return b, err
		}
	}
	if !info.Mode().IsRegular() {
		return b, fmt.Errorf("not a regular Kconfig file: %s", path)
	}
	b.Exists, b.Mode, b.Modified = true, info.Mode().Perm(), info.ModTime()
	b.Original, err = os.ReadFile(b.Target)
	b.Digest = fmt.Sprintf("%x", sha256.Sum256(b.Original))
	return b, err
}

func (b editBackup) save() ([]byte, error) {
	name := editRecord(b.Project)
	dir := filepath.Dir(name)
	for _, d := range []string{filepath.Dir(dir), dir} {
		if err := os.Mkdir(d, 0700); err != nil && !os.IsExist(err) {
			return nil, err
		}
		if st, err := os.Lstat(d); err != nil || !st.IsDir() {
			return nil, fmt.Errorf("unsafe recovery directory %s", d)
		}
	}
	data, err := json.Marshal(b)
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(name)
		return nil, err
	}
	return data, nil
}

func (b editBackup) verifyTarget() error {
	dir, err := filepath.EvalSymlinks(filepath.Dir(b.Path))
	if err != nil {
		return err
	}
	st, err := os.Lstat(b.Path)
	if b.Link != "" {
		link, linkErr := os.Readlink(b.Path)
		target, targetErr := filepath.EvalSymlinks(b.Path)
		if linkErr != nil || targetErr != nil || link != b.Link || target != b.Target {
			return fmt.Errorf("Kconfig symlink changed: %s", b.Path)
		}
	} else if filepath.Join(dir, filepath.Base(b.Path)) != b.Target || err == nil && !st.Mode().IsRegular() {
		return fmt.Errorf("Kconfig path replaced: %s", b.Path)
	} else if err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func (b editBackup) restore(record []byte) error {
	name := editRecord(b.Project)
	if disk, err := os.ReadFile(name); err != nil || !bytes.Equal(disk, record) {
		return fmt.Errorf("recovery record changed: %s", name)
	}
	if err := b.verifyTarget(); err != nil {
		return err
	}
	if !b.Exists {
		if err := os.Remove(b.Target); err != nil && !os.IsNotExist(err) {
			return err
		}
	} else {
		current, err := os.ReadFile(b.Target)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if err != nil || !bytes.Equal(current, b.Original) {
			f, err := os.CreateTemp(filepath.Dir(b.Target), ".vmake-restore-*")
			if err != nil {
				return err
			}
			defer os.Remove(f.Name())
			if _, err = f.Write(b.Original); err == nil {
				err = f.Chmod(b.Mode)
			}
			if closeErr := f.Close(); err == nil {
				err = closeErr
			}
			if err != nil {
				return err
			}
			if err := fs.RenameRetry(f.Name(), b.Target); err != nil {
				return err
			}
		} else if err := os.Chmod(b.Target, b.Mode); err != nil {
			return err
		}
		if err := os.Chtimes(b.Target, b.Modified, b.Modified); err != nil {
			return err
		}
	}
	return os.Remove(name)
}

func Edit(root, path string, run func() error) (text string, err error) {
	if !filepath.IsAbs(root) || !filepath.IsAbs(path) {
		return "", fmt.Errorf("Kconfig edit requires absolute project and file paths")
	}
	if err := CheckRecovery(root); err != nil {
		return "", err
	}
	b, err := readOriginal(root, path)
	if err != nil {
		return "", err
	}
	record, err := b.save()
	if err != nil {
		return "", err
	}
	defer func() {
		if restoreErr := b.restore(record); restoreErr != nil {
			text = ""
			err = errors.Join(err, fmt.Errorf("restore %s: %w; inspect recovery record %s", path, restoreErr, editRecord(root)))
		}
	}()
	if err := run(); err != nil {
		return "", err
	}
	if err := b.verifyTarget(); err != nil {
		return "", err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("menuconfig did not produce the declared file (check KCONFIG_CONFIG): %w", err)
	}
	if len(data) == 0 {
		return "", fmt.Errorf("menuconfig produced an empty file: %s", path)
	}
	return string(data), nil
}
