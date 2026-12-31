package pipeline

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
	"github.com/spock2300/vmake/pkg/resolver"
)

type layoutInput struct {
	Local      bool
	ProjectDir string
	PkgName    string
	RecipeDir  string
	OutputBase string
	CCKey      string
	AxesKey    string
	Options    map[string]any
	Facts      LayoutFacts
	Platform   api.Platform
	Ready      bool
}

func layoutFor(in layoutInput) (build.PackageLayout, error) {
	recipeDir := in.RecipeDir
	if !in.Ready {
		return build.PackageLayout{
			Dirs:     api.PkgDirs{RecipeDir: recipeDir},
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
	dirs := api.PkgDirs{RecipeDir: recipeDir}
	if in.Local {
		base := in.ProjectDir
		if base == "" {
			base = recipeDir
		}
		dirs.BuildDir = build.LocalBuildDir(base, in.PkgName, buildKey)
	} else {
		output := filepath.Join(in.OutputBase, build.KeyDir(buildKey))
		dirs.BuildDir = filepath.Join(output, "build")
		dirs.StagingDir = filepath.Join(output, "install")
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
	if layout.Dirs.StagingDir != "" && (old == nil || old.Dirs.StagingDir != layout.Dirs.StagingDir) {
		if err := clearInstallDir(name, layout.Dirs.StagingDir); err != nil {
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
		if err := rebaseKConfigSourceDirs(s.rc.ctx, name, old.Dirs.RecipeDir, layout.Dirs.RecipeDir); err != nil {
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

type packageLayoutSource struct {
	Ready           bool
	RecipeDir       string
	OutputBase      string
	ActiveSourceDir string
	Version         string
	Commit          string
	PatchHash       string
	SourceLink      string
}

type packageLayoutRequest struct {
	Ctx             *RuntimeContext
	Name            string
	Node            *resolver.PackageNode
	Platform        api.Platform
	CCKey           string
	HasTools        bool
	BaseAxesKey     string
	GlobalFlagsHash string
	Options         map[string]any
	ResolveSource   func(ctx *RuntimeContext, name string, node *resolver.PackageNode) (packageLayoutSource, error)
}

type resolvedPackageLayout struct {
	Input           layoutInput
	Layout          build.PackageLayout
	ActiveSourceDir string
}

func projectRootForLocal(ctx *RuntimeContext, node *resolver.PackageNode) string {
	if ctx != nil {
		if ctx.Paths != nil && ctx.Paths.ProjectDir != "" {
			return ctx.Paths.ProjectDir
		}
		if ctx.WorkDir != "" {
			return ctx.WorkDir
		}
		if ctx.DepGraph != nil {
			if c := ctx.DepGraph.Containers[api.LocalContainerID]; c != nil && c.Dir != "" {
				return c.Dir
			}
		}
	}
	if node != nil && node.IsLocal() && node.Source != nil && node.Source.Dir != "" {
		cleanDir := filepath.Clean(node.Source.Dir)
		if node.RelPath == "" {
			return cleanDir
		}
		suffix := string(filepath.Separator) + filepath.FromSlash(node.RelPath)
		if strings.HasSuffix(cleanDir, suffix) {
			return strings.TrimSuffix(cleanDir, suffix)
		}
	}
	return ""
}

func resolvePackageLayout(req packageLayoutRequest) (resolvedPackageLayout, error) {
	if req.Node == nil || req.Node.Source == nil {
		return resolvedPackageLayout{}, fmt.Errorf("package %s has no source", req.Name)
	}
	src, err := req.ResolveSource(req.Ctx, req.Name, req.Node)
	if err != nil {
		return resolvedPackageLayout{}, err
	}
	ready := req.HasTools && src.Ready
	in := layoutInput{
		Local:      req.Node.IsLocal(),
		ProjectDir: projectRootForLocal(req.Ctx, req.Node),
		PkgName:    req.Name,
		RecipeDir:  src.RecipeDir,
		OutputBase: src.OutputBase,
		Platform:   req.Platform,
		Ready:      ready,
	}
	if ready {
		kconfigHash, err := packageKConfigHash(req.Ctx, req.Name)
		if err != nil {
			return resolvedPackageLayout{}, err
		}
		axesKey := req.BaseAxesKey
		if isHostPackage(req.Ctx, req.Name) {
			axesKey = api.BuildAxesKeySignature(api.BindHostBuildAxes())
		}
		in.CCKey = req.CCKey
		in.AxesKey = axesKey
		in.Options = req.Options
		in.Facts = LayoutFacts{
			Version:     src.Version,
			Commit:      src.Commit,
			PatchHash:   src.PatchHash,
			SourceLink:  src.SourceLink,
			FlagsHash:   packageFlagsHash(req.Ctx, req.GlobalFlagsHash, req.Name, req.Node),
			KConfigHash: kconfigHash,
		}
	}
	layout, err := layoutFor(in)
	if err != nil {
		return resolvedPackageLayout{}, err
	}
	return resolvedPackageLayout{
		Input:           in,
		Layout:          layout,
		ActiveSourceDir: src.ActiveSourceDir,
	}, nil
}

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

func (s *sourceStage) liveLayoutSource(ctx *RuntimeContext, name string, node *resolver.PackageNode) (packageLayoutSource, error) {
	facts, err := s.layoutFactsFor(name)
	if err != nil {
		return packageLayoutSource{}, err
	}
	if node.IsLocal() {
		return packageLayoutSource{
			Ready:      true,
			RecipeDir:  node.Source.Dir,
			Commit:     facts.Commit,
			SourceLink: facts.SourceLink,
		}, nil
	}
	store := s.sourceStore()
	if store == nil {
		return packageLayoutSource{}, fmt.Errorf("package %s has no source store", name)
	}
	recipeDir := packageRecipeDir(ctx, name, node)
	if node.IsNative() && s.containerTrees[node.Container] != "" {
		base := s.containerTrees[node.Container]
		if node.RelPath != "" {
			recipeDir = filepath.Join(base, filepath.FromSlash(node.RelPath))
		} else {
			recipeDir = base
		}
	}
	return packageLayoutSource{
		Ready:      true,
		RecipeDir:  recipeDir,
		OutputBase: store.OutputDir(name),
		Version:    facts.Version,
		Commit:     facts.Commit,
		PatchHash:  facts.PatchHash,
		SourceLink: facts.SourceLink,
	}, nil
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
	baseAxesKey := ""
	if ready {
		ccKey = tools.CCKey()
		baseAxesKey = s.rc.cfg.axesKey()
	}
	res, err := resolvePackageLayout(packageLayoutRequest{
		Ctx:             s.rc.ctx,
		Name:            name,
		Node:            node,
		Platform:        platform,
		CCKey:           ccKey,
		HasTools:        ready,
		BaseAxesKey:     baseAxesKey,
		GlobalFlagsHash: s.rc.globalFlagsHash,
		Options:         s.conf.allPkgOptions[name],
		ResolveSource:   s.liveLayoutSource,
	})
	if err != nil {
		return build.PackageLayout{}, err
	}
	return res.Layout, nil
}

// clearRemoteInstallDirs removes stale published files from remote package
// install staging before OnBuild runs. Buildscript text no longer rotates the
// build directory, so files published by a previous script must not survive
// when the script stops declaring them.
func clearRemoteInstallDirs(layouts map[string]*build.PackageLayout) error {
	for _, name := range slices.Sorted(maps.Keys(layouts)) {
		layout := layouts[name]
		if layout == nil || layout.Dirs.StagingDir == "" {
			continue
		}
		if err := clearInstallDir(name, layout.Dirs.StagingDir); err != nil {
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
