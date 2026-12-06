package main

import (
	"github.com/spf13/cobra"

	"github.com/spock2300/vmake/internal/gitusr"
)

var (
	gitUserlandDirs []string
	pluginsLoaded   bool
)

func main() {
	gitUserlandDirs = gitusr.SetupProcessEnv()
	Execute()
}

func commandNeedsPlugins(root *cobra.Command, args []string) bool {
	cmd, _, err := root.Find(args)
	if err == nil {
		for current := cmd; current != nil; current = current.Parent() {
			switch current.Name() {
			case "ext", "cache":
				return false
			}
		}
	}
	return true
}
