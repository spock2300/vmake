package testgit

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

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

func Prepare() func() {
	root, err := ExternalTempRoot()
	if err != nil {
		panic(err)
	}
	for _, key := range gitboundary.LocatorEnv() {
		if err := os.Unsetenv(key); err != nil {
			panic(err)
		}
	}
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		for _, prefix := range gitboundary.LocatorEnvPrefixes() {
			if strings.HasPrefix(strings.ToUpper(key), prefix) {
				if err := os.Unsetenv(key); err != nil {
					panic(err)
				}
			}
		}
	}
	dir, err := os.MkdirTemp(root, "vt-")
	if err != nil {
		panic(err)
	}
	stateDir := filepath.Join(dir, "state")
	if err := os.MkdirAll(stateDir, 0755); err != nil {
		os.RemoveAll(dir)
		panic(err)
	}
	for key, value := range map[string]string{
		"GIT_CEILING_DIRECTORIES": root,
		"HOME":                    dir,
		"USERPROFILE":             dir,
		"VMAKE_HOME":              stateDir,
		"VMAKE_CACHE":             filepath.Join(dir, "cache"),
		"GOCACHE":                 filepath.Join(dir, "go-cache"),
		"TMPDIR":                  dir,
		"TMP":                     dir,
		"TEMP":                    dir,
	} {
		if err := os.Setenv(key, value); err != nil {
			os.RemoveAll(dir)
			panic(err)
		}
	}
	return func() { os.RemoveAll(dir) }
}
