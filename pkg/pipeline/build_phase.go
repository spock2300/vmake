package pipeline

import (
	"maps"

	"github.com/spock2300/vmake/internal/buildruntime"
	"github.com/spock2300/vmake/internal/scriptcall"
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
	vlog "github.com/spock2300/vmake/pkg/log"
)

type BuildResult struct {
	filteredPlan      *MultiUnitPlan
	MultiUnit         bool
	Units             []UnitBuildResult
	Targets           []build.TargetResult
	Stats             build.StatsSnapshot
	InstallFiles      []build.InstalledFile
	AllTargets        map[string]map[string]*api.Target
	Graph             *build.BuildGraph
	PkgDirs           map[string]*api.PkgDirs
	Layouts           map[string]*build.PackageLayout
	GlobalValues      map[string]any
	TcName            string
	TargetOS          string
	Axes              api.BuildAxes
	InstalledVersions map[string]string
	BuildCtxs         map[string]*api.BuildContext
	TargetPlacements  map[string]build.ArtifactPlacement
	BuildClosure      build.TargetClosure
	InstallClosure    build.TargetClosure
}

func (r *BuildResult) ExternalStages() int {
	total := 0
	for _, buildCtx := range r.BuildCtxs {
		total += api.BindBuildContextExecutedHelperStages(buildCtx)
	}
	return total
}

type BuildOptions struct {
	IncludeTests bool
	Jobs         int
	KeepGoing    bool
	Explain      bool
	Units        []string
	Overrides    []EphemeralOverride
	Packages     []string
	Targets      []string
}

func newRunContext(ctx *RuntimeContext, opts BuildOptions, cfg *buildConfig) *runContext {
	var budget *buildruntime.Budget
	if opts.Jobs > 0 {
		budget = buildruntime.NewBudget(opts.Jobs)
	}
	return &runContext{
		ctx:     ctx,
		opts:    opts,
		cfg:     cfg,
		session: build.NewSession(ctx.Context),
		budget:  budget,
	}
}

func RunBuild(ctx *RuntimeContext, opts BuildOptions) (_ *BuildResult, err error) {
	defer scriptcall.Recover(&err)
	if ctx.Context != nil && ctx.Context.Err() != nil {
		return nil, ctx.Context.Err()
	}
	return RunMultiUnitBuild(ctx, opts)
}

func newSourceStage(rc *runContext, cfg *configStage) *sourceStage {
	return &sourceStage{
		rc:                rc,
		conf:              cfg,
		pkgDirs:           packageSourceDirs(rc.ctx),
		srcCodeDirs:       make(map[string]string),
		layouts:           make(map[string]*build.PackageLayout),
		patchHashes:       make(map[string]string),
		sourceSeeds:       make(map[string]string),
		sourceCommits:     make(map[string]string),
		sourceVersions:    make(map[string]string),
		containerCommits:  make(map[string]string),
		containerVersions: make(map[string]string),
		containerTrees:    make(map[string]string),
		offline:           rc.ctx.effectiveLockPolicy().Offline,
		locked:            rc.ctx.effectiveLockPolicy().Locked,
	}
}

func prepareConfig(rc *runContext, needed NeededSet, pre *buildPrelude) (*configStage, error) {
	var sourceNeeded NeededSet
	if pre != nil {
		sourceNeeded = pre.sourceNeeded
	} else {
		var err error
		sourceNeeded, err = resolveSourceNeeded(rc.ctx, needed)
		if err != nil {
			return nil, err
		}
	}
	if err := acquireStorageOwners(rc.ctx, unionNeededSets(needed, sourceNeeded)); err != nil {
		return nil, err
	}
	if pre != nil {
		rc.globalFlags = pre.effectiveFlags
		rc.globalFlagsHash = pre.globalFlagsHash
	} else {
		_, effective, hash := aggregateGlobalFlags(rc.ctx, needed)
		rc.globalFlags = effective
		rc.globalFlagsHash = hash
	}

	return &configStage{
		needed:        needed,
		sourceNeeded:  sourceNeeded,
		allPkgOptions: collectAllPkgOptions(rc.ctx, needed),
	}, nil
}

func prepareSourcesForLock(rc *runContext, cfg *configStage) (*sourceStage, error) {
	src := newSourceStage(rc, cfg)
	if err := src.prepareAllPackages(); err != nil {
		return nil, err
	}
	return src, nil
}

func planBuild(rc *runContext, cfg *configStage, src *sourceStage, decl *declareStage) (*planStage, error) {
	graph, err := build.NewBuildGraph(decl.allTargets, decl.pkgMetaMap)
	if err != nil {
		return nil, err
	}
	unitKey := rc.ctx.unitName
	if unitKey == "" {
		unitKey = "default"
	}
	closures, err := selectUnitClosures([]string{unitKey}, map[string]*build.BuildGraph{unitKey: graph}, rc.opts.IncludeTests, targetFilterForOptions(rc.opts))
	if err != nil {
		return nil, err
	}
	return planBuildWithGraph(rc, cfg, src, decl, graph, closures[unitKey]), nil
}

func planBuildWithGraph(rc *runContext, cfg *configStage, src *sourceStage, decl *declareStage, graph *build.BuildGraph, closures unitClosures) *planStage {
	vlog.Verbose("")
	vlog.Verbose("Build order:")
	for _, fullName := range graph.Order {
		vlog.Verbose("  - %s", fullName)
	}

	env := buildEnvironment(rc, src, decl)
	plan := &planStage{
		graph:    graph,
		closures: closures,
	}
	plan.job = &build.BuildJob{
		Env:              env,
		Graph:            graph,
		Closure:          &plan.closures.Build,
		Toolchain:        rc.cfg.Tc,
		DefaultToolLimit: rc.cfg.defaultCompilerLimit,
		Platform:         rc.cfg.Platform,
		Axes:             rc.cfg.Axes,
		IncludeTests:     rc.opts.IncludeTests,
		Explain:          rc.opts.Explain,
	}

	vlog.Info("")
	vlog.Info("Building...")

	return plan
}

func emitBuildWarnings(rc *runContext, decl *declareStage) {
	if rc == nil || rc.ctx == nil || rc.ctx.Resolver == nil || decl == nil {
		return
	}
	for _, pkgName := range rc.ctx.Resolver.GetOrder() {
		buildCtx := decl.buildCtxs[pkgName]
		if buildCtx == nil {
			continue
		}
		for _, msg := range api.BindBuildContextWarnings(buildCtx) {
			vlog.Error("%s", msg)
		}
	}
}

func executePlan(rc *runContext, cfg *configStage, src *sourceStage, decl *declareStage, plan *planStage) (*BuildResult, error) {
	emitBuildWarnings(rc, decl)
	scheduler, err := plan.job.Run()
	if scheduler == nil {
		return nil, err
	}
	stats := scheduler.Stats().Snapshot()

	return &BuildResult{
		Targets:           rc.session.TargetResults(),
		Stats:             stats,
		AllTargets:        decl.allTargets,
		Graph:             plan.graph,
		PkgDirs:           src.pkgDirs,
		Layouts:           src.layouts,
		GlobalValues:      maps.Clone(rc.cfg.GlobalValues),
		TcName:            rc.cfg.TcName,
		TargetOS:          rc.cfg.Platform.OSOrHost(),
		Axes:              rc.cfg.Axes,
		InstalledVersions: src.installedVersions(),
		BuildCtxs:         decl.buildCtxs,
		TargetPlacements:  rc.session.TargetPlacements(),
		BuildClosure:      plan.closures.Build,
		InstallClosure:    plan.closures.Install,
	}, err
}
