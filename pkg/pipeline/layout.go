package pipeline

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
)

type layoutInput struct {
	Local      bool
	SourceDir  string
	OutputBase string
	CCKey      string
	AxesKey    string
	Options    map[string]any
	Facts      LayoutFacts
	Platform   api.Platform
	Ready      bool
}

func layoutFor(in layoutInput) (build.PackageLayout, error) {
	sourceDir := in.SourceDir
	if !in.Ready {
		return build.PackageLayout{
			Dirs:     api.PkgDirs{SourceDir: sourceDir},
			Platform: in.Platform,
			Ready:    false,
		}, nil
	}
	var key pkgKey
	if in.Local {
		key = newLocalPkgKey(in.CCKey, in.AxesKey, in.Options, in.Facts)
	} else {
		key = newRemotePkgKey(in.CCKey, in.AxesKey, in.Options, in.Facts)
	}
	buildKey, err := key.buildKeyE()
	if err != nil {
		return build.PackageLayout{}, err
	}
	dirs := api.PkgDirs{SourceDir: sourceDir}
	if in.Local {
		dirs.BuildDir = build.BuildPath(sourceDir, buildKey, "")
	} else {
		output := filepath.Join(in.OutputBase, build.KeyDir(buildKey))
		dirs.BuildDir = filepath.Join(output, "build")
		dirs.InstallDir = filepath.Join(output, "install")
	}
	return build.PackageLayout{
		Dirs:     dirs,
		BuildKey: buildKey,
		Platform: in.Platform,
		Ready:    true,
	}, nil
}

func (s *sourceStage) setLayout(name string, layout build.PackageLayout) {
	value := layout
	s.layouts[name] = &value
	s.pkgDirs[name] = &value.Dirs
}

func (s *sourceStage) setPackageLayout(name string) error {
	tools, err := s.rc.toolsForPackage(name)
	if err != nil {
		return err
	}
	layout, err := s.makeLayout(name, tools)
	if err != nil {
		return err
	}
	s.setLayout(name, layout)
	return nil
}

func (s *sourceStage) rebindLayout(name string, layout build.PackageLayout) error {
	old := s.layouts[name]
	if old == nil {
		if dirs := s.pkgDirs[name]; dirs != nil {
			old = &build.PackageLayout{Dirs: *dirs}
		}
	}
	changed := old == nil || old.BuildKey != layout.BuildKey || old.Dirs != layout.Dirs
	s.setLayout(name, layout)
	if err := s.preparePackageWorkspace(name); err != nil {
		return err
	}
	if !changed {
		return nil
	}
	if layout.Dirs.InstallDir != "" && (old == nil || old.Dirs.InstallDir != layout.Dirs.InstallDir) {
		if err := clearInstallDir(name, layout.Dirs.InstallDir); err != nil {
			return err
		}
	}
	hash, err := patchHashForNode(name, s.rc.ctx.DepGraph.Packages[name])
	if err != nil {
		return err
	}
	if hash != s.patchHashes[name] {
		return fmt.Errorf("apply patches for %s: patch inputs changed during build; run the build again", name)
	}
	if old != nil {
		if err := rebaseKConfigSourceDirs(s.rc.ctx, name, old.Dirs.SourceDir, layout.Dirs.SourceDir); err != nil {
			return err
		}
	}
	return restoreKConfigFiles(s.rc.ctx, s.pkgDirs, map[string]bool{name: true})
}

func joinVersion(base, sub string) string {
	if base != "" && sub != "" {
		return base + "+" + sub
	}
	if sub != "" {
		return sub
	}
	return base
}

// layoutFactsFor derives the layout facts from live source state; the
// inspection derives the same value from the lock.
func (s *sourceStage) layoutFactsFor(name string) (LayoutFacts, error) {
	node := s.rc.ctx.DepGraph.Packages[name]
	facts := LayoutFacts{
		FlagsHash: packageFlagsHash(s.rc.ctx, s.rc.globalFlagsHash, name, node),
	}
	if node != nil && node.Source != nil && node.Source.Link != nil {
		facts.SourceLink = node.Source.Link.Path
	}
	if node == nil || node.IsLocal() {
		facts.Commit = s.sourceCommits[name]
		return facts, nil
	}
	facts.PatchHash = s.patchHashes[name]
	if node.IsNative() {
		cID := node.Container
		c := s.rc.ctx.DepGraph.Containers[cID]
		version := s.containerVersions[cID]
		commit := s.containerCommits[cID]
		if version == "" && c != nil {
			version = c.Version
		}
		if commit == "" && c != nil {
			commit = c.Commit
		}
		if node.HasOwnGit() {
			version = joinVersion(version, s.sourceVersions[name])
		}
		facts.Version = version
		facts.Commit = s.packageCommitKey(name, commit)
		return facts, nil
	}
	facts.Version = s.sourceVersions[name]
	facts.Commit = s.sourceCommits[name]
	return facts, nil
}

func (s *sourceStage) makeLayout(name string, tools *build.ResolvedTools) (build.PackageLayout, error) {
	node := s.rc.ctx.DepGraph.Packages[name]
	if node == nil || node.Source == nil {
		return build.PackageLayout{}, fmt.Errorf("package %s has no source", name)
	}
	platform, err := PackagePlatform(s.rc.ctx, name)
	if err != nil {
		return build.PackageLayout{}, fmt.Errorf("package %s platform: %w", name, err)
	}
	ready := tools != nil && s.rc.cfg != nil
	ccKey := ""
	axesKey := ""
	var material LayoutFacts
	if ready {
		var err error
		material, err = s.layoutFactsFor(name)
		if err != nil {
			return build.PackageLayout{}, err
		}
		material.KConfigHash, err = packageKConfigHash(s.rc.ctx, name)
		if err != nil {
			return build.PackageLayout{}, err
		}
		ccKey = tools.CCKey()
		if isHostPackage(s.rc.ctx, name) {
			axesKey = api.BuildAxesKeySignature(api.BindHostBuildAxes())
		} else {
			axesKey = s.rc.cfg.axesKey()
		}
	}
	if node.IsLocal() {
		return layoutFor(layoutInput{
			Local:     true,
			SourceDir: node.Source.Dir,
			CCKey:     ccKey,
			AxesKey:   axesKey,
			Options:   s.conf.allPkgOptions[name],
			Facts:     material,
			Platform:  platform,
			Ready:     ready,
		})
	}
	store := s.sourceStore()
	if store == nil {
		return build.PackageLayout{}, fmt.Errorf("package %s has no source store", name)
	}
	recipeDir := packageRecipeDir(s.rc.ctx, name, node)
	if node.IsNative() && s.containerTrees[node.Container] != "" {
		base := s.containerTrees[node.Container]
		if node.RelPath != "" {
			recipeDir = filepath.Join(base, filepath.FromSlash(node.RelPath))
		} else {
			recipeDir = base
		}
	} else if node.IsRegistry() && s.sourceSeeds[name] != "" {
		recipeDir = s.sourceSeeds[name]
	}
	return layoutFor(layoutInput{
		SourceDir:  recipeDir,
		OutputBase: store.OutputDir(name),
		CCKey:      ccKey,
		AxesKey:    axesKey,
		Options:    s.conf.allPkgOptions[name],
		Facts:      material,
		Platform:   platform,
		Ready:      ready,
	})
}

// clearRemoteInstallDirs removes stale published files from remote package
// install staging before OnBuild runs. Buildscript text no longer rotates the
// build directory, so files published by a previous script must not survive
// when the script stops declaring them.
func clearRemoteInstallDirs(layouts map[string]*build.PackageLayout) error {
	for _, name := range slices.Sorted(maps.Keys(layouts)) {
		layout := layouts[name]
		if layout == nil || layout.Dirs.InstallDir == "" {
			continue
		}
		if err := clearInstallDir(name, layout.Dirs.InstallDir); err != nil {
			return err
		}
	}
	return nil
}

func clearInstallDir(name, dir string) error {
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("clear install dir for %s: %w", name, err)
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("create install dir for %s: %w", name, err)
	}
	return nil
}
