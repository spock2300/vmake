package build

import (
	"fmt"
	"path/filepath"

	"github.com/spock2300/vmake/internal/fs"
	"github.com/spock2300/vmake/pkg/api"
)

// ArtifactPlacement is the single description of where a target's output is
// staged and installed. Publish and install consume it instead of recomputing
// the same paths from PkgInfo/PkgInstallInfo.
type ArtifactPlacement struct {
	OutputPath      string
	VoidOutputs     []string
	ImportLib       string
	StageLibDir     string
	StageIncludeDir string
	InstallSubdir   string
	InstallName     string
	PostLinkOutputs []string
	Kind            api.TargetKind
	NoInstall       bool
	IsTest          bool
}

func NewPkgInfo(dirs api.PkgDirs, buildKey string) *PkgInfo {
	return &PkgInfo{PkgDirs: dirs, BuildKey: buildKey}
}

func primaryPlacement(target *api.Target, pkgInfo *PkgInfo, targetOS string) (name, path string) {
	name = targetFilename(target.Kind(), target.Name(), targetOS)
	return name, pkgInfo.OutputPath(name)
}

func PlacementFor(target *api.Target, pkgInfo *PkgInfo, targetOS string) (ArtifactPlacement, error) {
	kind := target.Kind()
	placement := ArtifactPlacement{
		Kind:      kind,
		NoInstall: api.BindTargetNoInstall(target),
		IsTest:    target.IsTest(),
	}
	if pkgInfo == nil {
		return placement, fmt.Errorf("target %s: no package build information", target.Name())
	}
	if pkgInfo.BuildDir != "" && !filepath.IsAbs(pkgInfo.BuildDir) {
		return placement, fmt.Errorf("target %s: build directory %q is not absolute", target.Name(), pkgInfo.BuildDir)
	}
	placement.InstallName, placement.OutputPath = primaryPlacement(target, pkgInfo, targetOS)
	if placement.OutputPath != "" {
		placement.PostLinkOutputs = postLinkOutputPaths(target, pkgInfo.RecipeDir, placement.OutputPath)
		if target.Prebuilt() == "" {
			placement.ImportLib = importLibraryPath(pkgInfo.ResolvePath(placement.OutputPath), targetOS, kind)
		}
	}
	if kind == api.TargetVoid {
		for _, rawOut := range api.BindTargetVoidOutputs(target) {
			resolved := filepath.Clean(pkgInfo.ResolveOutputPath(rawOut))
			if resolved != "" {
				placement.VoidOutputs = append(placement.VoidOutputs, resolved)
			}
		}
		placement.VoidOutputs = unique(placement.VoidOutputs)
	}
	if pkgInfo.StagingDir != "" {
		if !filepath.IsAbs(pkgInfo.StagingDir) {
			return placement, fmt.Errorf("target %s: staging directory %q is not absolute", target.Name(), pkgInfo.StagingDir)
		}
		placement.StageLibDir = filepath.Join(pkgInfo.StagingDir, "lib")
		placement.StageIncludeDir = filepath.Join(pkgInfo.StagingDir, "include")
	}
	placement.InstallSubdir = target.InstallDir()
	if placement.InstallSubdir == "" {
		placement.InstallSubdir = kind.InstallDir()
	}
	return placement, nil
}

func (p ArtifactPlacement) ImportLibPath() string { return p.ImportLib }

// Use the same output paths for reporting and filtered install ownership.
func (p ArtifactPlacement) outputFiles(recipeDir string) []string {
	if p.Kind == api.TargetVoid {
		return unique(append(append([]string{}, p.VoidOutputs...), p.PostLinkOutputs...))
	}
	outputs := []string{}
	if p.Kind != api.TargetObject {
		outputs = append(outputs, resolveWorkPath(recipeDir, p.OutputPath))
	}
	return append(outputs, p.PostLinkOutputs...)
}

func (p ArtifactPlacement) StagedLibPath() string {
	if p.StageLibDir == "" {
		return ""
	}
	return filepath.Join(p.StageLibDir, p.InstallName)
}

func (p ArtifactPlacement) StagedImportLibPath() string {
	if p.StageLibDir == "" || p.ImportLib == "" {
		return ""
	}
	return filepath.Join(p.StageLibDir, filepath.Base(p.ImportLib))
}

func (p ArtifactPlacement) resolveInstallDestination(prefix, name string) (string, error) {
	return fs.ResolveInstallDestination(prefix, p.InstallSubdir, name)
}

func (p ArtifactPlacement) InstallDirPath(prefix string) string {
	subdir := p.InstallSubdir
	if subdir == "" {
		return prefix
	}
	return filepath.Join(prefix, subdir)
}

func (p ArtifactPlacement) StagedIncludeDir() string { return p.StageIncludeDir }

func (p ArtifactPlacement) RelInstallPath() string {
	if p.InstallName == "" {
		return ""
	}
	return filepath.ToSlash(filepath.Join(p.InstallDirPath("."), p.InstallName))
}

func (p ArtifactPlacement) InstallPath(prefix string) string {
	if prefix == "" || p.InstallSubdir == "" {
		return ""
	}
	return filepath.Join(p.InstallDirPath(prefix), p.InstallName)
}

func (s *Scheduler) placementFor(node *BuildNode, pkgInfo *PkgInfo) (ArtifactPlacement, error) {
	if s.session != nil {
		if placement, ok := s.session.targetOutcomeForPlacement(node.FullName, pkgInfo.BuildKey); ok {
			return placement, nil
		}
	}
	return PlacementFor(node.Target, pkgInfo, s.targetOS(node.PkgName))
}
