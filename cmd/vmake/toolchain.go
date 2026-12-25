package main

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	vlog "github.com/spock2300/vmake/pkg/log"
	"github.com/spock2300/vmake/pkg/toolchain"
)

func (app *cliApp) newToolchainCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "toolchain",
		Short: "Show toolchain information",
		Long:  `Show information about the built-in fallback system toolchain.`,
	}
	show := app.newToolchainShowCmd()
	show.ValidArgsFunction = app.completeToolchain
	cmd.AddCommand(app.newToolchainListCmd(), show)
	return cmd
}

func (app *cliApp) newToolchainListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List available toolchains",
		Long:  `Show all available toolchains (built-in and registered by plugins).`,
		Run:   app.runToolchainList,
	}
}

func (app *cliApp) newToolchainShowCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "show [name]",
		Short: "Show toolchain details",
		Long: `Display detailed information about a specific toolchain.
If no name is provided, shows the built-in fallback toolchain (host).`,
		Run: app.runToolchainShow,
	}
}

func (app *cliApp) runToolchainList(cmd *cobra.Command, args []string) {
	mgr := app.toolchainManager()
	toolchains, err := mgr.ListToolchains()
	if err != nil {
		vlog.Error("Failed to load toolchains: %v", err)
		return
	}

	defaultTC := mgr.GetDefaultToolchain()
	vlog.Info("Available toolchains:")
	for name, tc := range toolchains {
		mark := ""
		if name == defaultTC {
			mark = " (built-in fallback)"
		}
		status := "installed"
		if len(toolchain.ValidateToolchain(tc)) > 0 {
			status = "unavailable"
		}
		vlog.Info("  %s%s [%s]", name, mark, status)
		vlog.Info("    Display: %s", tc.DisplayName)
		if target := formatToolchainTarget(tc); target != "" {
			vlog.Info("    Target:  %s", target)
		}
		vlog.Info("    CC:      %s", tc.Tools.CC)
		vlog.Info("    CXX:     %s", tc.Tools.CXX)
	}
	if errs := mgr.ToolchainErrors(); len(errs) > 0 {
		vlog.Info("Unavailable toolchains:")
		for _, err := range errs {
			vlog.Info("  %s", formatToolchainDefinitionError(err))
		}
	}
}

func formatToolchainDefinitionError(err *toolchain.DefinitionError) string {
	path := err.Path()
	if rel, relErr := filepath.Rel(getExtensionsDir(), path); relErr == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		path = filepath.ToSlash(rel)
	}
	if err.Name() == "" {
		return fmt.Sprintf("%s [unidentified]: %v", path, err.Unwrap())
	}
	return fmt.Sprintf("%s [%s]: %v", err.Name(), path, err.Unwrap())
}

func formatToolchainTarget(tc *toolchain.Toolchain) string {
	switch {
	case tc.TargetOS != "" && tc.TargetTriple != "":
		return tc.TargetOS + "/" + tc.TargetTriple
	case tc.TargetOS != "":
		return tc.TargetOS
	default:
		return tc.TargetTriple
	}
}

func formatToolchainTool(tool toolchain.ToolPath) string {
	label := tool.Name + ":"
	if tool.Program == "" {
		return fmt.Sprintf("%-8s (not configured)", label)
	}
	if tool.Err != nil {
		return fmt.Sprintf("%-8s %s (not found: %v)", label, tool.Program, tool.Err)
	}
	return fmt.Sprintf("%-8s %s -> %s [%s]", label, tool.Program, filepath.ToSlash(tool.Path), tool.Source)
}

func (app *cliApp) runToolchainShow(cmd *cobra.Command, args []string) {
	mgr := app.toolchainManager()

	name := mgr.GetDefaultToolchain()
	if len(args) > 0 {
		name = args[0]
	}

	tc, err := mgr.GetToolchain(name)
	fatalErr(err)

	vlog.Info("Toolchain: %s", tc.Name)
	vlog.Info("Display Name: %s", tc.DisplayName)
	if tc.TargetOS != "" || tc.TargetTriple != "" {
		vlog.Info("Target Defaults:")
		if tc.TargetOS != "" {
			vlog.Info("  target_os:     %s", tc.TargetOS)
		}
		if tc.TargetTriple != "" {
			vlog.Info("  target_triple: %s", tc.TargetTriple)
		}
	}
	vlog.Info("")
	if tc.Prefix != "" {
		vlog.Info("Prefix: %s", tc.Prefix)
	}
	vlog.Info("Tools:")
	paths, errs := toolchain.InspectToolPaths(tc)
	for _, item := range paths {
		vlog.Info("  %s", formatToolchainTool(item))
	}
	vlog.Info("")

	if tc.InstallPath != "" {
		vlog.Info("")
		vlog.Info("Install Path: %s", tc.InstallPath)
	}

	vlog.Info("")
	vlog.Info("Validation:")
	if len(errs) == 0 {
		vlog.Info("  All tools found")
	} else {
		for _, err := range errs {
			vlog.Error("  ERROR: %s", err)
		}
	}
}
