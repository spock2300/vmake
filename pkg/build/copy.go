package build

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/spock2300/vmake/internal/fs"
	"github.com/spock2300/vmake/pkg/api"
)

// FileHash returns the SHA256 of a file's content, used for exact
// publish-skip decisions where size+mtime would accept divergent content.
func FileHash(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("hash %s: %w", path, err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func CopyFile(src, dest string) error {
	if copyFileUnchanged(src, dest) {
		return nil
	}
	return api.CopyFile(src, dest)
}

func copyFileUnchanged(src, dest string) bool {
	srcInfo, err := os.Stat(src)
	if err != nil || !srcInfo.Mode().IsRegular() {
		return false
	}
	destInfo, err := os.Stat(dest)
	if err != nil || !destInfo.Mode().IsRegular() || os.SameFile(srcInfo, destInfo) || srcInfo.Size() != destInfo.Size() || srcInfo.Mode() != destInfo.Mode() {
		return false
	}
	return sameFileContent(src, dest)
}

type CopyFilter = api.CopyFilter

func CopyDir(src, dest string) error {
	return CopyDirWithFilter(src, dest, nil)
}

func CopyDirWithFilter(src, dest string, filter CopyFilter) error {
	return copyDirWithFilter(src, dest, "", filter, nil)
}

func copyDirWithFilter(src, dest, prefix string, filter CopyFilter, claim claimInstallFile) error {
	var relativeErr error
	var subdir string
	if prefix != "" {
		dir, err := filepath.Rel(prefix, dest)
		if err != nil {
			return err
		}
		subdir = filepath.ToSlash(dir)
	}
	err := api.CopyDirWithFilter(src, dest, func(path string, isDir bool) bool {
		if relativeErr != nil || (filter != nil && !filter(path, isDir)) {
			return false
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			relativeErr = err
			return false
		}
		destination := filepath.Join(dest, rel)
		if prefix != "" {
			destination, relativeErr = fs.ResolveInstallDestination(prefix, subdir, filepath.ToSlash(rel))
			if relativeErr != nil {
				return false
			}
		}
		if isDir {
			return true
		}
		if claim != nil {
			if relativeErr = claim(path, destination); relativeErr != nil {
				return false
			}
		}
		return !copyFileUnchanged(path, destination)
	})
	if err != nil {
		return err
	}
	return relativeErr
}

func MatchPatterns(patterns []string, name string) bool {
	return api.MatchPatterns(patterns, name)
}
