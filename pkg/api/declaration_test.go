package api

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/toolchain"
)

func TestBuildContextOmitsExecutionAndActionContextRejectsReadOnlyModes(t *testing.T) {
	bctxType := reflect.TypeFor[*BuildContext]()
	for _, removed := range []string{
		"Run", "RunIn", "RunEnv", "Cmd", "Make", "Exec", "Configure",
		"EnsureConfig", "CMakeConfigure", "CMakeBuild", "CMakeInstall",
		"Generate", "BuildDir", "InstallDir", "Toolchain", "ActiveProfile",
	} {
		if _, exists := bctxType.MethodByName(removed); exists {
			t.Errorf("*BuildContext unexpectedly exposes %s", removed)
		}
	}

	dir := t.TempDir()
	tool, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, "ran")
	t.Setenv("VMAKE_TEST_COMMAND_MARKER", marker)
	args := []string{"-test.run=^TestDeclarationCommandMarker$"}
	if runtime.GOOS != "windows" {
		for _, name := range []string{"make", "cmake"} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n: > \"$VMAKE_TEST_COMMAND_MARKER\"\n"), 0755); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	for op, call := range map[string]func(*ActionContext){
		"Run":            func(a *ActionContext) { a.Run(tool, args...) },
		"TryRun":         func(a *ActionContext) { _ = a.Cmd(tool, args...).TryRun() },
		"Output":         func(a *ActionContext) { _ = a.Cmd(tool, args...).Output() },
		"TryOutput":      func(a *ActionContext) { _, _ = a.Cmd(tool, args...).TryOutput() },
		"Make":           func(a *ActionContext) { a.Make() },
		"EnsureConfig":   func(a *ActionContext) { a.EnsureConfig(dir) },
		"CMakeConfigure": func(a *ActionContext) { a.CMakeConfigure() },
		"CMakeBuild":     func(a *ActionContext) { a.CMakeBuild() },
		"CMakeInstall":   func(a *ActionContext) { a.CMakeInstall() },
	} {
		t.Run(op, func(t *testing.T) {
			for _, mode := range []string{"draft", "readonly", "declaring"} {
				for _, tc := range []*toolchain.Toolchain{nil, {Name: "host"}} {
					for _, ctx := range []context.Context{nil, t.Context()} {
						pkg := NewPackage().setName("//app")
						facts := testBuildFacts(pkg, "//app", dir, dir)
						facts.Toolchain, facts.Context = tc, ctx
						facts.ReadOnlyScripts = mode == "readonly"
						facts.EnsureConfig = func(string, func(string, map[string]string, ...string) error) (bool, error) {
							return true, os.WriteFile(marker, nil, 0600)
						}
						res, evalErr := BindEvalBuild(BindBuildInput{Facts: facts, DraftCheck: mode == "draft"})
						if evalErr != nil {
							t.Fatalf("BindEvalBuild: %v", evalErr)
						}
						act := BindNewActionContext(res.Ctx, dir, dir)
						if mode == "declaring" {
							act.env.declaringBuild = true
						}
						var runErr error
						func() {
							defer recoverScriptError("//app", &runErr)
							call(act)
						}()
						var script *BuildScriptError
						if !errors.As(runErr, &script) || script.Package != "//app" || script.Op != op || !strings.Contains(runErr.Error(), "SetBuildFunc") || !strings.Contains(runErr.Error(), "read-only") {
							t.Fatalf("mode=%s tc=%t ctx=%t: %v", mode, tc != nil, ctx != nil, runErr)
						}
						if _, statErr := os.Stat(marker); !os.IsNotExist(statErr) {
							t.Fatal("command executed")
						}
					}
				}
			}
		})
	}
}

func TestTargetBuildFuncExecutesViaActionContext(t *testing.T) {
	dir := t.TempDir()
	tool, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, "ran")
	t.Setenv("VMAKE_TEST_COMMAND_MARKER", marker)
	p := NewPackage().setName("//app").OnBuild(func(c *BuildContext) {
		c.GenerateFile("generated.txt", func() ([]byte, error) {
			return []byte("generated"), nil
		})
		c.Target("custom").SetKind(TargetVoid).SetBuildFunc(func(act *ActionContext) error {
			act.Run(tool, "-test.run=^TestDeclarationCommandMarker$")
			return nil
		})
	})
	result, err := BindEvalBuild(BindBuildInput{Facts: testBuildFacts(p, "//app", dir, dir)})
	if err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("eager execution during OnBuild: %v %v", entries, err)
	}
	if err := BindBuildContextRunGenerators(result.Ctx, dir, dir, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "generated.txt")); err != nil {
		t.Fatal(err)
	}
	act := BindNewActionContext(result.Ctx, dir, dir)
	if err := BindRunTargetCallback(p, dir, act, BindTargetBuildFunc(result.Targets["custom"])); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatal(err)
	}
}

func TestDeclarationCommandMarker(t *testing.T) {
	if marker := os.Getenv("VMAKE_TEST_COMMAND_MARKER"); marker != "" {
		if err := os.WriteFile(marker, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
}
