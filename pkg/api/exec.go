package api

import (
	"os"

	"github.com/spock2300/vmake/internal/scriptcall"
	"github.com/spock2300/vmake/internal/scriptwatch"
)

func execInDir(pkgName, dir string, scope func(string, func()), fn func()) {
	if dir == "" {
		fn()
		return
	}
	if scope != nil {
		scope(dir, fn)
		return
	}
	previous, err := os.Getwd()
	if err != nil {
		fatalScript(pkgName, "working directory", "%v", err)
	}
	if err := os.Chdir(dir); err != nil {
		fatalScript(pkgName, "working directory", "%v", err)
	}
	defer func() {
		actual, err := os.Getwd()
		if restoreErr := os.Chdir(previous); restoreErr != nil {
			fatalScript(pkgName, "restore working directory", "%v", restoreErr)
		}
		if err != nil || actual != dir {
			want, statErr := os.Stat(dir)
			got, actualErr := os.Stat(actual)
			if err != nil || statErr != nil || actualErr != nil || !os.SameFile(want, got) {
				fatalScript(pkgName, "working directory", "script changed working directory from %q to %q", dir, actual)
			}
		}
	}()
	fn()
}

func runScriptInDir(pkgName, dir string, scope func(string, func()), fn func()) {
	execInDir(pkgName, dir, scope, func() { scriptwatch.Run(fn) })
}

func BindRunTargetCallback(pkg *Package, dir string, act *ActionContext, fn ActionFunc) (err error) {
	var scope func(string, func())
	var pkgName string
	if pkg != nil {
		scope = pkg.scriptScope
		pkgName = pkg.fullName()
	} else if act != nil {
		pkgName = act.PackageName()
	}
	if runErr := scriptcall.Run(func() {
		runScriptInDir(pkgName, dir, scope, func() { err = fn(act) })
	}); runErr != nil {
		err = normalizeScriptPanic(pkgName, runErr)
	}
	return err
}
