package pipeline

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"sort"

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
		for _, n := range f.Roots {
			facts.Roots = append(facts.Roots, prefix+n)
		}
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
		for _, n := range f.Targets {
			facts.Targets = append(facts.Targets, prefix+n)
		}
		for from, deps := range f.PackageDeps {
			prefixed := make([]string, len(deps))
			for i, dep := range deps {
				prefixed[i] = prefix + dep
			}
			facts.PackageDeps[prefix+from] = prefixed
		}
		for from, deps := range f.TargetDeps {
			prefixed := make([]string, len(deps))
			for i, dep := range deps {
				prefixed[i] = prefix + dep
			}
			facts.TargetDeps[prefix+from] = prefixed
		}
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
	sort.Strings(facts.Roots)
	sort.Strings(facts.Packages)
	sort.Strings(facts.Targets)
	sort.Slice(facts.PackageEdges, func(i, j int) bool {
		if facts.PackageEdges[i].From != facts.PackageEdges[j].From {
			return facts.PackageEdges[i].From < facts.PackageEdges[j].From
		}
		return facts.PackageEdges[i].To < facts.PackageEdges[j].To
	})
	sort.Slice(facts.TargetEdges, func(i, j int) bool {
		if facts.TargetEdges[i].From != facts.TargetEdges[j].From {
			return facts.TargetEdges[i].From < facts.TargetEdges[j].From
		}
		return facts.TargetEdges[i].To < facts.TargetEdges[j].To
	})
	sort.SliceStable(facts.Issues, func(i, j int) bool {
		return facts.Issues[i].Message < facts.Issues[j].Message
	})
	return facts, nil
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
		paths[i] = make([]string, len(path))
		for j, node := range path {
			paths[i][j] = prefix + node
		}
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
		return &ProjectInspection{
			RootCtx:                ctx,
			Resolved:               ctx.ResolvedConfig,
			MultiUnit:              false,
			Root:                   insp.Root,
			ConfigFile:             insp.ConfigFile,
			ConfigSHA256:           insp.ConfigSHA256,
			Overrides:              maps.Clone(insp.Overrides),
			Containers:             insp.Containers(),
			CompileDatabase:        insp.CompileDatabase,
			CompileDatabasePresent: insp.CompileDatabasePresent,
			BuildReport:            insp.BuildReport,
			BuildReportPresent:     insp.BuildReportPresent,
			TestReport:             insp.TestReport,
			TestReportPresent:      insp.TestReportPresent,
			InstallPrefix:          insp.InstallPrefix,
			InstallManifest:        insp.InstallManifest,
			Units:                  []*UnitInspection{ui},
			UnitMap:                map[string]*UnitInspection{config.DefaultUnitName: ui},
		}, nil
	}

	plan, err := buildMultiUnitPlan(ctx, BuildOptions{
		Units:     opts.Units,
		Overrides: opts.Overrides,
	}, opts.Inspect.toolchainAccess())
	if err != nil {
		return nil, err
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
	installPrefix := filepath.Join(root, "install")
	compileDB := filepath.Join(root, "build", "compile_commands.json")

	unionNeeded := make(NeededSet)
	res := &ProjectInspection{
		RootCtx:                ctx,
		Resolved:               plan.Resolved,
		MultiUnit:              true,
		Root:                   root,
		ConfigFile:             configFileFor(root, ctx.ConfigPath),
		ConfigSHA256:           ctx.ConfigDigest,
		Overrides:              maps.Clone(opts.Inspect.Overrides),
		CompileDatabase:        compileDB,
		CompileDatabasePresent: pathExists(compileDB),
		BuildReport:            opts.Inspect.BuildReport,
		BuildReportPresent:     pathExists(opts.Inspect.BuildReport),
		TestReport:             opts.Inspect.TestReport,
		TestReportPresent:      pathExists(opts.Inspect.TestReport),
		InstallPrefix:          installPrefix,
		InstallManifest:        filepath.Join(installPrefix, "manifest.json"),
		Units:                  make([]*UnitInspection, 0, len(plan.Active)),
		UnitMap:                make(map[string]*UnitInspection, len(plan.Active)),
		plan:                   plan,
		declarator:             decl,
	}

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
		sort.Strings(deps)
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
