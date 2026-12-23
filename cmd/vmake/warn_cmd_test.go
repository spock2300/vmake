package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildContextWarnSilentInInspectEmittedInBuild(t *testing.T) {
	dir := canonicalTempDir(t)
	project := filepath.Join(dir, "proj")

	writeExtensionFile(t, filepath.Join(project, "main.c"), "int main(void) { return 0; }\n")
	writeExtensionFile(t, filepath.Join(project, "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Warn("[DEV KEY] WARNING: using insecure key for %s", "app")
		ctx.Target("app").
			SetKind(api.TargetBinary).
			AddFiles("main.c")
	})
}
`)

	vmakeDir := canonicalTempDir(t)

	stdout, stderr, code := runInspectCommandWithState(t, project, vmakeDir, "inspect")
	if code != 0 {
		t.Fatalf("inspect failed (code=%d)\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	if strings.Contains(stdout, "[DEV KEY] WARNING:") || strings.Contains(stderr, "[DEV KEY] WARNING:") {
		t.Fatalf("ctx.Warn must not emit during inspect\nstdout:\n%s\nstderr:\n%s", stdout, stderr)
	}

	stdout, stderr, code = runInspectCommandWithState(t, project, vmakeDir, "deps", "graph", "--targets")
	if code != 0 {
		t.Fatalf("deps graph --targets failed (code=%d)\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	if strings.Contains(stdout, "[DEV KEY] WARNING:") || strings.Contains(stderr, "[DEV KEY] WARNING:") {
		t.Fatalf("ctx.Warn must not emit during deps graph --targets\nstdout:\n%s\nstderr:\n%s", stdout, stderr)
	}

	stdout, stderr, code = runInspectCommandWithState(t, project, vmakeDir, "build")
	if code != 0 {
		t.Fatalf("build failed (code=%d)\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	want := "[DEV KEY] WARNING: using insecure key for app"
	if !strings.Contains(stderr, want) {
		t.Fatalf("expected build stderr to contain %q\nstdout:\n%s\nstderr:\n%s", want, stdout, stderr)
	}

	stdout, stderr, code = runInspectCommandWithState(t, project, vmakeDir, "deps", "check")
	if code != 0 {
		t.Fatalf("deps check failed (code=%d)\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	if strings.Contains(stdout, "[DEV KEY] WARNING:") || strings.Contains(stderr, "[DEV KEY] WARNING:") {
		t.Fatalf("ctx.Warn must not emit during deps check\nstdout:\n%s\nstderr:\n%s", stdout, stderr)
	}

	stdout, stderr, code = runInspectCommandWithState(t, project, vmakeDir, "config", "check")
	if code != 0 {
		t.Fatalf("config check failed (code=%d)\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	if strings.Contains(stdout, "[DEV KEY] WARNING:") || strings.Contains(stderr, "[DEV KEY] WARNING:") {
		t.Fatalf("ctx.Warn must not emit during config check\nstdout:\n%s\nstderr:\n%s", stdout, stderr)
	}
}

func TestBuildContextWarnMultiUnitBuild(t *testing.T) {
	dir := canonicalTempDir(t)
	project := filepath.Join(dir, "proj")

	writeExtensionFile(t, filepath.Join(project, "vmake.json"), `{
  "roots": ["//boot", "//app"]
}
`)
	writeExtensionFile(t, filepath.Join(project, "configs", "default.json"), `{
  "units": {
    "boot": { "roots": ["//boot"] },
    "app":  { "roots": ["//app"] }
  }
}
`)
	writeExtensionFile(t, filepath.Join(project, "boot", "main.c"), "int main(void) { return 0; }\n")
	writeExtensionFile(t, filepath.Join(project, "boot", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Warn("boot unit warning")
		ctx.Target("boot").SetKind(api.TargetBinary).AddFiles("main.c")
	})
}
`)
	writeExtensionFile(t, filepath.Join(project, "app", "main.c"), "int main(void) { return 0; }\n")
	writeExtensionFile(t, filepath.Join(project, "app", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Warn("app unit warning: %d%% ready", 100)
		ctx.Target("app").SetKind(api.TargetBinary).AddFiles("main.c")
	})
}
`)

	vmakeDir := canonicalTempDir(t)

	stdout, stderr, code := runInspectCommandWithState(t, project, vmakeDir, "config", "check")
	if code != 0 {
		t.Fatalf("config check failed (code=%d)\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	if strings.Contains(stderr, "boot unit warning") || strings.Contains(stderr, "app unit warning") {
		t.Fatalf("ctx.Warn must not emit during multi-unit config check\nstderr:\n%s", stderr)
	}

	stdout, stderr, code = runInspectCommandWithState(t, project, vmakeDir, "build")
	if code != 0 {
		t.Fatalf("multi-unit build failed (code=%d)\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	if !strings.Contains(stderr, "boot unit warning") {
		t.Fatalf("expected multi-unit build stderr to contain boot warning\nstderr:\n%s", stderr)
	}
	if !strings.Contains(stderr, "app unit warning: 100% ready") {
		t.Fatalf("expected multi-unit build stderr to contain app warning\nstderr:\n%s", stderr)
	}
}
