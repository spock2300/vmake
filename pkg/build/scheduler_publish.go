package build

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/spock2300/vmake/pkg/api"
	vlog "github.com/spock2300/vmake/pkg/log"
)

func (s *Scheduler) publishTarget(resolved *ResolvedTarget, pkgInfo *PkgInfo, placement ArtifactPlacement, rebuilt bool) error {
	lock := s.publishLock(resolved.Node.PkgName)
	lock.Lock()
	defer lock.Unlock()
	t := resolved.Node.Target
	kind := placement.Kind

	if kind == api.TargetVoid || kind == api.TargetObject || placement.IsTest {
		return nil
	}

	libDir := placement.StageLibDir
	includeDir := placement.StageIncludeDir
	published := false

	if placement.OutputPath != "" {
		srcPath := resolveWorkPath(pkgInfo.SourceDir, placement.OutputPath)
		dest := filepath.Join(libDir, placement.InstallName)
		// An up-to-date action leaves an existing staged copy current without hashing.
		if info, err := os.Stat(dest); err == nil && info.Mode().IsRegular() &&
			(!rebuilt || sameFileContent(srcPath, dest)) && !implibMissingAt(placement.ImportLib, libDir) {
			vlog.Info("  SKIP (already published)")
			published = true
		}
	}

	if err := os.MkdirAll(libDir, 0755); err != nil {
		return fmt.Errorf("create lib dir: %w", err)
	}

	if placement.OutputPath != "" && !published {
		srcPath := resolveWorkPath(pkgInfo.SourceDir, placement.OutputPath)
		if _, err := os.Stat(srcPath); err == nil {
			if err := copyArtifact(srcPath, filepath.Join(libDir, placement.InstallName), nil); err != nil {
				return fmt.Errorf("install library failed: %w", err)
			}
		}
		if err := copyImportLibrary(placement.ImportLib, libDir, nil); err != nil {
			return fmt.Errorf("install import library failed: %w", err)
		}
	}

	if err := os.MkdirAll(includeDir, 0755); err != nil {
		return fmt.Errorf("create include dir: %w", err)
	}

	srcDir := s.packages[resolved.Node.PkgName].publishSourceDir()
	buildDir := resolveWorkPath(pkgInfo.SourceDir, pkgInfo.EffectiveBuildDir())
	return copyPublicIncludes(t, srcDir, buildDir, includeDir, nil)
}

// implibMissingAt reports whether a PE shared target's import library still
// needs publishing: LinkShared emitted one next to the artifact, but the
// destination directory does not have it.
func implibMissingAt(implib, destDir string) bool {
	if implib == "" {
		return false
	}
	if _, err := os.Stat(implib); err != nil {
		return false
	}
	_, err := os.Stat(filepath.Join(destDir, filepath.Base(implib)))
	return err != nil
}
