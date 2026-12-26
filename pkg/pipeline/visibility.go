package pipeline

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
	"github.com/spock2300/vmake/pkg/buildscript"
	"github.com/spock2300/vmake/pkg/config"
)

const (
	CodeVisibility       = "VMAKE_E_VISIBILITY"
	CodeVisibilityConfig = buildscript.CodeVisibilityConfig
)

type VisibilityViolation struct {
	Unit    string
	From    string
	To      string
	Rule    string
	Targets []string
	Message string
}

func (v VisibilityViolation) Diagnostic() Diagnostic {
	return Diagnostic{
		Severity: "error",
		Code:     CodeVisibility,
		Kind:     build.IssueKindVisibility,
		Unit:     v.Unit,
		Package:  v.From,
		From:     v.From,
		To:       v.To,
		Rule:     v.Rule,
		Message:  v.Message,
	}
}

func (v VisibilityViolation) GraphIssue(multiUnit bool) GraphIssue {
	msg := v.Message
	if multiUnit && v.Unit != "" {
		msg = "[" + v.Unit + "] " + msg
	}
	return GraphIssue{
		Severity: "error",
		Code:     CodeVisibility,
		Kind:     build.IssueKindVisibility,
		Unit:     v.Unit,
		Package:  v.From,
		From:     v.From,
		To:       v.To,
		Rule:     v.Rule,
		Message:  msg,
	}
}

type VisibilityError struct {
	MultiUnit  bool
	Violations []VisibilityViolation
}

func (e *VisibilityError) Error() string {
	if e == nil || len(e.Violations) == 0 {
		return CodeVisibility + ": visibility violation"
	}
	if len(e.Violations) == 1 {
		v := e.Violations[0]
		if e.MultiUnit && v.Unit != "" {
			return fmt.Sprintf("unit %q: %s", v.Unit, v.Message)
		}
		return v.Message
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s: found %d visibility violation(s):", CodeVisibility, len(e.Violations))
	for _, v := range e.Violations {
		b.WriteString("\n  - ")
		if e.MultiUnit && v.Unit != "" {
			fmt.Fprintf(&b, "[%s] ", v.Unit)
		}
		b.WriteString(v.Message)
	}
	return b.String()
}

func rootVisibilityPolicy(ctx *RuntimeContext) *buildscript.VisibilityPolicy {
	if ctx == nil || ctx.DepGraph == nil {
		return nil
	}
	local := ctx.DepGraph.Containers[api.LocalContainerID]
	if local == nil || local.Manifest == nil {
		return nil
	}
	return local.Manifest.Visibility
}

func sortVisibilityViolations(vs []VisibilityViolation) {
	slices.SortFunc(vs, func(a, b VisibilityViolation) int {
		return cmp.Or(
			cmp.Compare(a.Unit, b.Unit),
			cmp.Compare(a.From, b.From),
			cmp.Compare(a.To, b.To),
			cmp.Compare(a.Rule, b.Rule),
		)
	})
}

func evaluateUnitVisibility(ctx *RuntimeContext, unitName string, needed NeededSet, targets map[string]map[string]*api.Target, includeTargets bool) []VisibilityViolation {
	v, _ := evaluateUnitVisibilityE(ctx, unitName, needed, targets, includeTargets)
	return v
}

func evaluateUnitVisibilityE(ctx *RuntimeContext, unitName string, needed NeededSet, targets map[string]map[string]*api.Target, includeTargets bool) ([]VisibilityViolation, error) {
	policy := rootVisibilityPolicy(ctx)
	if policy == nil || ctx == nil || ctx.DepGraph == nil {
		return nil, nil
	}
	if unitName == "" {
		unitName = config.DefaultUnitName
	}

	activePkgs := make([]string, 0, len(needed))
	for pkg, ok := range needed {
		if ok {
			activePkgs = append(activePkgs, pkg)
		}
	}
	slices.Sort(activePkgs)

	edges := make(map[[2]string][]string)
	addEdge := func(fromPkg, toPkg, via string) {
		if fromPkg == "" || toPkg == "" || fromPkg == toPkg {
			return
		}
		key := [2]string{fromPkg, toPkg}
		list, exists := edges[key]
		if !exists {
			edges[key] = nil
		}
		if via != "" && !slices.Contains(list, via) {
			edges[key] = append(list, via)
		}
	}

	for _, fromPkg := range activePkgs {
		for _, rawDep := range ctx.packageDeps(fromPkg) {
			toPkg := canonicalPkgRef(ctx, fromPkg, rawDep)
			addEdge(fromPkg, toPkg, "")
		}
	}
	srcEdges, _, srcErr := collectActiveSourceEdges(ctx, needed)
	if srcErr != nil {
		return nil, srcErr
	}
	for _, edge := range srcEdges {
		addEdge(edge[0], edge[1], "")
	}

	if includeTargets && len(targets) > 0 {
		for _, fromPkg := range activePkgs {
			tMap := targets[fromPkg]
			if len(tMap) == 0 {
				continue
			}
			for _, tName := range slices.Sorted(maps.Keys(tMap)) {
				t := tMap[tName]
				if t == nil {
					continue
				}
				fromFull := fromPkg + ":" + tName
				recordRef := func(raw string) {
					ref := build.ParseDependencyRef(raw)
					if ref.HasTarget {
						if ref.Package == "" {
							return
						}
						toPkg := canonicalPkgRef(ctx, fromPkg, ref.Package)
						addEdge(fromPkg, toPkg, fromFull+" -> "+toPkg+":"+ref.Target)
						return
					}
					if ref.IsPackagePath() {
						toPkg := canonicalPkgRef(ctx, fromPkg, ref.Package)
						addEdge(fromPkg, toPkg, fromFull+" -> "+toPkg)
					}
				}
				if api.BindTargetUsesRequires(t) {
					for _, rawDep := range ctx.packageDeps(fromPkg) {
						toPkg := canonicalPkgRef(ctx, fromPkg, rawDep)
						addEdge(fromPkg, toPkg, fromFull+" -> "+toPkg+":*")
					}
				}
				for _, dep := range t.Deps() {
					recordRef(dep)
				}
				for _, dep := range t.PrivateDeps() {
					recordRef(dep)
				}
				for _, dep := range t.ObjectInputs() {
					recordRef(dep)
				}
				for _, cu := range api.BindTargetUnitDeps(t) {
					toPkg := canonicalPkgRef(ctx, fromPkg, cu.Package)
					addEdge(fromPkg, toPkg, fmt.Sprintf("%s -> @%s:%s:%s", fromFull, cu.Unit, toPkg, cu.Target))
				}
			}
		}
	}

	var violations []VisibilityViolation
	for key, via := range edges {
		fromPkg, toPkg := key[0], key[1]
		decisions := policy.EvaluateEdge(fromPkg, toPkg)
		if len(decisions) == 0 {
			continue
		}
		sortedVia := append([]string(nil), via...)
		slices.Sort(sortedVia)
		for _, d := range decisions {
			msg := fmt.Sprintf("%s: %s -> %s %s", CodeVisibility, fromPkg, toPkg, d.Reason)
			if len(sortedVia) > 0 {
				msg += fmt.Sprintf(" (via %s)", strings.Join(sortedVia, ", "))
			}
			violations = append(violations, VisibilityViolation{
				Unit:    unitName,
				From:    fromPkg,
				To:      toPkg,
				Rule:    d.Rule,
				Targets: sortedVia,
				Message: msg,
			})
		}
	}
	sortVisibilityViolations(violations)
	return violations, nil
}

// checkPackageVisibility checks post-FilterDeps package edges before source
// preparation. OnConfig and OnConfigureDeps have already run; a rejection here
// prevents source materialization, patch application, lockfile writes, build/
// creation, and compile_commands.json removal.
func (p *MultiUnitPlan) checkPackageVisibility() error {
	return p.checkVisibilityFor(false)
}

// checkVisibility normalizes target edges after declareAllActiveUnits has run
// OnBuild and before finalizeSharedSources performs lock/build/compile_commands
// side effects. Rebuild may still have cleaned old outputs before this point.
func (p *MultiUnitPlan) checkVisibility() error {
	return p.checkVisibilityFor(true)
}

func (p *MultiUnitPlan) checkVisibilityFor(includeTargets bool) error {
	if p == nil || rootVisibilityPolicy(p.RootCtx) == nil {
		return nil
	}
	var all []VisibilityViolation
	for _, uName := range p.Active {
		u := p.Units[uName]
		if u == nil || u.Ctx == nil || u.Conf == nil {
			continue
		}
		var targets map[string]map[string]*api.Target
		if includeTargets && u.Decl != nil {
			targets = u.Decl.allTargets
		}
		violations, err := evaluateUnitVisibilityE(u.Ctx, uName, u.Conf.needed, targets, includeTargets)
		if err != nil {
			return err
		}
		all = append(all, violations...)
	}
	if len(all) == 0 {
		return nil
	}
	sortVisibilityViolations(all)
	return &VisibilityError{MultiUnit: p.MultiUnit, Violations: all}
}
