package build

import (
	"context"
	"fmt"
	"sort"

	"github.com/spock2300/vmake/internal/buildruntime"
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/toolchain"
)

type PackageSpec struct {
	Pkg                     *api.Package
	Layout                  *PackageLayout
	Info                    *PkgInfo
	BuildCtx                *api.BuildContext
	SrcCodeDir              string
	WorkspaceDir            string
	Toolchain               *toolchain.Toolchain
	Platform                api.Platform
	Host                    bool
	CompilerIndependent     bool
	DefaultVisibilityHidden bool
	LinkerScript            string
}

func (p PackageSpec) sourceDir() string {
	if p.Info != nil {
		return p.Info.SourceDir
	}
	return ""
}

func (p PackageSpec) publishSourceDir() string {
	if p.SrcCodeDir != "" {
		return p.SrcCodeDir
	}
	return p.sourceDir()
}

func normalizePackageSpec(name string, spec PackageSpec, graph *BuildGraph, defaultPlatform api.Platform) PackageSpec {
	if spec.Info == nil {
		switch {
		case spec.Layout != nil && (spec.Layout.Dirs.SourceDir != "" || spec.Layout.Ready || spec.Layout.BuildKey != ""):
			spec.Info = spec.Layout.PkgInfo()
		case spec.WorkspaceDir != "":
			spec.Info = &PkgInfo{PkgDirs: api.PkgDirs{SourceDir: spec.WorkspaceDir}}
		case spec.BuildCtx != nil && spec.BuildCtx.RecipeDir() != "":
			spec.Info = &PkgInfo{PkgDirs: api.PkgDirs{SourceDir: spec.BuildCtx.RecipeDir()}}
		case spec.BuildCtx != nil && spec.BuildCtx.SourceDir() != "":
			spec.Info = &PkgInfo{PkgDirs: api.PkgDirs{SourceDir: spec.BuildCtx.SourceDir()}}
		case spec.Pkg != nil && spec.Pkg.RecipeDir() != "":
			spec.Info = &PkgInfo{PkgDirs: api.PkgDirs{SourceDir: spec.Pkg.RecipeDir()}}
		}
	}
	if spec.SrcCodeDir == "" && spec.BuildCtx != nil {
		if srcDir := spec.BuildCtx.SourceDir(); srcDir != "" && srcDir != spec.BuildCtx.RecipeDir() {
			spec.SrcCodeDir = srcDir
		}
	}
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
	if spec.LinkerScript == "" && spec.BuildCtx != nil {
		spec.LinkerScript = api.BindBuildContextProvidedLinkerScript(spec.BuildCtx)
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
	Budget          *buildruntime.Budget
}

type BuildJob struct {
	Env              *BuildEnv
	Graph            *BuildGraph
	Closure          *TargetClosure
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

	demands := make(map[string]ToolDemand)
	for _, node := range j.Graph.Nodes {
		demand, ok := demands[node.PkgName]
		if !ok {
			spec := specs[node.PkgName]
			demand = PackageToolDemand(spec.Host, spec.CompilerIndependent)
		}
		demands[node.PkgName] = demand.withTarget(node.Target)
	}
	baseDemand := j.DefaultToolLimit
	if len(demands) > 0 {
		graphDemand := NoCompilerTools
		for _, demand := range demands {
			graphDemand = graphDemand.Including(demand)
		}
		baseDemand = graphDemand.limitedTo(j.DefaultToolLimit)
	}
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

	names := make([]string, 0, len(demands))
	for name := range demands {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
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
		generation:     make(map[string]*packageGeneration),
	}
	if env.Budget != nil && env.Budget.Gate != nil {
		scheduler.gate = env.Budget.Gate
	}
	scheduler.auditorFor()
	err = scheduler.BuildAll()
	return scheduler, err
}
