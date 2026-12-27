package main

import (
	"github.com/spf13/cobra"

	"github.com/spock2300/vmake/pkg/buildreport"
	"github.com/spock2300/vmake/pkg/pipeline"
)

func (app *cliApp) newCleanCmd() *cobra.Command {
	var cleanAll bool
	cmd := &cobra.Command{
		Use:   "clean",
		Short: "Clean build artifacts",
		Long: `Remove build outputs for the current configuration.
Use --all to remove outputs for every configuration. Downloaded source trees
under .vmake_deps/ are kept; use 'vmake distclean --purge-sources' to remove
them too.`,
		Args: cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			app.runClean(cleanAll)
		},
	}
	app.addConfigFlag(cmd)
	cmd.Flags().BoolVar(&cleanAll, "all", false, "clean build outputs for every configuration")
	cmd.Flags().StringArrayVar(&app.unitFilterFlags, "unit", nil, "clean only the named build unit(s) without expanding upstream dependencies")
	return cmd
}

func (app *cliApp) runClean(cleanAll bool) {
	app.commandStorageLocks()
	ctx, ok := app.openCleanProject(cleanAll)
	if ok {
		defer closeProject(ctx)
	}
	if ok || cleanAll {
		fatalErr(buildreport.InvalidateReports(app.findProjectDir()))
	}
	fatalErr(pipeline.RunCleanUnits(ctx, pipeline.CleanOptions{
		ProjectOpened: ok,
		CleanAll:      cleanAll,
		Units:         append([]string(nil), app.currentCommandSession().units...),
	}))
}
