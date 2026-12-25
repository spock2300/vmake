package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/spf13/cobra"

	exec "github.com/spock2300/vmake/internal/exec"
	"github.com/spock2300/vmake/internal/flock"
	"github.com/spock2300/vmake/internal/scriptwatch"
	"github.com/spock2300/vmake/internal/storage"
	"github.com/spock2300/vmake/pkg/buildreport"
	vlog "github.com/spock2300/vmake/pkg/log"
	"github.com/spock2300/vmake/pkg/toolchain"
)

// runEnv selects the storage root and plugin loading of one invocation.
type runEnv struct {
	VmakeDir    string
	LoadPlugins bool
	Stdin       io.Reader
	Toolchains  *toolchain.Manager
}

// cliApp owns the state of one CLI invocation: the command tree built for it,
// its output streams and the ambient command session. Every invocation builds a
// fresh app through NewApp, so command, flag and session state is never shared
// between invocations.
type cliApp struct {
	stdin  io.Reader
	stdout io.Writer
	stderr io.Writer
	root   *cobra.Command

	loadPlugins        bool
	pluginFlagsUnknown bool
	toolchains         *toolchain.Manager

	// session holds the flags and storage lifecycle of the running command.
	// It is lazily created so helpers that only read flags still work when no
	// command preamble ran.
	session *commandSession

	// shells is the completion generator/installer table of the completion
	// command; it closes over this app's root command.
	shells map[string]shellHandler

	// verbose, veryVerbose, quiet and yesFlag are the root persistent flags.
	verbose       bool
	veryVerbose   bool
	quiet         bool
	yesFlag       bool
	scriptTimeout time.Duration

	projectOverride   string
	projectDir        string
	configFlag        string
	toolchainFlag     string
	installFlag       bool
	prefixFlag        string
	installTypeFlag   string
	manifestFlag      string
	testsFlag         bool
	jobsFlag          int
	keepGoingFlag     bool
	explainFlag       bool
	lockedFlag        bool
	offlineFlag       bool
	ephemeralSetFlags []string
	unitFilterFlags   []string

	report atomic.Pointer[buildreport.Report]
}

// NewApp builds the command tree of one CLI invocation and binds its streams.
func NewApp(stdout, stderr io.Writer, env runEnv) *cliApp {
	stdin := env.Stdin
	if stdin == nil {
		stdin = os.Stdin
	}
	if stdout == nil {
		stdout = os.Stdout
	}
	if stderr == nil {
		stderr = os.Stderr
	}
	app := &cliApp{
		stdin:       stdin,
		stdout:      stdout,
		stderr:      stderr,
		loadPlugins: env.LoadPlugins,
		toolchains:  env.Toolchains,
	}
	resetProcessState(env)
	vlog.SetOutput(stdout)
	vlog.SetErrorOutput(stderr)
	exec.SetOutput(stdout)
	exec.SetErrorOutput(stderr)
	app.root = app.newRootCommand()
	app.root.SetIn(stdin)
	app.root.SetOut(stdout)
	app.root.SetErr(stderr)
	app.root.SetContext(context.Background())
	return app
}

var invocationMu sync.Mutex

// run is the command seam: it builds an app for the invocation, executes argv
// and maps the result onto a process exit code.
func run(argv []string, stdout, stderr io.Writer, env runEnv) int {
	invocationMu.Lock()
	defer invocationMu.Unlock()
	app := NewApp(stdout, stderr, env)
	err := app.execute(argv)
	if closeErr := app.close(); err == nil {
		err = closeErr
	}
	return exitCodeFor(err)
}

// execute runs argv in the app's own tree. Fatal exits raised by helpers deep in
// a command unwind as *exitCodeError; they are turned back into a returned error
// at this boundary so no panic reaches the caller of run.
func (app *cliApp) execute(argv []string) (err error) {
	defer func() {
		if r := recover(); r != nil {
			exit, ok := r.(*exitCodeError)
			if !ok {
				panic(r)
			}
			err = exit
		}
	}()
	if app.loadPlugins {
		app.scriptTimeout = scriptTimeoutArg(argv)
	}
	defer scriptwatch.Start(func() time.Duration { return app.scriptTimeout }, app.abortScript)()
	if app.loadPlugins {
		app.preparePlugins(argv)
	}
	app.root.SetArgs(argv)
	return app.root.Execute()
}

func scriptTimeoutArg(argv []string) time.Duration {
	var duration time.Duration
	for i := 0; i < len(argv); i++ {
		arg := argv[i]
		if arg == "--" {
			break
		}
		value, ok := strings.CutPrefix(arg, "--script-timeout=")
		if !ok && arg == "--script-timeout" && i+1 < len(argv) {
			i++
			value, ok = argv[i], true
		}
		if !ok {
			continue
		}
		parsed, err := time.ParseDuration(value)
		if err != nil {
			duration = 0
			continue
		}
		duration = parsed
	}
	return duration
}

func (app *cliApp) abortScript(failure *scriptwatch.Failure) {
	var err error = failure
	if report := app.report.Load(); report != nil {
		report.Finish(&err)
	}
	if failure.RecoveryErr != nil {
		app.errorf("Error: installation recovery deferred until next install: %v\n", failure.RecoveryErr)
	}
	app.errorf("Error: %v\n", err)
	scriptwatch.HardExit(failure.Code)
}

// heldExtensionLocks keeps extension repository locks alive for the process.
// Extensions load once per process, so the locks guarding their worktrees are
// process-scoped too; holding them here keeps the descriptors reachable so the
// runtime cannot finalize them and release the flock early.
var heldExtensionLocks []*flock.FileLock

func (app *cliApp) close() error {
	// Extension repository locks stay held until the process exits: a build-time
	// toolchain install must read the same trusted worktree that was loaded.
	if app.session == nil {
		return nil
	}
	return app.session.close()
}

// preparePlugins loads extension plugins once per process and attaches the
// commands they registered to this app's tree. Extension and cache commands
// skip loading so a broken extension can still be removed or updated.
func (app *cliApp) preparePlugins(argv []string) {
	if commandNeedsPlugins(app.root, argv) {
		loadPlugins(app, false)
	}
	for _, pluginCmd := range loadedPluginCommands {
		app.root.AddCommand(pluginCmd)
	}
}

func (app *cliApp) toolchainManager() *toolchain.Manager {
	if app != nil && app.toolchains != nil {
		return app.toolchains
	}
	return toolchain.GetManager()
}

func (app *cliApp) currentCommandSession() *commandSession {
	if app.session == nil {
		app.session = app.newCommandSession()
	}
	return app.session
}

func (app *cliApp) commandStorageLocks() *storage.Session {
	return app.currentCommandSession().storageLocksAt(app.findProjectDir())
}

func (app *cliApp) printf(format string, args ...any) {
	fmt.Fprintf(app.stdout, format, args...)
}

func (app *cliApp) println(args ...any) {
	fmt.Fprintln(app.stdout, args...)
}

func (app *cliApp) print(values ...any) {
	fmt.Fprint(app.stdout, values...)
}

func (app *cliApp) errorf(format string, args ...any) {
	fmt.Fprintf(app.stderr, format, args...)
}

func exitCodeFor(err error) int {
	if err == nil {
		return 0
	}
	if exit, ok := errors.AsType[*exitCodeError](err); ok {
		return exit.code
	}
	if interrupted, ok := errors.AsType[*buildInterrupted](err); ok {
		return interrupted.code
	}
	return exitCodeForFailure(err)
}

func exitCodeForFailure(err error) int {
	if _, ok := errors.AsType[*usageError](err); ok {
		return 2
	}
	return 1
}

// resetProcessState clears the remaining package-level state that is not yet
// owned by cliApp: the process storage root and the log/exec verbosity.
func resetProcessState(env runEnv) {
	defaultVmakeDir = defaultVmakeHomeDir()
	vmakeDir = resolveVmakeDir(env)
	resetTrustAllWarning()
	vlog.SetLevel(vlog.Normal)
	exec.SetQuiet(false)
}

func resolveVmakeDir(env runEnv) string {
	if env.VmakeDir != "" {
		return env.VmakeDir
	}
	if dir := os.Getenv("VMAKE_HOME"); dir != "" {
		return dir
	}
	return defaultVmakeDir
}
