package main

import (
	"github.com/spf13/cobra"

	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/kconfig"
	vlog "github.com/spock2300/vmake/pkg/log"
	"github.com/spock2300/vmake/pkg/pipeline"
	"github.com/spock2300/vmake/pkg/tui"
)

var (
	setFlags   []string
	unsetFlags []string
)

func (app *cliApp) newConfigCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Edit the active build configuration or manage configuration files",
		Long: `Open a TUI to edit the active configuration, or use list, use, copy, describe and check to manage configuration files in configs/.
In the editor use Space to toggle optional modules (U to undo), f to filter the package tree (all/wired/active), w on an option to toggle @shared vs @unit write scope, P to switch profiles, S to save as a new profile, u to list build units, F1 for help, Ctrl+D to review changes and Ctrl+S to save and exit. A failed save keeps the draft open.

--set and --unset write to the selected configuration file (active or chosen with -c).
With a top-level units field, prefix each edit with @unit: or @shared: even with one entry.
Omit the prefix in files without that field.

Use vmake inspect --no-targets to read local option keys, choices and values.
Use vmake query config <pkg> for package values and defines (may resolve remote sources).

vmake build -i -s @app://lib:level=info      Override for one build and install
vmake config --set @app://lib:level=info     Save the unit override
vmake config --set @shared://lib:level=info  Save a cross-unit shared default
vmake config --unset @app://lib:level        Clear it and mask inherited values`,
		Args: cobra.NoArgs,
		Run:  app.runConfig,
	}
	addConfigFlag(cmd)
	cmd.Flags().StringArrayVarP(&setFlags, "set", "s", nil,
		"Set an option ([pkg:]option=value, @unit:[pkg:]option=value, or @shared:[pkg:]option=value)")
	cmd.Flags().StringArrayVarP(&unsetFlags, "unset", "u", nil,
		"Clear an override and mask any inherited value ([pkg:]option, @unit:[pkg:]option, or @shared:[pkg:]option)")
	cmd.AddCommand(app.newConfigListCmd(), app.newConfigUseCmd(), app.newConfigCopyCmd(), app.newConfigDescribeCmd(), app.newConfigCheckCmd(), app.newConfigExplainCmd())
	return cmd
}

func (app *cliApp) runConfig(cmd *cobra.Command, args []string) {
	ctx := app.mustOpenProject(projectOptions{})
	defer closeProject(ctx)
	fatalErr(kconfig.CheckRecovery(ctx.WorkDir))

	if len(setFlags) > 0 || len(unsetFlags) > 0 {
		runModifyConfig(ctx, setFlags, unsetFlags)
		return
	}

	workbench := ctx.Workspace().Workbench()
	if workbench == nil || (len(workbench.Options) == 0 && len(workbench.GlobalOptions) == 0 && len(workbench.KConfigs) == 0 && !workbench.MultiUnit) {
		vlog.Info("No configuration options found")
		return
	}
	input := app.editorInput(ctx, workbench)
	closeProject(ctx)

	result, err := tui.Run(input)
	fatalErr(err)

	if !result.Saved {
		vlog.Info("Configuration cancelled")
		return
	}

	vlog.Info("Configuration saved to %s", result.Session.Resolved().Path)
}

func (app *cliApp) editorInput(ctx *RuntimeContext, wb *config.Workbench) tui.Input {
	workDir := ctx.WorkDir
	reloadCurrent := func() (tui.Input, error) {
		fresh, err := app.openProject(projectOptions{root: workDir})
		if err != nil {
			return tui.Input{}, err
		}
		defer closeProject(fresh)
		if err := kconfig.CheckRecovery(fresh.WorkDir); err != nil {
			return tui.Input{}, err
		}
		return app.editorInput(fresh, fresh.Workspace().Workbench()), nil
	}
	switchTo := func(selector string) (tui.Input, error) {
		if _, err := config.UseProjectConfig(workDir, selector); err != nil {
			return tui.Input{}, err
		}
		if err := ensureLocalLinkIgnored(workDir); err != nil {
			return tui.Input{}, err
		}
		app.currentCommandSession().configSelector = ""
		return reloadCurrent()
	}
	return tui.Input{
		Workbench:     wb,
		WorkDir:       workDir,
		Save:          func(result *tui.ConfigResult) error { return saveConfigResult(ctx, result) },
		Reload:        reloadCurrent,
		ListProfiles:  func() ([]config.ProjectConfigInfo, error) { return config.ListProjectConfigs(workDir) },
		SwitchProfile: switchTo,
		SaveAs: func(result *tui.ConfigResult, dst string, switchActive bool) (tui.Input, error) {
			snap := result.Session.Snapshot()
			leaf, err := snap.Commit(nil)
			if err != nil {
				return tui.Input{}, err
			}
			sel, _, err := config.SaveProjectConfigAs(workDir, dst, leaf)
			if err != nil {
				return tui.Input{}, err
			}
			if !switchActive {
				return tui.Input{}, nil
			}
			return switchTo(sel)
		},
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
