package main

import (
	"fmt"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/spock2300/vmake/pkg/buildreport"
	"github.com/spock2300/vmake/pkg/pipeline"
)

func (app *cliApp) newBuildCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "build",
		Short: "Build the project",
		Long:  `Compile and link all targets defined in build.go files.`,
		RunE:  app.runBuild,
	}
	addInstallFlags(cmd)
	addBuildFlags(cmd)
	return cmd
}

func (app *cliApp) buildOptions(cmd *cobra.Command, overrides []pipeline.EphemeralOverride) BuildOptions {
	opts := BuildOptions{
		IncludeTests: testsFlag, Jobs: jobsFlag, KeepGoing: keepGoingFlag, Explain: explainFlag,
		Units:     append([]string(nil), app.currentCommandSession().units...),
		Overrides: overrides,
	}
	if cmd == app.root {
		return opts
	}
	var err error
	opts.Packages, err = cmd.Flags().GetStringArray("package")
	fatalErr(err)
	opts.Targets, err = cmd.Flags().GetStringArray("target")
	fatalErr(err)
	return opts
}

func (app *cliApp) runBuild(cmd *cobra.Command, args []string) error {
	return app.withReportedProject(buildreport.CommandBuild, func(ctx *RuntimeContext, report *buildreport.Report) error {
		return app.runBuildWithReport(cmd, ctx, report)
	})
}

func (app *cliApp) runBuildWithReport(cmd *cobra.Command, ctx *RuntimeContext, report *buildreport.Report) error {
	overrides, err := app.currentBuildOverrides()
	if err != nil {
		return err
	}
	_, err = runReportedBuild(ctx, report, app.buildOptions(cmd, overrides))
	return err
}

func (app *cliApp) withReportedProject(command string, run func(*RuntimeContext, *buildreport.Report) error) error {
	app.commandStorageLocks()
	return app.withReport(command, func(report *buildreport.Report) error {
		execution := &RuntimeContext{}
		return app.withResolvedProject(execution, func(ctx *RuntimeContext) error {
			return run(ctx, report)
		})
	})
}

func (app *cliApp) withResolvedProject(execution *RuntimeContext, run func(*RuntimeContext) error) error {
	return withBuildContext(execution, func() error {
		if lockedFlag && manifestFlag != "" {
			return fmt.Errorf("--locked cannot be combined with --manifest")
		}
		root := findProjectDir()
		var mf *installManifest
		if manifestFlag != "" {
			var err error
			mf, err = pipeline.LoadInstallManifest(manifestFlag)
			if err != nil {
				return err
			}
			if err := pipeline.ImportManifestIntoLock(execution.Context, root, getLockfilePathAt(root), mf); err != nil {
				return err
			}
		}
		ctx, err := app.openProject(projectOptions{root: root, execution: execution.Context})
		if err != nil {
			return err
		}
		defer closeProject(ctx)
		if mf != nil {
			if err := pipeline.CheckoutManifestLocals(ctx, mf); err != nil {
				return err
			}
		}
		return run(ctx)
	})
}

func runReportedBuild(ctx *RuntimeContext, report *buildreport.Report, opts BuildOptions) (*BuildResult, error) {
	if err := report.Bind(reportFacts(ctx, nil)); err != nil {
		return nil, err
	}
	if installFlag {
		projectDir := ""
		if ctx.Paths != nil {
			projectDir = ctx.Paths.ProjectDir
		}
		prefix := prefixFlag
		if prefix == "" && projectDir != "" {
			prefix = filepath.Join(projectDir, "install")
		}
		if err := pipeline.PrepareInstallPrefix(ctx.Context, prefix, projectDir, installStorageRoots(ctx)...); err != nil {
			return nil, err
		}
	}
	result, err := pipeline.RunBuild(ctx, opts)
	if err != nil {
		if result != nil {
			report.Partial(reportFacts(ctx, result), err)
		}
		return nil, err
	}
	if installFlag {
		if err := executeInstall(ctx, result); err != nil {
			return nil, err
		}
	}
	if err := report.Complete(reportFacts(ctx, result)); err != nil {
		return nil, err
	}
	return result, nil
}
