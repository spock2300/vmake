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
		"action-run":    func() { var a ActionContext; a.Run("sh", "-c", "echo ZERO > side-effect") },
		"action-cmd":    func() { var a ActionContext; _ = a.Cmd("sh", "-c", "echo ZERO > side-effect") },
		"action-make":   func() { var a ActionContext; a.Make() },
		"action-ensure": func() { var a ActionContext; _ = a.EnsureConfig(dir) },
		"action-cmake":  func() { var a ActionContext; a.CMakeConfigure(); a.CMakeBuild(); a.CMakeInstall() },
		"cmd-run":       func() { var c Cmd; c.Run() },
		"cmd-try-run":   func() { var c Cmd; _ = c.TryRun() },
		"cmd-output":    func() { var c Cmd; _ = c.Output() },
		"cmd-try-out":   func() { var c Cmd; _, _ = c.TryOutput() },
		"cmd-dir":       func() { var c *Cmd; _ = c.Dir(dir) },
		"cmd-env":       func() { var c *Cmd; _ = c.Env(map[string]string{"A": "1"}) },
		"build-write":   func() { var c BuildContext; _ = c.WriteBuildFile("side-effect", "changed") },
		"build-genfile": func() {
			var c BuildContext
			_ = c.GenerateFile("side-effect", func() ([]byte, error) { return []byte("changed"), nil })
		},
		"clean-run":  func() { var c CleanContext; c.Run("sh", "-c", "echo ZERO > side-effect") },
		"clean-cmd":  func() { var c CleanContext; _ = c.Cmd("sh", "-c", "echo ZERO > side-effect") },
		"clean-make": func() { var c CleanContext; c.Make() },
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

func TestReadOnlyScriptsRejectHostOperationsOnActionContextAndGenerators(t *testing.T) {
	dir := t.TempDir()
	buildDir := filepath.Join(dir, "build")
	p := NewPackage().setName("demo")
	p.OnBuild(func(ctx *BuildContext) {
		_ = ctx.WriteBuildFile("declared.txt", "ok")
		_ = ctx.GenerateFile("gen.txt", func() ([]byte, error) { return []byte("ok"), nil })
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
	assertReadOnlyError(t, BindBuildContextRunGenerators(res.Ctx, dir, buildDir, nil))

	act := BindNewActionContext(res.Ctx, dir, buildDir)
	for name, call := range map[string]func(){
		"run":       func() { act.Run("sh", "-c", "echo PWNED > side-effect") },
		"cmd-run":   func() { act.Cmd("sh", "-c", "echo PWNED > side-effect").Run() },
		"cmd-try":   func() { _ = act.Cmd("sh", "-c", "echo PWNED > side-effect").TryRun() },
		"cmd-out":   func() { _ = act.Cmd("sh", "-c", "echo PWNED > side-effect").Output() },
		"cmd-try-o": func() { _, _ = act.Cmd("sh", "-c", "echo PWNED > side-effect").TryOutput() },
		"make":      func() { act.Make() },
		"ensure":    func() { _ = act.EnsureConfig(dir) },
		"cmake": func() {
			act.CMakeConfigure()
			act.CMakeBuild()
			act.CMakeInstall()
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
			if _, statErr := os.Stat(filepath.Join(buildDir, "declared.txt")); !os.IsNotExist(statErr) {
				t.Fatalf("read-only context wrote build file: %v", statErr)
			}
		})
	}
}

func TestReadOnlyPackageMarkerPropagatesWithoutFactsFlag(t *testing.T) {
	dir := t.TempDir()
	buildDir := filepath.Join(dir, "build")
	p := NewPackage().setName("demo")
	BindScriptReadOnly(p, true)
	p.OnBuild(func(ctx *BuildContext) {
		_ = ctx.WriteBuildFile("declared.txt", "ok")
		ctx.Target("app").SetKind(TargetVoid)
	})
	res, err := BindEvalBuild(BindBuildInput{WorkDir: dir, Facts: testBuildFacts(p, "demo", dir, buildDir)})
	if err != nil {
		t.Fatalf("BindEvalBuild: %v", err)
	}
	assertReadOnlyError(t, BindBuildContextRunGenerators(res.Ctx, dir, buildDir, nil))

	for label, act := range map[string]*ActionContext{
		"from-build-ctx": BindNewActionContext(res.Ctx, dir, buildDir),
		"from-package":   BindNewActionContextForTarget(BindActionInput{Package: p, Name: "demo", SourceDir: dir, BuildDir: buildDir}),
	} {
		t.Run(label, func(t *testing.T) {
			var panicked any
			func() {
				defer func() { panicked = recover() }()
				act.Run("sh", "-c", "true")
			}()
			err, ok := panicked.(error)
			if !ok {
				t.Fatalf("panic = %v, want BuildScriptError", panicked)
			}
			assertReadOnlyError(t, err)
		})
	}
}

func TestGeneratorsRequireOnBuildAndRunViaHostRunner(t *testing.T) {
	dir := t.TempDir()
	buildDir := filepath.Join(dir, "build")
	standalone := NewBuildContext("strictpkg", nil)
	standalone.env.dirs = PkgDirs{SourceDir: dir, BuildDir: buildDir}
	expectBuildScriptError(t, func() {
		standalone.WriteBuildFile("ready.txt", "ok")
	}, "WriteBuildFile")
	expectBuildScriptError(t, func() {
		standalone.GenerateFile("ready.txt", func() ([]byte, error) { return []byte("ok"), nil })
	}, "GenerateFile")

	p := NewPackage().setName("demo")
	var path string
	p.OnBuild(func(ctx *BuildContext) {
		path = ctx.WriteBuildFile("ready.txt", "ok")
	})
	res, err := BindEvalBuild(BindBuildInput{WorkDir: dir, Facts: testBuildFacts(p, "demo", dir, buildDir)})
	if err != nil {
		t.Fatalf("BindEvalBuild: %v", err)
	}
	if err := BindBuildContextRunGenerators(res.Ctx, dir, buildDir, nil); err != nil {
		t.Fatalf("BindBuildContextRunGenerators: %v", err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "ok" {
		t.Fatalf("generated WriteBuildFile = %q, %v", data, err)
	}
}
