package build

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/toolchain"
)

func TestVoidCallbackRunsEachSessionWithoutInvalidatingUnchangedNativeInputs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell compiler counter")
	}
	dir := t.TempDir()
	writeAssemblyFixture(t, dir, "main.c", "#include <stdio.h>\n#include <generated.h>\nint main(void) { printf(\"%d\\n\", GENERATED_VALUE); return 0; }\n")
	value, callbacks := 1, 0
	header := filepath.Join(dir, "include", "generated.h")
	generate := makeTargetWithDeps("generate").SetKind(api.TargetVoid).AddPublicIncludes("include").SetBuildFunc(func(*api.ActionContext) error {
		callbacks++
		content := fmt.Sprintf("#define GENERATED_VALUE %d\n", value)
		previous, err := os.ReadFile(header)
		if err == nil && string(previous) == content {
			return nil
		}
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		before, _ := os.Stat(header)
		if err := os.MkdirAll(filepath.Dir(header), 0755); err != nil {
			return err
		}
		if err := os.WriteFile(header, []byte(content), 0644); err != nil {
			return err
		}
		if before != nil {
			return os.Chtimes(header, before.ModTime(), before.ModTime())
		}
		return nil
	})
	app := makeTargetWithDeps("app", "generate").SetKind(api.TargetBinary).AddFiles("main.c")
	native := nativeTestScheduler(t, dir, generate, app)
	countFile := filepath.Join(dir, "tool-calls")
	quote := func(value string) string { return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'" }
	wrapper := filepath.Join(dir, "compiler.sh")
	command := "#!/bin/sh\nif [ \"$1\" != --version ]; then\n action=link\n for arg in \"$@\"; do if [ \"$arg\" = -c ]; then action=compile; fi; done\n printf '%s\\n' \"$action\" >> " + quote(countFile) + "\nfi\nexec " + quote(native.defaultProfile.resolvedTools.CC) + " \"$@\"\n"
	if err := os.WriteFile(wrapper, []byte(command), 0755); err != nil {
		t.Fatal(err)
	}
	tc := *native.defaultProfile.toolchain
	tc.Tools.CC = wrapper
	dirs := map[string]*api.PkgDirs{"p": {RecipeDir: dir, BuildDir: filepath.Join(dir, "build")}}
	build := func(wantCallbacks, wantActions int, wantValue string) {
		t.Helper()
		env := testBuildEnv(dirs, testBuildPackages(dirs), nil, NewSession(nil), dir)
		job := testBuildJob(native.graph, &tc, env, api.ResolveBuildAxes(nil), api.Platform{OS: runtime.GOOS}, false)
		scheduler, err := job.Run()
		if err != nil {
			t.Fatal(err)
		}
		if callbacks != wantCallbacks {
			t.Fatalf("callback count = %d, want %d", callbacks, wantCallbacks)
		}
		calls, err := os.ReadFile(countFile)
		if err != nil {
			t.Fatal(err)
		}
		compiles, links := strings.Count(string(calls), "compile\n"), strings.Count(string(calls), "link\n")
		if compiles != wantActions || links != wantActions {
			t.Fatalf("after callback %d: compiles=%d links=%d, want %d each", callbacks, compiles, links, wantActions)
		}
		if got := readNativeValue(t, scheduler, "app"); got != wantValue {
			t.Fatalf("native output = %s, want %s", got, wantValue)
		}
	}
	build(1, 1, "1")
	build(2, 1, "1")
	value = 2
	build(3, 2, "2")
	build(4, 2, "2")
}

func TestIncrementalVoidWithActionInputsOnlyAndOutputVerification(t *testing.T) {
	dir := t.TempDir()
	buildDir := filepath.Join(dir, "build")
	outPath := filepath.Join(buildDir, "gen", "stamp.txt")
	runs := 0
	emitOutput := true

	runBuild := func(tag string) error {
		gen := makeTargetWithDeps("stamp").
			SetKind(api.TargetVoid).
			AddActionInput("tag", tag).
			AddOutputs(outPath).
			SetBuildFunc(func(*api.ActionContext) error {
				runs++
				if !emitOutput {
					return nil
				}
				return os.WriteFile(outPath, []byte(tag), 0644)
			})
		graph, err := NewBuildGraph(map[string]map[string]*api.Target{
			"p": {"stamp": gen},
		}, map[string]PkgBuildMeta{"p": {Container: "//"}})
		if err != nil {
			t.Fatal(err)
		}
		dirs := map[string]*api.PkgDirs{"p": {RecipeDir: dir, BuildDir: buildDir}}
		env := testBuildEnv(dirs, testBuildPackages(dirs), nil, NewSession(nil), dir)
		pkgSpec := env.Packages["p"]
		pkgSpec.CompilerIndependent = true
		env.Packages["p"] = pkgSpec
		hostTC := toolchain.Toolchain{Name: "host"}
		job := testBuildJob(graph, &hostTC, env, api.ResolveBuildAxes(nil), api.Platform{OS: runtime.GOOS}, false)
		_, err = job.Run()
		return err
	}

	if err := runBuild("v1"); err != nil {
		t.Fatalf("first build: %v", err)
	}
	if runs != 1 {
		t.Fatalf("runs = %d, want 1", runs)
	}
	if data, err := os.ReadFile(outPath); err != nil || string(data) != "v1" {
		t.Fatalf("output = %q, %v", data, err)
	}

	if err := runBuild("v1"); err != nil {
		t.Fatalf("cached build: %v", err)
	}
	if runs != 1 {
		t.Fatalf("cached build reran: runs = %d, want 1", runs)
	}

	if err := runBuild("v2"); err != nil {
		t.Fatalf("changed action input build: %v", err)
	}
	if runs != 2 {
		t.Fatalf("changed action input runs = %d, want 2", runs)
	}
	if data, err := os.ReadFile(outPath); err != nil || string(data) != "v2" {
		t.Fatalf("updated output = %q, %v", data, err)
	}

	if err := os.Remove(outPath); err != nil {
		t.Fatal(err)
	}
	emitOutput = false
	if err := runBuild("v3"); err == nil || !strings.Contains(err.Error(), "declared void output") {
		t.Fatalf("missing output error = %v, want declared void output", err)
	}

	missingOutputsTarget := api.BindNewTestTarget("bad").
		SetKind(api.TargetVoid).
		AddActionInput("tag", "v1").
		SetBuildFunc(func(_ *api.ActionContext) error { return nil })
	badGraph, err := NewBuildGraph(map[string]map[string]*api.Target{
		"p": {"bad": missingOutputsTarget},
	}, map[string]PkgBuildMeta{"p": {Container: "//"}})
	if err != nil {
		t.Fatal(err)
	}
	dirs := map[string]*api.PkgDirs{"p": {RecipeDir: dir, BuildDir: buildDir}}
	env := testBuildEnv(dirs, testBuildPackages(dirs), nil, NewSession(nil), dir)
	pkgSpec := env.Packages["p"]
	pkgSpec.CompilerIndependent = true
	env.Packages["p"] = pkgSpec
	hostTC := toolchain.Toolchain{Name: "host"}
	badJob := testBuildJob(badGraph, &hostTC, env, api.ResolveBuildAxes(nil), api.Platform{OS: runtime.GOOS}, false)
	if _, err := badJob.Run(); err == nil || !strings.Contains(err.Error(), "TargetVoid incremental tracking requires both AddInputs and AddOutputs") {
		t.Fatalf("AddActionInput without AddOutputs err = %v, want incremental tracking error", err)
	}
}
