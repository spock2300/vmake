package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/spf13/cobra"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
	vlog "github.com/spock2300/vmake/pkg/log"
	"github.com/spock2300/vmake/pkg/pipeline"
	"github.com/spock2300/vmake/pkg/symcheck"
)

func (app *cliApp) newCheckSymbolsCmd() *cobra.Command {
	var strict bool
	cmd := &cobra.Command{
		Use:   "check-symbols",
		Short: "Audit exported symbols of shared libraries and binaries via nm",
		Long: `Scan the built active TargetShared and TargetBinary outputs of local
packages using 'nm -D' and report issues automatically — no per-target
declaration required.

Detection categories:
  duplicate-export         Same symbol exported by multiple targets (runtime conflict risk)
  mangled-leak             C++ mangled symbol (_Z*) leaked into a C library or binary
  reserved-prefix          glibc/runtime internal symbol leaked (__libc_*, _IO_*, _Jv_*, ...)
  version-script-violation Target has SetVersionScript but exports symbols not in the .map
  no-version-script        TargetShared without version-script (info; does not fail --strict)

Requires a successful build first; scans existing build/ outputs.`,
		Run: func(cmd *cobra.Command, args []string) {
			app.runCheckSymbols(cmd.Context(), strict)
		},
	}
	cmd.Flags().BoolVar(&strict, "strict", false, "exit non-zero on any non-info finding")
	app.addConfigFlag(cmd)
	cmd.Flags().StringVar(&app.toolchainFlag, "toolchain", "", "override toolchain")
	cmd.Flags().StringArrayVarP(&app.ephemeralSetFlags, "set", "s", nil, "override an option for this run only (format: [@unit:][pkg:]option=value)")
	cmd.Flags().StringArrayVar(&app.unitFilterFlags, "unit", nil, "select build unit(s) (repeatable; includes upstream dependencies)")
	cmd.RegisterFlagCompletionFunc("toolchain", app.completeToolchain)
	return cmd
}

func (app *cliApp) runCheckSymbols(execution context.Context, strict bool) {
	root, err := app.resolveProjectRoot()
	if err != nil {
		fatalResolveRoot(err)
	}
	session, failure := app.openInspection(inspectionRequest{
		project:        projectOptions{execution: execution, root: root},
		quiet:          true,
		execQuiet:      true,
		facts:          true,
		units:          append([]string(nil), app.unitFilterFlags...),
		includeTargets: true,
	})
	if failure != nil {
		if failure.Stage == stageInspect {
			if failure.Kind == pipeline.FailureUsage {
				fatalErr(&usageError{err: failure})
			}
			vlog.Error("inspect: %v", failure)
			exitWithCode(1)
		}
		fatalErr(failure)
	}
	defer session.Close()

	if err := visibilityFailure(session.project); err != nil {
		fatalErr(err)
	}

	artifactCount := 0
	var findings []symcheck.Finding
	for _, u := range session.project.Units {
		if err := declarationFailure(u.Inspection); err != nil {
			if session.project.MultiUnit {
				fatalErr(fmt.Errorf("unit %q: %w", u.Name, err))
			}
			fatalErr(err)
		}
		unitLabel := ""
		if session.project.MultiUnit {
			unitLabel = u.Name
		}
		artifacts := discoverSymbolArtifacts(u.Inspection, unitLabel)
		artifactCount += len(artifacts)
		findings = append(findings, symcheck.Audit(artifacts, nil)...)
	}
	if artifactCount == 0 {
		app.println("No built Shared/Binary targets found. Run 'vmake build' first.")
		return
	}

	app.reportSymbolFindings(findings, artifactCount)

	if strict && symcheck.HasStrictFindings(findings) {
		exitWithCode(1)
	}
}

func declarationFailure(insp *pipeline.Inspection) error {
	for _, diagnostic := range insp.Diagnostics() {
		if diagnostic.Kind == build.IssueKindTargetDeclare {
			return errors.New(diagnostic.Message)
		}
	}
	return nil
}

func visibilityFailure(proj *pipeline.ProjectInspection) error {
	if proj == nil {
		return nil
	}
	var all []pipeline.VisibilityViolation
	for _, u := range proj.Units {
		all = append(all, u.Inspection.VisibilityViolations()...)
	}
	if len(all) == 0 {
		return nil
	}
	slices.SortFunc(all, func(a, b pipeline.VisibilityViolation) int {
		return cmp.Or(
			cmp.Compare(a.Unit, b.Unit),
			cmp.Compare(a.From, b.From),
			cmp.Compare(a.To, b.To),
			cmp.Compare(a.Rule, b.Rule),
		)
	})
	return &pipeline.VisibilityError{MultiUnit: proj.MultiUnit, Violations: all}
}

func discoverSymbolArtifacts(inspection *pipeline.Inspection, unit string) []symcheck.Artifact {
	var out []symcheck.Artifact
	for _, name := range inspection.Order() {
		facts, ok := inspection.Facts(name)
		if !ok || facts.Kind != "local" {
			continue
		}
		view, ok := inspection.Package(name)
		if !ok || view.Skipped || !view.Needed || view.Toolchain == nil {
			continue
		}
		buildDir := ""
		if view.Dirs != nil {
			buildDir = view.Dirs.BuildDir
		}
		for _, fact := range inspection.Targets(name) {
			target := fact.Target
			kind := target.Kind()
			if kind != api.TargetShared && kind != api.TargetBinary {
				continue
			}
			if !fact.Active {
				continue
			}
			outputPath := ""
			if buildDir != "" {
				outputPath = fact.OutputPath
			}
			out = append(out, symcheck.Artifact{
				Unit:              unit,
				Package:           name,
				Target:            target.Name(),
				Kind:              kind,
				OutputPath:        outputPath,
				VersionScript:     target.VersionScript(),
				VersionScriptPath: fact.VersionScriptPath,
				Toolchain:         view.Toolchain,
			})
		}
	}
	slices.SortFunc(out, func(a, b symcheck.Artifact) int {
		return cmp.Or(cmp.Compare(a.Unit, b.Unit), cmp.Compare(a.Package, b.Package), cmp.Compare(a.Target, b.Target))
	})
	return out
}

func (app *cliApp) reportSymbolFindings(findings []symcheck.Finding, artifactCount int) {
	if len(findings) == 0 {
		app.printf("Symbol audit: OK (%d artifacts scanned, no discrepancies)\n", artifactCount)
		return
	}

	byCategory := make(map[string][]symcheck.Finding)
	for _, f := range findings {
		byCategory[f.Category] = append(byCategory[f.Category], f)
	}

	app.printf("Symbol audit: %d finding(s) across %d artifacts\n", len(findings), artifactCount)

	for _, cat := range symcheck.CategoryOrder {
		items := byCategory[cat]
		if len(items) == 0 {
			continue
		}
		severity := items[0].Severity
		app.printf("\n[%s] (%s, %d)\n", cat, severity, len(items))
		for _, f := range items {
			switch f.Category {
			case "duplicate-export":
				app.printf("  %s exported by: %s\n", f.Symbol, f.Detail)
			case "no-version-script", "missing-artifact", "tool-error":
				app.printf("  %s: %s\n", f.Subject, f.Detail)
			default:
				if f.Symbol != "" {
					app.printf("  %s: %s — %s\n", f.Subject, f.Symbol, f.Detail)
				} else {
					app.printf("  %s: %s\n", f.Subject, f.Detail)
				}
			}
		}
	}
}
