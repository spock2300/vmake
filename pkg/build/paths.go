package build

import (
	"encoding/hex"
	"path/filepath"
)

// keyDirLen is the directory-name projection of a digest: 64 bits keep the
// output trees of one project distinct while leaving the rest of the Windows
// path budget to the files generated inside them.
const keyDirLen = 16

// KeyDir projects a build key to the name of its output directory. The full
// key remains the identity; the directory name only has to be unique under one
// out/ root, so it does not spend 64 hex characters of a path.
func KeyDir(key string) string {
	return digestDir(key)
}

func IsBuildKeyDir(name string) bool {
	if len(name) != keyDirLen {
		return false
	}
	_, err := hex.DecodeString(name)
	return err == nil
}

// digestDir projects a hex digest to one path component.
func digestDir(digest string) string {
	if len(digest) <= keyDirLen {
		return digest
	}
	return digest[:keyDirLen]
}

// BuildPath joins subdir inside the build key directory under baseDir.
func BuildPath(baseDir, buildKey, subdir string) string {
	return filepath.Join(baseDir, "build", KeyDir(buildKey), subdir)
}
