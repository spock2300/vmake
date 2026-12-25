package main

import (
	"errors"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/spock2300/vmake/pkg/buildreport"
	"github.com/spock2300/vmake/pkg/pipeline"
)

func (app *cliApp) newTestCmd() *cobra.Command {
	var testTimeout time.Duration
	cmd := &cobra.Command{
		Use:   "test",
		Short: "Build and run test targets",
		Long: `Build the project's test targets and run their native test binaries.

Test targets are default binary targets declared with SetTest(true). The target
platform is checked before building: vmake test refuses to execute tests for
cross, bare-metal, or triple-configured targets and points at
'vmake build --tests', which builds them without running them.

Independent test binaries run concurrently up to -j/--jobs (unless marked with
SetTestSerial(true)), while per-test timeouts come from SetTestTimeout or
--test-timeout. Declaratively skipped tests (SetSkip) and runtime exit code 77
are recorded as skipped without failing the run.

A project with no runnable test targets succeeds and exits 0, publishing a
succeeded test report with testsFound 0.

Results are published to build/vmake-test.json (schemaVersion 2) with per-test
pass/fail, skip, exit code, signal, and output. A failing, timed-out, or
signaled test exits 1; interrupting vmake with SIGINT/SIGTERM exits 130/143.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return app.runTest(cmd, testTimeout)
		},
	}
	addCommonBuildFlags(cmd)
	addTargetFilterFlags(cmd)
	cmd.Flags().DurationVar(&testTimeout, "test-timeout", 0, "per-test execution timeout (e.g. 60s, 2m; 0 uses per-target SetTestTimeout or unlimited)")
	return cmd
}

func (app *cliApp) runTest(cmd *cobra.Command, testTimeout time.Duration) error {
	return app.withReportedProject(buildreport.CommandTest, func(ctx *RuntimeContext, report *buildreport.Report) error {
		report.Stage(reportFacts(ctx, nil))
		if testTimeout < 0 {
			if bindErr := report.Bind(reportFacts(ctx, nil)); bindErr != nil {
				return bindErr
			}
			return fmt.Errorf("--test-timeout must be >= 0, got %s", testTimeout)
		}
		packages, err := cmd.Flags().GetStringArray("package")
		fatalErr(err)
		targets, err := cmd.Flags().GetStringArray("target")
		fatalErr(err)
		if err := pipeline.ValidateTestProjectForFilter(ctx, packages, targets); err != nil {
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
			Packages:     packages,
			Targets:      targets,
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
		tests, err := pipeline.RunAllTestsWithOptions(ctx.Context, result, pipeline.TestRunOptions{
			Jobs:    jobsFlag,
			Timeout: testTimeout,
		})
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
