package main

import (
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/spock2300/vmake/internal/fs"
	"github.com/spock2300/vmake/pkg/buildreport"
	"github.com/spock2300/vmake/pkg/kconfig"
	vlog "github.com/spock2300/vmake/pkg/log"
	"github.com/spock2300/vmake/pkg/pipeline"
)

func (app *cliApp) newDistCleanCmd() *cobra.Command {
	var purgeSources bool
	cmd := &cobra.Command{
		Use:   "distclean",
		Short: "Deep clean all build artifacts",
		Long: `Remove all build outputs, the install directory, and the build report.

This is equivalent to 'vmake clean --all' plus:
  - build/compile_commands.json
  - install/ directory at project root

Downloaded package sources under .vmake_deps/ are kept so the next build
reuses the existing working trees without re-downloading. Pass
--purge-sources to remove them too; use 'vmake pkg clean <repo/name> -a'
to purge individual packages.`,
		Args: cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			app.runDistClean(purgeSources)
		},
	}
	cmd.Flags().BoolVar(&purgeSources, "purge-sources", false, "also remove downloaded package sources under .vmake_deps")
	return cmd
}

func (app *cliApp) runDistClean(purgeSources bool) {
	app.commandStorageLocks()
	root := app.findProjectDir()
	fatalErr(kconfig.CheckRecovery(root))
	fatalErr(buildreport.InvalidateReports(root))
	ctx, ok := app.openCleanProject(true)
	defer closeProject(ctx)
	if ok {
		vlog.Info("")
		vlog.Info("Executing OnClean...")
		if err := pipeline.ExecuteCleanHooks(ctx, false, false, false); err != nil {
			vlog.Error("Skipping OnClean: %v", err)
		}
	}

	fatalErr(pipeline.CleanAllPackages(ctx))

	pipeline.RemoveIfExists(filepath.Join(ctx.Paths.ProjectDir, "build", "compile_commands.json"), "", "compile_commands.json", false)

	pipeline.CleanInstallPrefix(ctx.Paths.ProjectDir)

	depsDir := getDepsDirAt(root)
	if purgeSources {
		pipeline.RemoveIfExists(depsDir, "", ".vmake_deps/", true)
	} else if fs.FileExists(depsDir) {
		vlog.Info("Kept downloaded sources under .vmake_deps/ (use --purge-sources to remove them)")
	}

	vlog.Info("Distclean completed!")
}
