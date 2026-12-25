package main

import (
	"github.com/spf13/cobra"
)

func (app *cliApp) addConfigFlag(cmd *cobra.Command) {
	cmd.Flags().StringVarP(&app.configFlag, "config", "c", "", "use configuration profile for this run (e.g. configs/default.json or sku)")
	cmd.RegisterFlagCompletionFunc("config", app.completeConfigFilename)
}

func (app *cliApp) addPersistentConfigFlag(cmd *cobra.Command) {
	cmd.PersistentFlags().StringVarP(&app.configFlag, "config", "c", "", "use configuration profile for this run (e.g. configs/default.json or sku)")
	cmd.RegisterFlagCompletionFunc("config", app.completeConfigFilename)
}

func (app *cliApp) addInstallFlags(cmd *cobra.Command) {
	cmd.Flags().BoolVarP(&app.installFlag, "install", "i", false, "install after build")
	cmd.Flags().StringVarP(&app.prefixFlag, "prefix", "p", "", "installation prefix (default: <project>/install)")
	cmd.Flags().StringVar(&app.installTypeFlag, "install-type", "runtime", "install type: runtime or sdk")
	cmd.RegisterFlagCompletionFunc("install-type", completeInstallType)
}

func (app *cliApp) addCommonBuildFlags(cmd *cobra.Command) {
	app.addConfigFlag(cmd)
	cmd.Flags().StringVar(&app.toolchainFlag, "toolchain", "", "override toolchain")
	cmd.Flags().StringArrayVarP(&app.ephemeralSetFlags, "set", "s", nil, "override an option for this run only (format: [@unit:][pkg:]option=value)")
	cmd.Flags().StringArrayVar(&app.unitFilterFlags, "unit", nil, "select build unit(s) (repeatable; includes upstream dependencies)")
	cmd.Flags().StringVar(&app.manifestFlag, "manifest", "", "pin versions from manifest file")
	cmd.Flags().IntVarP(&app.jobsFlag, "jobs", "j", 0, "compile jobs within the active target and Make/CMake ceiling; targets run serially (0 = number of CPUs, 1 = sequential)")
	cmd.Flags().BoolVarP(&app.keepGoingFlag, "keep-going", "k", false, "keep building independent targets after a failure")
	cmd.Flags().BoolVar(&app.explainFlag, "explain", false, "print why each compile/link action was rebuilt")
	cmd.Flags().BoolVar(&app.lockedFlag, "locked", false, "require .vmake/vmake.lock to be up-to-date and forbid lockfile changes")
	cmd.Flags().BoolVar(&app.offlineFlag, "offline", false, "materialize dependency sources strictly from ~/.vmake/cache/git/ without network access")
	cmd.RegisterFlagCompletionFunc("toolchain", app.completeToolchain)
}

func addTargetFilterFlags(cmd *cobra.Command) {
	cmd.Flags().StringArray("package", nil, "select only matching package(s) and their dependencies (repeatable)")
	cmd.Flags().StringArray("target", nil, "select only matching target(s) in <package>:<target> form (repeatable)")
}

func (app *cliApp) addBuildFlags(cmd *cobra.Command) {
	app.addCommonBuildFlags(cmd)
	addTargetFilterFlags(cmd)
	cmd.Flags().BoolVar(&app.testsFlag, "tests", false, "build test targets")
}
