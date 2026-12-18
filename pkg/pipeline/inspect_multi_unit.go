package pipeline

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"

	"github.com/spock2300/vmake/pkg/build"
	"github.com/spock2300/vmake/pkg/config"
)

type UnitInspection struct {
	Name       string
	Install    bool
	Roots      []string
	DependsOn  []string
	Ctx        *RuntimeContext
	Inspection *Inspection
}

type ProjectInspectOptions struct {
	Units           []string
	Overrides       []EphemeralOverride
	Inspect         InspectOptions
	IncludeTargets  bool
	AuditBoundaries bool
}

type ProjectInspection struct {
	RootCtx                *RuntimeContext
	Resolved               *config.ResolvedProjectConfig
	MultiUnit              bool
	Root                   string
	ConfigFile             string
	ConfigSHA256           string
	Overrides              map[string]any
	Containers             []ContainerFacts
	CompileDatabase        string
	CompileDatabasePresent bool
	BuildReport            string
	BuildReportPresent     bool
	TestReport             string
	TestReportPresent      bool
	InstallPrefix          string
	InstallManifest        string
	Units                  []*UnitInspection
	UnitMap                map[string]*UnitInspection

	plan       *MultiUnitPlan
	declarator *unitDeclarator
}

func (p *ProjectInspection) Single() *UnitInspection {
	if p == nil || len(p.Units) == 0 {
		return nil
	}
	return p.Units[0]
}

func (p *ProjectInspection) UnitNames() []string {
	if p == nil {
		return nil
	}
	names := make([]string, 0, len(p.Units))
	for _, u := range p.Units {
		names = append(names, u.Name)
	}
	return names
}

func (p *ProjectInspection) GraphFacts() (GraphFacts, error) {
	if p == nil || len(p.Units) == 0 {
		return GraphFacts{}, nil
	}
	if !p.MultiUnit {
		u := p.Units[0]
		if err := u.Inspection.GraphError(); err != nil {
			return GraphFacts{}, err
		}
		return u.Inspection.GraphFacts(), nil
	}
	facts := GraphFacts{Needed: NeededSet{}, PackageDeps: make(map[string][]string), TargetDeps: make(map[string][]string)}
	for _, u := range p.Units {
		if err := u.Inspection.GraphError(); err != nil {
			return facts, err
		}
		if u.Inspection.declarations == nil {
			continue
		}
		f := u.Inspection.declarations.facts
		prefix := "@" + u.Name + ":"
		facts.Roots = append(facts.Roots, prefixStrings(prefix, f.Roots)...)
		for _, n := range f.Packages {
			facts.Packages = append(facts.Packages, prefix+n)
			if f.Needed[n] {
				facts.Needed[prefix+n] = true
			}
		}
		for _, e := range f.PackageEdges {
			facts.PackageEdges = append(facts.PackageEdges, PackageEdge{
				From: prefix + e.From, To: prefix + e.To, Kinds: e.Kinds, Via: e.Via,
			})
		}
		facts.Targets = append(facts.Targets, prefixStrings(prefix, f.Targets)...)
		prefixDepMap(facts.PackageDeps, prefix, f.PackageDeps)
		prefixDepMap(facts.TargetDeps, prefix, f.TargetDeps)
		for _, e := range f.TargetEdges {
			facts.TargetEdges = append(facts.TargetEdges, TargetEdge{
				From:  prefix + e.From,
				To:    prefix + e.To,
				Kinds: append([]string(nil), e.Kinds...),
			})
		}
		for _, iss := range f.Issues {
			if iss.Package != "" {
				iss.Package = prefix + iss.Package
			}
			if iss.Target != "" {
				iss.Target = prefix + iss.Target
			}
			facts.Issues = append(facts.Issues, iss)
		}
	}
	slices.Sort(facts.Roots)
	slices.Sort(facts.Packages)
	slices.Sort(facts.Targets)
	slices.SortFunc(facts.PackageEdges, func(a, b PackageEdge) int {
		return cmp.Or(cmp.Compare(a.From, b.From), cmp.Compare(a.To, b.To))
	})
	slices.SortFunc(facts.TargetEdges, func(a, b TargetEdge) int {
		return cmp.Or(cmp.Compare(a.From, b.From), cmp.Compare(a.To, b.To))
	})
	slices.SortStableFunc(facts.Issues, func(a, b GraphIssue) int {
		return cmp.Compare(a.Message, b.Message)
	})
	return facts, nil
}

func prefixStrings(prefix string, items []string) []string {
	out := make([]string, len(items))
	for i, item := range items {
		out[i] = prefix + item
	}
	return out
}

func prefixDepMap(dst map[string][]string, prefix string, src map[string][]string) {
	for from, deps := range src {
		dst[prefix+from] = prefixStrings(prefix, deps)
	}
}

type UnitWhyResult struct {
	Name string `json:"name"`
	WhyResult
}

type ProjectWhyResult struct {
	MultiUnit bool
	Merged    WhyResult
	Issues    []GraphIssue
	Units     []UnitWhyResult
}

func (p *ProjectInspection) WhyQuery(query string, allPaths bool) (*ProjectWhyResult, error) {
	if p == nil || len(p.Units) == 0 {
		return nil, fmt.Errorf("no build units inspected")
	}
	if !p.MultiUnit {
		u := p.Units[0]
		if err := u.Inspection.GraphError(); err != nil {
			return nil, err
		}
		res := u.Inspection.Why(u.Ctx, query, allPaths)
		return &ProjectWhyResult{
			MultiUnit: false,
			Merged:    *res,
			Issues:    u.Inspection.Issues(),
		}, nil
	}
	out := &ProjectWhyResult{
		MultiUnit: true,
		Merged:    WhyResult{Query: query},
		Units:     make([]UnitWhyResult, 0, len(p.Units)),
	}
	for _, u := range p.Units {
		if err := u.Inspection.GraphError(); err != nil {
			return nil, err
		}
		res := u.Inspection.Why(u.Ctx, query, allPaths)
		prefixed := prefixWhyResult(*res, u.Name)
		out.Units = append(out.Units, UnitWhyResult{Name: u.Name, WhyResult: prefixed})
		out.Issues = append(out.Issues, u.Inspection.Issues()...)
		out.Merged.Exists = out.Merged.Exists || prefixed.Exists
		out.Merged.Needed = out.Merged.Needed || prefixed.Needed
		out.Merged.IsRoot = out.Merged.IsRoot || prefixed.IsRoot
		out.Merged.Paths = append(out.Merged.Paths, prefixed.Paths...)
		out.Merged.Steps = append(out.Merged.Steps, prefixed.Steps...)
		if out.Merged.Kind == "" {
			out.Merged.Kind = prefixed.Kind
		}
	}
	if !out.Merged.Exists {
		out.Merged.Reason = fmt.Sprintf("%s was not found in any active build unit", query)
	}
	return out, nil
}

func prefixWhyResult(res WhyResult, unit string) WhyResult {
	prefix := "@" + unit + ":"
	res.Query = prefix + res.Query
	paths := make([][]string, len(res.Paths))
	for i, path := range res.Paths {
		paths[i] = prefixStrings(prefix, path)
	}
	res.Paths = paths
	steps := make([][]WhyStep, len(res.Steps))
	for i, step := range res.Steps {
		steps[i] = make([]WhyStep, len(step))
		for j, s := range step {
			steps[i][j] = WhyStep{From: prefix + s.From, To: prefix + s.To, Via: s.Via}
		}
	}
	res.Steps = steps
	return res
}

func InspectProject(ctx *RuntimeContext, opts ProjectInspectOptions) (*ProjectInspection, error) {
	if ctx == nil || ctx.DepGraph == nil || ctx.Resolver == nil {
		return nil, fmt.Errorf("project dependency graph is not initialized")
	}
	opts.Inspect.deferHostCompiler = opts.IncludeTargets
	isMulti := ctx.ResolvedConfig != nil && ctx.ResolvedConfig.MultiUnit
	if !isMulti {
		if len(opts.Units) > 0 {
			return nil, ErrUnitFilterSingleUnit
		}
		insp, err := InspectWithOptions(ctx, opts.Inspect)
		if err != nil {
			return nil, err
		}
		if opts.IncludeTargets && len(ctx.facts().kconfigs) > 0 {
			claims := make(kconfigPlan)
			if err := claims.addUnit(config.DefaultUnitName, ctx, nil, insp.Needed()); err != nil {
				return nil, err
			}
			ctx.kconfigPlan = claims
		}
		g, gErr := BuildUnifiedGraph(ctx, insp, GraphOptions{
			IncludeAll:     opts.Inspect.IncludeAll,
			DeclareTargets: opts.IncludeTargets,
		})
		if errors.Is(gErr, errInspectHostBinding) {
			return nil, gErr
		}
		if attachErr := insp.AttachGraph(ctx, g, gErr, opts.AuditBoundaries); attachErr != nil {
			return nil, attachErr
		}
		ui := &UnitInspection{
			Name:       config.DefaultUnitName,
			Install:    true,
			Roots:      insp.GraphRoots(),
			Ctx:        ctx,
			Inspection: insp,
		}
		res := newProjectInspection(ctx, ctx.ResolvedConfig, false, insp.Root, opts.Inspect, 1)
		res.Containers = insp.Containers()
		res.Units = append(res.Units, ui)
		res.UnitMap[config.DefaultUnitName] = ui
		return res, nil
	}

	plan, err := buildMultiUnitPlan(ctx, BuildOptions{
		Units:     opts.Units,
		Overrides: opts.Overrides,
	}, opts.Inspect.toolchainAccess())
	if err != nil {
		return nil, err
	}
	if len(opts.Units) == 0 {
		if err := plan.validateConfigOptions(); err != nil {
			return nil, err
		}
	}

	unitInsps := make(map[string]*Inspection, len(plan.Units))
	inspectUnit := func(u *BuildUnitState) (*Inspection, error) {
		if existing := unitInsps[u.Name]; existing != nil {
			return existing, nil
		}
		uInsp, err := inspectWithSession(u.Ctx, opts.Inspect, plan.Session)
		if err != nil {
			return nil, fmt.Errorf("unit %q: %w", u.Name, err)
		}
		unitInsps[u.Name] = uInsp
		return uInsp, nil
	}

	unitDeps := make(map[string][]string, len(plan.Active))
	var decl *unitDeclarator
	if opts.IncludeTargets {
		decl = plan.newDeclarator(declaratorOptions{
			includeAll:       opts.Inspect.IncludeAll,
			collectAllErrors: true,
			inspectUnit:      inspectUnit,
		})
		if len(opts.Units) > 0 {
			closure, err := decl.computeClosure(opts.Units)
			if err != nil {
				return nil, err
			}
			plan.Active = closure
		} else {
			if err := decl.declareUnits(plan.Active); err != nil {
				return nil, err
			}
		}
		for _, uName := range plan.Active {
			d := decl.units[uName]
			if d == nil {
				continue
			}
			for _, decErr := range d.errs {
				if errors.Is(decErr, errCircularUnitDependency) {
					return nil, decErr
				}
			}
			unitDeps[uName] = d.depUnits
		}
	} else if len(opts.Units) > 0 {
		plan.Active = dedupeStrings(opts.Units)
		if err := plan.validateConfigOptions(); err != nil {
			return nil, err
		}
	}

	ordered, err := topoSortUnits(plan.Active, unitDeps)
	if err != nil {
		return nil, err
	}
	plan.Active = ordered

	root := ctx.WorkDir
	if ctx.Paths != nil && ctx.Paths.ProjectDir != "" {
		root = ctx.Paths.ProjectDir
	}

	unionNeeded := make(NeededSet)
	res := newProjectInspection(ctx, plan.Resolved, true, root, opts.Inspect, len(plan.Active))
	res.plan = plan
	res.declarator = decl

	unitGraphs := make(map[string]*build.BuildGraph, len(plan.Active))
	for _, uName := range plan.Active {
		u := plan.Units[uName]
		uInsp, err := inspectUnit(u)
		if err != nil {
			return nil, err
		}
		for pkg := range u.Conf.needed {
			unionNeeded[pkg] = true
		}
		graphOpts := GraphOptions{
			IncludeAll:     opts.Inspect.IncludeAll,
			DeclareTargets: opts.IncludeTargets,
		}
		if decl != nil && opts.IncludeTargets {
			graphOpts.predeclared = decl.units[uName]
		}
		uGraph, uGraphErr := BuildUnifiedGraph(u.Ctx, uInsp, graphOpts)
		if attachErr := uInsp.AttachGraph(u.Ctx, uGraph, uGraphErr, opts.AuditBoundaries); attachErr != nil {
			return nil, attachErr
		}
		if uGraphErr == nil && uGraph != nil && uGraph.buildGraph != nil {
			unitGraphs[uName] = uGraph.buildGraph
		}
		deps := append([]string(nil), unitDeps[uName]...)
		slices.Sort(deps)
		ui := &UnitInspection{
			Name:       uName,
			Install:    u.Install,
			Roots:      append([]string(nil), u.Roots...),
			DependsOn:  deps,
			Ctx:        u.Ctx,
			Inspection: uInsp,
		}
		res.Units = append(res.Units, ui)
		res.UnitMap[uName] = ui
	}

	if opts.IncludeTargets && len(unitGraphs) > 0 {
		defaultClosures := resolveUnitClosures(plan.Active, unitGraphs, false)
		testClosures := resolveUnitClosures(plan.Active, unitGraphs, true)
		for _, ui := range res.Units {
			if unitGraphs[ui.Name] != nil {
				ui.Inspection.applyActiveClosures(defaultClosures[ui.Name], testClosures[ui.Name])
			}
		}
	}

	res.Containers = collectContainerFacts(ctx, unionNeeded)
	return res, nil
}

func newProjectInspection(ctx *RuntimeContext, resolved *config.ResolvedProjectConfig, multiUnit bool, root string, opts InspectOptions, unitCap int) *ProjectInspection {
	installPrefix := filepath.Join(root, "install")
	compileDB := filepath.Join(root, "build", "compile_commands.json")
	return &ProjectInspection{
		RootCtx:                ctx,
		Resolved:               resolved,
		MultiUnit:              multiUnit,
		Root:                   root,
		ConfigFile:             configFileFor(root, ctx.ConfigPath),
		ConfigSHA256:           ctx.ConfigDigest,
		Overrides:              maps.Clone(opts.Overrides),
		CompileDatabase:        compileDB,
		CompileDatabasePresent: pathExists(compileDB),
		BuildReport:            opts.BuildReport,
		BuildReportPresent:     pathExists(opts.BuildReport),
		TestReport:             opts.TestReport,
		TestReportPresent:      pathExists(opts.TestReport),
		InstallPrefix:          installPrefix,
		InstallManifest:        filepath.Join(installPrefix, "manifest.json"),
		Units:                  make([]*UnitInspection, 0, unitCap),
		UnitMap:                make(map[string]*UnitInspection, unitCap),
	}
}
