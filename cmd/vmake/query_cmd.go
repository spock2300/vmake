package main

import (
	"context"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/pipeline"
	"github.com/spock2300/vmake/pkg/resolver"
)

func (app *cliApp) newQueryCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "query",
		Short: "Show dependency tree",
		Long: `Show the resolved dependency tree.

Each package is expanded once; later occurrences are printed as "<label> (*)".
A package is labelled by its primary target as "<pkg>:<target> (<kind>)". Extra
targets are appended to the line as "+<target> (<kind>)". Targets are shown for
every needed package with a materialized source tree, including remote packages.

Target declaration runs with the restricted read-only interpreter: file writes,
process execution, network clients, working-directory changes and process exits
are rejected with a read-only inspection error and fail the command. A package
whose target declaration fails for another reason is omitted and warned;
missing required sources are warned without fetching. The interpreter is a
capability limit, not an OS sandbox; query only trusted projects. Move side
effects into SetBuildFunc or deferred generators for real builds.`,
		Run: func(cmd *cobra.Command, args []string) {
			fatalErr(app.runQuery(cmd, args))
		},
	}
	addPersistentConfigFlag(cmd)
	cmd.PersistentFlags().StringArrayVarP(&ephemeralSetFlags, "set", "s", nil, "override an option for this run only (format: [@unit:][pkg:]option=value)")
	cmd.PersistentFlags().StringArrayVar(&unitFilterFlags, "unit", nil, "select build unit(s) (repeatable; includes upstream dependencies)")
	cmd.AddCommand(app.newQueryTargetsCmd())
	cmd.AddCommand(app.newQueryConfigCmd())
	return cmd
}

func (app *cliApp) newQueryTargetsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "targets",
		Short: "List build targets without building",
		Long: `List the declared targets of needed packages without building.

Each target prints as "<package>:<target> (<kind>)". Both local and remote
packages are listed when their source tree is present. Target declaration runs
with the restricted read-only interpreter; write, execution, network,
working-directory and exit violations fail the command with a read-only
inspection error. A package whose expected source tree is missing keeps its
warning; a package whose OnBuild fails to declare targets for another reason
prints one warning on stderr and the command continues. The interpreter is a
capability limit, not an OS sandbox; query only trusted projects.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return app.runQueryTargets(cmd.Context())
		},
	}
}

func (app *cliApp) newQueryConfigCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "config <pkg>",
		Short: "Show effective option values and generated defines",
		Long: `Show the effective option values and generated defines for a package.

Configuration callbacks run with the restricted read-only interpreter: writes,
process execution, network access, working-directory changes and process exits
are rejected with a read-only inspection error. The interpreter is a capability
limit, not an OS sandbox; query only trusted projects.`,
		Args: cobra.ExactArgs(1),
		Run:  app.runQueryConfig,
	}
}

func (app *cliApp) openQueryInspection(execution context.Context, units []string, configOnly bool) (*inspectionSession, *pipeline.InspectionFailure) {
	root, err := resolveProjectRoot()
	if err != nil {
		fatalResolveRoot(err)
	}
	return app.openInspection(inspectionRequest{
		project:        projectOptions{execution: execution, root: root},
		quiet:          true,
		execQuiet:      !configOnly,
		facts:          !configOnly,
		units:          units,
		includeAll:     !configOnly,
		includeTargets: !configOnly,
		configOnly:     configOnly,
	})
}

func (app *cliApp) runQueryTargets(execution context.Context) error {
	session, failure := app.openQueryInspection(execution, app.currentCommandSession().units, false)
	if failure != nil {
		return failure
	}
	defer session.Close()

	for _, u := range session.project.Units {
		app.printInspectionDiagnostics(u.Inspection)
		for _, name := range u.Inspection.Order() {
			view, ok := u.Inspection.Package(name)
			if !ok || !view.Needed {
				continue
			}
			if session.project.MultiUnit {
				facts, _ := u.Inspection.Facts(name)
				if !facts.SourcePresent {
					continue
				}
				for _, target := range u.Inspection.Targets(name) {
					fmt.Fprintf(app.stdout, "@%s:%s:%s (%s)\n", u.Name, name, target.Target.Name(), target.Target.Kind())
				}
				continue
			}
			for _, k := range targetKindsOf(u.Inspection.Targets(name), name) {
				app.printf("%s:%s (%s)\n", name, k.name, k.kind)
			}
		}
	}
	return nil
}

func (app *cliApp) runQueryConfig(cmd *cobra.Command, args []string) {
	name, unitQuery, units, queryErr := resolveUnitQuery(args[0], app.currentCommandSession().units)
	if queryErr != nil {
		fatalUsage("%v", queryErr)
	}

	session, failure := app.openQueryInspection(cmd.Context(), units, true)
	if failure != nil {
		if failure.Kind == pipeline.FailureUsage {
			fatalUsage("%v", failure)
		}
		fatalErr(failure)
	}
	defer session.Close()

	printed := 0
	for _, u := range session.project.Units {
		if unitQuery != "" && u.Name != unitQuery {
			continue
		}
		if u.Inspection == nil {
			continue
		}
		view, ok := u.Inspection.Package(name)
		if !ok || (session.project.MultiUnit && !view.Needed) {
			continue
		}
		if printed > 0 {
			fmt.Fprintln(app.stdout)
		}
		if session.project.MultiUnit {
			fmt.Fprintf(app.stdout, "@%s:\n", u.Name)
		}
		if err := app.printPackageConfig(u.Ctx, name); err != nil {
			fatalErr(err)
		}
		printed++
	}
	if printed == 0 {
		fatalMsg("package %q not found", name)
	}
}

func (app *cliApp) printPackageConfig(ctx *RuntimeContext, name string) error {
	node := ctx.DepGraph.Packages[name]
	if node == nil {
		return fmt.Errorf("package %q not found", name)
	}
	if node.Source != nil && node.Source.Link != nil {
		app.printf("%s@%s (linked %s)\n", name, resolver.LocalLinkVersion, node.Source.Link.Path)
	} else if node.IsNative() {
		if c := ctx.DepGraph.Containers[node.Container]; c != nil && c.Version != "" {
			app.printf("%s@%s\n", name, c.Version)
		}
	}

	opts := maps.Clone(ctx.GlobalOptions())
	if opts == nil {
		opts = make(map[string]*api.Option)
	}
	maps.Copy(opts, ctx.PackageOptions(name))

	globalValues := pipeline.ProjectGlobalValues(ctx)
	vals := ctx.Values().Export(name, globalValues)
	defines, err := api.BindConfigDefines(opts, vals)
	if err != nil {
		return err
	}

	if s := formatOptions(ctx, name, globalValues); s != "" {
		app.println(s)
	}
	for _, d := range ctx.GlobalDefines() {
		app.printf("-D%s\n", d)
	}
	for _, d := range defines {
		app.printf("-D%s\n", d)
	}
	return nil
}

func (app *cliApp) runQuery(cmd *cobra.Command, args []string) error {
	session, failure := app.openQueryInspection(cmd.Context(), app.currentCommandSession().units, false)
	if failure != nil {
		return failure
	}
	defer session.Close()

	for i, u := range session.project.Units {
		if session.project.MultiUnit {
			if i > 0 {
				fmt.Fprintln(app.stdout)
			}
			header := fmt.Sprintf("[@%s]", u.Name)
			if len(u.DependsOn) > 0 {
				header += " <- " + strings.Join(u.DependsOn, ", ")
			}
			fmt.Fprintln(app.stdout, header)
		}
		app.printInspectionDiagnostics(u.Inspection)
		printer := &treePrinter{
			w:          app.stdout,
			inspection: u.Inspection,
			workDir:    u.Ctx.WorkDir,
			visited:    make(map[string]bool),
		}
		printed := 0
		for _, rootPkg := range u.Inspection.GraphRoots() {
			if len(printer.targetKinds(rootPkg)) == 0 && len(printer.packageDeps(rootPkg)) == 0 {
				continue
			}
			if !session.project.MultiUnit && printed > 0 {
				fmt.Fprintln(app.stdout)
			}
			printer.print(rootPkg, "", true, true)
			printed++
		}
	}
	return nil
}

func formatPkgDir(pkgDir, workDir string) string {
	if pkgDir == "" {
		return ""
	}
	rel, err := filepath.Rel(workDir, pkgDir)
	if err != nil {
		rel = pkgDir
	}
	return fmt.Sprintf("[%s]", rel)
}

type treePrinter struct {
	w          io.Writer
	inspection *pipeline.Inspection
	workDir    string

	visited map[string]bool
}

func (p *treePrinter) targetKinds(name string) []targetKindInfo {
	return targetKindsOf(p.inspection.Targets(name), name)
}

func (p *treePrinter) packageDeps(name string) []string {
	var out []string
	seen := make(map[string]bool)
	add := func(deps []string) {
		for _, dep := range deps {
			if !seen[dep] {
				seen[dep] = true
				out = append(out, dep)
			}
		}
	}
	if facts, ok := p.inspection.Facts(name); ok {
		add(facts.Deps)
	}
	add(inspectSortedStrings(p.inspection.PackageDeps(name)))
	return out
}

func (p *treePrinter) print(name, prefix string, isRoot, isLast bool) {
	if _, ok := p.inspection.Package(name); !ok {
		return
	}

	connector := ""
	if !isRoot {
		if isLast {
			connector = "└── "
		} else {
			connector = "├── "
		}
	}

	kinds := p.targetKinds(name)
	label := p.label(name, kinds)
	if p.visited[name] {
		fmt.Fprintf(p.w, "%s%s%s (*)\n", prefix, connector, label)
		return
	}
	p.visited[name] = true

	fmt.Fprintf(p.w, "%s%s%s\n", prefix, connector, strings.Join(p.parts(name, kinds), " "))

	deps := p.packageDeps(name)
	for i, dep := range deps {
		var childPrefix string
		if isRoot {
			childPrefix = ""
		} else if isLast {
			childPrefix = prefix + "    "
		} else {
			childPrefix = prefix + "│   "
		}
		p.print(dep, childPrefix, false, i == len(deps)-1)
	}
}

func (p *treePrinter) label(name string, kinds []targetKindInfo) string {
	if len(kinds) == 0 {
		return name
	}
	primary := name
	if kinds[0].name != name {
		primary = name + ":" + kinds[0].name
	}
	return fmt.Sprintf("%s (%s)", primary, kinds[0].kind)
}

func (p *treePrinter) parts(name string, kinds []targetKindInfo) []string {
	var parts []string
	parts = append(parts, p.label(name, kinds))
	if len(kinds) > 1 {
		parts = append(parts, formatExtraTargets(kinds[1:]))
	}
	facts, ok := p.inspection.Facts(name)
	if !ok {
		return parts
	}
	if facts.NativeVersion != "" {
		parts = append(parts, fmt.Sprintf("@%s", facts.NativeVersion))
	}
	if facts.Description != "" {
		parts = append(parts, fmt.Sprintf("- %q", facts.Description))
	}
	if view, ok := p.inspection.Package(name); ok {
		if !view.Skipped && facts.Kind == "local" && view.Dirs != nil {
			if dir := formatPkgDir(view.Dirs.SourceDir, p.workDir); dir != "" {
				parts = append(parts, dir)
			}
		}
		if opts := formatOptionValues(view.OptionValues(pipeline.OptionProfileQuery)); opts != "" {
			parts = append(parts, opts)
		}
	}
	return parts
}

func formatExtraTargets(kinds []targetKindInfo) string {
	if len(kinds) == 0 {
		return ""
	}
	items := make([]string, 0, len(kinds))
	for _, k := range kinds {
		items = append(items, fmt.Sprintf("%s (%s)", k.name, k.kind))
	}
	return "+" + strings.Join(items, ", ")
}

type targetKindInfo struct {
	name string
	kind string
}

func targetKindsOf(facts []pipeline.TargetFacts, name string) []targetKindInfo {
	if len(facts) == 0 {
		return nil
	}
	result := make([]targetKindInfo, 0, len(facts))
	for _, fact := range facts {
		target := fact.Target
		result = append(result, targetKindInfo{name: target.Name(), kind: string(target.Kind())})
	}
	primaryName := ""
	if name != api.LocalContainerID {
		if idx := strings.LastIndex(name, "/"); idx >= 0 && idx+1 < len(name) {
			primaryName = name[idx+1:]
		} else {
			primaryName = name
		}
	}
	for i, k := range result {
		if k.name == name || (primaryName != "" && k.name == primaryName) {
			primary := result[i]
			copy(result[1:i+1], result[0:i])
			result[0] = primary
			break
		}
	}
	return result
}

func (app *cliApp) printInspectionDiagnostics(inspection *pipeline.Inspection) {
	if err := inspection.GraphError(); err != nil {
		app.errorf("Warning: %s\n", err.Error())
		return
	}
	for _, diagnostic := range inspection.Diagnostics() {
		if diagnostic.Severity == "error" {
			app.errorf("Error: %s\n", diagnostic.Message)
		} else {
			app.errorf("Warning: %s\n", diagnostic.Message)
		}
	}
}

func formatOptions(ctx *RuntimeContext, name string, globalValues map[string]any) string {
	return formatOptionValues(pipeline.OptionProjection{
		Values:       ctx.Values().Export(name, globalValues),
		Defs:         ctx.PackageOptions(name),
		GlobalDefs:   ctx.GlobalOptions(),
		GlobalValues: globalValues,
	}.Project(pipeline.OptionProfileQuery))
}

func formatOptionValues(projected []pipeline.OptionValue) string {
	if len(projected) == 0 {
		return ""
	}

	parts := make([]string, 0, len(projected))
	for _, option := range projected {
		parts = append(parts, fmt.Sprintf("%s=%s", option.Name, formatOptionDisplay(option.Value)))
	}

	return strings.Join(parts, ", ")
}

func formatOptionDisplay(value any) string {
	s, ok := value.(string)
	if !ok {
		return fmt.Sprintf("%v", value)
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return strconv.Quote(s)
		}
	}
	return s
}
