package main

import (
	"github.com/spock2300/vmake/pkg/buildreport"
	vlog "github.com/spock2300/vmake/pkg/log"
	"github.com/spock2300/vmake/pkg/pipeline"

	"github.com/spf13/cobra"
)

var rebuildCmd = &cobra.Command{
	Use:   "rebuild",
	Short: "Rebuild the project",
	Long:  `Clean and then build the project from scratch.`,
	RunE:  runRebuild,
}

func runRebuild(cmd *cobra.Command, args []string) error {
	commandStorageLocks()
	return withBuildReport(func(report *buildreport.Report) error {
		report.Command = buildreport.CommandRebuild
		execution := &RuntimeContext{}
		return withResolvedProject(execution, func(ctx *RuntimeContext) error {
			executeCleanLocal(ctx)
			vlog.Info("")
			overrides, err := currentBuildOverrides()
			if err != nil {
				return err
			}
			_, err = runReportedBuild(ctx, report, BuildOptions{
				IncludeTests: testsFlag,
				Jobs:         jobsFlag,
				KeepGoing:    keepGoingFlag,
				Explain:      explainFlag,
				Units:        append([]string(nil), currentCommandSession().units...),
				Overrides:    overrides,
			})
			return err
		})
	})
}

func executeCleanLocal(ctx *RuntimeContext) {
	if isMulti := ctx != nil && ctx.ResolvedConfig != nil && ctx.ResolvedConfig.MultiUnit; isMulti {
		if err := pipeline.RunCleanUnits(ctx, true, false, append([]string(nil), currentCommandSession().units...)); err != nil {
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
