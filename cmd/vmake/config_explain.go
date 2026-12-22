package main

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/spock2300/vmake/internal/quiet"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/pipeline"
)

type explainOptions struct {
	units, sets []string
	goal        string
	check, json bool
}

type explainDocument struct {
	SchemaVersion int           `json:"schemaVersion"`
	Goal          string        `json:"goal,omitempty"`
	Units         []explainUnit `json:"units"`
	DraftCheck    string        `json:"draftCheck,omitempty"`
	Issues        []string      `json:"issues,omitempty"`
}

type explainUnit struct {
	config.Explanation
	Analysis *config.Analysis `json:"analysis,omitempty"`
}

func (app *cliApp) newConfigExplainCmd() *cobra.Command {
	var opts explainOptions
	cmd := &cobra.Command{Use: "explain <pkg>", Short: "Explain package reachability and optionally suggest configuration edits without saving", Args: cobra.ExactArgs(1), Run: func(cmd *cobra.Command, args []string) { app.explainConfig(cmd, args[0], opts) }}
	addConfigFlag(cmd)
	f := cmd.Flags()
	f.StringArrayVar(&opts.units, "unit", nil, "select a build unit (repeatable without --goal; alternatively use @unit:<pkg>)")
	f.StringArrayVarP(&opts.sets, "set", "s", nil, "override an option for this run only (format: [@unit:][pkg:]option=value)")
	f.StringVar(&opts.goal, "goal", "", "search for edits to make the package active or inactive in one unit")
	f.BoolVar(&opts.check, "check", false, "strictly validate the suggested drafts or, without edits, the current draft")
	f.BoolVar(&opts.json, "json", false, "print a versioned JSON document")
	return cmd
}

func (app *cliApp) explainConfig(cmd *cobra.Command, raw string, opts explainOptions) {
	pkg, unit, err := splitUnitQuery(raw)
	if err != nil {
		fatalUsage("%v", err)
	}
	if pkg == "" || strings.Contains(pkg, ":") {
		fatalUsage("expected a package, got %q", raw)
	}
	if cmd.Flags().Changed("goal") && opts.goal != "active" && opts.goal != "inactive" {
		fatalUsage("--goal must be active or inactive")
	}
	if unit != "" {
		if len(opts.units) > 0 && (len(opts.units) != 1 || opts.units[0] != unit) {
			fatalUsage("query unit %q conflicts with --unit", unit)
		}
		opts.units = []string{unit}
	}
	for _, name := range opts.units {
		if err := config.ValidateUnitName(name); err != nil {
			fatalUsage("%v", err)
		}
	}
	overrides, err := parseInspectOverrides(opts.sets)
	if err != nil {
		fatalUsage("%v", err)
	}
	root, err := resolveProjectRoot()
	if err != nil {
		fatalResolveRoot(err)
	}
	defer quiet.ProbeScope(true, true)()
	ctx, err := app.openProject(projectOptions{execution: cmd.Context(), root: root, skipGitignore: true, overrides: overrides})
	if err != nil {
		failure := openFailure(stageOpen, err)
		if failure.Kind == pipeline.FailureUsage {
			fatalUsage("%v", failure)
		}
		fatalErr(failure)
	}
	defer closeProject(ctx)
	if ctx.ResolvedConfig.MultiUnit {
		if opts.goal != "" && len(opts.units) != 1 {
			fatalUsage("--goal requires exactly one build unit (use @unit: or --unit)")
		}
		for _, name := range opts.units {
			if !slices.Contains(ctx.ResolvedConfig.UnitOrder, name) {
				fatalMsg("unknown build unit %q", name)
			}
		}
		if len(overrides) > 0 {
			if err := applyEphemeralOverrides(ctx, overrides); err != nil {
				fatalUsage("%v", err)
			}
		}
	} else if len(opts.units) > 0 {
		fatalUsage("%v", pipeline.ErrUnitFilterSingleUnit)
	}
	wb := ctx.Workspace().Workbench()
	session := config.NewSession(wb.SessionInput())
	doc := explainDocument{SchemaVersion: 1, Goal: opts.goal}
	for _, scope := range session.Scopes() {
		if scope.IsShared() {
			continue
		}
		if len(opts.units) > 0 && !slices.Contains(opts.units, scope.Name()) {
			continue
		}
		e, err := scope.Explain(pkg)
		fatalErr(err)
		item := explainUnit{Explanation: e}
		if opts.goal != "" {
			a, err := scope.Analyze(cmd.Context(), pkg, opts.goal == "active")
			fatalErr(err)
			if opts.check {
				fatalErr(scope.CheckAnalysis(cmd.Context(), &a))
			}
			item.Analysis = &a
		}
		doc.Units = append(doc.Units, item)
	}
	if len(doc.Units) == 0 {
		fatalMsg("no configuration scope available")
	}
	if opts.check && (opts.goal == "" || len(doc.Units[0].Analysis.Suggestions) == 0) {
		doc.Issues, err = session.CheckDraft(cmd.Context())
		fatalErr(err)
		doc.DraftCheck = "passed"
		if len(doc.Issues) > 0 {
			doc.DraftCheck = "failed"
		}
	}
	if opts.json {
		fatalErr(json.NewEncoder(app.stdout).Encode(doc))
		return
	}
	app.printExplanation(doc)
}

func (app *cliApp) printExplanation(doc explainDocument) {
	for _, u := range doc.Units {
		state := "inactive"
		if u.Active {
			state = "active"
		}
		if u.Root {
			state += " (root)"
		}
		app.printf("@%s:%s: %s\n", u.Unit, u.Package, state)
		if len(u.Path) > 0 {
			app.printf("  Path: %s\n", strings.Join(u.Path, " -> "))
		}
		if len(u.OtherUnits) > 0 {
			app.printf("  Active in other units: %s\n", strings.Join(u.OtherUnits, ", "))
		}
		for _, edges := range [][]config.DependencyReason{u.Incoming, u.Outgoing} {
			for _, d := range edges {
				app.printf("  %s -> %s (source active: %t, matched: %t)\n", d.From, d.To, d.SourceActive, d.Matched)
				for _, c := range d.Conditions {
					app.printCondition(c, "    ")
				}
			}
		}
		if a := u.Analysis; a != nil {
			app.printf("  Goal %s: %s (complete: %t, trials: %d)\n", doc.Goal, a.Status, a.Complete, a.Trials)
			for i, s := range a.Suggestions {
				app.printf("  %d. Check: %s\n", i+1, s.Check)
				for _, e := range s.Edits {
					app.printf("     %s: %v (%s) -> %v", pipeline.AppliedChange{Pkg: e.Package, Opt: e.Option}.Key(), e.Before.Value, e.Before.Provenance, e.Value)
					if e.Reason != "" {
						app.printf(" via %s", e.Reason)
					}
					app.println()
				}
				if len(s.Impact.Added) > 0 {
					app.printf("     Added: %s\n", strings.Join(s.Impact.Added, ", "))
				}
				if len(s.Impact.Removed) > 0 {
					app.printf("     Removed: %s\n", strings.Join(s.Impact.Removed, ", "))
				}
				if s.Blocked != "" {
					app.printf("     Blocked: %s\n", s.Blocked)
				}
			}
		}
	}
	if doc.DraftCheck != "" {
		app.printf("Draft check: %s\n", doc.DraftCheck)
		for _, issue := range doc.Issues {
			app.println(issue)
		}
	}
}

func (app *cliApp) printCondition(c config.ConditionReason, indent string) {
	app.printf("%s%s", indent, c.Op)
	if c.Current != nil {
		app.printf(" %s %v (current: %v, %s)", pipeline.AppliedChange{Pkg: c.Package, Opt: c.Option}.Key(), c.Values, c.Current.Value, c.Current.Provenance)
	}
	if c.HasTruth() {
		app.printf(" = %t", c.Matched)
	}
	app.println()
	for _, child := range c.Children {
		app.printCondition(child, indent+"  ")
	}
}
