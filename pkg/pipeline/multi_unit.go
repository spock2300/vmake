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
	RootCtx   *RuntimeContext
	Resolved  *config.ResolvedProjectConfig
	MultiUnit bool
	Session   *build.Session
	Budget    *buildruntime.Budget
	Opts      BuildOptions
	Units     map[string]*BuildUnitState
	Active    []string
	UnitDeps  map[string][]string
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

func BuildMultiUnitPlan(ctx *RuntimeContext, opts BuildOptions) (*MultiUnitPlan, error) {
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
		return nil, fmt.Errorf("--unit is only valid for multi-unit configurations")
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

	for _, uSpec := range resolved.Units {
		unitCtx := newUnitRuntimeContext(ctx, uSpec)
		if err := Configure(unitCtx); err != nil {
			return nil, plan.unitError(uSpec.Name, err)
		}
		plan.Units[uSpec.Name] = &BuildUnitState{
			Name:    uSpec.Name,
			Install: uSpec.Install,
			Roots:   append([]string(nil), uSpec.Roots...),
			Spec:    uSpec,
			Ctx:     unitCtx,
		}
	}

	if len(opts.Overrides) > 0 {
		if err := applyMultiUnitOverrides(plan, opts.Overrides); err != nil {
			return nil, err
		}
		for _, uName := range resolved.UnitOrder {
			if err := Configure(plan.Units[uName].Ctx); err != nil {
				return nil, plan.unitError(uName, err)
			}
		}
	}

	for _, uName := range resolved.UnitOrder {
		u := plan.Units[uName]
		pre, err := prepareBuild(u.Ctx, preludeOptions{
			filterDeps:    true,
			freezeDeps:    true,
			logFilter:     !plan.MultiUnit,
			resolveChip:   true,
			resolveConfig: true,
		})
		if err != nil {
			return nil, plan.unitError(uName, err)
		}
		u.Prelude = pre
		u.RC = &runContext{
			ctx:             u.Ctx,
			opts:            opts,
			cfg:             pre.cfg,
			session:         plan.Session,
			budget:          plan.Budget,
			globalFlags:     pre.effectiveFlags,
			globalFlagsHash: pre.globalFlagsHash,
		}
		u.Conf = &configStage{
			needed:        pre.needed,
			allPkgOptions: collectAllPkgOptions(u.Ctx, pre.needed),
		}
	}

	return plan, nil
}

func newUnitRuntimeContext(root *RuntimeContext, uSpec *config.ResolvedUnit) *RuntimeContext {
	unitResolver := root.Resolver.CloneForUnit()
	unitGraph := unitResolver.Graph()
	if len(uSpec.Roots) > 0 {
		unitGraph.Roots = append([]string(nil), uSpec.Roots...)
	}
	cfg := uSpec.Config.Clone()
	if cfg == nil {
		cfg = &config.ConfigFile{Version: config.ConfigVersion, Entries: make(map[string]*config.EntryConfig)}
	}
	return &RuntimeContext{
		Context:           root.Context,
		Locks:             root.Locks,
		WorkDir:           root.WorkDir,
		ConfigPath:        root.ConfigPath,
		ConfigDigest:      root.ConfigDigest,
		Config:            cfg,
		ResolvedConfig:    nil,
		Resolver:          unitResolver,
		DepGraph:          unitGraph,
		Lock:              root.Lock,
		LockPath:          root.LockPath,
		LockPolicy:        root.LockPolicy,
		Pins:              root.Pins,
		SourceLinks:       root.SourceLinks,
		Paths:             root.Paths,
		TrustChecker:      root.TrustChecker,
		ToolchainOverride: root.ToolchainOverride,
	}
}

func applyMultiUnitOverrides(plan *MultiUnitPlan, overrides []EphemeralOverride) error {
	for _, o := range overrides {
		if o.Unit != "" {
			if !plan.MultiUnit {
				return fmt.Errorf("unit prefix @%s: is not valid in a single-unit configuration", o.Unit)
			}
			u := plan.Units[o.Unit]
			if u == nil {
				return fmt.Errorf("unknown build unit %q (available: %s)", o.Unit, strings.Join(plan.Resolved.UnitOrder, ", "))
			}
			if _, err := MutateConfig(u.Ctx, ConfigMutation{
				Sets: []SetItem{{Pkg: o.Pkg, Opt: o.Opt, Raw: o.Raw}},
			}); err != nil {
				return fmt.Errorf("unit %q: %w", o.Unit, err)
			}
			continue
		}
		matched := 0
		var lastErr error
		for _, uName := range plan.Resolved.UnitOrder {
			u := plan.Units[uName]
			if _, _, err := ResolveSetPackageOption(u.Ctx, o.Pkg, o.Opt); err != nil {
				lastErr = err
				continue
			}
			if _, err := MutateConfig(u.Ctx, ConfigMutation{
				Sets: []SetItem{{Pkg: o.Pkg, Opt: o.Opt, Raw: o.Raw}},
			}); err != nil {
				return fmt.Errorf("unit %q: %w", uName, err)
			}
			matched++
		}
		if matched == 0 {
			if lastErr != nil {
				return lastErr
			}
			key := o.Opt
			if o.Pkg != "" {
				key = o.Pkg + ":" + o.Opt
			}
			return fmt.Errorf("option %q not found in any active build unit", key)
		}
	}
	return nil
}

func RunMultiUnitBuild(ctx *RuntimeContext, opts BuildOptions) (_ *BuildResult, err error) {
	defer scriptcall.Recover(&err)
	if ctx.Context != nil && ctx.Context.Err() != nil {
		return nil, ctx.Context.Err()
	}
	plan, err := BuildMultiUnitPlan(ctx, opts)
	if err != nil {
		return nil, err
	}

	if len(opts.Units) > 0 {
		closure, err := plan.computeUnitClosure(opts.Units)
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

type dryRunUnitDecl struct {
	targets  map[string]map[string]*api.Target
	pkgMeta  map[string]build.PkgBuildMeta
	depUnits []string
	errs     []error
}

type dryRunDeclCache struct {
	plan             *MultiUnitPlan
	collectAllErrors bool
	state            map[string]uint8
	stack            []string
	units            map[string]*dryRunUnitDecl
}

func (p *MultiUnitPlan) newDryRunDeclCache(collectAllErrors bool) *dryRunDeclCache {
	return &dryRunDeclCache{
		plan:             p,
		collectAllErrors: collectAllErrors,
		state:            make(map[string]uint8, len(p.Units)),
		units:            make(map[string]*dryRunUnitDecl, len(p.Units)),
	}
}

func (c *dryRunDeclCache) ensureUnit(unitName string) (*dryRunUnitDecl, error) {
	if c.state[unitName] == 2 {
		return c.units[unitName], nil
	}
	if c.state[unitName] == 1 {
		cycle := append(append([]string(nil), c.stack...), unitName)
		return nil, fmt.Errorf("circular build unit dependency detected: %s", strings.Join(cycle, " -> "))
	}
	u := c.plan.Units[unitName]
	if u == nil {
		return nil, fmt.Errorf("unknown build unit %q", unitName)
	}
	c.state[unitName] = 1
	c.stack = append(c.stack, unitName)
	defer func() {
		c.stack = c.stack[:len(c.stack)-1]
	}()
	decl := c.declareUnit(u)
	c.units[unitName] = decl
	c.state[unitName] = 2
	return decl, nil
}

func (p *MultiUnitPlan) declareAllUnitsDryRun(units []string, collectAllErrors bool) (*dryRunDeclCache, error) {
	cache := p.newDryRunDeclCache(collectAllErrors)
	sorted := append([]string(nil), units...)
	sort.Strings(sorted)
	for _, uName := range sorted {
		if _, err := cache.ensureUnit(uName); err != nil {
			return cache, err
		}
	}
	return cache, nil
}

func (p *MultiUnitPlan) declareUnitTargets(u *BuildUnitState, collectAllErrors bool) (targets map[string]map[string]*api.Target, pkgMeta map[string]build.PkgBuildMeta, depUnits []string, errs []error) {
	cache := p.newDryRunDeclCache(collectAllErrors)
	decl, err := cache.ensureUnit(u.Name)
	if err != nil {
		return nil, nil, nil, []error{err}
	}
	return decl.targets, decl.pkgMeta, decl.depUnits, decl.errs
}

func (c *dryRunDeclCache) declareUnit(u *BuildUnitState) *dryRunUnitDecl {
	p := c.plan
	pkgDirs := packageSourceDirs(u.Ctx)
	targets := make(map[string]map[string]*api.Target)
	pkgMeta := make(map[string]build.PkgBuildMeta)
	var depUnits []string
	var errs []error
	for _, pkgName := range u.Ctx.Resolver.GetOrder() {
		if !u.Conf.needed[pkgName] {
			continue
		}
		node := u.Ctx.DepGraph.Packages[pkgName]
		if node == nil || node.Pkg == nil {
			continue
		}
		visPath := u.Ctx.Resolver.VisibilityPath(pkgName)
		present := IsPackageSourcePresent(u.Ctx, pkgName, node)
		pkgMeta[pkgName] = pkgBuildMetaFor(u.Ctx, node, visPath, !present)
		if !present {
			continue
		}
		dirs := pkgDirs[pkgName]
		if dirs == nil {
			dirs = &api.PkgDirs{SourceDir: ExpectedPackageSourceDir(u.Ctx, pkgName, node)}
		}
		var buildCtx *api.BuildContext
		var err error
		func() {
			defer scriptcall.Recover(&err)
			buildCtx, err = ActivatePackage(u.Ctx, pkgName, *dirs, u.Prelude.cfg.Tc, u.Prelude.cfg.GlobalValues, ActivationOptions{
				Configure: func(bc *api.BuildContext) {
					api.BindSetConfigLookup(&bc.ConfigAccessor, newConfigLookup(u.Ctx, pkgName, u.Prelude.cfg.GlobalValues, nil))
					api.BindSetDepOutputFunc(bc, func(string) string { return "" })
					api.BindSetDepBuildDirFunc(bc, func(string) string { return "" })
					api.BindSetDepSrcDirFunc(bc, func(string) string { return "" })
					api.BindSetDepPackageDirFunc(bc, func(depRef string) string {
						validateDirectDepPackageRef(u.Ctx, pkgName, depRef)
						return ""
					})
					api.BindTargetOutputResolver(bc, func(ref, outName string) (string, error) {
						if strings.HasPrefix(ref, "@") {
							parsed, err := api.ParseCrossUnitOutputRef(ref)
							if err != nil {
								return "", err
							}
							if parsed.Unit == u.Name {
								return "", fmt.Errorf("unit %q cannot reference itself via %q; use an intra-unit reference instead", u.Name, ref)
							}
							targetUnit := p.Units[parsed.Unit]
							if targetUnit == nil {
								return "", fmt.Errorf("unknown build unit %q referenced by %s (%q)", parsed.Unit, pkgName, ref)
							}
							if !slices.Contains(depUnits, parsed.Unit) {
								depUnits = append(depUnits, parsed.Unit)
							}
							upDecl, err := c.ensureUnit(parsed.Unit)
							if err != nil {
								return "", err
							}
							if !targetUnit.Conf.needed[parsed.Pkg] {
								return "", fmt.Errorf("package %q is not active in build unit %q (referenced by unit %q %s via %q)", parsed.Pkg, parsed.Unit, u.Name, pkgName, ref)
							}
							if err := checkPackageVisibility(targetUnit.Ctx, pkgName, parsed.Pkg); err != nil {
								return "", err
							}
							if isHostPackage(u.Ctx, pkgName) && !isHostPackage(targetUnit.Ctx, parsed.Pkg) {
								return "", fmt.Errorf("host package %q in unit %q cannot depend on non-host target %q in unit %q", pkgName, u.Name, parsed.Pkg+":"+parsed.Target, parsed.Unit)
							}
							if upDecl != nil && upDecl.targets != nil {
								if upPkgTargets := upDecl.targets[parsed.Pkg]; upPkgTargets != nil {
									upTarget := upPkgTargets[parsed.Target]
									if upTarget == nil {
										return "", fmt.Errorf("target %q not found in package %q of build unit %q", parsed.Target, parsed.Pkg, parsed.Unit)
									}
									callerTarget := api.BindActiveUseTargetOutputTarget(bc)
									if upTarget.IsTest() && (callerTarget == nil || !callerTarget.IsTest()) {
										return "", fmt.Errorf("non-test target in unit %q (%s) cannot reference test target %q in unit %q", u.Name, pkgName, parsed.Pkg+":"+parsed.Target, parsed.Unit)
									}
									if err := validateTargetOutputSelection(upTarget, outName); err != nil {
										return "", err
									}
								}
							}
							return formatCrossUnitTargetOutputToken(parsed.Unit, parsed.Pkg, parsed.Target, outName), nil
						}
						return resolveDryRunTargetOutput(u.Ctx, pkgName, bc, targets, ref, outName)
					})
					api.BindTargetMetaResolver(bc, func(ref, key string) (any, bool, error) {
						if strings.HasPrefix(ref, "@") {
							parsed, err := api.ParseCrossUnitOutputRef(ref)
							if err != nil {
								return nil, false, err
							}
							if parsed.Unit == u.Name {
								return nil, false, fmt.Errorf("unit %q cannot reference itself via %q; use an intra-unit reference instead", u.Name, ref)
							}
							targetUnit := p.Units[parsed.Unit]
							if targetUnit == nil {
								return nil, false, fmt.Errorf("unknown build unit %q referenced by %s (%q)", parsed.Unit, pkgName, ref)
							}
							if !slices.Contains(depUnits, parsed.Unit) {
								depUnits = append(depUnits, parsed.Unit)
							}
							upDecl, err := c.ensureUnit(parsed.Unit)
							if err != nil {
								return nil, false, err
							}
							if !targetUnit.Conf.needed[parsed.Pkg] {
								return nil, false, fmt.Errorf("package %q is not active in build unit %q (referenced by unit %q %s via %q)", parsed.Pkg, parsed.Unit, u.Name, pkgName, ref)
							}
							if err := checkPackageVisibility(targetUnit.Ctx, pkgName, parsed.Pkg); err != nil {
								return nil, false, err
							}
							if upDecl != nil && upDecl.targets != nil {
								if upPkgTargets := upDecl.targets[parsed.Pkg]; upPkgTargets != nil {
									upTarget := upPkgTargets[parsed.Target]
									if upTarget == nil {
										return nil, false, fmt.Errorf("target %q not found in package %q of build unit %q", parsed.Target, parsed.Pkg, parsed.Unit)
									}
									val, ok := upTarget.Meta()[key]
									return val, ok, nil
								}
							}
							return nil, false, fmt.Errorf("target %q not found in package %q of build unit %q", parsed.Target, parsed.Pkg, parsed.Unit)
						}
						return resolveDryRunTargetMeta(u.Ctx, pkgName, bc, targets, ref, key)
					})
				},
			})
		}()
		if err != nil {
			wrapped := fmt.Errorf("unit %q package %s: %w", u.Name, pkgName, err)
			if !c.collectAllErrors {
				return &dryRunUnitDecl{targets: targets, pkgMeta: pkgMeta, depUnits: depUnits, errs: []error{wrapped}}
			}
			errs = append(errs, wrapped)
			continue
		}
		if buildCtx != nil {
			pkgTargets := make(map[string]*api.Target)
			for tName, t := range buildCtx.GetTargets() {
				pkgTargets[tName] = api.SnapshotTarget(t)
			}
			targets[pkgName] = pkgTargets
		}
	}
	sort.Strings(depUnits)
	return &dryRunUnitDecl{targets: targets, pkgMeta: pkgMeta, depUnits: depUnits, errs: errs}
}

func (c *dryRunDeclCache) crossUnitOutputResolverFor(u *BuildUnitState) func(callerPkg string, callerTarget *api.Target, ref, outName string) (string, error) {
	return func(callerPkg string, callerTarget *api.Target, ref, outName string) (string, error) {
		parsed, err := api.ParseCrossUnitOutputRef(ref)
		if err != nil {
			return "", err
		}
		if parsed.Unit == u.Name {
			return "", fmt.Errorf("unit %q cannot reference itself via %q; use an intra-unit reference instead", u.Name, ref)
		}
		targetUnit := c.plan.Units[parsed.Unit]
		if targetUnit == nil {
			return "", fmt.Errorf("unknown build unit %q referenced by %s (%q)", parsed.Unit, callerPkg, ref)
		}
		upDecl, err := c.ensureUnit(parsed.Unit)
		if err != nil {
			return "", err
		}
		if !targetUnit.Conf.needed[parsed.Pkg] {
			return "", fmt.Errorf("package %q is not active in build unit %q (referenced by unit %q %s via %q)", parsed.Pkg, parsed.Unit, u.Name, callerPkg, ref)
		}
		if err := checkPackageVisibility(targetUnit.Ctx, callerPkg, parsed.Pkg); err != nil {
			return "", err
		}
		if isHostPackage(u.Ctx, callerPkg) && !isHostPackage(targetUnit.Ctx, parsed.Pkg) {
			return "", fmt.Errorf("host package %q in unit %q cannot depend on non-host target %q in unit %q", callerPkg, u.Name, parsed.Pkg+":"+parsed.Target, parsed.Unit)
		}
		if upDecl != nil && upDecl.targets != nil {
			if upPkgTargets := upDecl.targets[parsed.Pkg]; upPkgTargets != nil {
				upTarget := upPkgTargets[parsed.Target]
				if upTarget == nil {
					return "", fmt.Errorf("target %q not found in package %q of build unit %q", parsed.Target, parsed.Pkg, parsed.Unit)
				}
				if upTarget.IsTest() && (callerTarget == nil || !callerTarget.IsTest()) {
					return "", fmt.Errorf("non-test target in unit %q (%s) cannot reference test target %q in unit %q", u.Name, callerPkg, parsed.Pkg+":"+parsed.Target, parsed.Unit)
				}
				if err := validateTargetOutputSelection(upTarget, outName); err != nil {
					return "", err
				}
			}
		}
		return formatCrossUnitTargetOutputToken(parsed.Unit, parsed.Pkg, parsed.Target, outName), nil
	}
}

func (c *dryRunDeclCache) crossUnitMetaResolverFor(u *BuildUnitState) func(callerPkg, ref, key string) (any, bool, error) {
	return func(callerPkg, ref, key string) (any, bool, error) {
		parsed, err := api.ParseCrossUnitOutputRef(ref)
		if err != nil {
			return nil, false, err
		}
		if parsed.Unit == u.Name {
			return nil, false, fmt.Errorf("unit %q cannot reference itself via %q; use an intra-unit reference instead", u.Name, ref)
		}
		targetUnit := c.plan.Units[parsed.Unit]
		if targetUnit == nil {
			return nil, false, fmt.Errorf("unknown build unit %q referenced by %s (%q)", parsed.Unit, callerPkg, ref)
		}
		upDecl, err := c.ensureUnit(parsed.Unit)
		if err != nil {
			return nil, false, err
		}
		if !targetUnit.Conf.needed[parsed.Pkg] {
			return nil, false, fmt.Errorf("package %q is not active in build unit %q (referenced by unit %q %s via %q)", parsed.Pkg, parsed.Unit, u.Name, callerPkg, ref)
		}
		if err := checkPackageVisibility(targetUnit.Ctx, callerPkg, parsed.Pkg); err != nil {
			return nil, false, err
		}
		if upDecl != nil && upDecl.targets != nil {
			if upPkgTargets := upDecl.targets[parsed.Pkg]; upPkgTargets != nil {
				upTarget := upPkgTargets[parsed.Target]
				if upTarget == nil {
					return nil, false, fmt.Errorf("target %q not found in package %q of build unit %q", parsed.Target, parsed.Pkg, parsed.Unit)
				}
				val, ok := upTarget.Meta()[key]
				return val, ok, nil
			}
		}
		return nil, false, fmt.Errorf("target %q not found in package %q of build unit %q", parsed.Target, parsed.Pkg, parsed.Unit)
	}
}

func (p *MultiUnitPlan) computeUnitClosure(selected []string) ([]string, error) {
	visited := make(map[string]bool)
	visiting := make(map[string]bool)
	var stack []string
	var order []string

	var visit func(unitName string) error
	visit = func(unitName string) error {
		if visited[unitName] {
			return nil
		}
		if visiting[unitName] {
			cycle := append(append([]string(nil), stack...), unitName)
			return fmt.Errorf("circular build unit dependency detected: %s", strings.Join(cycle, " -> "))
		}
		u := p.Units[unitName]
		if u == nil {
			return fmt.Errorf("unknown build unit %q", unitName)
		}
		visiting[unitName] = true
		stack = append(stack, unitName)
		defer func() {
			delete(visiting, unitName)
			stack = stack[:len(stack)-1]
		}()

		_, _, refs, errs := p.declareUnitTargets(u, false)
		if len(errs) > 0 {
			return errs[0]
		}
		for _, depUnit := range refs {
			if err := visit(depUnit); err != nil {
				return err
			}
		}
		visited[unitName] = true
		order = append(order, unitName)
		return nil
	}

	sortedSelected := append([]string(nil), selected...)
	sort.Strings(sortedSelected)
	for _, uName := range sortedSelected {
		if err := visit(uName); err != nil {
			return nil, err
		}
	}
	return order, nil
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
			tools, err := u.RC.toolsForPackage(name)
			if err != nil {
				return p.unitError(uName, err)
			}
			if err := uSrc.setPackageLayout(name, tools); err != nil {
				return p.unitError(uName, err)
			}
			if err := uSrc.preparePackageWorkspace(name); err != nil {
				return p.unitError(uName, fmt.Errorf("prepare workspace for %s: %w", name, err))
			}
		}

		if err := uSrc.restoreKConfigs(); err != nil {
			return p.unitError(uName, err)
		}
		u.Source = uSrc
	}
	return nil
}

func (p *MultiUnitPlan) checkSharedSourceConsistency() error {
	if len(p.Active) <= 1 {
		return nil
	}
	type pkgClaim struct {
		unit           string
		version        string
		commit         string
		patchHash      string
		hasKConfig     bool
		kconfigTargets string
		kconfig        string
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
			kconfigs := u.Ctx.allKConfigs[pkgName]
			hasKC := len(kconfigs) > 0
			kcContent := ""
			kcTarget := ""
			if hasKC {
				entry := config.GetEntry(u.Ctx.Config, pkgName)
				kcContent = entry.KConfig
				if kcContent == "" && entry.SelectedPreset != "" {
					kcContent = "preset:" + entry.SelectedPreset
				}
				if kconfigs[0] != nil {
					kcTarget = filepath.Clean(filepath.Join(kconfigs[0].SrcDir(), kconfigs[0].ConfigPath()))
					if kcContent == "" {
						if txt, ok := api.BindKConfigReadFile(kconfigs[0]); ok {
							kcContent = txt
						}
					}
				}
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
				if hasKC && prev.hasKConfig && prev.kconfigTargets == kcTarget && prev.kconfig != kcContent {
					return fmt.Errorf("shared package %s has conflicting Kconfig .config content between unit %q and unit %q",
						pkgName, prev.unit, uName)
				}
			} else {
				claims[pkgName] = pkgClaim{
					unit:           uName,
					version:        ver,
					commit:         commit,
					patchHash:      pHash,
					hasKConfig:     hasKC,
					kconfigTargets: kcTarget,
					kconfig:        kcContent,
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
			return fmt.Errorf("circular build unit dependency detected: %s", strings.Join(cycle, " -> "))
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
				return p.resolveCrossUnitOutput(unitName, callerPkg, callerTarget, ref, outName, declareUnit)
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

func (p *MultiUnitPlan) resolveCrossUnitOutput(
	callerUnit, callerPkg string,
	callerTarget *api.Target,
	rawRef, outName string,
	ensureDeclared func(string) error,
) (string, error) {
	if !p.MultiUnit {
		return "", fmt.Errorf("cross-unit reference %q is not valid in a single-unit configuration", rawRef)
	}
	parsed, err := api.ParseCrossUnitOutputRef(rawRef)
	if err != nil {
		return "", err
	}
	if parsed.Unit == callerUnit {
		return "", fmt.Errorf("unit %q cannot reference itself via %q; use an intra-unit reference instead", callerUnit, rawRef)
	}
	targetUnit := p.Units[parsed.Unit]
	if targetUnit == nil {
		return "", fmt.Errorf("unknown build unit %q referenced by %s (%q)", parsed.Unit, callerPkg, rawRef)
	}

	if !slices.Contains(p.UnitDeps[callerUnit], parsed.Unit) {
		p.UnitDeps[callerUnit] = append(p.UnitDeps[callerUnit], parsed.Unit)
	}

	if err := ensureDeclared(parsed.Unit); err != nil {
		return "", err
	}

	if !targetUnit.Conf.needed[parsed.Pkg] {
		return "", fmt.Errorf("package %q is not active in build unit %q (referenced by unit %q %s via %q)",
			parsed.Pkg, parsed.Unit, callerUnit, callerPkg, rawRef)
	}

	if err := checkPackageVisibility(targetUnit.Ctx, callerPkg, parsed.Pkg); err != nil {
		return "", err
	}

	callerCtx := p.Units[callerUnit].Ctx
	if isHostPackage(callerCtx, callerPkg) && !isHostPackage(targetUnit.Ctx, parsed.Pkg) {
		return "", fmt.Errorf("host package %q in unit %q cannot depend on non-host target %q in unit %q",
			callerPkg, callerUnit, parsed.Pkg+":"+parsed.Target, parsed.Unit)
	}

	pkgTargets := targetUnit.Decl.allTargets[parsed.Pkg]
	target := pkgTargets[parsed.Target]
	if target == nil {
		return "", fmt.Errorf("target %q not found in package %q of build unit %q", parsed.Target, parsed.Pkg, parsed.Unit)
	}

	if target.IsTest() && (callerTarget == nil || !callerTarget.IsTest()) {
		return "", fmt.Errorf("non-test target in unit %q (%s) cannot reference test target %q in unit %q",
			callerUnit, callerPkg, parsed.Pkg+":"+parsed.Target, parsed.Unit)
	}

	pd := targetUnit.Source.pkgDirs[parsed.Pkg]
	if pd == nil {
		return "", fmt.Errorf("build directories not available for package %q in unit %q", parsed.Pkg, parsed.Unit)
	}
	platform := targetUnit.RC.cfg.Platform
	if bctx := targetUnit.Decl.buildCtxs[parsed.Pkg]; bctx != nil && bctx.TargetOS() != "" {
		platform.OS = bctx.TargetOS()
	} else if layout := targetUnit.Source.layouts[parsed.Pkg]; layout != nil && layout.Platform.OS != "" {
		platform.OS = layout.Platform.OS
	}
	return build.ResolveTargetOutputPath(target, outName, pd.SourceDir, pd.BuildDir, platform.OSOrHost())
}

func (p *MultiUnitPlan) resolveCrossUnitMeta(
	callerUnit, callerPkg, rawRef, key string,
	ensureDeclared func(string) error,
) (any, bool, error) {
	if !p.MultiUnit {
		return nil, false, fmt.Errorf("cross-unit reference %q is not valid in a single-unit configuration", rawRef)
	}
	parsed, err := api.ParseCrossUnitOutputRef(rawRef)
	if err != nil {
		return nil, false, err
	}
	if parsed.Unit == callerUnit {
		return nil, false, fmt.Errorf("unit %q cannot reference itself via %q; use an intra-unit reference instead", callerUnit, rawRef)
	}
	targetUnit := p.Units[parsed.Unit]
	if targetUnit == nil {
		return nil, false, fmt.Errorf("unknown build unit %q referenced by %s (%q)", parsed.Unit, callerPkg, rawRef)
	}
	if !slices.Contains(p.UnitDeps[callerUnit], parsed.Unit) {
		p.UnitDeps[callerUnit] = append(p.UnitDeps[callerUnit], parsed.Unit)
	}
	if err := ensureDeclared(parsed.Unit); err != nil {
		return nil, false, err
	}
	if !targetUnit.Conf.needed[parsed.Pkg] {
		return nil, false, fmt.Errorf("package %q is not active in build unit %q (referenced by unit %q %s via %q)",
			parsed.Pkg, parsed.Unit, callerUnit, callerPkg, rawRef)
	}
	if err := checkPackageVisibility(targetUnit.Ctx, callerPkg, parsed.Pkg); err != nil {
		return nil, false, err
	}
	pkgTargets := targetUnit.Decl.allTargets[parsed.Pkg]
	target := pkgTargets[parsed.Target]
	if target == nil {
		return nil, false, fmt.Errorf("target %q not found in package %q of build unit %q", parsed.Target, parsed.Pkg, parsed.Unit)
	}
	val, ok := target.Meta()[key]
	return val, ok, nil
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

	for _, uName := range p.Active {
		u := p.Units[uName]
		vlog.Info("")
		vlog.Info("==> Building unit %s (toolchain=%s, optimization=%s, debug_info=%v, assertions=%v)",
			u.Name, u.RC.cfg.TcName, u.RC.cfg.Axes.Optimization, u.RC.cfg.Axes.DebugInfo, u.RC.cfg.Axes.Assertions)

		p.Session.ResetUnitOutcomes()
		plan, err := planBuild(u.RC, u.Conf, u.Source, u.Decl)
		if err != nil {
			return combined, fmt.Errorf("unit %q: %w", u.Name, err)
		}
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
		return nil, fmt.Errorf("circular build unit dependency detected")
	}
	return order, nil
}
