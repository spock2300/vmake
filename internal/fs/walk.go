package fs

import (
	"fmt"
	"os"
	"path/filepath"
)

func Walk(root string, fn filepath.WalkFunc) error {
	err := walk(filepath.Clean(root), nil, fn)
	if err == filepath.SkipDir || err == filepath.SkipAll {
		return nil
	}
	return err
}

func walk(path string, ancestors []os.FileInfo, fn filepath.WalkFunc) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fn(path, nil, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		linkInfo := info
		info, err = os.Stat(path)
		if err != nil {
			return fn(path, linkInfo, err)
		}
	}
	if err := fn(path, info, nil); err != nil {
		if err == filepath.SkipDir && info.IsDir() {
			return nil
		}
		return err
	}
	if !info.IsDir() {
		return nil
	}
	for _, ancestor := range ancestors {
		if os.SameFile(info, ancestor) {
			return fn(path, info, fmt.Errorf("directory symlink cycle at %s", path))
		}
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return fn(path, info, err)
	}
	ancestors = append(ancestors, info)
	for _, entry := range entries {
		if err := walk(filepath.Join(path, entry.Name()), ancestors, fn); err != nil {
			if err == filepath.SkipDir {
				return nil
			}
			return err
		}
	}
	return nil
}

func WalkCopyDir(src, dest string, filter func(string, bool) bool, visit func(string, string, bool) error) error {
	src = filepath.Clean(src)
	srcInfo, err := os.Stat(src)
	if err != nil {
		return err
	}
	if !srcInfo.IsDir() {
		return fmt.Errorf("copy directory %s: source is not a directory", src)
	}
	if err := visit(src, dest, true); err != nil {
		return err
	}
	realSrc, err := CanonicalPath(src)
	if err != nil {
		return err
	}
	realDest, err := CanonicalPath(dest)
	if os.IsNotExist(err) {
		absDest, err := filepath.Abs(dest)
		if err != nil {
			return err
		}
		realDest = CanonicalInstallPath(absDest)
	} else if err != nil {
		return err
	}
	if WithinDir(realSrc, realDest) {
		return fmt.Errorf("copy directory %s: destination %s is inside source", src, dest)
	}
	return Walk(src, func(srcPath string, info os.FileInfo, err error) error {
		if err != nil {
			if info != nil && info.Mode()&os.ModeSymlink != 0 && filter != nil && !filter(srcPath, info.IsDir()) {
				return nil
			}
			return err
		}
		if srcPath == src {
			return nil
		}
		if info.IsDir() && info.Name() == ".git" {
			return filepath.SkipDir
		}
		if filter != nil && !filter(srcPath, info.IsDir()) {
			if info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if info.IsDir() {
			realPath, err := CanonicalPath(srcPath)
			if err != nil {
				return err
			}
			if WithinDir(realDest, realPath) {
				return fmt.Errorf("copy directory %s: source path %s reaches destination %s", src, srcPath, dest)
			}
		}
		rel, err := filepath.Rel(src, srcPath)
		if err != nil {
			return err
		}
		return visit(srcPath, filepath.Join(dest, rel), info.IsDir())
	})
}

func CanonicalPath(path string) (string, error) {
	realPath, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	return filepath.Abs(realPath)
}
