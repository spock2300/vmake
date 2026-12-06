package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	quietpkg "github.com/spock2300/vmake/internal/quiet"
	"github.com/spock2300/vmake/pkg/pipeline"
)

type depsGraphEnvelope struct {
	SchemaVersion int                    `json:"schemaVersion"`
	Command       string                 `json:"command"`
	Roots         []string               `json:"roots"`
	Packages      []string               `json:"packages"`
	PackageEdges  []pipeline.PackageEdge `json:"packageEdges"`
	Targets       []string               `json:"targets"`
	TargetEdges   []pipeline.TargetEdge  `json:"targetEdges"`
	Issues        []pipeline.GraphIssue  `json:"issues,omitempty"`
	Units         []string               `json:"units,omitempty"`
}

type depsWhyEnvelope struct {
	SchemaVersion int                   `json:"schemaVersion"`
	Command       string                `json:"command"`
	Query         string                `json:"query"`
	Kind          string                `json:"kind"`
	Exists        bool                  `json:"exists"`
	Needed        bool                  `json:"needed"`
	IsRoot        bool                  `json:"isRoot"`
	Paths         [][]string            `json:"paths,omitempty"`
	Steps         [][]pipeline.WhyStep  `json:"steps,omitempty"`
	Reason        string                `json:"reason,omitempty"`
	Issues        []pipeline.GraphIssue `json:"issues,omitempty"`
	Units         []depsWhyUnit         `json:"units,omitempty"`
}

type depsCheckEnvelope struct {
	SchemaVersion    int                   `json:"schemaVersion"`
	Command          string                `json:"command"`
	Status           string                `json:"status"`
	Roots            []string              `json:"roots"`
	PackageCount     int                   `json:"packageCount"`
	TargetCount      int                   `json:"targetCount"`
	PackageEdgeCount int                   `json:"packageEdgeCount"`
	TargetEdgeCount  int                   `json:"targetEdgeCount"`
	Issues           []pipeline.GraphIssue `json:"issues"`
}

// openDepsInspection opens a deps inspection command's project with the shared
// quiet and lock conventions: it silences the process streams while the project
// is opened and returns the session with the function that restores them.
// Callers restore before writing their output; project-root errors stay with
// the caller, which owns their per-command reporting.
func (app *cliApp) openDepsInspection(execution context.Context, root string, overrides []inspectOverride, jsonOut, locked, offline bool) (*inspectionSession, func(), error) {
	restoreStdout := quietpkg.SilenceStdout()
	restoreStderr := func() {}
	if jsonOut {
		restoreStderr = quietpkg.SilenceStderr()
	}
	policy := lockPolicyFor(true, locked, offline)
	quiet := jsonOut || (!app.verbose && !app.veryVerbose)
	session, err := app.openInspection(inspectionRequest{
		project:   projectOptions{execution: execution, root: root, policy: &policy, overrides: overrides, skipGitignore: true},
		quiet:     quiet,
		execQuiet: quiet,
	})
	if err != nil {
		restoreStdout()
		restoreStderr()
		return nil, nil, err
	}
	restore := func() {
		restoreStdout()
		restoreStderr()
	}
	return session, restore, nil
}

type depsInspection struct {
	Ctx        *RuntimeContext
	Inspection *pipeline.Inspection
	Graph      *pipeline.UnifiedGraph
	Multi      *pipeline.MultiUnitInspection
}

// runDepsInspection opens the shared preamble and hands the built graph to
// render with the process streams restored. Multi-unit projects build one
// inspection per selected unit; single-unit projects keep the shared graph.
func (app *cliApp) runDepsInspection(execution context.Context, overrides []inspectOverride, units []string, includeAll, jsonOut, locked, offline bool, render func(*depsInspection) error) error {
	root, err := resolveProjectRoot()
	if err != nil {
		if errors.Is(err, errNotInProject) {
			return errNotInProject
		}
		return err
	}
	session, restore, err := app.openDepsInspection(execution, root, overrides, jsonOut, locked, offline)
	if err != nil {
		return unwrapDepsOpenErr(err)
	}
	defer session.Close()
	if session.ctx.ResolvedConfig != nil && session.ctx.ResolvedConfig.MultiUnit {
		mu, muErr := pipeline.InspectMultiUnit(session.ctx, units, inspectOverridesToEphemeral(overrides), pipeline.InspectOptions{FilterDeps: true, Facts: true, IncludeAll: includeAll}, true)
		restore()
		if muErr != nil {
			return muErr
		}
		return render(&depsInspection{Ctx: session.ctx, Inspection: session.inspection, Multi: mu})
	}
	if len(units) > 0 {
		restore()
		return &usageError{err: errors.New("--unit is only valid for multi-unit configurations")}
	}
	graph := attachInspectionGraphOptions(session.ctx, session.inspection, pipeline.GraphOptions{IncludeAll: includeAll, DeclareTargets: true})
	restore()
	if err := session.inspection.GraphError(); err != nil {
		return err
	}
	return render(&depsInspection{Ctx: session.ctx, Inspection: session.inspection, Graph: graph})
}

func (app *cliApp) newDepsGraphCmd() *cobra.Command {
	var targetLevel bool
	var format string
	var includeAll bool
	var jsonOut bool
	var locked bool
	var offline bool
	var setFlags []string
	var units []string

	cmd := &cobra.Command{
		Use:   "graph",
		Short: "Print the unified package or target dependency graph",
		Long: `Print the unified dependency graph combining OnRequire and OnBuild (AddDeps and
UseRequires) edges without building or fetching sources.

By default, each line prints "<from> <to>" at package granularity (matching
'go mod graph'). Pass --targets for "<pkg>:<target>" granularity, or --format
dot|mermaid to render Graphviz DOT or Mermaid flowcharts.

On a multi-unit configuration each active build unit is projected separately:
nodes and edges carry an "@<unit>:" prefix and --json adds "units". Pass
--unit to audit only a unit closure; single-unit output is unchanged.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if jsonOut && cmd.Flags().Changed("format") {
				return &usageError{err: fmt.Errorf("--json cannot be combined with --format")}
			}
			if jsonOut && targetLevel {
				return &usageError{err: fmt.Errorf("--json cannot be combined with --targets")}
			}
			switch format {
			case "text", "dot", "mermaid":
			default:
				return &usageError{err: fmt.Errorf("invalid --format %q (expected text, dot, or mermaid)", format)}
			}
			overrides, err := parseInspectOverrides(setFlags)
			if err != nil {
				return &usageError{err: err}
			}
			return app.runDepsInspection(cmd.Context(), overrides, units, includeAll, jsonOut, locked, offline, func(view *depsInspection) error {
				facts, err := depsGraphFacts(view)
				if err != nil {
					return err
				}
				if jsonOut {
					env := &depsGraphEnvelope{
						SchemaVersion: 1,
						Command:       "deps graph",
						Roots:         nonNilStrings(facts.Roots),
						Packages:      nonNilStrings(facts.Packages),
						PackageEdges:  nonNilPackageEdges(facts.PackageEdges),
						Targets:       nonNilStrings(facts.Targets),
						TargetEdges:   nonNilTargetEdges(facts.TargetEdges),
						Issues:        facts.Issues,
					}
					if view.Multi != nil {
						env.Units = multiUnitNames(view.Multi)
					}
					return writeDepsJSON(cmd.OutOrStdout(), env)
				}
				if view.Multi != nil {
					warnMultiUnitTargetDeclareIssues(cmd.ErrOrStderr(), view.Multi)
				} else {
					warnTargetDeclareIssues(cmd.ErrOrStderr(), facts)
				}
				renderDepsGraph(cmd.OutOrStdout(), facts, targetLevel, format)
				return nil
			})
		},
	}
	cmd.Flags().BoolVar(&targetLevel, "targets", false, "print target-level (<pkg>:<target>) dependency edges")
	cmd.Flags().StringVar(&format, "format", "text", "output format: text, dot, or mermaid")
	cmd.Flags().BoolVar(&includeAll, "all", false, "include resolved workspace packages not needed by active roots")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "print machine-readable JSON")
	cmd.Flags().BoolVar(&locked, "locked", false, "require .vmake/vmake.lock to be up-to-date")
	cmd.Flags().BoolVar(&offline, "offline", false, "resolve strictly from local cache without network access")
	cmd.Flags().StringArrayVarP(&setFlags, "set", "s", nil, "override an option for this run only (format: [@unit:][pkg:]option=value)")
	cmd.Flags().StringArrayVar(&units, "unit", nil, "select build unit(s) (repeatable; multi-unit configs only)")
	cmd.RegisterFlagCompletionFunc("format", func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		return []string{"text", "dot", "mermaid"}, cobra.ShellCompDirectiveNoFileComp
	})
	return cmd
}

func (app *cliApp) newDepsWhyCmd() *cobra.Command {
	var allPaths bool
	var jsonOut bool
	var locked bool
	var offline bool
	var setFlags []string
	var units []string

	cmd := &cobra.Command{
		Use:   "why <pkg|pkg:target>",
		Short: "Explain why a package or target is needed by the root build",
		Long: `Show the dependency chain from active root package(s) or target(s) to the
queried package or <pkg>:<target>, including the OnRequire or OnBuild target
edge that introduced each hop.

On a multi-unit configuration pass --unit to select a unit closure or query a
unit directly with "@<unit>:<pkg|pkg:target>"; results are printed per unit
with "@<unit>:" prefixes and --json adds per-unit entries under "units".`,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: app.completeDepsWhyArg,
		RunE: func(cmd *cobra.Command, args []string) error {
			query := strings.TrimSpace(args[0])
			if query == "" {
				return &usageError{err: fmt.Errorf("empty package or target query")}
			}
			overrides, err := parseInspectOverrides(setFlags)
			if err != nil {
				return &usageError{err: err}
			}
			query, unitQuery, queryErr := splitUnitQuery(strings.TrimSpace(args[0]))
			if queryErr != nil {
				return &usageError{err: queryErr}
			}
			if unitQuery != "" {
				if len(units) > 0 && !containsString(units, unitQuery) {
					return &usageError{err: fmt.Errorf("query unit %q conflicts with --unit %s", unitQuery, strings.Join(units, ","))}
				}
				units = []string{unitQuery}
			}
			return app.runDepsInspection(cmd.Context(), overrides, units, false, jsonOut, locked, offline, func(view *depsInspection) error {
				if view.Multi != nil {
					results, err := multiUnitWhy(view.Multi, query, allPaths)
					if err != nil {
						return err
					}
					return renderMultiUnitWhy(cmd.OutOrStdout(), cmd.ErrOrStderr(), jsonOut, view.Multi, results, query)
				}
				res := pipeline.WhyQuery(view.Ctx, view.Graph, query, allPaths)
				facts := view.Inspection.GraphFacts()
				if jsonOut {
					if err := writeDepsJSON(cmd.OutOrStdout(), &depsWhyEnvelope{
						SchemaVersion: 1,
						Command:       "deps why",
						Query:         res.Query,
						Kind:          res.Kind,
						Exists:        res.Exists,
						Needed:        res.Needed,
						IsRoot:        res.IsRoot,
						Paths:         res.Paths,
						Steps:         res.Steps,
						Reason:        res.Reason,
						Issues:        facts.Issues,
					}); err != nil {
						return err
					}
					if !res.Exists {
						return errors.New(res.Reason)
					}
					return nil
				}
				warnTargetDeclareIssues(cmd.ErrOrStderr(), facts)
				if !res.Exists {
					return errors.New(res.Reason)
				}
				renderDepsWhy(cmd.OutOrStdout(), res)
				return nil
			})
		},
	}
	cmd.Flags().BoolVar(&allPaths, "all", false, "show multiple dependency paths instead of only the shortest path")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "print machine-readable JSON")
	cmd.Flags().BoolVar(&locked, "locked", false, "require .vmake/vmake.lock to be up-to-date")
	cmd.Flags().BoolVar(&offline, "offline", false, "resolve strictly from local cache without network access")
	cmd.Flags().StringArrayVarP(&setFlags, "set", "s", nil, "override an option for this run only (format: [@unit:][pkg:]option=value)")
	cmd.Flags().StringArrayVar(&units, "unit", nil, "select build unit(s) (repeatable; multi-unit configs only)")
	return cmd
}

func (app *cliApp) newDepsCheckCmd() *cobra.Command {
	var jsonOut bool
	var locked bool
	var offline bool
	var setFlags []string

	cmd := &cobra.Command{
		Use:   "check",
		Short: "Verify DAG acyclicity, internal/ visibility, and header boundaries",
		Long: `Audit the project dependency architecture against VMake's Go-style rules:
  1. Package-level and target-level DAG acyclicity (including cross-package
     reverse target edges)
  2. Go-style internal/ directory visibility across local and remote packages
  3. Declared target dependency existence and self-contained package paths
  4. C/C++ public and direct header boundary enforcement (via .d depfiles when
     built, or static #include scanning on cold trees)

Exits 0 when clean and 1 when any violation is detected.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			overrides, err := parseInspectOverrides(setFlags)
			if err != nil {
				return &usageError{err: err}
			}
			root, rootErr := resolveProjectRoot()
			if rootErr != nil {
				if !errors.Is(rootErr, errNotInProject) {
					return rootErr
				}
				if jsonOut {
					return finishDepsCheck(cmd.OutOrStdout(), true, &pipeline.DepsCheckReport{
						Issues: []pipeline.GraphIssue{pipeline.IssueFor(errNotInProject)},
					})
				}
				return errNotInProject
			}

			session, restore, err := app.openDepsInspection(cmd.Context(), root, overrides, jsonOut, locked, offline)
			if err != nil {
				var overrideErr *optionOverrideError
				if errors.As(err, &overrideErr) {
					return &usageError{err: overrideErr.err}
				}
				issue := pipeline.IssueFor(err)
				return finishDepsCheck(cmd.OutOrStdout(), jsonOut, &pipeline.DepsCheckReport{
					Issues: []pipeline.GraphIssue{issue},
				})
			}
			defer session.Close()
			report, err := pipeline.CheckProjectDeps(session.ctx, session.inspection)
			restore()
			if err != nil {
				issue := pipeline.IssueFor(err)
				return finishDepsCheck(cmd.OutOrStdout(), jsonOut, &pipeline.DepsCheckReport{
					Issues: []pipeline.GraphIssue{issue},
				})
			}
			return finishDepsCheck(cmd.OutOrStdout(), jsonOut, report)
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "print machine-readable JSON")
	cmd.Flags().BoolVar(&locked, "locked", false, "require .vmake/vmake.lock to be up-to-date")
	cmd.Flags().BoolVar(&offline, "offline", false, "resolve strictly from local cache without network access")
	cmd.Flags().StringArrayVarP(&setFlags, "set", "s", nil, "override an option for this run only (format: [pkg:]option=value)")
	return cmd
}

func unwrapDepsOpenErr(err error) error {
	var overrideErr *optionOverrideError
	if errors.As(err, &overrideErr) {
		return &usageError{err: overrideErr.err}
	}
	return err
}

// warnTargetDeclareIssues reports declaration failures for the active package
// set. --all declares every resolved package, and a package outside the active
// roots is allowed to reject the current configuration.
func warnTargetDeclareIssues(w io.Writer, facts pipeline.GraphFacts) {
	for _, iss := range facts.Issues {
		if iss.Kind != "target-declare" {
			continue
		}
		if !facts.Needed.Has(iss.Package) {
			continue
		}
		fmt.Fprintf(w, "Warning: %s\n", iss.Message)
	}
}

func finishDepsCheck(w io.Writer, jsonOut bool, report *pipeline.DepsCheckReport) error {
	issues := report.Issues
	if issues == nil {
		issues = []pipeline.GraphIssue{}
	}
	status := "ok"
	if len(issues) > 0 {
		status = "error"
	}
	if jsonOut {
		if err := writeDepsJSON(w, &depsCheckEnvelope{
			SchemaVersion:    1,
			Command:          "deps check",
			Status:           status,
			Roots:            nonNilStrings(report.Roots),
			PackageCount:     report.PackageCount,
			TargetCount:      report.TargetCount,
			PackageEdgeCount: report.PackageEdgeCount,
			TargetEdgeCount:  report.TargetEdgeCount,
			Issues:           issues,
		}); err != nil {
			return err
		}
		if len(issues) > 0 {
			return fmt.Errorf("found %d dependency architecture issue(s)", len(issues))
		}
		return nil
	}

	if len(issues) == 0 {
		fmt.Fprintf(w, "Dependency graph OK: %d package(s), %d target(s), %d package edge(s), %d target edge(s)\n",
			report.PackageCount, report.TargetCount, report.PackageEdgeCount, report.TargetEdgeCount)
		return nil
	}

	for _, iss := range issues {
		fmt.Fprintf(w, "[%s] %s\n", iss.Kind, iss.Message)
	}
	return fmt.Errorf("found %d dependency architecture issue(s)", len(issues))
}

func renderDepsGraph(w io.Writer, facts pipeline.GraphFacts, targetLevel bool, format string) {
	var nodes []string
	var edges [][2]string
	if targetLevel {
		nodes = facts.Targets
		edges = make([][2]string, 0, len(facts.TargetEdges))
		for _, te := range facts.TargetEdges {
			edges = append(edges, [2]string{te.From, te.To})
		}
	} else {
		nodes = facts.Packages
		edges = make([][2]string, 0, len(facts.PackageEdges))
		for _, pe := range facts.PackageEdges {
			edges = append(edges, [2]string{pe.From, pe.To})
		}
	}

	switch format {
	case "text":
		for _, e := range edges {
			fmt.Fprintf(w, "%s %s\n", e[0], e[1])
		}
	case "dot":
		fmt.Fprintln(w, "digraph vmake_deps {")
		fmt.Fprintln(w, "  rankdir=LR;")
		for _, n := range nodes {
			fmt.Fprintf(w, "  %s;\n", strconv.Quote(n))
		}
		for _, e := range edges {
			fmt.Fprintf(w, "  %s -> %s;\n", strconv.Quote(e[0]), strconv.Quote(e[1]))
		}
		fmt.Fprintln(w, "}")
	case "mermaid":
		fmt.Fprintln(w, "flowchart TD")
		ids := make(map[string]string, len(nodes))
		for i, n := range nodes {
			id := fmt.Sprintf("n%d", i)
			ids[n] = id
			fmt.Fprintf(w, "  %s[%s]\n", id, strconv.Quote(n))
		}
		nextID := len(nodes)
		ensureID := func(n string) string {
			if id, ok := ids[n]; ok {
				return id
			}
			id := fmt.Sprintf("n%d", nextID)
			nextID++
			ids[n] = id
			fmt.Fprintf(w, "  %s[%s]\n", id, strconv.Quote(n))
			return id
		}
		for _, e := range edges {
			fromID := ensureID(e[0])
			toID := ensureID(e[1])
			fmt.Fprintf(w, "  %s --> %s\n", fromID, toID)
		}
	}
}

func renderDepsWhy(w io.Writer, res *pipeline.WhyResult) {
	fmt.Fprintf(w, "# %s\n", res.Query)
	if !res.Needed {
		fmt.Fprintf(w, "(%s)\n", res.Reason)
		return
	}
	if res.IsRoot {
		fmt.Fprintf(w, "%s (root)\n", res.Query)
		return
	}
	if len(res.Steps) == 0 {
		if res.Reason != "" {
			fmt.Fprintf(w, "%s (%s)\n", res.Query, res.Reason)
		} else {
			fmt.Fprintf(w, "%s\n", res.Query)
		}
		return
	}
	for pIdx, path := range res.Paths {
		if pIdx > 0 {
			fmt.Fprintln(w)
		}
		if len(path) == 0 {
			continue
		}
		fmt.Fprintln(w, path[0])
		steps := res.Steps[pIdx]
		for i, step := range steps {
			indent := strings.Repeat("  ", i+1)
			if len(step.Via) > 0 {
				fmt.Fprintf(w, "%s└── %s (%s)\n", indent, step.To, strings.Join(step.Via, ", "))
			} else {
				fmt.Fprintf(w, "%s└── %s\n", indent, step.To)
			}
		}
	}
}

func (app *cliApp) completeDepsWhyArg(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	if len(args) > 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	seen := make(map[string]bool)
	var refs []string
	add := func(s string) {
		if s != "" && !seen[s] {
			seen[s] = true
			refs = append(refs, s)
		}
	}

	base, _ := completeDepsPkgRef(cmd, args, toComplete)
	for _, s := range base {
		add(s)
	}

	root, rootErr := resolveProjectRoot()
	if rootErr != nil {
		sort.Strings(refs)
		return refs, cobra.ShellCompDirectiveNoFileComp
	}
	session, restore, err := app.openDepsInspection(cmd.Context(), root, nil, true, false, true)
	if err != nil {
		sort.Strings(refs)
		return refs, cobra.ShellCompDirectiveNoFileComp
	}
	defer session.Close()
	for name := range session.ctx.DepGraph.Packages {
		add(name)
	}
	for id, c := range session.ctx.DepGraph.Containers {
		if c != nil && !c.IsLocal() {
			add(id)
		}
	}
	if strings.Contains(toComplete, ":") {
		g := attachInspectionGraphOptions(session.ctx, session.inspection, pipeline.GraphOptions{IncludeAll: true, DeclareTargets: true})
		if g != nil {
			for _, target := range g.Facts().Targets {
				add(target)
			}
		}
	}
	restore()

	sort.Strings(refs)
	return refs, cobra.ShellCompDirectiveNoFileComp
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func nonNilPackageEdges(in []pipeline.PackageEdge) []pipeline.PackageEdge {
	if in == nil {
		return []pipeline.PackageEdge{}
	}
	return in
}

func nonNilTargetEdges(in []pipeline.TargetEdge) []pipeline.TargetEdge {
	if in == nil {
		return []pipeline.TargetEdge{}
	}
	return in
}
