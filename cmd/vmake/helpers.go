package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/spock2300/vmake/internal/gitstore"
	"github.com/spock2300/vmake/pkg/api"
	vlog "github.com/spock2300/vmake/pkg/log"
)

// optionFailure unwraps a command-level option override error so renderers can
// choose its envelope code without running their own errors.As chain.
func optionFailure(err error) error {
	var overrideErr *optionOverrideError
	if errors.As(err, &overrideErr) {
		return overrideErr.err
	}
	return nil
}

type usageError struct{ err error }

func (e *usageError) Error() string { return e.err.Error() }

func (e *usageError) Unwrap() error { return e.err }

// exitCodeError carries the process exit code of a fatal command outcome. It is
// raised as a panic by fatal helpers and returned as an error by
// cliApp.execute, so callers above run never see the panic.
type exitCodeError struct {
	code int
	err  error
}

func (e *exitCodeError) Error() string {
	if e.err != nil {
		return e.err.Error()
	}
	return fmt.Sprintf("exit status %d", e.code)
}

func (e *exitCodeError) Unwrap() error { return e.err }

func (e *exitCodeError) VmakeExitCode() int { return e.code }

func fatalErr(err error) {
	if err != nil {
		vlog.Error("Error: %v", err)
		exitWithError(err)
	}
}

func fatalMsg(format string, args ...any) {
	vlog.Error(format, args...)
	exitWithError(fmt.Errorf(format, args...))
}

func fatalResolveRoot(err error) {
	if errors.Is(err, errNotInProject) {
		cwd, _ := os.Getwd()
		fatalUsage("not inside a vmake project (no vmake.json, .vmake/, build.go or */build.go found in %s or any parent directory)", cwd)
	}
	var usage *usageError
	if errors.As(err, &usage) {
		fatalUsage("%v", usage.err)
	}
	fatalErr(err)
}

func fatalUsage(format string, args ...any) {
	err := &usageError{err: fmt.Errorf(format, args...)}
	vlog.Error("%v", err)
	exitWithError(err)
}

func exitWithError(err error) {
	panic(&exitCodeError{code: exitCodeFor(err), err: err})
}

func exitWithCode(code int) {
	panic(&exitCodeError{code: code})
}

func newPkgRef(repoName, pkgName string) *api.Package {
	return api.NewPackage().SetRepo(repoName).SetName(pkgName)
}

func mustSplitPkgRef(ref string) (string, string) {
	repoName, pkgName, ok := api.SplitPackageRef(ref)
	if !ok {
		fatalMsg("Error: invalid package reference: %s", ref)
	}
	if !validPkgRefComponent(repoName) || !validPkgRefComponent(pkgName) {
		fatalMsg("Error: invalid package reference: %s", ref)
	}
	return repoName, pkgName
}

func validPkgRefComponent(s string) bool {
	return gitstore.ValidateName(s) == nil
}

func (app *cliApp) newActionCmd(use, short, verb, entityType string, action func(name string) error) *cobra.Command {
	return &cobra.Command{
		Use:   use,
		Short: short,
		Args:  cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			fatalErr(action(args[0]))
			app.printf("%s %s '%s'\n", verb, entityType, args[0])
		},
	}
}
