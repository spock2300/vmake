package pipeline

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"

	"github.com/spock2300/vmake/internal/buildruntime"
	"github.com/spock2300/vmake/internal/scriptcall"
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/kconfig"
	vlog "github.com/spock2300/vmake/pkg/log"
)

type BuildUnitState struct {
	Name      string
	Install   bool
	Roots     []string
	Spec      *config.ResolvedUnit
	Ctx       *RuntimeContext
	Prelude   *buildPrelude
	RC        *runContext
	Conf      *configStage
	Source    *sourceStage
	Decl      *declareStage
	Plan      *planStage
	DependsOn []string
	Result    *BuildResult
}

type MultiUnitPlan struct {
	RootCtx       *RuntimeContext
	Resolved      *config.ResolvedProjectConfig
	MultiUnit     bool
	Session       *build.Session
	Budget        *buildruntime.Budget
	Opts          BuildOptions
	Units         map[string]*BuildUnitState
	Active        []string
	UnitDeps      map[string][]string
	absentOutputs map[outputProbe]error
}

// unitError keeps single-unit errors unwrapped so BuildRun's messages stay
// identical to the former single-unit path.
func (p *MultiUnitPlan) unitError(unit string, err error) error {
	if p == nil || !p.MultiUnit {
		return err
	}
	return fmt.Errorf("unit %q: %w", unit, err)
}

type UnitBuildResult struct {
	Name             string
	Install          bool
	Roots            []string
	DependsOn        []string
	TcName           string
	TargetOS         string
	Axes             api.BuildAxes
	GlobalValues     map[string]any
	Targets          []build.TargetResult
	AllTargets       map[string]map[string]*api.Target
	Graph            *build.BuildGraph
	InstallClosure   build.TargetClosure
	PkgDirs          map[string]*api.PkgDirs
	Layouts          map[string]*build.PackageLayout
	InstalledPkgs    map[string]*api.InstalledPackage
	BuildCtxs        map[string]*api.BuildContext
	TargetPlacements map[string]build.ArtifactPlacement
	Ctx              *RuntimeContext
}

type EphemeralOverride struct {
	Unit string
	Pkg  string
	Opt  string
	Raw  string
}

type OverrideError struct {
	Err error
}

func (e *OverrideError) Error() string { return e.Err.Error() }
func (e *OverrideError) Unwrap() error { return e.Err }

func BuildMultiUnitPlan(ctx *RuntimeContext, opts BuildOptions) (*MultiUnitPlan, error) {
	return buildMultiUnitPlan(ctx, opts, buildTools)
}

func buildMultiUnitPlan(ctx *RuntimeContext, opts BuildOptions, access toolchainAccess) (*MultiUnitPlan, error) {
	if ctx == nil || ctx.DepGraph == nil || ctx.Resolver == nil {
		return nil, fmt.Errorf("project dependency graph is not initialized")
	}
	resolved := ctx.ResolvedConfig
	if resolved == nil {
		u := &config.ResolvedUnit{
			Name:    config.DefaultUnitName,
			Roots:   configRootOverrides(ctx),
			Install: true,
			Config:  ctx.Config.Clone(),
		}
		resolved = &config.ResolvedProjectConfig{
			MultiUnit: false,
			Path:      ctx.ConfigPath,
			Leaf:      ctx.Config,
			Units:     []*config.ResolvedUnit{u},
			UnitMap:   map[string]*config.ResolvedUnit{config.DefaultUnitName: u},
			UnitOrder: []string{config.DefaultUnitName},
		}
	}

	if !resolved.MultiUnit && len(opts.Units) > 0 {
		return nil, ErrUnitFilterSingleUnit
	}
	for _, uName := range opts.Units {
		if _, ok := resolved.UnitMap[uName]; !ok {
			return nil, fmt.Errorf("unknown build unit %q (available: %s)", uName, strings.Join(resolved.UnitOrder, ", "))
		}
	}

	jobs := opts.Jobs
	if jobs < 0 {
		return nil, fmt.Errorf("jobs must be non-negative")
	}
	if jobs == 0 {
		jobs = runtime.NumCPU()
	}
	opts.Jobs = jobs

	plan := &MultiUnitPlan{
		RootCtx:   ctx,
		Resolved:  resolved,
		MultiUnit: resolved.MultiUnit,
		Session:   build.NewSession(ctx.Context),
		Budget:    &buildruntime.Budget{Jobs: jobs},
		Opts:      opts,
		Units:     make(map[string]*BuildUnitState, len(resolved.Units)),
		Active:    append([]string(nil), resolved.UnitOrder...),
		UnitDeps:  make(map[string][]string),
	}

	evaluated, err := ctx.Workspace().evaluate(EvaluateOptions{
		Resolved:  resolved,
		Overrides: opts.Overrides,
		LogFilter: !plan.MultiUnit,
	}, access)
	if err != nil {
		return nil, err
	}

	for _, ev := range evaluated {
		plan.Units[ev.Name] = &BuildUnitState{
			Name:    ev.Name,
			Install: ev.Install,
			Roots:   append([]string(nil), ev.Roots...),
			Spec:    ev.Spec,
			Ctx:     ev.Ctx,
			Prelude: ev.Prelude,
			RC: &runContext{
				ctx:             ev.Ctx,
				opts:            opts,
				cfg:             ev.Prelude.cfg,
				session:         plan.Session,
				budget:          plan.Budget,
				globalFlags:     ev.Prelude.effectiveFlags,
				globalFlagsHash: ev.Prelude.globalFlagsHash,
			},
			Conf: &configStage{
				needed:        ev.Prelude.needed,
				allPkgOptions: collectAllPkgOptions(ev.Ctx, ev.Prelude.needed),
			},
		}
	}

	return plan, nil
}

func newUnitRuntimeContext(root *RuntimeContext, uSpec *config.ResolvedUnit) *RuntimeContext {
	ws := root.Workspace()
	cfg := uSpec.Config.Clone()
	if cfg == nil {
		cfg = &config.ConfigFile{Version: config.ConfigVersion, Entries: make(map[string]*config.EntryConfig)}
	}
	unitCtx := &RuntimeContext{
		ws:                ws,
		Context:           root.Context,
		Locks:             root.Locks,
		WorkDir:           root.WorkDir,
		ConfigPath:        root.ConfigPath,
		ConfigDigest:      root.ConfigDigest,
		ProfileName:       root.ProfileName,
		UnitName:          uSpec.Name,
		Config:            cfg,
		ResolvedConfig:    nil,
		Resolver:          root.Resolver,
		DepGraph:          root.DepGraph,
		unitRoots:         append([]string(nil), uSpec.Roots...),
		Lock:              root.Lock,
		LockPath:          root.LockPath,
		LockPolicy:        root.LockPolicy,
		Pins:              root.Pins,
		SourceLinks:       root.SourceLinks,
		Paths:             root.Paths,
		TrustChecker:      root.TrustChecker,
		ToolchainOverride: root.ToolchainOverride,
	}
	if ws.staticCollected {
		bindWorkspaceStaticFields(unitCtx, ws)
	}
	return unitCtx
}

func RunMultiUnitBuild(ctx *RuntimeContext, opts BuildOptions) (_ *BuildResult, err error) {
	if err := kconfig.CheckRecovery(ctx.WorkDir); err != nil {
		return nil, err
	}
	defer scriptcall.Recover(&err)
	if ctx.Context != nil && ctx.Context.Err() != nil {
		return nil, ctx.Context.Err()
	}
	plan, err := BuildMultiUnitPlan(ctx, opts)
	if err != nil {
		return nil, err
	}

	if len(opts.Units) > 0 {
		closure, err := plan.newDeclarator(declaratorOptions{}).computeClosure(opts.Units)
		if err != nil {
			return nil, err
		}
		plan.Active = closure
	}

	if err := plan.prepareSharedSources(); err != nil {
		return nil, err
	}

	if err := plan.declareAllActiveUnits(); err != nil {
		return nil, err
	}

	return plan.executeActiveUnits()
}

type outputProbe struct {
	unit, pkg, target, ref, name string
	test                         bool
}

func probeFor(unit, pkg string, caller *api.Target, ref, name string) outputProbe {
	probe := outputProbe{unit: unit, pkg: pkg, ref: ref, name: name}
	if caller != nil {
		probe.target, probe.test = caller.Name(), caller.IsTest()
	}
	return probe
}

type resolvedCrossUnitTarget struct {
	parsed     *api.DepRef
	targetUnit *BuildUnitState
	target     *api.Target
}

type crossUnitTargetLookup struct {
	callerCtx     *RuntimeContext
	callerUnit    string
	callerPkg     string
	callerTarget  *api.Target
	rawRef        string
	requireTarget bool
	loadTargets   func(unitName string) (map[string]map[string]*api.Target, error)
}

func (p *MultiUnitPlan) resolveCrossUnitTarget(req crossUnitTargetLookup) (resolvedCrossUnitTarget, error) {
	parsed, err := api.ParseCrossUnitOutputRef(req.rawRef)
	if err != nil {
		return resolvedCrossUnitTarget{}, err
	}
	if parsed.Unit == req.callerUnit {
		return resolvedCrossUnitTarget{}, fmt.Errorf("unit %q cannot reference itself via %q; use an intra-unit reference instead", req.callerUnit, req.rawRef)
	}
	targetUnit := p.Units[parsed.Unit]
	if targetUnit == nil {
		return resolvedCrossUnitTarget{}, fmt.Errorf("unknown build unit %q referenced by %s (%q)", parsed.Unit, req.callerPkg, req.rawRef)
	}
	upTargets, err := req.loadTargets(parsed.Unit)
	if err != nil {
		return resolvedCrossUnitTarget{}, err
	}
	if !targetUnit.Conf.needed[parsed.Pkg] {
		return resolvedCrossUnitTarget{}, fmt.Errorf("package %q is not active in build unit %q (referenced by unit %q %s via %q)", parsed.Pkg, parsed.Unit, req.callerUnit, req.callerPkg, req.rawRef)
	}
	if err := checkPackageVisibility(targetUnit.Ctx, req.callerPkg, parsed.Pkg); err != nil {
		return resolvedCrossUnitTarget{}, err
	}
	if isHostPackage(req.callerCtx, req.callerPkg) && !isHostPackage(targetUnit.Ctx, parsed.Pkg) {
		return resolvedCrossUnitTarget{}, fmt.Errorf("host package %q in unit %q cannot depend on non-host target %q in unit %q", req.callerPkg, req.callerUnit, parsed.Pkg+":"+parsed.Target, parsed.Unit)
	}
	var upTarget *api.Target
	if upTargets != nil {
		if upPkgTargets := upTargets[parsed.Pkg]; upPkgTargets != nil {
			upTarget = upPkgTargets[parsed.Target]
			if upTarget == nil {
				return resolvedCrossUnitTarget{}, fmt.Errorf("target %q not found in package %q of build unit %q", parsed.Target, parsed.Pkg, parsed.Unit)
			}
			if upTarget.IsTest() && (req.callerTarget == nil || !req.callerTarget.IsTest()) {
				return resolvedCrossUnitTarget{}, fmt.Errorf("non-test target in unit %q (%s) cannot reference test target %q in unit %q", req.callerUnit, req.callerPkg, parsed.Pkg+":"+parsed.Target, parsed.Unit)
			}
		}
	}
	if req.requireTarget && upTarget == nil {
		return resolvedCrossUnitTarget{}, fmt.Errorf("target %q not found in package %q of build unit %q", parsed.Target, parsed.Pkg, parsed.Unit)
	}
	return resolvedCrossUnitTarget{parsed: parsed, targetUnit: targetUnit, target: upTarget}, nil
}

func (p *MultiUnitPlan) prepareSharedSources() error {
	if err := p.checkSharedSourceConsistency(); err != nil {
		return err
	}

	unionNeeded := make(NeededSet)
	for _, uName := range p.Active {
		for pkg := range p.Units[uName].Conf.needed {
			unionNeeded[pkg] = true
		}
	}

	if err := acquireStorageOwners(p.RootCtx, unionNeeded); err != nil {
		return err
	}

	unionRC := &runContext{
		ctx:             p.RootCtx,
		opts:            p.Opts,
		cfg:             p.Units[p.Active[0]].Prelude.cfg,
		session:         p.Session,
		budget:          p.Budget,
		globalFlags:     p.Units[p.Active[0]].Prelude.effectiveFlags,
		globalFlagsHash: p.Units[p.Active[0]].Prelude.globalFlagsHash,
	}
	unionConf := &configStage{
		needed:        unionNeeded,
		allPkgOptions: make(map[string]map[string]any),
	}
	sharedSrc := newSourceStage(unionRC, unionConf)
	sharedSrc.skipLayout = true
	if err := sharedSrc.prepareAllPackages(); err != nil {
		return err
	}
	if err := sharedSrc.applyPatchesToNeeded(); err != nil {
		return err
	}
	if sharedSrc.locked {
		if err := sharedSrc.verifyLocked(); err != nil {
			return err
		}
	} else if err := sharedSrc.writeLockfile(); err != nil {
		return err
	}

	if err := os.MkdirAll(filepath.Join(p.RootCtx.Paths.ProjectDir, "build"), 0755); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(p.RootCtx.Paths.ProjectDir, "build", "compile_commands.json")); err != nil && !os.IsNotExist(err) {
		return err
	}

	for _, uName := range p.Active {
		u := p.Units[uName]
		uSrc := newSourceStage(u.RC, u.Conf)
		uSrc.patchHashes = maps.Clone(sharedSrc.patchHashes)
		uSrc.sourceSeeds = maps.Clone(sharedSrc.sourceSeeds)
		uSrc.sourceCommits = maps.Clone(sharedSrc.sourceCommits)
		uSrc.sourceVersions = maps.Clone(sharedSrc.sourceVersions)
		uSrc.containerCommits = maps.Clone(sharedSrc.containerCommits)
		uSrc.containerVersions = maps.Clone(sharedSrc.containerVersions)
		uSrc.containerTrees = maps.Clone(sharedSrc.containerTrees)

		for _, name := range u.Ctx.Resolver.GetOrder() {
			if !u.Conf.needed[name] {
				continue
			}
			node := u.Ctx.DepGraph.Packages[name]
			if node == nil || node.Pkg == nil {
				continue
			}
			if rootDir := sharedSrc.pkgDirs[name]; rootDir != nil {
				uSrc.pkgDirs[name] = &api.PkgDirs{
					SourceDir: rootDir.SourceDir,
				}
			}
			if raw := sharedSrc.srcCodeDirs[name]; raw != "" {
				uSrc.srcCodeDirs[name] = raw
			}
			if err := uSrc.setPackageLayout(name); err != nil {
				return p.unitError(uName, err)
			}
			if err := uSrc.preparePackageWorkspace(name); err != nil {
				return p.unitError(uName, fmt.Errorf("prepare workspace for %s: %w", name, err))
			}
		}

		u.Source = uSrc
	}
	plan, err := p.planKConfigs(true)
	if err != nil {
		return err
	}
	for _, name := range p.Active {
		p.Units[name].Ctx.kconfigPlan = plan
	}
	return plan.restore()
}

func (p *MultiUnitPlan) checkSharedSourceConsistency() error {
	if _, err := p.planKConfigs(false); err != nil {
		return err
	}
	if len(p.Active) <= 1 {
		return nil
	}
	type pkgClaim struct {
		unit      string
		version   string
		commit    string
		patchHash string
	}
	claims := make(map[string]pkgClaim)
	for _, uName := range p.Active {
		u := p.Units[uName]
		for _, pkgName := range u.Ctx.Resolver.GetOrder() {
			if !u.Conf.needed[pkgName] {
				continue
			}
			node := u.Ctx.DepGraph.Packages[pkgName]
			if node == nil || node.Pkg == nil {
				continue
			}
			pHash, err := patchHashForNode(pkgName, node)
			if err != nil {
				return fmt.Errorf("unit %q: %w", uName, err)
			}
			ver, commit := "", ""
			if node.HasOwnGit() {
				ver, commit, _ = sourceVersionKey(u.Ctx, pkgName, node)
			} else if node.IsNative() {
				ver, commit, _ = containerVersionKey(u.Ctx, node.Container, u.Ctx.DepGraph.Containers[node.Container])
			} else if node.IsRegistry() {
				ver, commit, _ = sourceVersionKey(u.Ctx, pkgName, node)
			}
			if prev, exists := claims[pkgName]; exists {
				if prev.version != ver || prev.commit != commit {
					return fmt.Errorf("shared package %s resolves to conflicting source version/commit between unit %q (%s@%s) and unit %q (%s@%s)",
						pkgName, prev.unit, prev.version, prev.commit, uName, ver, commit)
				}
				if prev.patchHash != pHash {
					return fmt.Errorf("shared package %s has conflicting patch sets between unit %q (%s) and unit %q (%s)",
						pkgName, prev.unit, prev.patchHash, uName, pHash)
				}
			} else {
				claims[pkgName] = pkgClaim{
					unit:      uName,
					version:   ver,
					commit:    commit,
					patchHash: pHash,
				}
			}
		}
	}
	return nil
}

func (p *MultiUnitPlan) declareAllActiveUnits() error {
	activeSet := make(map[string]bool, len(p.Active))
	for _, name := range p.Active {
		activeSet[name] = true
	}

	state := make(map[string]uint8, len(p.Active))
	var stack []string
	var topoOrder []string

	var declareUnit func(unitName string) error
	declareUnit = func(unitName string) error {
		if state[unitName] == 2 {
			return nil
		}
		if state[unitName] == 1 {
			cycle := append(append([]string(nil), stack...), unitName)
			return fmt.Errorf("%w: %s", errCircularUnitDependency, strings.Join(cycle, " -> "))
		}
		u := p.Units[unitName]
		if u == nil {
			return fmt.Errorf("unknown build unit %q", unitName)
		}
		if !activeSet[unitName] {
			return fmt.Errorf("unit %q was referenced during OnBuild but excluded by --unit filter; run without --unit or run 'vmake deps sync' first", unitName)
		}

		state[unitName] = 1
		stack = append(stack, unitName)
		defer func() {
			stack = stack[:len(stack)-1]
		}()

		decl := &declareStage{
			rc:           u.RC,
			conf:         u.Conf,
			source:       u.Source,
			bindings:     make(map[string]*packageBinding),
			declarations: make(map[string]uint8),
			unitName:     unitName,
			crossUnitResolver: func(callerPkg string, callerTarget *api.Target, ref, outName string) (string, error) {
				load := p.loadLiveUnitTargets(declareUnit)
				return p.resolveCrossUnitOutput(unitName, callerPkg, callerTarget, ref, outName, func(upstream string) (map[string]map[string]*api.Target, error) {
					if !activeSet[upstream] {
						if missing := p.absentOutputs[probeFor(unitName, callerPkg, callerTarget, ref, outName)]; missing != nil {
							return nil, missing
						}
					}
					return load(upstream)
				})
			},
			crossUnitMetaResolver: func(callerPkg, ref, key string) (any, bool, error) {
				return p.resolveCrossUnitMeta(unitName, callerPkg, ref, key, declareUnit)
			},
		}
		u.Decl = decl
		if err := decl.executeOnBuild(); err != nil {
			state[unitName] = 3
			if p.MultiUnit {
				return fmt.Errorf("unit %q: %w", unitName, err)
			}
			return err
		}
		if !p.MultiUnit {
			decl.logResults()
		}
		if err := clearRemoteInstallDirs(u.Source.layouts); err != nil {
			return err
		}
		state[unitName] = 2
		topoOrder = append(topoOrder, unitName)
		return nil
	}

	sortedActive := append([]string(nil), p.Active...)
	sort.Strings(sortedActive)
	for _, uName := range sortedActive {
		if err := declareUnit(uName); err != nil {
			return err
		}
	}

	ordered, err := topoSortUnits(p.Active, p.UnitDeps)
	if err != nil {
		return err
	}
	p.Active = ordered
	for _, uName := range p.Active {
		deps := append([]string(nil), p.UnitDeps[uName]...)
		sort.Strings(deps)
		p.Units[uName].DependsOn = deps
	}
	return nil
}

func (p *MultiUnitPlan) loadLiveUnitTargets(ensureDeclared func(string) error) func(string) (map[string]map[string]*api.Target, error) {
	return func(unitName string) (map[string]map[string]*api.Target, error) {
		if err := ensureDeclared(unitName); err != nil {
			return nil, err
		}
		return p.Units[unitName].Decl.allTargets, nil
	}
}

func (p *MultiUnitPlan) resolveCrossUnitOutput(
	callerUnit, callerPkg string,
	callerTarget *api.Target,
	rawRef, outName string,
	loadTargets func(string) (map[string]map[string]*api.Target, error),
) (string, error) {
	if !p.MultiUnit {
		return "", fmt.Errorf("cross-unit reference %q is not valid in a single-unit configuration", rawRef)
	}
	res, err := p.resolveCrossUnitTarget(crossUnitTargetLookup{
		callerCtx:     p.Units[callerUnit].Ctx,
		callerUnit:    callerUnit,
		callerPkg:     callerPkg,
		callerTarget:  callerTarget,
		rawRef:        rawRef,
		requireTarget: true,
		loadTargets:   loadTargets,
	})
	if err != nil {
		return "", err
	}
	pd := res.targetUnit.Source.pkgDirs[res.parsed.Pkg]
	if pd == nil {
		return "", fmt.Errorf("build directories not available for package %q in unit %q", res.parsed.Pkg, res.parsed.Unit)
	}
	targetOS := targetOSForPackage(res.targetUnit.RC.cfg.Platform, res.targetUnit.Decl.buildCtxs[res.parsed.Pkg], res.targetUnit.Source.layouts[res.parsed.Pkg])
	outPath, err := build.ResolveTargetOutputPath(res.target, outName, pd.SourceDir, pd.BuildDir, targetOS)
	if err != nil {
		return "", err
	}
	if !slices.Contains(p.UnitDeps[callerUnit], res.parsed.Unit) {
		p.UnitDeps[callerUnit] = append(p.UnitDeps[callerUnit], res.parsed.Unit)
	}
	return outPath, nil
}

func (p *MultiUnitPlan) resolveCrossUnitMeta(
	callerUnit, callerPkg, rawRef, key string,
	ensureDeclared func(string) error,
) (any, bool, error) {
	if !p.MultiUnit {
		return nil, false, fmt.Errorf("cross-unit reference %q is not valid in a single-unit configuration", rawRef)
	}
	res, err := p.resolveCrossUnitTarget(crossUnitTargetLookup{
		callerCtx:     p.Units[callerUnit].Ctx,
		callerUnit:    callerUnit,
		callerPkg:     callerPkg,
		rawRef:        rawRef,
		requireTarget: true,
		loadTargets:   p.loadLiveUnitTargets(ensureDeclared),
	})
	if err != nil {
		return nil, false, err
	}
	if !slices.Contains(p.UnitDeps[callerUnit], res.parsed.Unit) {
		p.UnitDeps[callerUnit] = append(p.UnitDeps[callerUnit], res.parsed.Unit)
	}
	val, ok := res.target.Meta()[key]
	return val, ok, nil
}

func (p *MultiUnitPlan) executeActiveUnits() (*BuildResult, error) {
	if !p.MultiUnit {
		u := p.Units[p.Active[0]]
		graph, err := build.NewBuildGraph(u.Decl.allTargets, u.Decl.pkgMetaMap)
		if err != nil {
			return nil, err
		}
		closure := graph.ActiveClosure(build.ClosureOptions{IncludeTests: p.Opts.IncludeTests})
		closure, err = build.FilterClosure(graph, closure, p.targetFilter())
		if err != nil {
			return nil, err
		}
		plan := planBuildWithGraph(u.RC, u.Conf, u.Source, u.Decl, graph, &closure)
		u.Plan = plan
		return executePlan(u.RC, u.Conf, u.Source, u.Decl, plan)
	}

	combined := &BuildResult{
		MultiUnit:        true,
		Targets:          make([]build.TargetResult, 0),
		AllTargets:       make(map[string]map[string]*api.Target),
		PkgDirs:          make(map[string]*api.PkgDirs),
		Layouts:          make(map[string]*build.PackageLayout),
		InstalledPkgs:    make(map[string]*api.InstalledPackage),
		BuildCtxs:        make(map[string]*api.BuildContext),
		TargetPlacements: make(map[string]build.ArtifactPlacement),
		Units:            make([]UnitBuildResult, 0, len(p.Active)),
	}

	unitGraphs := make(map[string]*build.BuildGraph, len(p.Active))
	for _, uName := range p.Active {
		u := p.Units[uName]
		g, err := build.NewBuildGraph(u.Decl.allTargets, u.Decl.pkgMetaMap)
		if err != nil {
			return combined, fmt.Errorf("unit %q: %w", u.Name, err)
		}
		unitGraphs[uName] = g
	}
	buildClosures := resolveUnitClosures(p.Active, unitGraphs, p.Opts.IncludeTests)
	installClosures := resolveUnitClosures(p.Active, unitGraphs, false)
	if !p.targetFilter().Empty() {
		for _, uName := range p.Active {
			filtered, err := build.FilterClosure(unitGraphs[uName], buildClosures[uName], p.targetFilter())
			if err != nil {
				return combined, fmt.Errorf("unit %q: %w", uName, err)
			}
			buildClosures[uName] = filtered
			installFiltered, installErr := build.FilterClosure(unitGraphs[uName], installClosures[uName], p.targetFilter())
			if installErr == nil {
				installClosures[uName] = installFiltered
			} else {
				installClosures[uName] = build.TargetClosure{Active: map[string]bool{}}
			}
		}
	}

	for _, uName := range p.Active {
		u := p.Units[uName]
		vlog.Info("")
		vlog.Info("==> Building unit %s (toolchain=%s, optimization=%s, debug_info=%v, assertions=%v)",
			u.Name, u.RC.cfg.TcName, u.RC.cfg.Axes.Optimization, u.RC.cfg.Axes.DebugInfo, u.RC.cfg.Axes.Assertions)

		p.Session.ResetUnitOutcomes()
		bc := buildClosures[uName]
		plan := planBuildWithGraph(u.RC, u.Conf, u.Source, u.Decl, unitGraphs[uName], &bc)
		u.Plan = plan
		res, err := executePlan(u.RC, u.Conf, u.Source, u.Decl, plan)
		if res != nil {
			unitTargets := make([]build.TargetResult, len(res.Targets))
			for i, tr := range res.Targets {
				tr.Unit = u.Name
				unitTargets[i] = tr
				combined.Targets = append(combined.Targets, tr)
			}
			uRes := UnitBuildResult{
				Name:             u.Name,
				Install:          u.Install,
				Roots:            append([]string(nil), u.Roots...),
				DependsOn:        append([]string(nil), u.DependsOn...),
				TcName:           res.TcName,
				TargetOS:         res.TargetOS,
				Axes:             res.Axes,
				GlobalValues:     res.GlobalValues,
				Targets:          unitTargets,
				AllTargets:       res.AllTargets,
				Graph:            res.Graph,
				InstallClosure:   installClosures[uName],
				PkgDirs:          res.PkgDirs,
				Layouts:          res.Layouts,
				InstalledPkgs:    res.InstalledPkgs,
				BuildCtxs:        res.BuildCtxs,
				TargetPlacements: res.TargetPlacements,
				Ctx:              u.Ctx,
			}
			combined.Units = append(combined.Units, uRes)
			for k, v := range res.InstalledPkgs {
				if _, exists := combined.InstalledPkgs[k]; !exists {
					combined.InstalledPkgs[k] = v
				}
			}
			for k, v := range res.PkgDirs {
				combined.PkgDirs[k] = v
			}
			for k, v := range res.Layouts {
				combined.Layouts[k] = v
			}
			for k, v := range res.BuildCtxs {
				combined.BuildCtxs[u.Name+":"+k] = v
			}
			combined.Stats = p.Session.Stats().Snapshot()
		}
		if err != nil {
			return combined, fmt.Errorf("unit %q: %w", u.Name, err)
		}
	}

	return combined, nil
}

func (p *MultiUnitPlan) targetFilter() build.TargetFilter {
	return build.TargetFilter{Packages: p.Opts.Packages, Targets: p.Opts.Targets}
}

func resolveUnitClosures(unitOrder []string, graphs map[string]*build.BuildGraph, includeTests bool) map[string]build.TargetClosure {
	closures := make(map[string]build.TargetClosure, len(unitOrder))
	extraRoots := make(map[string][]string, len(unitOrder))
	for i := len(unitOrder) - 1; i >= 0; i-- {
		uName := unitOrder[i]
		g := graphs[uName]
		if g == nil {
			continue
		}
		extras := dedupeStrings(extraRoots[uName])
		sort.Strings(extras)
		c := g.ActiveClosure(build.ClosureOptions{
			IncludeTests: includeTests,
			ExtraRoots:   extras,
		})
		closures[uName] = c
		for _, cu := range c.CrossUnitDeps {
			extraRoots[cu.Unit] = append(extraRoots[cu.Unit], cu.Package+":"+cu.Target)
		}
	}
	return closures
}

func formatCrossUnitTargetOutputToken(unitName, canonicalPkg, targetName, outputName string) string {
	if outputName != "" {
		return api.BindTargetOutputTokenPrefix() + "@" + unitName + ":" + canonicalPkg + ":" + targetName + "#" + outputName + ")"
	}
	return api.BindTargetOutputTokenPrefix() + "@" + unitName + ":" + canonicalPkg + ":" + targetName + ")"
}

func topoSortUnits(units []string, deps map[string][]string) ([]string, error) {
	inSet := make(map[string]bool, len(units))
	for _, u := range units {
		inSet[u] = true
	}
	inDegree := make(map[string]int, len(units))
	dependents := make(map[string][]string, len(units))
	for _, u := range units {
		inDegree[u] = 0
	}
	for _, u := range units {
		seen := make(map[string]bool)
		for _, dep := range deps[u] {
			if !inSet[dep] || seen[dep] {
				continue
			}
			seen[dep] = true
			inDegree[u]++
			dependents[dep] = append(dependents[dep], u)
		}
	}

	var ready []string
	for _, u := range units {
		if inDegree[u] == 0 {
			ready = append(ready, u)
		}
	}
	sort.Strings(ready)

	order := make([]string, 0, len(units))
	for len(ready) > 0 {
		cur := ready[0]
		ready = ready[1:]
		order = append(order, cur)
		for _, next := range dependents[cur] {
			inDegree[next]--
			if inDegree[next] == 0 {
				ready = append(ready, next)
			}
		}
		sort.Strings(ready)
	}
	if len(order) != len(units) {
		return nil, errCircularUnitDependency
	}
	return order, nil
}
