package testgit

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/spock2300/vmake/internal/fs"
	"github.com/spock2300/vmake/internal/gitboundary"
)

func ExternalTempRoot() (string, error) {
	root, err := fs.CanonicalPath(os.TempDir())
	if err != nil {
		return "", err
	}
	for dir := root; ; dir = filepath.Dir(dir) {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return "", fmt.Errorf("choose a temporary directory outside any Git worktree: %s is inside %s", root, dir)
		} else if !os.IsNotExist(err) {
			return "", err
		}
		if filepath.Dir(dir) == dir {
			return root, nil
		}
	}
}

func Prepare() {
	root, err := ExternalTempRoot()
	if err != nil {
		panic(err)
	}
	for _, key := range gitboundary.LocatorEnv() {
		if err := os.Unsetenv(key); err != nil {
			panic(err)
		}
	}
	if err := os.Setenv("GIT_CEILING_DIRECTORIES", root); err != nil {
		panic(err)
	}
}
