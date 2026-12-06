package main

import (
	"github.com/spf13/cobra"

	"github.com/spock2300/vmake/pkg/buildreport"
	"github.com/spock2300/vmake/pkg/pipeline"
)

var cleanAllFlag bool

func (app *cliApp) newCleanCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "clean",
		Short: "Clean build artifacts",
		Long: `Remove build outputs for the current configuration.
Use --all to remove outputs for every configuration. Downloaded source trees
under .vmake_deps/ are kept; use 'vmake distclean --purge-sources' to remove
them too.`,
		Args: cobra.NoArgs,
		Run:  app.runClean,
	}
	addConfigFlag(cmd)
	cmd.Flags().BoolVar(&cleanAllFlag, "all", false, "clean build outputs for every configuration")
	cmd.Flags().StringArrayVar(&unitFilterFlags, "unit", nil, "clean only the named build unit(s) without expanding upstream dependencies")
	return cmd
}

type pkgCleanEntry = pipeline.PkgCleanEntry

func (app *cliApp) runClean(cmd *cobra.Command, args []string) {
	app.commandStorageLocks()
	ctx, ok := app.openProjectBestEffort(projectOptions{softGitignore: true})
	if ok {
		defer closeProject(ctx)
	}
	if ok || cleanAllFlag {
		fatalErr(buildreport.InvalidateReports(findProjectDir()))
	}
	fatalErr(pipeline.RunCleanUnits(ctx, ok, cleanAllFlag, append([]string(nil), app.currentCommandSession().units...)))
}
