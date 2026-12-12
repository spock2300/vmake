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
In the editor use F1 for help, u to list units, Ctrl+D to review changes and Ctrl+S to save and exit. A failed save keeps the draft open.`,
		Args: cobra.NoArgs,
		Run:  app.runConfig,
	}
	addConfigFlag(cmd)
	cmd.Flags().StringArrayVarP(&setFlags, "set", "s", nil,
		"Set option value non-interactively (format: [pkg:]option=value)")
	cmd.Flags().StringArrayVarP(&unsetFlags, "unset", "u", nil,
		"Remove explicit option override and revert to default (format: [pkg:]option)")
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
	return tui.Input{Workbench: wb, WorkDir: ctx.WorkDir, Save: func(result *tui.ConfigResult) error { return saveConfigResult(ctx, result) }, Reload: func() (tui.Input, error) {
		fresh, err := app.openProject(projectOptions{root: ctx.WorkDir})
		if err != nil {
			return tui.Input{}, err
		}
		defer closeProject(fresh)
		if err := kconfig.CheckRecovery(fresh.WorkDir); err != nil {
			return tui.Input{}, err
		}
		return app.editorInput(fresh, fresh.Workspace().Workbench()), nil
	}}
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
