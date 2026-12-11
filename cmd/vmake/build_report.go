package main

import (
	quietpkg "github.com/spock2300/vmake/internal/quiet"
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
	"github.com/spock2300/vmake/pkg/buildreport"
	vlog "github.com/spock2300/vmake/pkg/log"
	"github.com/spock2300/vmake/pkg/pipeline"
)

func (app *cliApp) withBuildReport(run func(*buildreport.Report) error) error {
	return app.withReport(buildreport.CommandBuild, run)
}

func (app *cliApp) withReport(command string, run func(*buildreport.Report) error) (err error) {
	report, err := buildreport.Begin(findProjectDir(), command, app.currentCommandSession().configSelector)
	if err != nil {
		return err
	}
	stdout := app.stdout
	restoreStdout := func() {}
	if vlog.IsQuiet() {
		restoreStdout = quietpkg.SilenceStdout()
	}
	defer func() {
		defer restoreStdout()
		if r := recover(); r != nil {
			if _, ok := r.(*exitCodeError); ok {
				reportErr := r.(error)
				report.Finish(&reportErr)
				restoreStdout()
				buildreport.PrintSummary(stdout, report, reportErr)
			}
			panic(r)
		}
		report.Finish(&err)
		restoreStdout()
		buildreport.PrintSummary(stdout, report, err)
		if err != nil && report.Error != "" {
			err = &buildreport.SummaryError{Summary: report.Error, Err: err}
		}
	}()
	return run(report)
}

func reportFacts(ctx *pipeline.RuntimeContext, result *pipeline.BuildResult) buildreport.Facts {
	facts := buildreport.Facts{
		ConfigPath:   ctx.ConfigPath,
		ConfigDigest: ctx.ConfigDigest,
		Toolchain:    pipeline.ResolveToolchainName(ctx.Config, ctx.ToolchainOverride, ctx.PreferredToolchain),
		Global:       pipeline.ReportGlobalValues(ctx),
	}
	if result == nil {
		facts.Axes = api.ResolveBuildAxes(facts.Global)
		return facts
	}
	facts.Toolchain = result.TcName
	facts.Axes = result.Axes
	facts.Global = result.GlobalValues
	if facts.Global == nil {
		facts.Global = pipeline.ReportGlobalValues(ctx)
	}
	facts.MultiUnit = result.MultiUnit
	facts.Targets = result.Targets
	facts.Stats = result.Stats
	facts.ExternalStages = result.ExternalStages()
	facts.InstallFiles = result.InstallFiles
	if result.MultiUnit {
		for _, u := range result.Units {
			unit := buildreport.UnitFacts{
				Name:      u.Name,
				Install:   u.Install,
				Roots:     append([]string(nil), u.Roots...),
				DependsOn: append([]string(nil), u.DependsOn...),
				Toolchain: u.TcName,
				Axes:      u.Axes,
				Global:    u.GlobalValues,
				Targets:   append([]build.TargetResult(nil), u.Targets...),
				Packages:  make(map[string]map[string]any, len(u.BuildCtxs)),
			}
			for name, bc := range u.BuildCtxs {
				_, vals := api.BindBuildContextConfig(bc)
				unit.Packages[name] = vals
			}
			facts.Units = append(facts.Units, unit)
		}
		return facts
	}
	facts.Packages = make(map[string]map[string]any, len(result.BuildCtxs))
	for name, bc := range result.BuildCtxs {
		_, vals := api.BindBuildContextConfig(bc)
		facts.Packages[name] = vals
	}
	return facts
}

func reportTestFacts(tests []pipeline.TestResult) []buildreport.TestFacts {
	facts := make([]buildreport.TestFacts, len(tests))
	for i, test := range tests {
		facts[i] = buildreport.TestFacts{
			Unit:        test.Unit,
			FullName:    test.FullName,
			PackageName: test.PackageName,
			TargetName:  test.TargetName,
			Passed:      test.Passed,
			NotRun:      test.NotRun,
			SkipReason:  test.SkipReason,
			ElapsedMs:   test.Elapsed.Milliseconds(),
			ExitCode:    test.ExitCode,
			Signal:      test.Signal,
			Output:      test.Output,
		}
	}
	return facts
}
