package pipeline

import (
	"errors"
	"fmt"

	"github.com/spock2300/vmake/internal/issue"
	"github.com/spock2300/vmake/internal/pkgvis"
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
	"github.com/spock2300/vmake/pkg/buildscript"
	"github.com/spock2300/vmake/pkg/resolver"
)

type PackageEdge = build.PackageEdge

type TargetEdge = build.TargetEdge

type GraphIssue = build.GraphIssue

func IssueFor(err error) GraphIssue {
	var visCfgErr *buildscript.VisibilityConfigError
	if errors.As(err, &visCfgErr) {
		return GraphIssue{
			Severity: "error",
			Code:     CodeVisibilityConfig,
			Kind:     build.IssueKindVisibilityConfig,
			Message:  visCfgErr.Error(),
		}
	}
	var visErr *VisibilityError
	if errors.As(err, &visErr) {
		return GraphIssue{
			Severity: "error",
			Code:     CodeVisibility,
			Kind:     build.IssueKindVisibility,
			Message:  visErr.Error(),
		}
	}
	kind := build.IssueKindResolve
	var resolveErr *build.ResolveError
	var internalErr *pkgvis.InternalUseError
	var exportErr *resolver.ExportVisibilityError
	switch {
	case errors.As(err, &resolveErr):
		kind = resolveErr.Kind
	case errors.Is(err, issue.ErrCircularDependency):
		kind = build.IssueKindPackageCycle
	case errors.As(err, &internalErr), errors.As(err, &exportErr):
		kind = build.IssueKindInternalVisibility
	}
	return GraphIssue{Severity: "error", Kind: kind, Message: err.Error()}
}

type UnifiedGraph struct {
	Roots        []string            `json:"roots"`
	Needed       NeededSet           `json:"-"`
	Packages     []string            `json:"packages"`
	PackageDeps  map[string][]string `json:"packageDeps"`
	PackageEdges []PackageEdge       `json:"packageEdges"`
	Targets      []string            `json:"targets"`
	TargetDeps   map[string][]string `json:"targetDeps"`
	TargetEdges  []TargetEdge        `json:"targetEdges"`
	Issues       []GraphIssue        `json:"issues,omitempty"`

	declaredTargets map[string]map[string]*api.Target
	declaredCtxs    map[string]*api.BuildContext
	pkgMeta         map[string]build.PkgBuildMeta
	buildGraph      *build.BuildGraph
}

func targetDeclareIssue(pkgName, targetFull string, err error) GraphIssue {
	return GraphIssue{
		Severity: "error",
		Kind:     build.IssueKindTargetDeclare,
		Package:  pkgName,
		Target:   targetFull,
		Message:  fmt.Sprintf("cannot declare targets for %s: %v", pkgName, err),
	}
}

type WhyStep struct {
	From string   `json:"from"`
	To   string   `json:"to"`
	Via  []string `json:"via,omitempty"`
}

type WhyResult struct {
	Query  string      `json:"query"`
	Kind   string      `json:"kind"`
	Exists bool        `json:"exists"`
	Needed bool        `json:"needed"`
	IsRoot bool        `json:"isRoot"`
	Paths  [][]string  `json:"paths,omitempty"`
	Steps  [][]WhyStep `json:"steps,omitempty"`
	Reason string      `json:"reason,omitempty"`
}

type DepsCheckReport struct {
	Roots            []string     `json:"roots"`
	PackageCount     int          `json:"packageCount"`
	TargetCount      int          `json:"targetCount"`
	PackageEdgeCount int          `json:"packageEdgeCount"`
	TargetEdgeCount  int          `json:"targetEdgeCount"`
	Issues           []GraphIssue `json:"issues"`
}

// DeclaredTargets returns the targets declared for a package, if any.
func (g *UnifiedGraph) DeclaredTargets(name string) map[string]*api.Target {
	if g == nil {
		return nil
	}
	return g.declaredTargets[name]
}

// BuildContext returns the declaration context of a package, which carries the
// install items and sub-graph registrations that targets alone do not.
func (g *UnifiedGraph) BuildContext(name string) (*api.BuildContext, bool) {
	if g == nil {
		return nil, false
	}
	bc, ok := g.declaredCtxs[name]
	return bc, ok
}

// GraphFacts is the stable answer of a built graph: the edges, roots and
// issues a consumer renders. It deliberately omits construction state
// (declarations, per-package meta, validator input) so callers cannot depend on
// how the graph was computed, only on what it says.
type GraphFacts struct {
	Packages     []string
	Needed       NeededSet
	Roots        []string
	Targets      []string
	PackageEdges []PackageEdge
	TargetEdges  []TargetEdge
	PackageDeps  map[string][]string
	TargetDeps   map[string][]string
	Issues       []GraphIssue
}

func (f GraphFacts) clone() GraphFacts {
	cloneMap := func(src map[string][]string) map[string][]string {
		dst := make(map[string][]string, len(src))
		for name, list := range src {
			dst[name] = append([]string(nil), list...)
		}
		return dst
	}
	return GraphFacts{
		Packages:     append([]string(nil), f.Packages...),
		Needed:       f.Needed.Clone(),
		Roots:        append([]string(nil), f.Roots...),
		Targets:      append([]string(nil), f.Targets...),
		PackageEdges: append([]PackageEdge(nil), f.PackageEdges...),
		TargetEdges:  append([]TargetEdge(nil), f.TargetEdges...),
		PackageDeps:  cloneMap(f.PackageDeps),
		TargetDeps:   cloneMap(f.TargetDeps),
		Issues:       append([]GraphIssue(nil), f.Issues...),
	}
}

// Facts snapshots the graph. Slices and maps are copied so a renderer cannot
// mutate the graph it reports on.
func (g *UnifiedGraph) Facts() GraphFacts {
	if g == nil {
		return GraphFacts{}
	}
	return GraphFacts{
		Packages:     g.Packages,
		Needed:       g.Needed,
		Roots:        g.Roots,
		Targets:      g.Targets,
		PackageEdges: g.PackageEdges,
		TargetEdges:  g.TargetEdges,
		PackageDeps:  g.PackageDeps,
		TargetDeps:   g.TargetDeps,
		Issues:       g.Issues,
	}.clone()
}

// ResolvePackageRef canonicalizes a package reference made from fromPkg.
func ResolvePackageRef(ctx *RuntimeContext, _ NeededSet, fromPkg, ref string) string {
	return canonicalPkgRef(ctx, fromPkg, ref)
}

// GraphOptions selects what the unified graph computes. DeclareTargets runs the
// OnBuild callbacks, so callers that only need package edges can turn it off.
type GraphOptions struct {
	IncludeAll     bool
	DeclareTargets bool
	predeclared    *declaredUnit
}
