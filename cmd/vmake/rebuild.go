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
	app.addInstallFlags(cmd)
	app.addBuildFlags(cmd)
	return cmd
}

func (app *cliApp) runRebuild(cmd *cobra.Command, args []string) error {
	app.commandStorageLocks()
	fatalErr(kconfig.CheckRecovery(app.findProjectDir()))
	return app.withReportedProject(buildreport.CommandRebuild, func(ctx *RuntimeContext, report *buildreport.Report) error {
		// Clean still runs before visibility preflight. A rejected rebuild may
		// therefore run OnClean and remove old active BuildDir outputs; lockfile
		// writing, build/ creation, compile_commands.json removal, and report
		// persistence remain blocked until the pipeline visibility checks pass
		// (configuration facts are staged only in memory before preflight).
		report.Stage(reportFacts(ctx, nil))
		app.executeCleanLocal(ctx)
		vlog.Info("")
		return app.runBuildWithReport(cmd, ctx, report)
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
