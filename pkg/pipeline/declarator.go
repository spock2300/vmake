package pipeline

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
	"github.com/spock2300/vmake/pkg/kconfig"
)

var (
	errCircularUnitDependency = errors.New("circular build unit dependency detected")
	ErrUnitFilterSingleUnit   = errors.New("--unit is only valid for multi-unit configurations")
)

type upstreamUnitEvalError struct {
	err error
}

func (e *upstreamUnitEvalError) Error() string { return e.err.Error() }
func (e *upstreamUnitEvalError) Unwrap() error { return e.err }

type declaredUnit struct {
	targets  map[string]map[string]*api.Target
	ctxs     map[string]*api.BuildContext
	pkgMeta  map[string]build.PkgBuildMeta
	depUnits []string
	errs     []error
	pkgErrs  map[string]error
}

type declaratorOptions struct {
	strictDraft      bool
	includeAll       bool
	collectAllErrors bool
	inspectUnit      func(u *BuildUnitState) (*Inspection, error)
}

type visitState uint8

const (
	visitUnvisited visitState = iota
	visitActive
	visitDone
	visitFailed
)

func formatUnitCycleError(stack []string, unitName string) error {
	cycle := append(append([]string(nil), stack...), unitName)
	return fmt.Errorf("%w: %s", errCircularUnitDependency, strings.Join(cycle, " -> "))
}

type unitDeclarator struct {
	strictDraft      bool
	plan             *MultiUnitPlan
	includeAll       bool
	collectAllErrors bool
	inspectUnit      func(u *BuildUnitState) (*Inspection, error)
	state            map[string]visitState
	stack            []string
	units            map[string]*declaredUnit
}

func (p *MultiUnitPlan) newDeclarator(opts declaratorOptions) *unitDeclarator {
	return &unitDeclarator{
		plan:             p,
		strictDraft:      opts.strictDraft,
		includeAll:       opts.includeAll,
		collectAllErrors: opts.collectAllErrors,
		inspectUnit:      opts.inspectUnit,
		state:            make(map[string]visitState, len(p.Units)),
		units:            make(map[string]*declaredUnit, len(p.Units)),
	}
}

func (c *unitDeclarator) ensureUnit(unitName string) (*declaredUnit, error) {
	switch c.state[unitName] {
	case visitDone:
		return c.units[unitName], nil
	case visitActive:
		return nil, formatUnitCycleError(c.stack, unitName)
	}
	u := c.plan.Units[unitName]
	if u == nil {
		var evalErr error
		u, evalErr = c.plan.ensureEvaluatedUnit(unitName)
		if evalErr != nil {
			return nil, &upstreamUnitEvalError{err: evalErr}
		}
	}
	c.state[unitName] = visitActive
	c.stack = append(c.stack, unitName)
	defer func() {
		c.stack = c.stack[:len(c.stack)-1]
	}()
	if len(u.Ctx.facts().kconfigs) > 0 {
		claims := u.Ctx.kconfigPlan.Clone()
		if err := addUnitKConfigClaims(claims, unitName, u.Ctx, nil, u.Conf.needed); err != nil {
			return nil, err
		}
		u.Ctx.kconfigPlan = claims
	}
	decl, err := c.declareUnit(u)
	if err != nil {
		c.state[unitName] = visitFailed
		return nil, err
	}
	c.units[unitName] = decl
	c.state[unitName] = visitDone
	return decl, nil
}

func (c *unitDeclarator) declareUnits(units []string) error {
	sorted := append([]string(nil), units...)
	slices.Sort(sorted)
	if err := c.bindClaims(kconfig.NewPlan(), sorted); err != nil {
		return err
	}
	for _, uName := range sorted {
		if _, err := c.ensureUnit(uName); err != nil {
			return err
		}
	}
	return nil
}

func (c *unitDeclarator) bindClaims(claims *kconfig.Plan, active []string) error {
	count := claims.Len()
	for _, name := range active {
		u := c.plan.Units[name]
		if u == nil {
			var evalErr error
			u, evalErr = c.plan.ensureEvaluatedUnit(name)
			if evalErr != nil {
				return evalErr
			}
		}
		if u != nil && len(u.Ctx.facts().kconfigs) > 0 {
			if err := addUnitKConfigClaims(claims, name, u.Ctx, nil, u.Conf.needed); err != nil {
				return err
			}
		}
	}
	if claims.Len() > count {
		for _, u := range c.plan.Units {
			u.Ctx.kconfigPlan = claims
		}
		for _, uCtx := range c.plan.lazyCtxs {
			uCtx.kconfigPlan = claims
		}
		clear(c.plan.absentOutputs)
		clear(c.units)
		clear(c.state)
	}
	return nil
}

func (c *unitDeclarator) computeClosure(selected []string) ([]string, error) {
	claims := kconfig.NewPlan()
	active := dedupeStrings(selected)
	for pass := 0; ; pass++ {
		count := claims.Len()
		if err := c.bindClaims(claims, active); err != nil {
			return nil, err
		}
		if pass > 0 && count == claims.Len() {
			return active, nil
		}
		closure, err := c.walkClosure(selected)
		if err != nil {
			return nil, err
		}
		for _, name := range active {
			if !slices.Contains(closure, name) {
				return nil, fmt.Errorf("shared Kconfig changed the dependency closure of unit %q", name)
			}
		}
		if len(closure) == len(active) {
			return closure, nil
		}
		active = closure
	}
}

func (c *unitDeclarator) walkClosure(selected []string) ([]string, error) {
	state := make(map[string]visitState, len(selected))
	var stack []string
	var order []string

	var visit func(unitName string) error
	visit = func(unitName string) error {
		switch state[unitName] {
		case visitDone:
			return nil
		case visitActive:
			return formatUnitCycleError(stack, unitName)
		}
		if c.plan.Units[unitName] == nil {
			return fmt.Errorf("unknown build unit %q", unitName)
		}
		state[unitName] = visitActive
		stack = append(stack, unitName)
		defer func() {
			stack = stack[:len(stack)-1]
		}()

		decl, err := c.ensureUnit(unitName)
		if err != nil {
			state[unitName] = visitFailed
			return err
		}
		if !c.collectAllErrors && len(decl.errs) > 0 {
			state[unitName] = visitFailed
			return decl.errs[0]
		}
		for _, depUnit := range decl.depUnits {
			if err := visit(depUnit); err != nil {
				state[unitName] = visitFailed
				return err
			}
		}
		state[unitName] = visitDone
		order = append(order, unitName)
		return nil
	}

	sortedSelected := append([]string(nil), selected...)
	slices.Sort(sortedSelected)
	for _, uName := range sortedSelected {
		if err := visit(uName); err != nil {
			return nil, err
		}
	}
	return order, nil
}

func (c *unitDeclarator) loadUnitTargets(unitName string) (map[string]map[string]*api.Target, error) {
	upDecl, err := c.ensureUnit(unitName)
	if err != nil {
		return nil, err
	}
	if upDecl == nil {
		return nil, nil
	}
	if !c.collectAllErrors && len(upDecl.errs) > 0 {
		return nil, upDecl.errs[0]
	}
	return upDecl.targets, nil
}

func orderedWorkspacePackages(ctx *RuntimeContext) []string {
	if ctx == nil || ctx.DepGraph == nil {
		return nil
	}
	allWorkspacePkgs := make([]string, 0, len(ctx.DepGraph.Packages))
	for name, node := range ctx.DepGraph.Packages {
		if node != nil && node.Source != nil {
			allWorkspacePkgs = append(allWorkspacePkgs, name)
		}
	}
	slices.Sort(allWorkspacePkgs)

	ordered := make([]string, 0, len(allWorkspacePkgs))
	seen := make(map[string]bool, len(allWorkspacePkgs))
	for _, name := range ctx.packageOrder() {
		if node := ctx.DepGraph.Packages[name]; node != nil && node.Source != nil {
			ordered = append(ordered, name)
			seen[name] = true
		}
	}
	for _, name := range allWorkspacePkgs {
		if !seen[name] {
			ordered = append(ordered, name)
		}
	}
	return ordered
}

func (c *unitDeclarator) declareUnit(u *BuildUnitState) (*declaredUnit, error) {
	var insp *Inspection
	var err error
	if c.inspectUnit != nil {
		insp, err = c.inspectUnit(u)
	} else {
		independent := make(NeededSet)
		for name := range u.Conf.needed {
			if isCompilerIndependent(u.Ctx, name) {
				independent[name] = true
			}
		}
		if len(independent) != 0 {
			insp, err = inspectPreparedUnit(u.Ctx, u.Prelude, InspectOptions{FilterDeps: true}, c.plan.Session, independent)
		}
	}
	if err != nil {
		return nil, err
	}

	pkgDirs := packageSourceDirs(u.Ctx)
	targets := make(map[string]map[string]*api.Target)
	ctxs := make(map[string]*api.BuildContext)
	pkgMeta := make(map[string]build.PkgBuildMeta)
	pkgErrs := make(map[string]error)
	depUnits := slices.Clone(u.Ctx.configDepUnits)
	var errs []error

	recordDepUnit := func(callerPkg, unitName string) {
		if u.Conf.needed[callerPkg] {
			depUnits = appendUniqueString(depUnits, unitName)
		}
	}
	crossEnv := c.crossUnitEnvFor(u, recordDepUnit)

	globalVals := u.Prelude.cfg.GlobalValues
	if insp != nil && insp.GlobalValues != nil {
		globalVals = insp.GlobalValues
	}

	for _, pkgName := range orderedWorkspacePackages(u.Ctx) {
		node := u.Ctx.DepGraph.Packages[pkgName]
		if node == nil {
			continue
		}
		included := c.includeAll || u.Conf.needed[pkgName]
		visPath := ""
		if u.Ctx.Resolver != nil {
			visPath = u.Ctx.Resolver.VisibilityPath(pkgName)
		}
		present := IsPackageSourcePresent(u.Ctx, pkgName, node)
		pkgMeta[pkgName] = pkgBuildMetaFor(u.Ctx, node, visPath, !present)
		if c.strictDraft && included && (!present || node.Pkg == nil) {
			errs = append(errs, fmt.Errorf("unit %q package %s: cannot check without a materialized source tree", u.Name, pkgName))
		}
		if !included || node.Pkg == nil || !present {
			continue
		}

		var dirs *api.PkgDirs
		if insp != nil {
			dirs = insp.pkgDirs[pkgName]
		}
		if dirs == nil {
			dirs = pkgDirs[pkgName]
		}
		if dirs == nil {
			dirs = &api.PkgDirs{SourceDir: ExpectedPackageSourceDir(u.Ctx, pkgName, node)}
		}
		tc := u.Prelude.cfg.Tc
		if insp != nil && insp.packageToolchains[pkgName] != nil {
			tc = insp.packageToolchains[pkgName]
		}

		if c.strictDraft && tc != nil {
			name := u.Ctx.Values().PackageToolchainWithDefault(pkgName, tc.Name)
			if name != tc.Name {
				bound, err := installedTools.bind(u.Ctx.toolchains(), name, packageToolDemand(u.Ctx, pkgName))
				if err != nil {
					return nil, fmt.Errorf("unit %q package %s: %w", u.Name, pkgName, err)
				}
				tc = bound
			}
		}
		previousDepCount := len(depUnits)
		buildCtx, err := insp.declareWithHostLayout(pkgName, dirs, func(dirs *api.PkgDirs) (*api.BuildContext, error) {
			depUnits = depUnits[:previousDepCount]
			return declareTargetsWithSpec(u.Ctx, pkgName, targetDeclarationSpec{
				dirs:         dirs,
				tc:           tc,
				globalValues: globalVals,
				knownTargets: targets,
				knownCtxs:    ctxs,
				cross:        crossEnv,
			})
		})
		if c.strictDraft && err == nil && buildCtx != nil && tc != nil {
			demand := packageToolDemand(u.Ctx, pkgName)
			if final := demand.WithTargets(api.BindBuildContextTargets(buildCtx)); final != demand {
				_, err = installedTools.bind(u.Ctx.toolchains(), tc.Name, final)
			}
		}
		if err != nil {
			if !c.collectAllErrors {
				depUnits = depUnits[:previousDepCount]
			}
			if errors.Is(err, errCircularUnitDependency) {
				return nil, err
			}
			var upEvalErr *upstreamUnitEvalError
			if errors.As(err, &upEvalErr) {
				return nil, upEvalErr.err
			}
			if u.Conf.needed[pkgName] && errors.Is(err, errInspectHostBinding) {
				return nil, c.plan.unitError(u.Name, err)
			}
			wrapped := fmt.Errorf("unit %q package %s: %w", u.Name, pkgName, err)
			if !c.plan.MultiUnit {
				wrapped = fmt.Errorf("package %s: %w", pkgName, err)
			}
			if isReadOnlyScriptViolation(err) {
				return nil, wrapped
			}
			pkgErrs[pkgName] = err
			errs = append(errs, wrapped)
			if !c.collectAllErrors {
				break
			}
			continue
		}
		if buildCtx != nil {
			ctxs[pkgName] = buildCtx
			if pkgTargets := snapshotTargets(buildCtx); len(pkgTargets) > 0 {
				targets[pkgName] = pkgTargets
			}
		}
	}
	if len(errs) == 0 || c.collectAllErrors {
		slices.Sort(depUnits)
	}
	return &declaredUnit{
		targets:  targets,
		ctxs:     ctxs,
		pkgMeta:  pkgMeta,
		depUnits: depUnits,
		errs:     errs,
		pkgErrs:  pkgErrs,
	}, nil
}

func (c *unitDeclarator) crossUnitEnvFor(u *BuildUnitState, onDepUnit func(callerPkg, unitName string)) *targetCrossEnv {
	cross := c.plan.baseCrossEnv()
	cross.loadTargets = func(callerPkg string, callerTarget *api.Target, rawRef, outName string, output bool, unit string) (map[string]map[string]*api.Target, error) {
		return c.loadUnitTargets(unit)
	}
	cross.absentOutput = func(callerPkg string, callerTarget *api.Target, rawRef, outName string, err error) {
		if c.plan.absentOutputs == nil {
			c.plan.absentOutputs = make(map[outputProbe]error)
		}
		c.plan.absentOutputs[probeFor(u.Name, callerPkg, callerTarget, rawRef, outName)] = err
	}
	cross.onDepUnit = func(callerPkg, unitName string) {
		if onDepUnit != nil {
			onDepUnit(callerPkg, unitName)
		}
	}
	return cross
}

func targetOSForPackage(defaultPlatform api.Platform, bctx *api.BuildContext, layout *build.PackageLayout) string {
	platform := defaultPlatform
	if bctx != nil && bctx.TargetOS() != "" {
		platform.OS = bctx.TargetOS()
	} else if layout != nil && layout.Platform.OS != "" {
		platform.OS = layout.Platform.OS
	}
	return platform.OSOrHost()
}
