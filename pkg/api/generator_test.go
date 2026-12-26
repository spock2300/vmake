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

	p := NewPackage().setName("demo")

	genCalls := 0
	var hdrPath, srcPath string
	p.OnBuild(func(ctx *BuildContext) {
		hdrPath = ctx.WriteBuildFile("generated/cfg.h", "#define DEMO_VAL 42\n")
		srcPath = ctx.GenerateFile("generated/gen.c", func() ([]byte, error) {
			genCalls++
			return []byte("int demo_val(void) { return 42; }\n"), nil
		})
	})

	res, err := BindEvalBuild(BindBuildInput{
		WorkDir: srcDir,
		Facts:   testBuildFacts(p, "demo", srcDir, buildDir),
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
	if genCalls != 1 {
		t.Fatalf("RunGenerators ran %d callbacks, want 1", genCalls)
	}
	if written != 2 {
		t.Fatalf("RunGenerators wrote %d files, want 2", written)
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
	if got := ctx.StagingDir(); got != filepath.Join(BindBuildDirToken(), "staging") {
		t.Fatalf("StagingDir without BuildDir = %q", got)
	}
}

func TestWriteBuildFileRejectsOutsideOnBuildAndEscapingPath(t *testing.T) {
	outside := NewBuildContext("strictpkg", nil)
	expectBuildScriptError(t, func() {
		outside.WriteBuildFile("ok.h", "bad")
	}, "WriteBuildFile")

	p := NewPackage().setName("demo")
	p.OnBuild(func(ctx *BuildContext) {
		ctx.WriteBuildFile("../outside.h", "bad")
	})
	dir := t.TempDir()
	_, err := BindEvalBuild(BindBuildInput{
		WorkDir: dir,
		Facts:   testBuildFacts(p, "demo", dir, filepath.Join(dir, "build")),
	})
	if err == nil || !strings.Contains(err.Error(), "escapes build directory") {
		t.Fatalf("expected escaping path error, got %v", err)
	}
}

func TestMultipleOnBuildCallbacksKeepEveryGenerator(t *testing.T) {
	p := NewPackage().setName("pkg")
	p.OnBuild(func(ctx *BuildContext) {
		ctx.WriteBuildFile("first.txt", "one")
	})
	p.OnBuild(func(ctx *BuildContext) {
		ctx.WriteBuildFile("second.txt", "two")
		ctx.AddInstalls("second.txt", "share/second.txt")
	})
	res, err := BindEvalBuild(BindBuildInput{
		WorkDir: t.TempDir(),
		Facts:   testBuildFacts(p, "pkg", t.TempDir(), t.TempDir()),
	})
	if err != nil {
		t.Fatalf("BindEvalBuild: %v", err)
	}
	ctx := res.Ctx

	files := ctx.hostGeneratedFiles()
	if len(files) != 2 {
		t.Fatalf("generators = %v, want both callbacks' files", files)
	}
	if items := BindBuildContextInstallItems(ctx); len(items) != 1 || items[0].Dest != "share/second.txt" {
		t.Fatalf("install items = %+v, want [share/second.txt]", items)
	}
}
