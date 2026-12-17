package pipeline

import (
	"errors"
	"fmt"
	"maps"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
)

func BuildUnifiedGraph(ctx *RuntimeContext, inspection *Inspection, opts GraphOptions) (*UnifiedGraph, error) {
	if ctx == nil || ctx.DepGraph == nil {
		return nil, fmt.Errorf("project dependency graph is not initialized")
	}
	var err error
	if inspection == nil {
		inspection, err = InspectWithOptions(ctx, InspectOptions{FilterDeps: true, deferHostCompiler: opts.DeclareTargets})
		if err != nil {
			return nil, err
		}
	}

	g := &UnifiedGraph{
		Needed:          inspection.needed,
		PackageDeps:     make(map[string][]string),
		TargetDeps:      make(map[string][]string),
		declaredTargets: make(map[string]map[string]*api.Target),
		declaredCtxs:    make(map[string]*api.BuildContext),
		pkgMeta:         make(map[string]build.PkgBuildMeta),
		unmaterialized:  make(map[string]bool),
		inspection:      inspection,
	}

	orderedWorkspacePkgs := orderedWorkspacePackages(ctx)
	included := make(map[string]bool, len(orderedWorkspacePkgs))
	for _, name := range orderedWorkspacePkgs {
		if opts.IncludeAll || inspection.needed[name] {
			included[name] = true
		}
	}

	for _, name := range orderedWorkspacePkgs {
		node := ctx.DepGraph.Packages[name]
		visPath := ""
		if ctx.Resolver != nil {
			visPath = ctx.Resolver.VisibilityPath(name)
		}
		present := IsPackageSourcePresent(ctx, name, node)
		meta := pkgBuildMetaFor(ctx, node, visPath, !present)
		if !present && included[name] {
			g.unmaterialized[name] = true
		}
		if opts.predeclared != nil {
			if preMeta, ok := opts.predeclared.pkgMeta[name]; ok {
				meta = preMeta
			}
			if included[name] && opts.DeclareTargets {
				if declErr := opts.predeclared.pkgErrs[name]; declErr != nil {
					g.Issues = append(g.Issues, GraphIssue{
						Severity: "error",
						Kind:     build.IssueKindTargetDeclare,
						Package:  name,
						Message:  fmt.Sprintf("cannot declare targets for %s: %v", name, declErr),
					})
				} else {
					if buildCtx := opts.predeclared.ctxs[name]; buildCtx != nil {
						g.declaredCtxs[name] = buildCtx
					}
					if targets := opts.predeclared.targets[name]; len(targets) > 0 {
						g.declaredTargets[name] = maps.Clone(targets)
					}
				}
			}
		} else if included[name] && node.Pkg != nil && present && opts.DeclareTargets {
			dirs := inspection.pkgDirs[name]
			if dirs == nil {
				dirs = &api.PkgDirs{SourceDir: ExpectedPackageSourceDir(ctx, name, node)}
			}
			buildCtx, declErr := inspection.declareWithHostLayout(name, dirs, func(dirs *api.PkgDirs) (*api.BuildContext, error) {
				return declareTargetsWithSpec(ctx, name, targetDeclarationSpec{
					dirs:         dirs,
					tc:           inspection.packageToolchains[name],
					globalValues: inspection.GlobalValues,
					knownTargets: g.declaredTargets,
				})
			})
			if errors.Is(declErr, errInspectHostBinding) {
				return nil, declErr
			}
			if declErr != nil {
				g.Issues = append(g.Issues, GraphIssue{
					Severity: "error",
					Kind:     build.IssueKindTargetDeclare,
					Package:  name,
					Message:  fmt.Sprintf("cannot declare targets for %s: %v", name, declErr),
				})
			} else if buildCtx != nil {
				g.declaredCtxs[name] = buildCtx
				targets := make(map[string]*api.Target)
				for tName, t := range buildCtx.GetTargets() {
					targets[tName] = api.SnapshotTarget(t)
				}
				if len(targets) > 0 {
					g.declaredTargets[name] = targets
				}
			}
		}
		g.pkgMeta[name] = meta
	}

	bg := build.AuditBuildGraph(g.declaredTargets, g.pkgMeta, build.GraphAuditOptions{
		Needed:   inspection.needed,
		Included: included,
	})
	g.buildGraph = bg
	g.Packages = bg.Packages
	g.PackageDeps = bg.PackageDeps
	g.PackageEdges = bg.PackageEdges
	g.Targets = bg.Targets
	g.TargetDeps = bg.TargetDeps
	g.TargetEdges = bg.TargetEdges
	g.Issues = append(g.Issues, bg.Issues...)
	g.Roots = RootsFromEdges(ctx, g.Packages, g.PackageEdges, inspection.needed)

	return g, nil
}
