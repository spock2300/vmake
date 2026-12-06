package pipeline

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"

	"github.com/spock2300/vmake/internal/buildruntime"
	"github.com/spock2300/vmake/internal/scriptcall"
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
	vlog "github.com/spock2300/vmake/pkg/log"
)

type BuildResult struct {
	MultiUnit        bool
	Units            []UnitBuildResult
	Targets          []build.TargetResult
	Stats            build.StatsSnapshot
	InstallFiles     []build.InstalledFile
	AllTargets       map[string]map[string]*api.Target
	Graph            *build.BuildGraph
	PkgDirs          map[string]*api.PkgDirs
	Layouts          map[string]*build.PackageLayout
	GlobalValues     map[string]any
	TcName           string
	TargetOS         string
	Axes             api.BuildAxes
	InstalledPkgs    map[string]*api.InstalledPackage
	BuildCtxs        map[string]*api.BuildContext
	TargetPlacements map[string]build.ArtifactPlacement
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
}

func newRunContext(ctx *RuntimeContext, opts BuildOptions, cfg *buildConfig) *runContext {
	var budget *buildruntime.Budget
	if opts.Jobs > 0 {
		budget = &buildruntime.Budget{Jobs: opts.Jobs}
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
	if (ctx.ResolvedConfig != nil && ctx.ResolvedConfig.MultiUnit) || len(opts.Units) > 0 {
		return RunMultiUnitBuild(ctx, opts)
	}
	if opts.Jobs < 0 {
		return nil, fmt.Errorf("jobs must be non-negative")
	}
	if opts.Jobs == 0 {
		opts.Jobs = runtime.NumCPU()
	}
	pre, err := prepareBuild(ctx, preludeOptions{
		filterDeps:    true,
		freezeDeps:    true,
		logFilter:     true,
		resolveChip:   true,
		resolveConfig: true,
	})
	if err != nil {
		return nil, err
	}
	rc := newRunContext(ctx, opts, pre.cfg)
	return runStages(rc, pre)
}

// runStages is the single composition of the build's stages; RunBuild and
// tests enter it instead of re-assembling the chain.
func runStages(rc *runContext, pre *buildPrelude) (*BuildResult, error) {
	conf, err := prepareConfig(rc, pre.needed, pre)
	if err != nil {
		return nil, err
	}

	src, err := prepareSources(rc, conf)
	if err != nil {
		return nil, err
	}

	decl, err := declareTargets(rc, conf, src)
	if err != nil {
		return nil, err
	}

	plan, err := planBuild(rc, conf, src, decl)
	if err != nil {
		return nil, err
	}

	return executePlan(rc, conf, src, decl, plan)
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
	if err := acquireStorageOwners(rc.ctx, needed); err != nil {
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

func prepareSources(rc *runContext, cfg *configStage) (*sourceStage, error) {
	src, err := prepareSourcesForLock(rc, cfg)
	if err != nil {
		return nil, err
	}
	if err := src.applyPatchesToNeeded(); err != nil {
		return nil, err
	}
	if src.locked {
		if err := src.verifyLocked(); err != nil {
			return nil, err
		}
	} else if err := src.writeLockfile(); err != nil {
		return nil, err
	}
	if err := src.restoreKConfigs(); err != nil {
		return nil, err
	}
	if err := clearRemoteInstallDirs(src.layouts); err != nil {
		return nil, err
	}
	if err := os.Remove(filepath.Join(rc.ctx.Paths.ProjectDir, "build", "compile_commands.json")); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	return src, nil
}

func declareTargets(rc *runContext, cfg *configStage, src *sourceStage) (*declareStage, error) {
	decl := &declareStage{
		rc:           rc,
		conf:         cfg,
		source:       src,
		bindings:     make(map[string]*packageBinding),
		declarations: make(map[string]uint8),
	}
	if err := decl.executeOnBuild(); err != nil {
		return nil, err
	}
	decl.logResults()
	return decl, nil
}

func planBuild(rc *runContext, cfg *configStage, src *sourceStage, decl *declareStage) (*planStage, error) {
	graph, err := build.NewBuildGraph(decl.allTargets, decl.pkgMetaMap)
	if err != nil {
		return nil, err
	}

	vlog.Verbose("")
	vlog.Verbose("Build order:")
	for _, fullName := range graph.Order {
		vlog.Verbose("  - %s", fullName)
	}

	env := buildEnvironment(rc, cfg, src, decl)
	job := &build.BuildJob{
		Env:          env,
		Graph:        graph,
		Toolchain:    rc.cfg.Tc,
		Platform:     rc.cfg.Platform,
		Axes:         rc.cfg.Axes,
		IncludeTests: rc.opts.IncludeTests,
		Explain:      rc.opts.Explain,
	}

	vlog.Info("")
	vlog.Info("Building...")

	return &planStage{
		graph: graph,
		job:   job,
	}, nil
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
		Targets:          rc.session.TargetResults(),
		Stats:            stats,
		AllTargets:       decl.allTargets,
		Graph:            plan.graph,
		PkgDirs:          src.pkgDirs,
		Layouts:          src.layouts,
		GlobalValues:     maps.Clone(rc.cfg.GlobalValues),
		TcName:           rc.cfg.TcName,
		TargetOS:         rc.cfg.Platform.OSOrHost(),
		Axes:             rc.cfg.Axes,
		InstalledPkgs:    src.installedPkgs(),
		BuildCtxs:        decl.buildCtxs,
		TargetPlacements: rc.session.TargetPlacements(),
	}, err
}
