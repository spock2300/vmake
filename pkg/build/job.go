package build

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/toolchain"
)

type PackageSpec struct {
	Pkg                     *api.Package
	Layout                  *PackageLayout
	Info                    *PkgInfo
	BuildCtx                *api.BuildContext
	SourceDir               string
	WorkspaceDir            string
	Toolchain               *toolchain.Toolchain
	Platform                api.Platform
	Host                    bool
	CompilerIndependent     bool
	DefaultVisibilityHidden bool
}

func (p PackageSpec) recipeDir() string {
	if p.Info != nil {
		return p.Info.RecipeDir
	}
	return ""
}

func (p PackageSpec) publishSourceDir() string {
	if p.SourceDir != "" {
		return p.SourceDir
	}
	return p.recipeDir()
}

func layoutHasInfo(layout *PackageLayout) bool {
	return layout != nil && (layout.Dirs.RecipeDir != "" || layout.Ready || layout.BuildKey != "")
}

// ApplyExplicitStagingDir synchronizes an explicitly configured staging
// directory from bc onto spec.Info without attaching bc to spec. When
// spec.Info is nil, it initializes Info from spec.Layout.PkgInfo() if layout
// carries package info; pre-existing spec.Info fields other than StagingDir
// are preserved (cloned before mutation). Default/non-explicit staging
// directories leave spec untouched.
func ApplyExplicitStagingDir(spec *PackageSpec, bc *api.BuildContext) bool {
	if spec == nil || !api.BindBuildContextHasExplicitStagingDir(bc) {
		return false
	}
	dir := bc.StagingDir()
	if dir == "" {
		return false
	}
	if spec.Info == nil {
		if !layoutHasInfo(spec.Layout) {
			return false
		}
		spec.Info = spec.Layout.PkgInfo()
	} else {
		cloned := *spec.Info
		spec.Info = &cloned
	}
	spec.Info.StagingDir = dir
	return true
}

func normalizePackageSpec(name string, spec PackageSpec, graph *BuildGraph, defaultPlatform api.Platform) PackageSpec {
	if spec.Info == nil {
		if layoutHasInfo(spec.Layout) {
			spec.Info = spec.Layout.PkgInfo()
		} else {
			var ctxRecipe, ctxSource, pkgRecipe string
			if spec.BuildCtx != nil {
				ctxRecipe, ctxSource = spec.BuildCtx.RecipeDir(), spec.BuildCtx.SourceDir()
			}
			if spec.Pkg != nil {
				pkgRecipe = spec.Pkg.RecipeDir()
			}
			if dir := cmp.Or(spec.WorkspaceDir, ctxRecipe, ctxSource, pkgRecipe); dir != "" {
				spec.Info = &PkgInfo{PkgDirs: api.PkgDirs{RecipeDir: dir}}
			}
		}
	}
	if spec.SourceDir == "" && spec.BuildCtx != nil {
		if srcDir := spec.BuildCtx.SourceDir(); srcDir != "" && srcDir != spec.BuildCtx.RecipeDir() {
			spec.SourceDir = srcDir
		}
	}
	ApplyExplicitStagingDir(&spec, spec.BuildCtx)
	if spec.Platform.OS == "" && spec.Platform.Triple == "" {
		switch {
		case spec.Layout != nil && (spec.Layout.Platform.OS != "" || spec.Layout.Platform.Triple != ""):
			spec.Platform = spec.Layout.Platform
		case spec.BuildCtx != nil && (spec.BuildCtx.TargetOS() != "" || spec.BuildCtx.TargetTriple() != ""):
			spec.Platform = api.Platform{OS: spec.BuildCtx.TargetOS(), Triple: spec.BuildCtx.TargetTriple()}
		default:
			spec.Platform = defaultPlatform
		}
	}
	if spec.Platform.OS == "" && defaultPlatform.OS != "" {
		spec.Platform.OS = defaultPlatform.OS
	}
	if graph != nil && graph.PkgMeta != nil && graph.PkgMeta[name].Host {
		spec.Host = true
	}
	return spec
}

func normalizePackageSpecs(graph *BuildGraph, raw map[string]PackageSpec, defaultPlatform api.Platform) map[string]PackageSpec {
	out := make(map[string]PackageSpec, len(raw))
	for name, spec := range raw {
		out[name] = normalizePackageSpec(name, spec, graph, defaultPlatform)
	}
	if graph != nil && graph.PkgMeta != nil {
		for name, meta := range graph.PkgMeta {
			if !meta.Host {
				continue
			}
			if _, ok := out[name]; !ok {
				out[name] = PackageSpec{Host: true, Platform: defaultPlatform}
			}
		}
	}
	return out
}

type BuildEnv struct {
	Packages        map[string]PackageSpec
	GlobalFlags     [4][]string
	HostGlobalFlags [4][]string
	Session         *Session
	RootDir         string
	Jobs            int
	KeepGoing       bool
}

type BuildJob struct {
	Env              *BuildEnv
	Graph            *BuildGraph
	Closure          *TargetClosure
	BlockedTargets   map[string]bool
	Toolchain        *toolchain.Toolchain
	DefaultToolLimit ToolDemand
	Platform         api.Platform
	Axes             api.BuildAxes
	IncludeTests     bool
	Explain          bool
}

type buildProfileKey struct {
	Toolchain toolchain.Toolchain
	Platform  api.Platform
	Host      bool
	Demand    ToolDemand
}

func (j *BuildJob) Run() (*Scheduler, error) {
	if j == nil || j.Graph == nil {
		return nil, fmt.Errorf("build job has no graph")
	}
	if j.Env == nil {
		return nil, fmt.Errorf("build job has no environment")
	}
	if j.Toolchain == nil {
		return nil, fmt.Errorf("build job has no toolchain")
	}
	env := j.Env
	session := env.Session
	if session == nil {
		session = NewSession(nil)
		env.Session = session
	}
	defaultPlatform := j.Platform
	defaultPlatform.OS = defaultPlatform.OSOrHost()
	specs := normalizePackageSpecs(j.Graph, env.Packages, defaultPlatform)

	demandNodes := make([]TargetDemandNode, 0, len(j.Graph.Nodes))
	for _, node := range j.Graph.Nodes {
		spec := specs[node.PkgName]
		demandNodes = append(demandNodes, TargetDemandNode{
			Package:             node.PkgName,
			Host:                spec.Host,
			CompilerIndependent: spec.CompilerIndependent,
			Target:              node.Target,
		})
	}
	demands, baseDemand := TargetGraphToolDemands(demandNodes, j.DefaultToolLimit)
	profiles := make(map[buildProfileKey]*toolProfile)
	profileFor := func(tc *toolchain.Toolchain, platform api.Platform, host bool, demand ToolDemand) (*toolProfile, error) {
		key := buildProfileKey{Toolchain: *tc, Platform: platform, Host: host, Demand: demand}
		if prof := profiles[key]; prof != nil {
			return prof, nil
		}
		tools, err := demand.Resolve(session, tc, platform)
		if err != nil {
			return nil, err
		}
		axes, flags := j.Axes, env.GlobalFlags
		if host {
			axes, flags = api.BindHostBuildAxes(), env.HostGlobalFlags
		}
		if demand == NoCompilerTools {
			tc = nil
		}
		prof := newToolProfile(session.ctx, tc, platform, axes, flags, tools)
		profiles[key] = prof
		return prof, nil
	}
	baseProfile, err := profileFor(j.Toolchain, defaultPlatform, false, baseDemand)
	if err != nil {
		return nil, err
	}
	pkgProfiles := make(map[string]*toolProfile, len(demands))

	for _, name := range slices.Sorted(maps.Keys(demands)) {
		spec := specs[name]
		if spec.Layout == nil || !spec.Layout.Ready {
			return nil, fmt.Errorf("package %s has no ready build layout", name)
		}
		tc := spec.Toolchain
		if tc == nil {
			tc = j.Toolchain
		}
		platform := spec.Platform
		platform.OS = platform.OSOrHost()
		spec.Platform = platform
		specs[name] = spec

		prof, err := profileFor(tc, platform, spec.Host, demands[name])
		if err != nil {
			return nil, err
		}
		pkgProfiles[name] = prof
	}

	runCtx := session.ctx
	if runCtx == nil {
		runCtx = context.Background()
	}
	stats := session.Stats()
	if stats == nil {
		stats = NewBuildStats()
	}
	closure := j.Graph.ActiveClosure(ClosureOptions{IncludeTests: j.IncludeTests})
	if j.Closure != nil {
		closure = *j.Closure
	}
	scheduler := &Scheduler{
		ctx:            runCtx,
		graph:          j.Graph,
		closure:        closure,
		blockedTargets: j.BlockedTargets,
		defaultProfile: baseProfile,
		pkgProfiles:    pkgProfiles,
		packages:       specs,
		ccWriter:       NewCompileCommandsWriter(),
		pkgGenerated:   make(map[string]bool),
		rootDir:        env.RootDir,
		includeTests:   j.IncludeTests,
		numWorkers:     env.Jobs,
		keepGoing:      env.KeepGoing,
		explain:        j.Explain,
		hashes:         newFileHashCache(),
		stats:          stats,
		session:        session,
		canonCache:     newPathCanonCache(),
	}
	scheduler.auditorFor()
	err = scheduler.BuildAll()
	return scheduler, err
}
