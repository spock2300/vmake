package main

import (
	"errors"

	"github.com/spf13/cobra"

	"github.com/spock2300/vmake/pkg/buildreport"
	"github.com/spock2300/vmake/pkg/pipeline"
)

func (app *cliApp) newTestCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "test",
		Short: "Build and run test targets",
		Long: `Build the project's test targets and run their native test binaries.

Test targets are default binary targets declared with SetTest(true). The target
platform is checked before building: vmake test refuses to execute tests for
cross, bare-metal, or triple-configured targets and points at
'vmake build --tests', which builds them without running them.

A project with no runnable test targets succeeds and exits 0, publishing a
succeeded test report with testsFound 0.

Results are published to build/vmake-test.json (schemaVersion 2) with per-test
pass/fail, exit code, signal, and output. A failing or signaled test exits 1;
interrupting vmake with SIGINT/SIGTERM exits 130/143.`,
		RunE: app.runTest,
	}
	addCommonBuildFlags(cmd)
	return cmd
}

func (app *cliApp) runTest(cmd *cobra.Command, args []string) error {
	return app.withReportedProject(buildreport.CommandTest, func(ctx *RuntimeContext, report *buildreport.Report) error {
		report.Stage(reportFacts(ctx, nil))
		if err := pipeline.ValidateTestProject(ctx); err != nil {
			if bindErr := report.Bind(reportFacts(ctx, nil)); bindErr != nil {
				return bindErr
			}
			return err
		}
		overrides, err := app.currentBuildOverrides()
		if err != nil {
			if bindErr := report.Bind(reportFacts(ctx, nil)); bindErr != nil {
				return bindErr
			}
			return err
		}
		opts := BuildOptions{
			IncludeTests: true,
			Jobs:         jobsFlag,
			KeepGoing:    keepGoingFlag,
			Explain:      explainFlag,
			Units:        append([]string(nil), app.currentCommandSession().units...),
			Overrides:    overrides,
		}
		prepared, err := pipeline.PrepareBuild(ctx, opts)
		if err != nil {
			if bindErr := bindReportForPreflight(report, ctx, err); bindErr != nil {
				return bindErr
			}
			return err
		}
		if err := report.Bind(reportFacts(ctx, nil)); err != nil {
			return err
		}
		result, err := prepared.Run()
		if err != nil {
			if result != nil {
				report.Partial(reportFacts(ctx, result), err)
			}
			return err
		}
		if err := report.Complete(reportFacts(ctx, result)); err != nil {
			return err
		}
		tests, err := pipeline.RunAllTests(ctx.Context, result)
		report.SetTestResults(reportTestFacts(tests))
		if errors.Is(err, pipeline.ErrNoTestTargets) {
			return nil
		}
		return err
	})
}

const (
	buildTestOutputLimit  = pipeline.BuildTestOutputLimit
	buildTestOutputMarker = pipeline.BuildTestOutputMarker
)
