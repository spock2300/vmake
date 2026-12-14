package main

import (
	"github.com/spf13/cobra"
)

var (
	ephemeralSetFlags []string
	unitFilterFlags   []string
)

func addConfigFlag(cmd *cobra.Command) {
	cmd.Flags().StringVarP(&configFlag, "config", "c", "", "use configuration profile for this run (e.g. configs/default.json or sku)")
	cmd.RegisterFlagCompletionFunc("config", completeConfigFilename)
}

func addPersistentConfigFlag(cmd *cobra.Command) {
	cmd.PersistentFlags().StringVarP(&configFlag, "config", "c", "", "use configuration profile for this run (e.g. configs/default.json or sku)")
	cmd.RegisterFlagCompletionFunc("config", completeConfigFilename)
}

func addInstallFlags(cmd *cobra.Command) {
	cmd.Flags().BoolVarP(&installFlag, "install", "i", false, "install after build")
	cmd.Flags().StringVarP(&prefixFlag, "prefix", "p", "", "installation prefix (default: <project>/install)")
	cmd.Flags().StringVar(&installTypeFlag, "install-type", "runtime", "install type: runtime or sdk")
	cmd.RegisterFlagCompletionFunc("install-type", completeInstallType)
}

func addCommonBuildFlags(cmd *cobra.Command) {
	addConfigFlag(cmd)
	cmd.Flags().StringVar(&toolchainFlag, "toolchain", "", "override toolchain")
	cmd.Flags().StringArrayVarP(&ephemeralSetFlags, "set", "s", nil, "override an option for this run only (format: [@unit:][pkg:]option=value)")
	cmd.Flags().StringArrayVar(&unitFilterFlags, "unit", nil, "select build unit(s) (repeatable; includes upstream dependencies)")
	cmd.Flags().StringArrayVar(&packageFilter, "package", nil, "build only selected package(s) and their dependencies (repeatable)")
	cmd.Flags().StringArrayVar(&targetFilter, "target", nil, "build only selected target(s) in <package>:<target> form (repeatable)")
	cmd.Flags().StringVar(&manifestFlag, "manifest", "", "pin versions from manifest file")
	cmd.Flags().IntVarP(&jobsFlag, "jobs", "j", 0, "parallel compile and independent target jobs, plus Make/CMake ceiling (0 = number of CPUs, 1 = sequential)")
	cmd.Flags().BoolVarP(&keepGoingFlag, "keep-going", "k", false, "keep building independent targets after a failure")
	cmd.Flags().BoolVar(&explainFlag, "explain", false, "print why each compile/link action was rebuilt")
	cmd.Flags().BoolVar(&lockedFlag, "locked", false, "require .vmake/vmake.lock to be up-to-date and forbid lockfile changes")
	cmd.Flags().BoolVar(&offlineFlag, "offline", false, "materialize dependency sources strictly from ~/.vmake/cache/git/ without network access")
	cmd.RegisterFlagCompletionFunc("toolchain", completeToolchain)
}

func addBuildFlags(cmd *cobra.Command) {
	addCommonBuildFlags(cmd)
	cmd.Flags().BoolVar(&testsFlag, "tests", false, "build test targets")
}

func addTestFlags(cmd *cobra.Command) {
	addCommonBuildFlags(cmd)
}
