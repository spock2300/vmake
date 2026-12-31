package pipeline

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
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
	Inactive      []string
	UnitDeps      map[string][]string
	hasConfigDeps bool
	absentOutputs map[outputProbe]error
	shared        *sourceStage
	lazyCtxs      map[string]*RuntimeContext
	lazyAccess    toolchainAccess
	lazyInspect   *InspectOptions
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
	Name              string
	Install           bool
	Roots             []string
	DependsOn         []string
	TcName            string
	TargetOS          string
	Axes              api.BuildAxes
	GlobalValues      map[string]any
	Targets           []build.TargetResult
	AllTargets        map[string]map[string]*api.Target
	Graph             *build.BuildGraph
	BuildClosure      build.TargetClosure
	InstallClosure    build.TargetClosure
	PkgDirs           map[string]*api.PkgDirs
	Layouts           map[string]*build.PackageLayout
	InstalledVersions map[string]string
	BuildCtxs         map[string]*api.BuildContext
	TargetPlacements  map[string]build.ArtifactPlacement
	Ctx               *RuntimeContext
}

type EphemeralOverride = config.SetEdit

func ParseEphemeralOverrides(flags []string) ([]EphemeralOverride, error) {
	if len(flags) == 0 {
		return nil, nil
	}
	out := make([]EphemeralOverride, 0, len(flags))
	for _, flag := range flags {
		unit, pkg, opt, raw, err := config.ParseUnitSetFlag(flag)
		if err != nil {
			return nil, err
		}
		out = append(out, EphemeralOverride{Unit: unit, Pkg: pkg, Opt: opt, Raw: raw})
	}
	return out, nil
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
	return buildMultiUnitPlanLazy(ctx, opts, access, false)
}

func buildMultiUnitPlanLazy(ctx *RuntimeContext, opts BuildOptions, access toolchainAccess, lazyOnDemand bool) (*MultiUnitPlan, error) {
	return buildMultiUnitPlanInternal(ctx, opts, access, nil, lazyOnDemand, !isMultiUnitContext(ctx))
}

func buildInspectPlan(ctx *RuntimeContext, opts ProjectInspectOptions) (*MultiUnitPlan, error) {
	inspOpts := opts.Inspect
	return buildMultiUnitPlanInternal(
		ctx,
		BuildOptions{Units: opts.Units, Overrides: opts.Overrides},
		inspOpts.toolchainAccess(),
		&inspOpts,
		true,
		false,
	)
}

func isMultiUnitContext(ctx *RuntimeContext) bool {
	return ctx != nil && ctx.ResolvedConfig != nil && ctx.ResolvedConfig.MultiUnit
}

func buildMultiUnitPlanInternal(
	ctx *RuntimeContext,
	opts BuildOptions,
	access toolchainAccess,
	inspectOpts *InspectOptions,
	lazyOnDemand bool,
	logFilter bool,
) (*MultiUnitPlan, error) {
	if ctx == nil || ctx.DepGraph == nil || ctx.Resolver == nil {
		return nil, fmt.Errorf("project dependency graph is not initialized")
	}
	resolved := ctx.ResolvedConfig
	if resolved == nil {
		resolved = defaultResolvedConfig(ctx)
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

	ws := ctx.Workspace()
	evalResolved, unitsByName, cg, err := ws.prepareUnitContexts(EvaluateOptions{
		Resolved:       resolved,
		Overrides:      opts.Overrides,
		RequestedUnits: opts.Units,
		LogFilter:      logFilter,
	})
	if err != nil {
		return nil, err
	}

	unitDeps := make(map[string][]string)
	for k, v := range cg.unitDeps {
		unitDeps[k] = slices.Clone(v)
	}

	plan := &MultiUnitPlan{
		RootCtx:       ctx,
		Resolved:      evalResolved,
		MultiUnit:     evalResolved.MultiUnit,
		Session:       build.NewSession(ctx.Context),
		Budget:        buildruntime.NewBudget(jobs),
		Opts:          opts,
		Units:         make(map[string]*BuildUnitState, len(evalResolved.Units)),
		Active:        append([]string(nil), evalResolved.UnitOrder...),
		UnitDeps:      unitDeps,
		hasConfigDeps: cg.hasEdges,
		lazyCtxs:      unitsByName,
		lazyAccess:    access,
		lazyInspect:   inspectOpts,
	}

	initialUnits := evalResolved.UnitOrder
	if lazyOnDemand && evalResolved.MultiUnit {
		if len(opts.Units) > 0 {
			reqSeeds := dedupeStrings(opts.Units)
			if cg.hasEdges {
				closure, cErr := walkUnitDepsClosure(reqSeeds, cg.unitDeps)
				if cErr != nil {
					return nil, cErr
				}
				initialUnits = closure
			} else {
				initialUnits = reqSeeds
			}
		} else {
			seeds, err := plan.deliveryUnits()
			if err != nil {
				return nil, err
			}
			if cg.hasEdges && len(cg.closure) > 0 {
				initialUnits = cg.closure
			} else {
				initialUnits = seeds
			}
		}
	}

	for _, uName := range initialUnits {
		if _, err := plan.ensureEvaluatedUnit(uName); err != nil {
			return nil, err
		}
	}

	return plan, nil
}

func (p *MultiUnitPlan) ensureEvaluatedUnit(uName string) (*BuildUnitState, error) {
	if p == nil {
		return nil, fmt.Errorf("multi-unit plan is not initialized")
	}
	if existing := p.Units[uName]; existing != nil {
		return existing, nil
	}
	if p.Resolved == nil || p.lazyCtxs == nil {
		return nil, fmt.Errorf("unknown build unit %q", uName)
	}
	uCtx := p.lazyCtxs[uName]
	if uCtx == nil {
		return nil, fmt.Errorf("unknown build unit %q", uName)
	}
	var (
		ev  *EvaluatedUnit
		err error
	)
	if p.lazyInspect != nil {
		ev, err = p.RootCtx.Workspace().evaluatePreparedInspectUnit(p.Resolved, uName, uCtx, *p.lazyInspect)
	} else {
		ev, err = p.RootCtx.Workspace().evaluatePreparedUnit(
			p.Resolved,
			uName,
			uCtx,
			!p.MultiUnit,
			p.lazyAccess,
			p.MultiUnit,
		)
	}
	if err != nil {
		return nil, err
	}
	st := &BuildUnitState{
		Name:    ev.Name,
		Install: ev.Install,
		Roots:   append([]string(nil), ev.Roots...),
		Spec:    ev.Spec,
		Ctx:     ev.Ctx,
		Prelude: ev.Prelude,
		RC: &runContext{
			ctx:             ev.Ctx,
			opts:            p.Opts,
			cfg:             ev.Prelude.cfg,
			session:         p.Session,
			budget:          p.Budget,
			globalFlags:     ev.Prelude.effectiveFlags,
			globalFlagsHash: ev.Prelude.globalFlagsHash,
		},
		Conf: &configStage{
			needed:        ev.Prelude.needed,
			sourceNeeded:  ev.Prelude.sourceNeeded,
			allPkgOptions: collectAllPkgOptions(ev.Ctx, ev.Prelude.needed),
		},
	}
	p.Units[uName] = st
	return st, nil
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
		unitName:          uSpec.Name,
		staticFacts:       ws.staticFacts,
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
		Toolchains:        root.toolchains(),
	}
	unitCtx.setEvalTiers(uSpec.Tiers)
	return unitCtx
}

// PreparedBuild is a build whose configuration, source layouts, target
// declarations, and visibility checks have completed without writing the
// lockfile, creating build/, or removing build/compile_commands.json.
type PreparedBuild struct {
	plan *MultiUnitPlan
}

// PrepareBuild runs unit configuration, package and target visibility checks,
// and source/layout preparation before any final build side effects. OnConfig,
// OnConfigureDeps, and OnBuild may run to establish the graph; package-level
// rejections stop before prepareSharedSources, while target-level rejections
// stop after declareAllActiveUnits and before finalizeSharedSources.
func PrepareBuild(ctx *RuntimeContext, opts BuildOptions) (_ *PreparedBuild, err error) {
	if err := kconfig.CheckRecovery(ctx.WorkDir); err != nil {
		return nil, err
	}
	defer scriptcall.Recover(&err)
	if ctx.Context != nil && ctx.Context.Err() != nil {
		return nil, ctx.Context.Err()
	}
	plan, err := buildMultiUnitPlanLazy(ctx, opts, buildTools, true)
	if err != nil {
		return nil, err
	}

	decl := plan.newDeclarator(declaratorOptions{})
	preflightPass := ctx.beginScriptTimingPass("OnBuild")
	if err := plan.selectActiveUnits(decl); err != nil {
		preflightPass.discard()
		return nil, err
	}
	preflightPass.emit("", "preflight", "packages", false)
	if err := plan.checkPackageVisibility(); err != nil {
		return nil, err
	}

	if err := plan.prepareSharedSources(); err != nil {
		return nil, err
	}

	if err := plan.declareAllActiveUnits(); err != nil {
		return nil, err
	}
	if err := plan.checkVisibility(); err != nil {
		return nil, err
	}
	return &PreparedBuild{plan: plan}, nil
}

func (b *PreparedBuild) Run() (_ *BuildResult, err error) {
	defer scriptcall.Recover(&err)
	if b == nil || b.plan == nil {
		return nil, fmt.Errorf("build preflight is not initialized")
	}
	if err := b.plan.finalizeSharedSources(); err != nil {
		return nil, err
	}
	result, err := b.plan.executeActiveUnits()
	if err == nil && !targetFilterForOptions(b.plan.Opts).Empty() {
		result.filteredPlan = b.plan
	}
	return result, err
}

func RunMultiUnitBuild(ctx *RuntimeContext, opts BuildOptions) (*BuildResult, error) {
	prepared, err := PrepareBuild(ctx, opts)
	if err != nil {
		return nil, err
	}
	return prepared.Run()
}

func (p *MultiUnitPlan) deliveryUnits() ([]string, error) {
	if p == nil || !p.MultiUnit || p.Resolved == nil {
		return nil, nil
	}
	var seeds []string
	for _, uName := range p.Resolved.UnitOrder {
		if u := p.Resolved.UnitMap[uName]; u != nil && u.Install {
			seeds = append(seeds, uName)
		}
	}
	if len(seeds) == 0 {
		sel := p.Resolved.Selector
		if sel == "" {
			sel = p.Resolved.Path
		}
		return nil, fmt.Errorf("config %s: multi-unit configuration has no delivery unit (at least one unit must have install: true)", sel)
	}
	return seeds, nil
}

func (p *MultiUnitPlan) resolveActiveClosure(decl *unitDeclarator) error {
	if !p.MultiUnit {
		if decl != nil {
			_, err := decl.computeClosure(p.Active)
			return err
		}
		return nil
	}
	deliverySeeds, err := p.deliveryUnits()
	if err != nil {
		return err
	}
	seeds := deliverySeeds
	if len(p.Opts.Units) > 0 {
		seeds = dedupeStrings(p.Opts.Units)
	}
	p.Inactive = nil
	if decl != nil {
		closure, err := decl.computeClosure(seeds)
		if err != nil {
			return err
		}
		p.Active = closure
		if len(p.Opts.Units) == 0 && p.Resolved != nil {
			activeSet := make(map[string]bool, len(p.Active))
			for _, uName := range p.Active {
				activeSet[uName] = true
			}
			for _, uName := range p.Resolved.UnitOrder {
				if !activeSet[uName] {
					p.Inactive = append(p.Inactive, uName)
				}
			}
		}
		return nil
	}
	if p.hasConfigDeps {
		closure, err := walkUnitDepsClosure(seeds, p.UnitDeps)
		if err != nil {
			return err
		}
		p.Active = closure
		if len(p.Opts.Units) == 0 && p.Resolved != nil {
			activeSet := make(map[string]bool, len(p.Active))
			for _, uName := range p.Active {
				activeSet[uName] = true
			}
			for _, uName := range p.Resolved.UnitOrder {
				if !activeSet[uName] {
					p.Inactive = append(p.Inactive, uName)
				}
			}
		}
		return nil
	}
	if len(p.Opts.Units) > 0 {
		p.Active = seeds
	} else if p.Resolved != nil {
		p.Active = append([]string(nil), p.Resolved.UnitOrder...)
	}
	return nil
}

func (p *MultiUnitPlan) selectActiveUnits(decl *unitDeclarator) error {
	if !p.MultiUnit {
		return p.resolveActiveClosure(decl)
	}
	unitsToValidate := p.Active
	if len(p.Opts.Units) > 0 {
		unitsToValidate = dedupeStrings(p.Opts.Units)
	} else if p.Resolved != nil {
		if _, err := p.deliveryUnits(); err != nil {
			return err
		}
		unitsToValidate = p.Resolved.UnitOrder
	}
	validated := make(map[string]bool, len(unitsToValidate))
	for _, name := range unitsToValidate {
		u := p.Units[name]
		if u == nil {
			continue
		}
		if err := validateOptionKeys(u.Ctx, u.Conf.needed); err != nil {
			return p.unitError(name, err)
		}
		validated[name] = true
	}
	if err := p.resolveActiveClosure(decl); err != nil {
		return err
	}
	for _, name := range p.Active {
		if validated[name] {
			continue
		}
		if u := p.Units[name]; u != nil {
			if err := validateOptionKeys(u.Ctx, u.Conf.needed); err != nil {
				return p.unitError(name, err)
			}
		}
	}
	return nil
}

// Extra installs can reference any package or unit. Include declarations
// from skipped units and retain selected dependencies even when their own
// unit does not publish directly.
func (p *MultiUnitPlan) installOutputs() (build.InstallOutputs, error) {
	outputs := make(build.InstallOutputs)
	for _, name := range p.Active {
		u := p.Units[name]
		for pkg, targets := range u.Decl.allTargets {
			if p.RootCtx.Context != nil && p.RootCtx.Context.Err() != nil {
				return nil, p.RootCtx.Context.Err()
			}
			layout := u.Source.layouts[pkg]
			if layout == nil {
				return nil, fmt.Errorf("missing layout for %s in unit %q", pkg, name)
			}
			info := layout.PkgInfo()
			targetOS := targetOSForPackage(u.RC.cfg.Platform, u.Decl.buildCtxs[pkg], layout)
			for key, target := range targets {
				placement, err := build.PlacementFor(target, info, targetOS)
				if err != nil {
					return nil, p.unitError(name, err)
				}
				selected := u.Plan != nil && u.Plan.closures.Install.Has(pkg+":"+key)
				if err := outputs.Record(placement, info.RecipeDir, selected); err != nil {
					return nil, p.unitError(name, err)
				}
			}
		}
	}
	return outputs, nil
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

func (p *MultiUnitPlan) prepareSharedSources() error {
	if err := p.checkSharedSourceConsistency(); err != nil {
		return err
	}

	unionNeeded := make(NeededSet)
	for _, uName := range p.Active {
		for pkg := range p.Units[uName].Conf.needed {
			unionNeeded[pkg] = true
		}
		for pkg := range p.Units[uName].Conf.sourceNeeded {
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
	}
	p.shared = sharedSrc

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
			inBuild := u.Conf.needed[name]
			inSource := u.Conf.sourceNeeded[name]
			if !inBuild && !inSource {
				continue
			}
			node := u.Ctx.DepGraph.Packages[name]
			if node == nil || node.Pkg == nil {
				continue
			}
			if rootDir := sharedSrc.pkgDirs[name]; rootDir != nil {
				uSrc.pkgDirs[name] = &api.PkgDirs{
					RecipeDir: rootDir.RecipeDir,
				}
			}
			if raw := sharedSrc.sourceDirs[name]; raw != "" {
				uSrc.sourceDirs[name] = raw
			}
			if inBuild {
				if err := uSrc.setPackageLayout(name); err != nil {
					return p.unitError(uName, err)
				}
				if err := uSrc.preparePackageWorkspace(name); err != nil {
					return p.unitError(uName, fmt.Errorf("prepare workspace for %s: %w", name, err))
				}
			} else if !node.IsLocal() || node.HasOwnGit() {
				if err := uSrc.preparePackageWorkspace(name); err != nil {
					return p.unitError(uName, fmt.Errorf("prepare workspace for %s: %w", name, err))
				}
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
	return restoreKConfigPlan(plan)
}

// finalizeSharedSources applies the deferred build side effects (lockfile
// write, build/ creation, stale compile_commands.json removal) only after all
// package-level and target-level visibility checks have passed.
func (p *MultiUnitPlan) finalizeSharedSources() error {
	if p.shared == nil {
		return nil
	}
	if !p.shared.locked {
		if err := p.shared.writeLockfile(); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Join(p.RootCtx.Paths.ProjectDir, "build"), 0755); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(p.RootCtx.Paths.ProjectDir, "build", "compile_commands.json")); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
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
			if !u.Conf.needed[pkgName] && !u.Conf.sourceNeeded[pkgName] {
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
			if node.HasOwnGit() || node.IsRegistry() {
				ver, commit, _ = sourceVersionKey(u.Ctx, pkgName, node)
			} else if node.IsNative() {
				ver, commit, _ = containerVersionKey(u.Ctx, node.Container, u.Ctx.DepGraph.Containers[node.Container])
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

	var declareUnit func(unitName string) error
	declareUnit = func(unitName string) error {
		if state[unitName] == 2 {
			return nil
		}
		if state[unitName] == 1 {
			return formatUnitCycleError(stack, unitName)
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

		cross := p.baseCrossEnv()
		cross.loadTargets = func(callerPkg string, callerTarget *api.Target, rawRef, outName string, output bool, upstream string) (map[string]map[string]*api.Target, error) {
			if output && !activeSet[upstream] {
				if missing := p.absentOutputs[probeFor(unitName, callerPkg, callerTarget, rawRef, outName)]; missing != nil {
					return nil, missing
				}
			}
			if err := declareUnit(upstream); err != nil {
				return nil, err
			}
			return p.Units[upstream].Decl.allTargets, nil
		}
		cross.dirs = func(unitName, pkg string) (*api.PkgDirs, string) {
			unit := p.Units[unitName]
			if unit == nil || unit.Source == nil {
				return nil, ""
			}
			pd := unit.Source.pkgDirs[pkg]
			targetOS := targetOSForPackage(unit.RC.cfg.Platform, unit.Decl.buildCtxs[pkg], unit.Source.layouts[pkg])
			return pd, targetOS
		}
		cross.onDepUnit = func(callerPkg, targetUnit string) {
			p.UnitDeps[unitName] = appendUniqueString(p.UnitDeps[unitName], targetUnit)
		}
		decl := &declareStage{
			rc:           u.RC,
			conf:         u.Conf,
			source:       u.Source,
			bindings:     make(map[string]*packageBinding),
			declarations: make(map[string]uint8),
			unitName:     unitName,
			cross:        cross,
		}
		u.Decl = decl
		if err := decl.executeOnBuild(); err != nil {
			state[unitName] = 3
			return p.unitError(unitName, err)
		}
		if !p.MultiUnit {
			decl.logResults()
		}
		if err := clearRemoteInstallDirs(u.Source.layouts); err != nil {
			return err
		}
		state[unitName] = 2
		return nil
	}

	sortedActive := append([]string(nil), p.Active...)
	slices.Sort(sortedActive)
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
		slices.Sort(deps)
		p.Units[uName].DependsOn = deps
	}
	return nil
}

func (p *MultiUnitPlan) baseCrossEnv() *targetCrossEnv {
	return &targetCrossEnv{
		multiUnit: p.MultiUnit,
		unitExists: func(name string) bool {
			if p.Units[name] != nil {
				return true
			}
			return p.Resolved != nil && p.Resolved.UnitMap[name] != nil
		},
		unitActive: func(name, pkg string) bool {
			unit, err := p.ensureEvaluatedUnit(name)
			return err == nil && unit != nil && unit.Conf.needed[pkg]
		},
		unitCtx: func(name string) *RuntimeContext {
			if unit, err := p.ensureEvaluatedUnit(name); err == nil && unit != nil {
				return unit.Ctx
			}
			if p.lazyCtxs != nil {
				return p.lazyCtxs[name]
			}
			return nil
		},
	}
}

func (p *MultiUnitPlan) executeActiveUnits() (*BuildResult, error) {
	if !p.MultiUnit {
		u := p.Units[p.Active[0]]
		plan, err := planBuild(u.RC, u.Conf, u.Source, u.Decl)
		if err != nil {
			return nil, err
		}
		u.Plan = plan
		return executePlan(u.RC, u.Conf, u.Source, u.Decl, plan)
	}

	combined := &BuildResult{
		MultiUnit:         true,
		Targets:           make([]build.TargetResult, 0),
		AllTargets:        make(map[string]map[string]*api.Target),
		PkgDirs:           make(map[string]*api.PkgDirs),
		Layouts:           make(map[string]*build.PackageLayout),
		InstalledVersions: make(map[string]string),
		BuildCtxs:         make(map[string]*api.BuildContext),
		TargetPlacements:  make(map[string]build.ArtifactPlacement),
		Units:             make([]UnitBuildResult, 0, len(p.Active)),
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
	filter := targetFilterForOptions(p.Opts)
	selectedClosures, err := selectUnitClosures(p.Active, unitGraphs, p.Opts.IncludeTests, filter)
	if err != nil {
		return combined, err
	}

	var failures []error
	unavailable := make(map[string]map[string]bool)
	for _, uName := range p.Active {
		u := p.Units[uName]
		closures := selectedClosures[uName]
		if !filter.Empty() && len(closures.Build.Order) == 0 {
			continue
		}
		vlog.Info("")
		vlog.Info("==> Building unit %s (toolchain=%s, optimization=%s, debug_info=%v, assertions=%v)",
			u.Name, u.RC.cfg.TcName, u.RC.cfg.Axes.Optimization, u.RC.cfg.Axes.DebugInfo, u.RC.cfg.Axes.Assertions)

		p.Session.ResetUnitOutcomes()
		plan := planBuildWithGraph(u.RC, u.Conf, u.Source, u.Decl, unitGraphs[uName], closures)
		u.Plan = plan
		if len(unavailable) != 0 {
			plan.job.BlockedTargets = blockedConsumers(unitGraphs[uName], closures.Build, unavailable)
		}
		res, err := executePlan(u.RC, u.Conf, u.Source, u.Decl, plan)
		if err != nil || len(plan.job.BlockedTargets) != 0 {
			unavailable[uName] = maps.Clone(closures.Build.Active)
		}
		if res != nil {
			unitTargets := make([]build.TargetResult, len(res.Targets))
			for i, tr := range res.Targets {
				delete(unavailable[uName], tr.Package+":"+tr.Target)
				tr.Unit = u.Name
				unitTargets[i] = tr
				combined.Targets = append(combined.Targets, tr)
			}
			uRes := UnitBuildResult{
				Name:              u.Name,
				Install:           u.Install,
				Roots:             append([]string(nil), u.Roots...),
				DependsOn:         append([]string(nil), u.DependsOn...),
				TcName:            res.TcName,
				TargetOS:          res.TargetOS,
				Axes:              res.Axes,
				GlobalValues:      res.GlobalValues,
				Targets:           unitTargets,
				AllTargets:        res.AllTargets,
				Graph:             res.Graph,
				PkgDirs:           res.PkgDirs,
				Layouts:           res.Layouts,
				InstalledVersions: res.InstalledVersions,
				BuildCtxs:         res.BuildCtxs,
				TargetPlacements:  res.TargetPlacements,
				BuildClosure:      closures.Build,
				InstallClosure:    closures.Install,
				Ctx:               u.Ctx,
			}
			combined.Units = append(combined.Units, uRes)
			for k, v := range res.InstalledVersions {
				if _, exists := combined.InstalledVersions[k]; !exists {
					combined.InstalledVersions[k] = v
				}
			}
			maps.Copy(combined.PkgDirs, res.PkgDirs)
			maps.Copy(combined.Layouts, res.Layouts)
			for k, v := range res.BuildCtxs {
				combined.BuildCtxs[u.Name+":"+k] = v
			}
			combined.Stats = p.Session.Stats().Snapshot()
		}
		if err != nil {
			failures = append(failures, p.unitError(uName, err))
			if !p.Opts.KeepGoing || (u.Ctx.Context != nil && u.Ctx.Context.Err() != nil) {
				break
			}
		}
	}

	return combined, errors.Join(failures...)
}

func blockedConsumers(graph *build.BuildGraph, closure build.TargetClosure, unavailable map[string]map[string]bool) map[string]bool {
	blocked := make(map[string]bool)
	for _, name := range closure.Order {
		for _, edge := range api.BindTargetUnitDeps(graph.Nodes[name].Target) {
			if unavailable[edge.Unit][edge.Package+":"+edge.Target] {
				blocked[name] = true
				break
			}
		}
	}
	return blocked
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
		slices.Sort(extras)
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

func topoSortUnits(units []string, deps map[string][]string) ([]string, error) {
	inDegree := make(map[string]int, len(units))
	dependents := make(map[string][]string, len(units))
	for _, u := range units {
		inDegree[u] = 0
	}
	for _, u := range units {
		seen := make(map[string]bool)
		for _, dep := range deps[u] {
			if _, ok := inDegree[dep]; !ok || seen[dep] {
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
	slices.Sort(ready)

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
		slices.Sort(ready)
	}
	if len(order) != len(units) {
		return nil, errCircularUnitDependency
	}
	return order, nil
}
