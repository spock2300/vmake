package main

import (
	"github.com/spf13/cobra"

	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/kconfig"
	vlog "github.com/spock2300/vmake/pkg/log"
	"github.com/spock2300/vmake/pkg/pipeline"
	"github.com/spock2300/vmake/pkg/toolchain"
	"github.com/spock2300/vmake/pkg/tui"
)

func (app *cliApp) newConfigCmd() *cobra.Command {
	var setFlags, unsetFlags []string
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Edit the active build configuration or manage configuration files",
		Long: `Open a TUI to edit the active configuration, or use list, use, copy, describe and check to manage configuration files in configs/.
In the editor use Space to toggle optional modules (U to undo), u to list build units, F1 for help, Ctrl+D to review changes and Ctrl+S to save and exit. A failed save keeps the draft open.

--set and --unset write to the selected configuration file (active or chosen with -c).
With a top-level units field, prefix each edit with @unit: even with one entry.
Omit the prefix in files without that field.

Use vmake inspect --no-targets to read local option keys, choices, provenance and constraints.
Use vmake config explain <pkg> to inspect package reachability and suggested edits.

vmake build -i -s @app://lib:level=info   Override for one build and install
vmake config --set @app://lib:level=info  Save the unit override
vmake config --unset @app://lib:level     Clear it and mask inherited values`,
		Args: cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			app.runConfig(setFlags, unsetFlags)
		},
	}
	app.addConfigFlag(cmd)
	cmd.Flags().StringArrayVarP(&setFlags, "set", "s", nil,
		"Set an option ([pkg:]option=value or @unit:[pkg:]option=value)")
	cmd.Flags().StringArrayVarP(&unsetFlags, "unset", "u", nil,
		"Clear an override and mask any inherited value ([pkg:]option or @unit:[pkg:]option)")
	cmd.AddCommand(app.newConfigListCmd(), app.newConfigUseCmd(), app.newConfigCopyCmd(), app.newConfigDescribeCmd(), app.newConfigCheckCmd(), app.newConfigExplainCmd())
	return cmd
}

func (app *cliApp) runConfig(setFlags, unsetFlags []string) {
	ctx := app.mustOpenProject(projectOptions{})
	defer closeProject(ctx)
	fatalErr(kconfig.CheckRecovery(ctx.WorkDir))

	if len(setFlags) > 0 || len(unsetFlags) > 0 {
		runModifyConfig(ctx, setFlags, unsetFlags)
		return
	}

	session := ctx.Workspace().InteractiveSession()
	cat := session.Catalog()
	if len(cat.Options) == 0 && len(cat.GlobalOptions) == 0 && len(cat.KConfigs) == 0 && !session.MultiUnit() {
		vlog.Info("No configuration options found")
		return
	}
	input := app.editorInput(ctx, session)
	closeProject(ctx)

	result, err := tui.Run(input)
	fatalErr(err)

	if !result.Saved {
		vlog.Info("Configuration cancelled")
		return
	}

	vlog.Info("Configuration saved to %s", result.Session.Resolved().Path)
}

func (app *cliApp) editorInput(ctx *RuntimeContext, sess *config.ConfigSession) tui.Input {
	workDir := ctx.WorkDir
	mgr := app.toolchainManager()
	reloadCurrent := func() (tui.Input, error) {
		fresh, err := app.openProject(projectOptions{root: workDir})
		if err != nil {
			return tui.Input{}, err
		}
		defer closeProject(fresh)
		if err := kconfig.CheckRecovery(fresh.WorkDir); err != nil {
			return tui.Input{}, err
		}
		return app.editorInput(fresh, fresh.Workspace().InteractiveSession()), nil
	}
	return tui.Input{
		Session: sess,
		WorkDir: workDir,
		ResolveMake: func(name string) (string, error) {
			tc, err := mgr.GetToolchain(name)
			if err != nil {
				return "", err
			}
			if tc.Tools.MAKE != "" {
				return toolchain.ResolveToolPath(tc.Tools.MAKE, tc.InstallPath)
			}
			return toolchain.ResolveToolPath(tc.MakeTool(), "")
		},
		CheckToolchain: func(name string) (int, error) {
			_, err := mgr.GetToolchain(name)
			return len(mgr.ToolchainErrors()), err
		},
		Save:   func(result *tui.ConfigResult) error { return saveConfigResult(ctx, result) },
		Reload: reloadCurrent,
	}
}

func saveConfigResult(ctx *RuntimeContext, result *tui.ConfigResult) error {
	return pipeline.CommitConfig(ctx, result.Session, config.PublishFile)
}

func runModifyConfig(ctx *RuntimeContext, sets []string, unsets []string) {
	req := pipeline.ConfigMutation{Publish: config.PublishFile}
	for _, f := range sets {
		unitName, pkgName, optName, rawVal, err := config.ParseUnitSetFlag(f)
		if err != nil {
			fatalErr(err)
		}
		req.Sets = append(req.Sets, pipeline.SetItem{Unit: unitName, Pkg: pkgName, Opt: optName, Raw: rawVal})
	}
	for _, f := range unsets {
		unitName, pkgName, optName, err := config.ParseUnitUnsetFlag(f)
		if err != nil {
			fatalErr(err)
		}
		req.Unsets = append(req.Unsets, pipeline.UnsetItem{Unit: unitName, Pkg: pkgName, Opt: optName})
	}

	changes, err := pipeline.MutateConfig(ctx, req)
	if err != nil {
		fatalErr(err)
	}

	for _, ch := range changes {
		if ch.Kind == "unset" {
			vlog.Info("  unset %s", ch.Key())
		}
	}
	for _, ch := range changes {
		if ch.Kind == "set" {
			vlog.Info("  %s = %s", ch.Key(), ch.Raw)
		}
	}
	vlog.Info("Configuration saved to %s", ctx.ConfigPath)
}
