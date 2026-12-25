package main

import (
	"bytes"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	vlog "github.com/spock2300/vmake/pkg/log"
)

func TestRunIsRepeatableInOneProcess(t *testing.T) {
	var first, second bytes.Buffer
	var stderr1, stderr2 bytes.Buffer
	if code := run([]string{"version"}, &first, &stderr1, runEnv{}); code != 0 {
		t.Fatalf("first run exit code = %d", code)
	}
	if code := run([]string{"version"}, &second, &stderr2, runEnv{}); code != 0 {
		t.Fatalf("second run exit code = %d", code)
	}
	if second.Len() == 0 {
		t.Fatal("second run produced no output")
	}
	if first.String() != second.String() {
		t.Fatalf("invocations produced different output:\n%s\n---\n%s", first.String(), second.String())
	}
}

func TestRunResetsFlagDefaultsBetweenInvocations(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"-q", "version"}, &out, &errOut, runEnv{}); code != 0 {
		t.Fatalf("quiet run exit code = %d", code)
	}
	if vlog.GetLevel() != vlog.Quiet {
		t.Fatalf("log level = %v, want Quiet", vlog.GetLevel())
	}

	out.Reset()
	errOut.Reset()
	if code := run([]string{"version"}, &out, &errOut, runEnv{}); code != 0 {
		t.Fatalf("second run exit code = %d", code)
	}
	if vlog.GetLevel() != vlog.Normal {
		t.Fatalf("log level = %v, want Normal", vlog.GetLevel())
	}
}

func TestRunResetsProcessScopedState(t *testing.T) {
	first, _, _ := newTestApp(runEnv{})
	first.projectDir = "/stale/project"
	first.projectOverride = "/stale/override"
	first.configFlag = "configs/stale.json"

	second, _, _ := newTestApp(runEnv{})
	if second.projectDir != "" || second.projectOverride != "" || second.configFlag != "" {
		t.Fatalf("second app inherited state: projectDir=%q override=%q config=%q", second.projectDir, second.projectOverride, second.configFlag)
	}
}

func TestRunUsesEnvVmakeDir(t *testing.T) {
	dir := t.TempDir()
	app, _, _ := newTestApp(runEnv{VmakeDir: dir})
	if vmakeDir != dir {
		t.Fatalf("vmakeDir = %q, want %q", vmakeDir, dir)
	}
	if got, want := getReposDir(), filepath.Join(dir, "repos"); got != want {
		t.Fatalf("getReposDir() = %q, want the invocation root", got)
	}

	t.Setenv("VMAKE_HOME", "")
	newTestApp(runEnv{})
	if vmakeDir != defaultVmakeDir {
		t.Fatalf("vmakeDir = %q, want the process default %q", vmakeDir, defaultVmakeDir)
	}
	envDir := t.TempDir()
	t.Setenv("VMAKE_HOME", envDir)
	newTestApp(runEnv{})
	if vmakeDir != envDir {
		t.Fatalf("vmakeDir = %q, want VMAKE_HOME %q", vmakeDir, envDir)
	}
	newTestApp(runEnv{VmakeDir: dir})
	if vmakeDir != dir {
		t.Fatalf("runEnv.VmakeDir did not override VMAKE_HOME: %q", vmakeDir)
	}
	if app.root == nil {
		t.Fatal("app has no command tree")
	}
}

func TestRunReturnsUsageExitCode(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"version"}, &out, &errOut, runEnv{}); code != 0 {
		t.Fatalf("version exit code = %d, want 0", code)
	}
	if code := run([]string{"build", "--no-such-flag"}, &out, &errOut, runEnv{}); code != 2 {
		t.Fatalf("unknown flag exit code = %d, want 2", code)
	}
}

func TestUnknownCommandIsPlainError(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"no-such-command"}, &out, &errOut, runEnv{}); code != 1 {
		t.Fatalf("unknown command exit code = %d, want 1", code)
	}
}

func TestEachInvocationBuildsItsOwnTree(t *testing.T) {
	first := testApp(t)
	second := testApp(t)
	if first.root == second.root {
		t.Fatal("two invocations shared one command tree")
	}
	if first.root == nil || len(first.root.Commands()) == 0 {
		t.Fatal("app tree has no commands")
	}
	pkg, _, err := second.root.Find([]string{"pkg", "clean"})
	if err != nil {
		t.Fatalf("second tree is missing pkg clean: %v", err)
	}
	if prev, _, err := pkg.Find([]string{"clean"}); err != nil || prev != pkg {
		t.Fatalf("pkg clean lookup after a rebuild = %v, %v", prev, err)
	}
	if got, want := len(second.root.Commands()), len(first.root.Commands()); got != want {
		t.Fatalf("command count differs between invocations: %d != %d", got, want)
	}
	parent, _, err := first.root.Find([]string{"pkg"})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := len(parent.Commands()), 6; got != want {
		t.Fatalf("pkg subcommands = %d, want %d", got, want)
	}
}

func TestFatalRunsDeferredCleanup(t *testing.T) {
	vlog.SetErrorOutput(io.Discard)
	defer vlog.SetErrorOutput(nil)
	cleaned := false
	defer func() {
		value := recover()
		exit, ok := value.(*exitCodeError)
		if !ok {
			t.Fatalf("panic value = %v, want *exitCodeError", value)
		}
		if exit.VmakeExitCode() != 1 {
			t.Fatalf("exit code = %d, want 1", exit.VmakeExitCode())
		}
		if !cleaned {
			t.Fatal("deferred cleanup did not run before the fatal path unwound")
		}
	}()
	func() {
		defer func() { cleaned = true }()
		fatalErr(errors.New("boom"))
	}()
}

func TestFatalClassifiesUsageErrors(t *testing.T) {
	vlog.SetErrorOutput(io.Discard)
	defer vlog.SetErrorOutput(nil)
	defer func() {
		value := recover()
		exit, ok := value.(*exitCodeError)
		if !ok {
			t.Fatalf("panic value = %v, want *exitCodeError", value)
		}
		if exit.VmakeExitCode() != 2 {
			t.Fatalf("exit code = %d, want 2", exit.VmakeExitCode())
		}
	}()
	fatalErr(&usageError{err: errors.New("bad usage")})
}

func TestExecuteReturnsFatalExitCodeAsError(t *testing.T) {
	app, _, _ := newTestApp(runEnv{})
	err := app.execute([]string{"deps", "pin"})
	var usage *usageError
	if !errors.As(err, &usage) {
		t.Fatalf("execute error = %v, want a usage error", err)
	}
	if got := exitCodeFor(err); got != 2 {
		t.Fatalf("exit code = %d, want 2", got)
	}
}

func TestCommandTreeSurvivesRebuild(t *testing.T) {
	testApp(t)
	app := testApp(t)

	if app.root.PersistentFlags().Lookup("project") == nil {
		t.Fatal("--project missing from a fresh tree")
	}
	if _, _, err := app.root.Find([]string{"deps", "graph"}); err != nil {
		t.Fatalf("deps graph missing from a fresh tree: %v", err)
	}
	if _, _, err := app.root.Find([]string{"inspect"}); err != nil {
		t.Fatalf("inspect missing from a fresh tree: %v", err)
	}
	if got := generateCLIRef(app.root); !strings.Contains(got, "--project <value> -C") {
		t.Fatalf("CLI reference lost the --project entry:\n%s", got)
	}
}

func TestCommandReferenceStableAcrossInvocations(t *testing.T) {
	before := generateCLIRef(testApp(t).root)
	after := generateCLIRef(testApp(t).root)
	if after != before {
		t.Fatalf("command tree changed across invocations:\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

func TestUsageValidatorNotStacked(t *testing.T) {
	target := firstCommandWithArgs(testApp(t).root)
	if target == nil {
		t.Fatal("no command with an argument validator")
	}
	argErr := target.Args(target, []string{"unexpected", "extra"})
	if argErr == nil {
		argErr = target.Args(target, nil)
	}
	if argErr == nil {
		t.Fatalf("%s accepted both a wrong argument count and no arguments", target.CommandPath())
	}
	var usage *usageError
	if !errors.As(argErr, &usage) {
		t.Fatalf("validator error = %v, want a usage error", argErr)
	}
	var stacked *usageError
	if errors.As(usage.Unwrap(), &stacked) {
		t.Fatal("argument validator was wrapped more than once")
	}
}

func firstCommandWithArgs(cmd *cobra.Command) *cobra.Command {
	if cmd.Args != nil {
		return cmd
	}
	for _, child := range cmd.Commands() {
		if found := firstCommandWithArgs(child); found != nil {
			return found
		}
	}
	return nil
}
