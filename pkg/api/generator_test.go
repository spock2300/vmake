package api

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPackageDeclarativeGeneratorsDeferDuringOnBuild(t *testing.T) {
	srcDir := t.TempDir()
	buildDir := filepath.Join(srcDir, "build", "key1")

	p := NewPackage().SetName("demo")

	genCalls := 0
	var hdrPath, srcPath string
	p.OnBuild(func(ctx *BuildContext) {
		hdrPath = ctx.WriteBuildFile("generated/cfg.h", "#define DEMO_VAL 42\n")
		srcPath = ctx.GenerateFile("generated/gen.c", func() ([]byte, error) {
			genCalls++
			return []byte("int demo_val(void) { return 42; }\n"), nil
		})
		ctx.Generate(func() error {
			genCalls++
			ctx.WriteBuildFile("generated/extra.txt", "extra")
			return nil
		})
	})

	res, err := BindEvalBuild(BindBuildInput{
		Package: p,
		Name:    "demo",
		WorkDir: srcDir,
		Runtime: BindRuntimeConfig{
			Dirs: PkgDirs{SourceDir: srcDir, BuildDir: buildDir},
		},
	})
	if err != nil {
		t.Fatalf("BindEvalBuild: %v", err)
	}
	ctx := res.Ctx

	if genCalls != 0 {
		t.Fatalf("OnBuild executed %d generator callbacks during declaration, want 0", genCalls)
	}
	if _, err := os.Stat(buildDir); !os.IsNotExist(err) {
		t.Fatalf("OnBuild created buildDir during declaration: %v", err)
	}
	if want := filepath.Join(buildDir, "generated", "cfg.h"); hdrPath != want {
		t.Fatalf("hdrPath = %q, want %q", hdrPath, want)
	}
	if want := filepath.Join(buildDir, "generated", "gen.c"); srcPath != want {
		t.Fatalf("srcPath = %q, want %q", srcPath, want)
	}
	if !BindBuildContextHasGenerators(ctx) {
		t.Fatal("HasGenerators() = false, want true")
	}

	written := 0
	if err := BindBuildContextRunGenerators(ctx, srcDir, buildDir, func(string) { written++ }); err != nil {
		t.Fatalf("RunGenerators: %v", err)
	}
	if genCalls != 2 {
		t.Fatalf("RunGenerators ran %d callbacks, want 2", genCalls)
	}
	if written != 3 {
		t.Fatalf("RunGenerators wrote %d files, want 3", written)
	}
	data, err := os.ReadFile(hdrPath)
	if err != nil || string(data) != "#define DEMO_VAL 42\n" {
		t.Fatalf("cfg.h = %q, %v", string(data), err)
	}

	written = 0
	if err := BindBuildContextRunGenerators(ctx, srcDir, buildDir, func(string) { written++ }); err != nil {
		t.Fatalf("second RunGenerators: %v", err)
	}
	if written != 0 {
		t.Fatalf("unchanged RunGenerators rewrote %d files, want 0", written)
	}
}

func TestBuildPathSymbolicWhenBuildDirEmpty(t *testing.T) {
	ctx := NewBuildContext("demo", nil)
	if got := ctx.BuildPath("generated", "foo.h"); got != filepath.Join(BindBuildDirToken(), "generated", "foo.h") {
		t.Fatalf("BuildPath without BuildDir = %q", got)
	}
	if got := ctx.CMakeInstallDir(); got != filepath.Join(BindBuildDirToken(), "staging") {
		t.Fatalf("CMakeInstallDir without BuildDir = %q", got)
	}
}

func TestWriteBuildFileRejectsEscapingPath(t *testing.T) {
	ctx := NewBuildContext("demo", nil)
	defer func() {
		r := recover()
		if r == nil {
			t.Fatal("expected panic for escaping path")
		}
		err, ok := r.(*BuildScriptError)
		if !ok || !strings.Contains(err.Error(), "escapes build directory") {
			t.Fatalf("unexpected panic: %T %v", r, r)
		}
	}()
	ctx.WriteBuildFile("../outside.h", "bad")
}

func TestMultipleOnBuildCallbacksKeepEveryGenerator(t *testing.T) {
	p := NewPackage().SetName("pkg")
	p.OnBuild(func(ctx *BuildContext) {
		ctx.WriteBuildFile("first.txt", "one")
	})
	p.OnBuild(func(ctx *BuildContext) {
		ctx.WriteBuildFile("second.txt", "two")
		ctx.SetProvidedLinkerScript("pkg.ld")
	})
	res, err := BindEvalBuild(BindBuildInput{
		Package: p,
		Name:    "pkg",
		WorkDir: t.TempDir(),
		Runtime: BindRuntimeConfig{Dirs: PkgDirs{BuildDir: t.TempDir()}},
	})
	if err != nil {
		t.Fatalf("BindEvalBuild: %v", err)
	}
	ctx := res.Ctx

	files := ctx.hostGeneratedFiles()
	if len(files) != 2 {
		t.Fatalf("generators = %v, want both callbacks' files", files)
	}
	if got := BindBuildContextProvidedLinkerScript(ctx); got != "pkg.ld" {
		t.Fatalf("provided linker script = %q, want pkg.ld", got)
	}
}
