package pipeline

import (
	"fmt"
	"path/filepath"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
)

func localPkgKeyFromParts(ccKey, mode string, opts map[string]any, globalFlagsHash, commit string) pkgKey {
	return newLocalPkgKey(ccKey, mode, opts, LayoutFacts{Commit: commit, FlagsHash: globalFlagsHash})
}

func remotePkgKeyFromParts(ccKey, mode string, opts map[string]any, version, commit, globalFlagsHash, patchHash string) pkgKey {
	return newRemotePkgKey(ccKey, mode, opts, LayoutFacts{
		Version:   version,
		Commit:    commit,
		FlagsHash: globalFlagsHash,
		PatchHash: patchHash,
	})
}

func (k pkgKey) buildKey() string {
	key, _ := build.BuildKeyE(k.ccKey, k.axesKey, k.options, k.extra)
	return key
}

func makeLocalPkgDirs(projectDir, pkgName, scriptDir string, key pkgKey) *api.PkgDirs {
	return &api.PkgDirs{
		RecipeDir: scriptDir,
		BuildDir:  build.LocalBuildDir(projectDir, pkgName, key.buildKey()),
	}
}

func makeRemotePkgDirs(pkgRoot, member string, key pkgKey) *api.PkgDirs {
	member = filepath.ToSlash(member)
	memberKey := "root"
	if member != "" {
		memberKey = filepath.ToSlash(member)
	}
	output := filepath.Join(pkgRoot, "out", memberKey, build.KeyDir(key.buildKey()))
	return &api.PkgDirs{
		RecipeDir:  filepath.Join(pkgRoot, "src", filepath.FromSlash(member)),
		BuildDir:   filepath.Join(output, "build"),
		StagingDir: filepath.Join(output, "install"),
	}
}

func (s *sourceStage) selectPackageSource(name string) error {
	if s.rc.ctx.DepGraph.Packages[name] == nil {
		return fmt.Errorf("package %s has no source placement", name)
	}
	return s.selectPackageSourceRoot(name)
}
