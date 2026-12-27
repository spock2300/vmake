package main

import (
	"context"
	"errors"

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
		// Clean runs before visibility preflight. A rejected rebuild may therefore
		// run OnClean and remove old active BuildDir outputs; lockfile writing,
		// build/ creation, compile_commands.json removal, and report persistence
		// remain blocked until pipeline visibility checks pass.
		report.Stage(reportFacts(ctx, nil))
		if err := pipeline.RunCleanUnits(ctx, pipeline.CleanOptions{
			ProjectOpened:       true,
			Units:               append([]string(nil), app.currentCommandSession().units...),
			KeepCompileDatabase: true,
		}); err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return err
			}
			vlog.Error("Error: %v", err)
		}
		vlog.Info("")
		return app.runBuildWithReport(cmd, ctx, report)
	})
}
