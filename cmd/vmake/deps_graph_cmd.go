package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	quietpkg "github.com/spock2300/vmake/internal/quiet"
	"github.com/spock2300/vmake/pkg/build"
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
	SchemaVersion int                      `json:"schemaVersion"`
	Command       string                   `json:"command"`
	Query         string                   `json:"query"`
	Kind          string                   `json:"kind"`
	Exists        bool                     `json:"exists"`
	Needed        bool                     `json:"needed"`
	IsRoot        bool                     `json:"isRoot"`
	Paths         [][]string               `json:"paths,omitempty"`
	Steps         [][]pipeline.WhyStep     `json:"steps,omitempty"`
	Reason        string                   `json:"reason,omitempty"`
	Issues        []pipeline.GraphIssue    `json:"issues,omitempty"`
	Units         []pipeline.UnitWhyResult `json:"units,omitempty"`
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
func (app *cliApp) openDepsInspection(execution context.Context, root string, overrides []inspectOverride, req inspectionRequest, jsonOut, locked, offline bool) (*inspectionSession, func(), *pipeline.InspectionFailure) {
	restoreStdout := quietpkg.SilenceStdout()
	restoreStderr := func() {}
	if jsonOut {
		restoreStderr = quietpkg.SilenceStderr()
	}
	policy := lockPolicyFor(true, locked, offline)
	req.project = projectOptions{execution: execution, root: root, policy: &policy, overrides: overrides, skipGitignore: true}
	req.quiet = jsonOut || (!app.verbose && !app.veryVerbose)
	req.execQuiet = req.quiet
	req.facts = true
	session, err := app.openInspection(req)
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

type depsInspectFlags struct {
	jsonOut  bool
	locked   bool
	offline  bool
	setFlags []string
	units    []string
}

func (f *depsInspectFlags) bind(cmd *cobra.Command, withUnits bool, setUsage string) {
	cmd.Flags().BoolVar(&f.jsonOut, "json", false, "print machine-readable JSON")
	cmd.Flags().BoolVar(&f.locked, "locked", false, "require .vmake/vmake.lock to be up-to-date")
	cmd.Flags().BoolVar(&f.offline, "offline", false, "resolve strictly from local cache without network access")
	cmd.Flags().StringArrayVarP(&f.setFlags, "set", "s", nil, setUsage)
	if withUnits {
		cmd.Flags().StringArrayVar(&f.units, "unit", nil, "select build unit(s) (repeatable; multi-unit configs only)")
	}
}

func (f *depsInspectFlags) parseOverrides() ([]inspectOverride, error) {
	overrides, err := parseInspectOverrides(f.setFlags)
	if err != nil {
		return nil, &usageError{err: err}
	}
	return overrides, nil
}

func (app *cliApp) runDepsInspection(execution context.Context, overrides []inspectOverride, units []string, includeAll, jsonOut, locked, offline bool, render func(*pipeline.ProjectInspection) error) error {
	root, err := resolveProjectRoot()
	if err != nil {
		return err
	}
	session, restore, failure := app.openDepsInspection(execution, root, overrides, inspectionRequest{units: units, includeAll: includeAll, includeTargets: true}, jsonOut, locked, offline)
	if failure != nil {
		if failure.Kind == pipeline.FailureUsage {
			return &usageError{err: failure}
		}
		return failure
	}
	defer session.Close()
	restore()
	return render(session.project)
}

func (app *cliApp) newDepsGraphCmd() *cobra.Command {
	var targetLevel, includeAll bool
	var format string
	var flags depsInspectFlags

	cmd := &cobra.Command{
		Use:   "graph",
		Short: "Print the unified package or target dependency graph",
		Long: `Print the unified dependency graph combining package declarations and OnBuild
(AddDeps, AddPrivateDeps, AddObjectInputs, and UseRequires) edges without
building or fetching sources.

By default, each line prints "<from> <to>" at package granularity (matching
'go mod graph'). Pass --targets for "<pkg>:<target>" granularity, or --format
dot|mermaid to render Graphviz DOT or Mermaid flowcharts. Non-public target
edges (private, object-input) are annotated in text/dot/mermaid and reported
via targetEdges[].kinds in --json.

On a multi-unit configuration each active build unit is projected separately:
nodes and edges carry an "@<unit>:" prefix and --json adds "units". Pass
--unit to audit only a unit closure; single-unit output is unchanged.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if flags.jsonOut && cmd.Flags().Changed("format") {
				return &usageError{err: fmt.Errorf("--json cannot be combined with --format")}
			}
			if flags.jsonOut && targetLevel {
				return &usageError{err: fmt.Errorf("--json cannot be combined with --targets")}
			}
			switch format {
			case "text", "dot", "mermaid":
			default:
				return &usageError{err: fmt.Errorf("invalid --format %q (expected text, dot, or mermaid)", format)}
			}
			overrides, err := flags.parseOverrides()
			if err != nil {
				return err
			}
			return app.runDepsInspection(cmd.Context(), overrides, flags.units, includeAll, flags.jsonOut, flags.locked, flags.offline, func(proj *pipeline.ProjectInspection) error {
				facts, err := proj.GraphFacts()
				if err != nil {
					return err
				}
				if flags.jsonOut {
					env := &depsGraphEnvelope{
						SchemaVersion: 1,
						Command:       "deps graph",
						Roots:         nonNilSlice(facts.Roots),
						Packages:      nonNilSlice(facts.Packages),
						PackageEdges:  nonNilSlice(facts.PackageEdges),
						Targets:       nonNilSlice(facts.Targets),
						TargetEdges:   nonNilSlice(facts.TargetEdges),
						Issues:        facts.Issues,
					}
					if proj.MultiUnit {
						env.Units = proj.UnitNames()
					}
					return writePkgJSON(cmd.OutOrStdout(), env)
				}
				warnProjectTargetDeclareIssues(cmd.ErrOrStderr(), proj)
				renderDepsGraph(cmd.OutOrStdout(), facts, targetLevel, format)
				return nil
			})
		},
	}
	cmd.Flags().BoolVar(&targetLevel, "targets", false, "print target-level (<pkg>:<target>) dependency edges")
	cmd.Flags().StringVar(&format, "format", "text", "output format: text, dot, or mermaid")
	cmd.Flags().BoolVar(&includeAll, "all", false, "include resolved workspace packages not needed by active roots")
	flags.bind(cmd, true, "override an option for this run only (format: [@unit:][pkg:]option=value)")
	cmd.RegisterFlagCompletionFunc("format", completeStatic("text", "dot", "mermaid"))
	return cmd
}

func (app *cliApp) newDepsWhyCmd() *cobra.Command {
	var allPaths bool
	var flags depsInspectFlags

	cmd := &cobra.Command{
		Use:   "why <pkg|pkg:target>",
		Short: "Explain why a package or target is needed by the root build",
		Long: `Show the dependency chain from active root package(s) or target(s) to the
queried package or <pkg>:<target>, including the package declaration or OnBuild target
edge that introduced each hop.

On a multi-unit configuration pass --unit to select a unit closure or query a
unit directly with "@<unit>:<pkg|pkg:target>"; results are printed per unit
with "@<unit>:" prefixes and --json adds per-unit entries under "units".`,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: app.completeDepsWhyArg,
		RunE: func(cmd *cobra.Command, args []string) error {
			rawQuery := strings.TrimSpace(args[0])
			if rawQuery == "" {
				return &usageError{err: fmt.Errorf("empty package or target query")}
			}
			overrides, err := flags.parseOverrides()
			if err != nil {
				return err
			}
			query, _, units, err := resolveUnitQuery(rawQuery, flags.units)
			if err != nil {
				return &usageError{err: err}
			}
			return app.runDepsInspection(cmd.Context(), overrides, units, false, flags.jsonOut, flags.locked, flags.offline, func(proj *pipeline.ProjectInspection) error {
				res, err := proj.WhyQuery(query, allPaths)
				if err != nil {
					return err
				}
				if flags.jsonOut {
					env := &depsWhyEnvelope{
						SchemaVersion: 1,
						Command:       "deps why",
						Query:         res.Merged.Query,
						Kind:          res.Merged.Kind,
						Exists:        res.Merged.Exists,
						Needed:        res.Merged.Needed,
						IsRoot:        res.Merged.IsRoot,
						Paths:         res.Merged.Paths,
						Steps:         res.Merged.Steps,
						Reason:        res.Merged.Reason,
						Issues:        res.Issues,
					}
					if res.MultiUnit {
						env.Units = res.Units
					}
					if err := writePkgJSON(cmd.OutOrStdout(), env); err != nil {
						return err
					}
					if !res.Merged.Exists {
						return errors.New(res.Merged.Reason)
					}
					return nil
				}
				warnProjectTargetDeclareIssues(cmd.ErrOrStderr(), proj)
				if !res.MultiUnit {
					if !res.Merged.Exists {
						return errors.New(res.Merged.Reason)
					}
					renderDepsWhy(cmd.OutOrStdout(), &res.Merged)
					return nil
				}
				var chosen []int
				for i := range res.Units {
					if res.Units[i].Needed || res.Units[i].IsRoot {
						chosen = append(chosen, i)
					}
				}
				if len(chosen) == 0 {
					if i := slices.IndexFunc(res.Units, func(u pipeline.UnitWhyResult) bool { return u.Exists }); i >= 0 {
						chosen = append(chosen, i)
					}
				}
				if len(chosen) == 0 {
					return errors.New(res.Merged.Reason)
				}
				for i, idx := range chosen {
					if i > 0 {
						fmt.Fprintln(cmd.OutOrStdout())
					}
					renderDepsWhy(cmd.OutOrStdout(), &res.Units[idx].WhyResult)
				}
				return nil
			})
		},
	}
	cmd.Flags().BoolVar(&allPaths, "all", false, "show multiple dependency paths instead of only the shortest path")
	flags.bind(cmd, true, "override an option for this run only (format: [@unit:][pkg:]option=value)")
	return cmd
}

func (app *cliApp) newDepsCheckCmd() *cobra.Command {
	var flags depsInspectFlags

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
			overrides, err := flags.parseOverrides()
			if err != nil {
				return err
			}
			root, rootErr := resolveProjectRoot()
			if rootErr != nil {
				if !errors.Is(rootErr, errNotInProject) {
					return rootErr
				}
				if flags.jsonOut {
					return finishDepsCheck(cmd.OutOrStdout(), true, &pipeline.DepsCheckReport{
						Issues: []pipeline.GraphIssue{pipeline.IssueFor(errNotInProject)},
					})
				}
				return errNotInProject
			}

			session, restore, failure := app.openDepsInspection(cmd.Context(), root, overrides, inspectionRequest{includeTargets: true, auditBoundaries: true}, flags.jsonOut, flags.locked, flags.offline)
			if failure != nil {
				if failure.Kind == pipeline.FailureUsage {
					return &usageError{err: failure}
				}
				issue := pipeline.IssueFor(failure)
				return finishDepsCheck(cmd.OutOrStdout(), flags.jsonOut, &pipeline.DepsCheckReport{
					Issues: []pipeline.GraphIssue{issue},
				})
			}
			defer session.Close()
			report := session.project.CheckDeps()
			restore()
			return finishDepsCheck(cmd.OutOrStdout(), flags.jsonOut, report)
		},
	}
	flags.bind(cmd, false, "override an option for this run only (format: [pkg:]option=value)")
	return cmd
}

func warnTargetDeclareIssues(w io.Writer, unit string, facts pipeline.GraphFacts) {
	for _, iss := range facts.Issues {
		if iss.Kind != build.IssueKindTargetDeclare || !facts.Needed.Has(iss.Package) {
			continue
		}
		if unit != "" {
			fmt.Fprintf(w, "Warning: unit %s: %s\n", unit, iss.Message)
		} else {
			fmt.Fprintf(w, "Warning: %s\n", iss.Message)
		}
	}
}

func warnProjectTargetDeclareIssues(w io.Writer, proj *pipeline.ProjectInspection) {
	for _, u := range proj.Units {
		unit := ""
		if proj.MultiUnit {
			unit = u.Name
		}
		warnTargetDeclareIssues(w, unit, u.Inspection.GraphFacts())
	}
}

func finishDepsCheck(w io.Writer, jsonOut bool, report *pipeline.DepsCheckReport) error {
	issues := nonNilSlice(report.Issues)
	status := "ok"
	if len(issues) > 0 {
		status = "error"
	}
	if jsonOut {
		if err := writePkgJSON(w, &depsCheckEnvelope{
			SchemaVersion:    1,
			Command:          "deps check",
			Status:           status,
			Roots:            nonNilSlice(report.Roots),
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

func isPublicOnlyKinds(kinds []string) bool {
	return len(kinds) == 0 || (len(kinds) == 1 && kinds[0] == build.EdgeKindPublic)
}

func renderDepsGraph(w io.Writer, facts pipeline.GraphFacts, targetLevel bool, format string) {
	type graphEdge struct {
		from  string
		to    string
		kinds []string
	}
	var nodes []string
	var edges []graphEdge
	if targetLevel {
		nodes = facts.Targets
		edges = make([]graphEdge, 0, len(facts.TargetEdges))
		for _, te := range facts.TargetEdges {
			edges = append(edges, graphEdge{from: te.From, to: te.To, kinds: te.Kinds})
		}
	} else {
		nodes = facts.Packages
		edges = make([]graphEdge, 0, len(facts.PackageEdges))
		for _, pe := range facts.PackageEdges {
			edges = append(edges, graphEdge{from: pe.From, to: pe.To})
		}
	}

	switch format {
	case "text":
		for _, e := range edges {
			if targetLevel && !isPublicOnlyKinds(e.kinds) {
				fmt.Fprintf(w, "%s %s [%s]\n", e.from, e.to, strings.Join(e.kinds, ","))
			} else {
				fmt.Fprintf(w, "%s %s\n", e.from, e.to)
			}
		}
	case "dot":
		fmt.Fprintln(w, "digraph vmake_deps {")
		fmt.Fprintln(w, "  rankdir=LR;")
		for _, n := range nodes {
			fmt.Fprintf(w, "  %s;\n", strconv.Quote(n))
		}
		for _, e := range edges {
			if targetLevel && !isPublicOnlyKinds(e.kinds) {
				style := "dashed"
				if len(e.kinds) == 1 && e.kinds[0] == build.EdgeKindObjectInput {
					style = "dotted"
				}
				fmt.Fprintf(w, "  %s -> %s [label=%s, style=%s];\n",
					strconv.Quote(e.from), strconv.Quote(e.to),
					strconv.Quote(strings.Join(e.kinds, ",")), style)
			} else {
				fmt.Fprintf(w, "  %s -> %s;\n", strconv.Quote(e.from), strconv.Quote(e.to))
			}
		}
		fmt.Fprintln(w, "}")
	case "mermaid":
		fmt.Fprintln(w, "flowchart TD")
		ids := make(map[string]string, len(nodes))
		ensureID := func(n string) string {
			if id, ok := ids[n]; ok {
				return id
			}
			id := fmt.Sprintf("n%d", len(ids))
			ids[n] = id
			fmt.Fprintf(w, "  %s[%s]\n", id, strconv.Quote(n))
			return id
		}
		for _, n := range nodes {
			ensureID(n)
		}
		for _, e := range edges {
			fromID := ensureID(e.from)
			toID := ensureID(e.to)
			if targetLevel && !isPublicOnlyKinds(e.kinds) {
				fmt.Fprintf(w, "  %s -. %s .-> %s\n", fromID, strconv.Quote(strings.Join(e.kinds, ",")), toID)
			} else {
				fmt.Fprintf(w, "  %s --> %s\n", fromID, toID)
			}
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

	if root, err := resolveProjectRoot(); err == nil {
		wantTargets := strings.Contains(toComplete, ":")
		if session, restore, err := app.openDepsInspection(cmd.Context(), root, nil, inspectionRequest{includeAll: true, includeTargets: wantTargets}, true, false, true); err == nil {
			defer session.Close()
			for name := range session.ctx.DepGraph.Packages {
				add(name)
			}
			for id, c := range session.ctx.DepGraph.Containers {
				if c != nil && !c.IsLocal() {
					add(id)
				}
			}
			if wantTargets {
				if facts, err := session.project.GraphFacts(); err == nil {
					for _, target := range facts.Targets {
						add(target)
					}
				}
			}
			restore()
		}
	}

	slices.Sort(refs)
	return refs, cobra.ShellCompDirectiveNoFileComp
}

func nonNilSlice[T any](in []T) []T {
	if in == nil {
		return []T{}
	}
	return in
}
