package api

import (
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"

	"github.com/spock2300/vmake/internal/fs"
)

func CopyFile(src, dest string) error {
	srcFile, err := os.Open(src)
	if err != nil {
		return err
	}
	defer srcFile.Close()

	srcInfo, err := srcFile.Stat()
	if err != nil {
		return err
	}
	if srcInfo.IsDir() {
		return fmt.Errorf("copy file %s: source is a directory", src)
	}
	dst, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE, 0666)
	if err != nil {
		return err
	}
	defer dst.Close()
	info, err := dst.Stat()
	if err != nil {
		return err
	}
	if os.SameFile(srcInfo, info) {
		return fmt.Errorf("copy file %s -> %s: source and destination are the same file", src, dest)
	}
	if err := dst.Truncate(0); err != nil {
		return err
	}
	if _, err := io.Copy(dst, srcFile); err != nil {
		return err
	}
	return dst.Chmod(srcInfo.Mode())
}

type CopyFilter func(path string, isDir bool) bool

func CopyDir(src, dest string) error {
	return CopyDirWithFilter(src, dest, nil)
}

func CopyDirWithFilter(src, dest string, filter CopyFilter) error {
	return fs.WalkCopyDir(src, dest, filter, func(source, destination string, isDir bool) error {
		if isDir {
			return fs.EnsureDir(destination)
		}
		return CopyFile(source, destination)
	})
}

func CopyDirIfExists(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil || !info.IsDir() {
		return nil
	}
	return CopyDir(src, dst)
}

func MatchPatterns(patterns []string, name string) bool {
	for _, p := range patterns {
		if ok, _ := path.Match(filepath.ToSlash(p), filepath.ToSlash(name)); ok {
			return true
		}
	}
	return false
}
