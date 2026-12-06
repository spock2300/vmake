package main

import (
	"github.com/spf13/cobra"
	"github.com/spock2300/vmake/pkg/version"
)

func (app *cliApp) newVersionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print version information",
		Long:  `Display the version, git commit, and build date of vmake.`,
		Run: func(cmd *cobra.Command, args []string) {
			app.printf("vmake %s\n", version.Version)
			app.printf("  Git commit: %s\n", version.GitCommit)
			app.printf("  Build date: %s\n", version.BuildDate)
		},
	}
}
