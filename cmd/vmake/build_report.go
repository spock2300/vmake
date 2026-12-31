package main

import (
	"errors"
	"fmt"

	quietpkg "github.com/spock2300/vmake/internal/quiet"
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
	"github.com/spock2300/vmake/pkg/buildreport"
	vlog "github.com/spock2300/vmake/pkg/log"
	"github.com/spock2300/vmake/pkg/pipeline"
)

func (app *cliApp) withReport(command string, run func(*buildreport.Report) error) (err error) {
	report, err := buildreport.Begin(app.findProjectDir(), command, app.currentCommandSession().configSelector)
	if err != nil {
		return err
	}
	app.report.Store(report)
	defer app.report.Store(nil)
	stdout := app.stdout
	restoreStdout := func() {}
	if vlog.IsQuiet() {
		restoreStdout = quietpkg.SilenceStdout()
	}
	defer func() {
		defer restoreStdout()
		if r := recover(); r != nil {
			reportErr := fmt.Errorf("build panicked: %v", r)
			if exit, ok := r.(*exitCodeError); ok {
				reportErr = exit
			}
			report.Finish(&reportErr)
			restoreStdout()
			buildreport.PrintSummary(stdout, report, reportErr)
			panic(r)
		}
		if isVisibilityRejection(err) {
			restoreStdout()
			_, summary := buildreport.FailureDetails(err)
			err = &buildreport.SummaryError{Summary: summary, Err: err}
			buildreport.PrintSummary(stdout, report, err)
			return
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

func isVisibilityRejection(err error) bool {
	var visErr *pipeline.VisibilityError
	return errors.As(err, &visErr)
}

func reportFacts(ctx *pipeline.RuntimeContext, result *pipeline.BuildResult) buildreport.Facts {
	facts := buildreport.Facts{
		ConfigPath:    ctx.ConfigPath,
		ConfigDigest:  ctx.ConfigDigest,
		Toolchain:     pipeline.ResolveToolchainName(ctx.Config, ctx.ToolchainOverride, ctx.PreferredToolchain),
		Global:        pipeline.ReportGlobalValues(ctx),
		ScriptTimings: reportScriptTimings(ctx.ScriptTimings()),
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
	facts.Packages = reportPackageValues(result.BuildCtxs)
	if result.MultiUnit {
		for _, u := range result.Units {
			facts.Units = append(facts.Units, buildreport.UnitFacts{
				Name:      u.Name,
				Install:   u.Install,
				Roots:     append([]string(nil), u.Roots...),
				DependsOn: append([]string(nil), u.DependsOn...),
				Toolchain: u.TcName,
				Axes:      u.Axes,
				Global:    u.GlobalValues,
				Targets:   append([]build.TargetResult(nil), u.Targets...),
				Packages:  reportPackageValues(u.BuildCtxs),
			})
		}
	}
	return facts
}

func reportPackageValues(contexts map[string]*api.BuildContext) map[string]map[string]any {
	values := make(map[string]map[string]any, len(contexts))
	for name, bc := range contexts {
		_, values[name] = api.BindBuildContextConfig(bc)
	}
	return values
}

func reportScriptTimings(st *pipeline.ScriptTimings) *buildreport.ScriptTimings {
	if st == nil {
		return nil
	}
	slow := make([]buildreport.ScriptCallbackTiming, len(st.Slowest))
	for i, s := range st.Slowest {
		slow[i] = buildreport.ScriptCallbackTiming{
			Phase:      s.Phase,
			Unit:       s.Unit,
			Package:    s.Package,
			DurationMs: s.DurationMs,
		}
	}
	return &buildreport.ScriptTimings{
		PackagesLoaded:    st.PackagesLoaded,
		ResolveMs:         st.ResolveMs,
		ImportCheckMs:     st.ImportCheckMs,
		DigestMs:          st.DigestMs,
		CompileMs:         st.CompileMs,
		MainMs:            st.MainMs,
		OnConfigMs:        st.OnConfigMs,
		OnConfigureDepsMs: st.OnConfigureDepsMs,
		OnBuildMs:         st.OnBuildMs,
		Slowest:           slow,
	}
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
