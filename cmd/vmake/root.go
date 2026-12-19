package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	exec "github.com/spock2300/vmake/internal/exec"
	"github.com/spock2300/vmake/internal/storage"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/lockfile"
	vlog "github.com/spock2300/vmake/pkg/log"
	"github.com/spock2300/vmake/pkg/pipeline"
	"github.com/spock2300/vmake/pkg/version"
)

func init() {
	defaultVmakeDir = defaultVmakeHomeDir()
	vmakeDir = defaultVmakeDir
}

func defaultVmakeHomeDir() string {
	homeDir, _ := os.UserHomeDir()
	return filepath.Join(homeDir, ".vmake")
}

type RuntimeContext = pipeline.RuntimeContext
type BuildOptions = pipeline.BuildOptions
type BuildResult = pipeline.BuildResult

func (app *cliApp) newRootCommand() *cobra.Command {
	root := &cobra.Command{
		Use:   "vmake",
		Short: "VMake - A Go-based C/C++ build system",
		Long: `VMake is a minimal build system for C/C++ projects.
It uses Go buildscripts for configuration and provides a TUI for option management.`,
		RunE:         app.runBuild,
		SilenceUsage: true,
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			if app.scriptTimeout < 0 {
				return &usageError{err: fmt.Errorf("--script-timeout must be non-negative (0 disables it)")}
			}
			app.prepareInvocation(cmd)
			return nil
		},
	}
	app.root = root
	root.CompletionOptions.DisableDefaultCmd = true
	root.Version = version.Version
	root.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error {
		return &usageError{err: err}
	})

	persistent := root.PersistentFlags()
	persistent.BoolVarP(&app.verbose, "verbose", "v", false, "verbose output")
	persistent.BoolVarP(&app.veryVerbose, "very-verbose", "V", false, "very verbose output")
	persistent.BoolVarP(&app.quiet, "quiet", "q", false, "quiet mode")
	persistent.DurationVar(&app.scriptTimeout, "script-timeout", 0, "wall-clock limit per script callback, including commands (e.g. 30s; 0 disables)")
	persistent.BoolVarP(&app.yesFlag, "yes", "y", false, "assume yes for interactive prompts (e.g. trusting repositories; trust persists for future updates)")
	persistent.StringVarP(&projectOverride, "project", "C", "", "project root directory (default: search upward from the current directory)")
	addConfigFlag(root)

	root.AddCommand(
		app.newBuildCmd(),
		app.newRebuildCmd(),
		app.newTestCmd(),
		app.newCleanCmd(),
		app.newDistCleanCmd(),
		app.newDoctorCmd(),
		app.newConfigCmd(),
		app.newCacheCmd(),
		app.newCompletionCmd(),
		app.newExtCmd(),
		app.newGitCmd(),
		app.newManifestCmd(),
		app.newPkgCmd(),
		app.newRepoCmd(),
		app.newSkillCmd(),
		app.newToolchainCmd(),
		app.newUpdateCmd(),
		app.newVersionCmd(),
		app.newQueryCmd(),
		app.newInspectCmd(),
		app.newCheckSymbolsCmd(),
		app.newInitEditorCmd(),
		app.newDepsCmd(),
	)
	wrapCommandArgs(root)
	return root
}

func (app *cliApp) prepareInvocation(cmd *cobra.Command) {
	if projectOverride != "" {
		findProjectDir()
	} else if isSilentResolveCmd(cmd) {
		// inspect and deps graph/why/check silence stdout/stderr while resolving,
		// so report a shadowed root before they start.
		rejectShadowedProjectRootFromCWD()
	}
	session := app.currentCommandSession()
	session.exclusive = requiresExclusiveStorage(cmd)
	switch {
	case app.veryVerbose:
		vlog.SetLevel(vlog.VeryVerbose)
	case app.verbose:
		vlog.SetLevel(vlog.VerboseLevel)
	case app.quiet:
		vlog.SetLevel(vlog.Quiet)
	default:
		vlog.SetLevel(vlog.Normal)
	}
	exec.SetQuiet(vlog.IsQuiet())
	if len(gitUserlandDirs) > 0 {
		vlog.Debug("git userland on PATH: %v", gitUserlandDirs)
	}
}

var (
	vmakeDir        string
	defaultVmakeDir string
)

// Execute is the process entry point: it runs one invocation against the real
// process streams and exits with its code.
func Execute() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, runEnv{LoadPlugins: true}))
}

func isSilentResolveCmd(cmd *cobra.Command) bool {
	if cmd == nil {
		return false
	}
	if cmd.Name() == "inspect" {
		return true
	}
	if p := cmd.Parent(); p != nil && p.Name() == "deps" {
		switch cmd.Name() {
		case "graph", "why", "check":
			return true
		}
	}
	return false
}

// requiresExclusiveStorage reports whether the command may delete or rewrite
// shared storage. Ordinary builds reuse the cache lifecycle lock in shared
// mode so unrelated projects can build concurrently; the project lock already
// serializes commands within one project.
func requiresExclusiveStorage(cmd *cobra.Command) bool {
	for current := cmd; current != nil; current = current.Parent() {
		switch current.Name() {
		case "clean", "distclean", "rebuild", "update", "sync", "prune", "pin", "unpin", "fetch":
			return true
		}
	}
	return false
}

// wrapCommandArgs classifies positional-argument validation failures as usage
// errors. Each invocation wraps its own freshly built tree, so the wrapper is
// never stacked.
func wrapCommandArgs(cmd *cobra.Command) {
	for _, child := range cmd.Commands() {
		wrapCommandArgs(child)
	}
	if cmd.Args == nil {
		return
	}
	validate := cmd.Args
	cmd.Args = func(cmd *cobra.Command, args []string) error {
		if err := validate(cmd, args); err != nil {
			return &usageError{err: err}
		}
		return nil
	}
}

func pipelinePathsAt(workDir string) *pipeline.Paths {
	return &pipeline.Paths{
		ProjectDir: workDir,
		DepsDir:    getDepsDirAt(workDir),
		CacheDir:   getCacheDir(),
		ReposDir:   getReposDir(),
		LockPath:   getLockfilePathAt(workDir),
	}
}

func (app *cliApp) loadResolveParamsAt(workDir string, ignoreLock bool, softGitignore bool, skipGitignore bool, configOverride string) (pipeline.ResolveParams, error) {
	resolvedCfg, configPath, err := config.LoadResolvedProjectWithOverride(workDir, configOverride)
	if err != nil {
		return pipeline.ResolveParams{}, err
	}
	effectiveCfg := resolvedCfg.Leaf
	if !resolvedCfg.MultiUnit && len(resolvedCfg.Units) == 1 {
		effectiveCfg = resolvedCfg.Units[0].Config
	}
	pins, err := config.LoadProjectPins(workDir)
	if err != nil {
		return pipeline.ResolveParams{}, err
	}
	if !skipGitignore {
		if err := ensureGitignore(workDir); err != nil {
			if !softGitignore {
				return pipeline.ResolveParams{}, err
			}
			vlog.Error("gitignore: %v", err)
		}
	}
	paths := pipelinePathsAt(workDir)
	lock, err := lockfile.LoadOrCreate(paths.LockPath)
	if err != nil {
		return pipeline.ResolveParams{}, err
	}
	local, err := config.LoadLocal(workDir)
	if err != nil {
		return pipeline.ResolveParams{}, fmt.Errorf("load %s: %w", config.LocalPath(workDir), err)
	}
	return pipeline.ResolveParams{
		WorkDir:           workDir,
		ConfigPath:        configPath,
		ConfigDigest:      resolvedCfg.Digest(),
		Config:            effectiveCfg,
		ResolvedConfig:    resolvedCfg,
		Lock:              lock,
		LockPath:          paths.LockPath,
		IgnoreLock:        ignoreLock,
		Pins:              pins,
		SourceLinks:       local.Links,
		TrustChecker:      app.remoteScriptTrustChecker,
		Paths:             paths,
		ToolchainOverride: toolchainFlag,
	}, nil
}

func newRuntimeContext(params pipeline.ResolveParams, locks *storage.Session) *RuntimeContext {
	ctx := pipeline.NewContext(params)
	ctx.Locks = locks
	return ctx
}

func ensureGitignore(workDir string) error {
	stage, err := ensureGitignoreEntry(workDir, ".vmake_deps/", ".vmake_deps", ".vmake_deps/")
	if err != nil {
		return fmt.Errorf("%s %s: %w", stage, filepath.Join(workDir, ".gitignore"), err)
	}
	return nil
}

func ensureGitignoreEntry(workDir, entry string, matches ...string) (string, error) {
	gitignorePath := filepath.Join(workDir, ".gitignore")
	data, _ := os.ReadFile(gitignorePath)
	content := string(data)
	for line := range strings.SplitSeq(content, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "!") && slices.Contains(matches, line) {
			return "", nil
		}
	}
	f, err := os.OpenFile(gitignorePath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return "open", err
	}
	defer f.Close()
	if len(content) > 0 && !strings.HasSuffix(content, "\n") {
		entry = "\n" + entry
	}
	if _, err := f.WriteString(entry + "\n"); err != nil {
		return "write", err
	}
	return "", nil
}
