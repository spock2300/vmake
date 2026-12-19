package api

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func assertReadOnlyError(t *testing.T, err error) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), "read-only inspection") {
		t.Fatalf("error = %v, want read-only inspection rejection", err)
	}
}

func TestReadOnlyScriptsRejectZeroValueContextHostOperations(t *testing.T) {
	dir := t.TempDir()
	side := filepath.Join(dir, "side-effect")
	for name, call := range map[string]func(){
		"build-run":       func() { var c BuildContext; c.Run("sh", "-c", "echo ZERO > side-effect") },
		"build-run-in":    func() { var c BuildContext; c.RunIn(dir, "sh", "-c", "echo ZERO > side-effect") },
		"build-run-env":   func() { var c BuildContext; _ = c.RunEnv(nil, "sh", "-c", "echo ZERO > side-effect") },
		"build-exec":      func() { var c BuildContext; c.Exec("sh", "-c", "echo ZERO > side-effect") },
		"build-make":      func() { var c BuildContext; _ = c.Make() },
		"build-configure": func() { var c BuildContext; _ = c.Configure() },
		"build-ensure":    func() { var c BuildContext; _ = c.EnsureConfig(dir) },
		"build-cmake":     func() { var c BuildContext; c.CMakeConfigure(); c.CMakeBuild(); c.CMakeInstall() },
		"build-write":     func() { var c BuildContext; _ = c.WriteBuildFile("side-effect", "changed") },
		"build-genfile": func() {
			var c BuildContext
			_ = c.GenerateFile("side-effect", func() ([]byte, error) { return []byte("changed"), nil })
		},
		"build-generate": func() {
			var c BuildContext
			c.Generate(func() error { return os.WriteFile(side, []byte("changed"), 0644) })
		},
		"clean-run":     func() { var c CleanContext; c.Run("sh", "-c", "echo ZERO > side-effect") },
		"clean-run-in":  func() { var c CleanContext; c.RunIn(dir, "sh", "-c", "echo ZERO > side-effect") },
		"clean-run-env": func() { var c CleanContext; _ = c.RunEnv(nil, "sh", "-c", "echo ZERO > side-effect") },
		"clean-make":    func() { var c CleanContext; _ = c.Make() },
	} {
		t.Run(name, func(t *testing.T) {
			var panicked any
			func() {
				defer func() { panicked = recover() }()
				call()
			}()
			err, ok := panicked.(error)
			if !ok {
				t.Fatalf("panic = %v, want BuildScriptError", panicked)
			}
			assertReadOnlyError(t, err)
			if _, statErr := os.Stat(side); !os.IsNotExist(statErr) {
				t.Fatalf("zero context performed host side effect: %v", statErr)
			}
		})
	}
}

func TestReadOnlyScriptsRejectImmediateHostOperationsAfterOnBuild(t *testing.T) {
	dir := t.TempDir()
	buildDir := filepath.Join(dir, "build")
	p := NewPackage().SetName("demo")
	p.OnBuild(func(ctx *BuildContext) {
		_ = ctx.WriteBuildFile("declared.txt", "ok")
		ctx.Generate(func() error { return nil })
	})
	facts := testBuildFacts(p, "demo", dir, buildDir)
	facts.ReadOnlyScripts = true
	res, err := BindEvalBuild(BindBuildInput{WorkDir: dir, Facts: facts})
	if err != nil {
		t.Fatalf("BindEvalBuild: %v", err)
	}
	if _, err := os.Stat(buildDir); !os.IsNotExist(err) {
		t.Fatalf("read-only declaration wrote buildDir: %v", err)
	}
	for name, call := range map[string]func(){
		"run":       func() { res.Ctx.Run("sh", "-c", "echo PWNED > side-effect") },
		"run-in":    func() { res.Ctx.RunIn(dir, "sh", "-c", "echo PWNED > side-effect") },
		"run-env":   func() { _ = res.Ctx.RunEnv(nil, "sh", "-c", "echo PWNED > side-effect") },
		"exec":      func() { res.Ctx.Exec("sh", "-c", "echo PWNED > side-effect") },
		"make":      func() { _ = res.Ctx.Make() },
		"configure": func() { _ = res.Ctx.Configure() },
		"ensure":    func() { _ = res.Ctx.EnsureConfig(dir) },
		"cmake": func() {
			res.Ctx.CMakeConfigure()
			res.Ctx.CMakeBuild()
			res.Ctx.CMakeInstall()
		},
		"write":   func() { _ = res.Ctx.WriteBuildFile("ready.txt", "ok") },
		"genfile": func() { _ = res.Ctx.GenerateFile("ready.txt", func() ([]byte, error) { return []byte("ok"), nil }) },
		"generate": func() {
			res.Ctx.Generate(func() error { return os.WriteFile(filepath.Join(dir, "side-effect"), []byte("PWNED"), 0644) })
		},
	} {
		t.Run(name, func(t *testing.T) {
			var panicked any
			func() {
				defer func() { panicked = recover() }()
				call()
			}()
			err, ok := panicked.(error)
			if !ok {
				t.Fatalf("panic = %v, want BuildScriptError", panicked)
			}
			assertReadOnlyError(t, err)
			if _, statErr := os.Stat(filepath.Join(dir, "side-effect")); !os.IsNotExist(statErr) {
				t.Fatalf("read-only context performed host side effect: %v", statErr)
			}
			if _, statErr := os.Stat(filepath.Join(buildDir, "ready.txt")); !os.IsNotExist(statErr) {
				t.Fatalf("read-only context wrote build file: %v", statErr)
			}
		})
	}
}

func TestReadOnlyPackageMarkerPropagatesWithoutFactsFlag(t *testing.T) {
	dir := t.TempDir()
	buildDir := filepath.Join(dir, "build")
	p := NewPackage().SetName("demo")
	BindScriptReadOnly(p, true)
	p.OnBuild(func(ctx *BuildContext) {
		_ = ctx.WriteBuildFile("declared.txt", "ok")
		ctx.Target("app").SetKind(TargetVoid)
	})
	res, err := BindEvalBuild(BindBuildInput{WorkDir: dir, Facts: testBuildFacts(p, "demo", dir, buildDir)})
	if err != nil {
		t.Fatalf("BindEvalBuild: %v", err)
	}
	var panicked any
	func() {
		defer func() { panicked = recover() }()
		_ = res.Ctx.WriteBuildFile("ready.txt", "ok")
	}()
	err, ok := panicked.(error)
	if !ok {
		t.Fatalf("panic = %v, want BuildScriptError", panicked)
	}
	assertReadOnlyError(t, err)
}

func TestNormalBuildContextStillExecutesImmediateGenerators(t *testing.T) {
	dir := t.TempDir()
	buildDir := filepath.Join(dir, "build")
	ctx := NewBuildContext("demo", nil)
	ctx.env.dirs = PkgDirs{SourceDir: dir, BuildDir: buildDir}
	path := ctx.WriteBuildFile("ready.txt", "ok")
	if data, err := os.ReadFile(path); err != nil || string(data) != "ok" {
		t.Fatalf("normal build WriteBuildFile = %q, %v", data, err)
	}
	ctx.Generate(func() error { return os.WriteFile(filepath.Join(dir, "gen-ran"), []byte("ok"), 0644) })
	if _, err := os.Stat(filepath.Join(dir, "gen-ran")); err != nil {
		t.Fatalf("normal build generator did not run: %v", err)
	}
}
