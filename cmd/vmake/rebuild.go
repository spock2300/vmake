package main

import (
	"github.com/spf13/cobra"

	"github.com/spock2300/vmake/pkg/buildreport"
	"github.com/spock2300/vmake/pkg/kconfig"
	vlog "github.com/spock2300/vmake/pkg/log"
	"github.com/spock2300/vmake/pkg/pipeline"
)

func (app *cliApp) newRebuildCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "rebuild",
		Short: "Rebuild the project",
		Long:  `Clean and then build the project from scratch.`,
		RunE:  app.runRebuild,
	}
	addInstallFlags(cmd)
	addBuildFlags(cmd)
	return cmd
}

func (app *cliApp) runRebuild(cmd *cobra.Command, args []string) error {
	app.commandStorageLocks()
	fatalErr(kconfig.CheckRecovery(findProjectDir()))
	return app.withBuildReport(func(report *buildreport.Report) error {
		report.Command = buildreport.CommandRebuild
		execution := &RuntimeContext{}
		return app.withResolvedProject(execution, func(ctx *RuntimeContext) error {
			app.executeCleanLocal(ctx)
			vlog.Info("")
			overrides, err := app.currentBuildOverrides()
			if err != nil {
				return err
			}
			_, err = runReportedBuild(ctx, report, BuildOptions{
				IncludeTests: testsFlag,
				Jobs:         jobsFlag,
				KeepGoing:    keepGoingFlag,
				Explain:      explainFlag,
				Units:        append([]string(nil), app.currentCommandSession().units...),
				Overrides:    overrides,
				Packages:     append([]string(nil), packageFilter...),
				Targets:      append([]string(nil), targetFilter...),
			})
			return err
		})
	})
}

func (app *cliApp) executeCleanLocal(ctx *RuntimeContext) {
	if isMulti := ctx != nil && ctx.ResolvedConfig != nil && ctx.ResolvedConfig.MultiUnit; isMulti {
		if err := pipeline.RunCleanUnits(ctx, true, false, append([]string(nil), app.currentCommandSession().units...)); err != nil {
			vlog.Error("Error: %v", err)
		}
		return
	}
	vlog.Info("")
	vlog.Info("Executing OnClean...")
	if err := pipeline.ExecuteCleanHooks(ctx, true, true, true); err != nil {
		vlog.Error("Skipping OnClean: %v", err)
	}
	if err := pipeline.CleanPackages(pipeline.CollectCleanEntries(ctx), ctx, false); err != nil {
		vlog.Error("Error: %v", err)
	}
}
