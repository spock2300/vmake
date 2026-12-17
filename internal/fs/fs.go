package fs

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func EnsureDir(path string) error {
	if err := os.MkdirAll(path, 0755); err != nil {
		return fmt.Errorf("create directory %s: %w", path, err)
	}
	return nil
}

// SameStat reports whether a and b describe the same unchanged file.
func SameStat(previous, current os.FileInfo) bool {
	return previous.Size() == current.Size() &&
		previous.ModTime().Equal(current.ModTime()) &&
		os.SameFile(previous, current)
}

func EnsureParentDir(filePath string) error {
	return EnsureDir(filepath.Dir(filePath))
}

func FileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func RemoveAll(path string) error {
	if err := RemoveAllRetry(path); err != nil {
		return fmt.Errorf("remove %s: %w", path, err)
	}
	return nil
}

func RemoveIfExists(path string) {
	_ = RemoveAllRetry(path)
}

func ListDirs(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		if entry.IsDir() {
			names = append(names, entry.Name())
		}
	}
	return names, nil
}

func DetectLibDir(installDir string) string {
	lib64Dir := filepath.Join(installDir, "lib64")
	if FileExists(lib64Dir) {
		return lib64Dir
	}
	return filepath.Join(installDir, "lib")
}

func ListDirEntries(dir string) ([]os.DirEntry, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var result []os.DirEntry
	for _, entry := range entries {
		if entry.IsDir() {
			result = append(result, entry)
		}
	}
	return result, nil
}

func WithinDir(root, path string) bool {
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(path))
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func ResolveContained(root, target string) (string, bool, error) {
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", false, err
	}
	realTarget, err := filepath.EvalSymlinks(target)
	if err != nil {
		return "", false, err
	}
	realTarget = filepath.Clean(realTarget)
	return realTarget, !WithinDir(realRoot, realTarget), nil
}
