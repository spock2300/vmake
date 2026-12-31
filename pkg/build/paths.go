package build

import (
	"encoding/hex"
	"path/filepath"

	"github.com/spock2300/vmake/internal/pathseg"
	"github.com/spock2300/vmake/pkg/api"
)

// keyDirLen is the directory-name projection of a build key digest: 64 bits
// keep the output trees of one project distinct while bounding path depth.
const keyDirLen = 16

// shortDigestLen is the intra-BuildDir content-addressed directory/filename
// digest length (48 bits) used for object buckets, response files and state
// records to conserve the Windows MAX_PATH budget.
const shortDigestLen = 12

// LocalPackagesBuildRoot is the directory under <projectDir>/build that houses
// per-package build directories for non-root local packages (//<rel>).
const LocalPackagesBuildRoot = "_pkgs"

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

// digestDir projects a hex digest to one BuildKey path component.
func digestDir(digest string) string {
	if len(digest) <= keyDirLen {
		return digest
	}
	return digest[:keyDirLen]
}

// shortDigestDir projects a hex digest to a compact intra-BuildDir component.
func shortDigestDir(digest string) string {
	if len(digest) <= shortDigestLen {
		return digest
	}
	return digest[:shortDigestLen]
}

// LocalPkgDir maps a non-empty local package relative path (e.g. "a/b") to
// a bounded, collision-resistant directory name (<slug>-<12hex>, <= 25 chars)
// so deep local package trees never accumulate into BuildDir depth.
func LocalPkgDir(rel string) string {
	return pathseg.CompactSlug(rel, "pkg")
}

// LocalBuildBase returns the directory containing <keyDir> subdirectories for
// a local package under projectDir: root "//" uses <projectDir>/build; non-root
// local packages "//<rel>" use <projectDir>/build/_pkgs/<LocalPkgDir(rel)>.
func LocalBuildBase(projectDir, pkgName string) string {
	if rel, ok := api.LocalRelPath(pkgName); ok && rel != "" {
		return filepath.Join(projectDir, "build", LocalPackagesBuildRoot, LocalPkgDir(rel))
	}
	return filepath.Join(projectDir, "build")
}

// LocalBuildDir returns the concrete per-BuildKey output directory for a local
// package under projectDir.
func LocalBuildDir(projectDir, pkgName, buildKey string) string {
	return filepath.Join(LocalBuildBase(projectDir, pkgName), KeyDir(buildKey))
}

// BuildPath joins subdir inside the build key directory under baseDir.
func BuildPath(baseDir, buildKey, subdir string) string {
	return filepath.Join(baseDir, "build", KeyDir(buildKey), subdir)
}
