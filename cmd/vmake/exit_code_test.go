package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestSingleUnitFilterKeepsExistingExitOne(t *testing.T) {
	proj := writeRootedGraphProject(t, t.TempDir())
	for _, args := range [][]string{{"build"}, {"rebuild"}, {"test"}, {"clean"}, {"query"}, {"query", "targets"}} {
		_, stderr, code := runInspectCommand(t, proj, append(args, "--unit", "x")...)
		if code != 1 || !strings.Contains(stderr, "--unit is only valid for multi-unit") {
			t.Errorf("%v: exit %d, stderr %q", args, code, stderr)
		}
	}
}

func TestInspectionUsageFailuresExitWithTwo(t *testing.T) {
	proj := writeRootedGraphProject(t, t.TempDir())
	unit := []string{"--unit", "nope"}
	option := []string{"-s", "//app:bogus=1"}
	cases := [][]string{
		append([]string{"inspect"}, unit...),
		append([]string{"check-symbols"}, unit...),
		append([]string{"query", "config"}, unit...),
		append([]string{"deps", "graph"}, unit...),
		append([]string{"deps", "why", "//leaf"}, unit...),
		append([]string{"deps", "check"}, option...),
	}
	for _, args := range cases {
		_, _, code := runInspectCommand(t, proj, args...)
		if code != 2 {
			t.Errorf("%v exit = %d, want 2", args, code)
		}
	}
}

func TestResolutionFailuresKeepExitCodeOne(t *testing.T) {
	proj := filepath.Join(t.TempDir(), "ws")
	writeExtensionFile(t, filepath.Join(proj, "vmake.json"), `{"roots":["//app"]}`)
	writeExtensionFile(t, filepath.Join(proj, "app", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnRequire(func(ctx *api.RequireContext) {
		ctx.AddRequires("//missing")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetVoid)
	})
}
`)
	cases := [][]string{
		{"inspect"},
		{"check-symbols"},
		{"deps", "graph"},
		{"deps", "why", "//app:app"},
		{"deps", "check"},
	}
	for _, args := range cases {
		_, _, code := runInspectCommand(t, proj, args...)
		if code != 1 {
			t.Errorf("%v exit = %d, want 1", args, code)
		}
	}
}

// A package that declares an invalid option default fails during declaration,
// not during flag parsing: the inspection commands report it as a real
// inspection failure (1), except `query config`, which already reported
// configuration errors with 2 before this card.
func TestDeclarationFailuresKeepTheirCodes(t *testing.T) {
	proj := filepath.Join(t.TempDir(), "ws")
	writeExtensionFile(t, filepath.Join(proj, "vmake.json"), `{"roots":["//app"]}`)
	writeExtensionFile(t, filepath.Join(proj, "app", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("gate").SetType(api.OptionBool).SetDefault("maybe")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetVoid)
	})
}
`)
	cases := []struct {
		args []string
		want int
	}{
		{[]string{"inspect"}, 1},
		{[]string{"check-symbols"}, 1},
		{[]string{"query", "config"}, 2},
		{[]string{"deps", "graph"}, 1},
		{[]string{"deps", "why", "//app:app"}, 1},
		{[]string{"deps", "check"}, 1},
	}
	for _, tt := range cases {
		_, _, code := runInspectCommand(t, proj, tt.args...)
		if code != tt.want {
			t.Errorf("%v exit = %d, want %d", tt.args, code, tt.want)
		}
	}
}

func TestExitCodeTableAcrossCommandsAndFailures(t *testing.T) {
	usageProj := writeRootedGraphProject(t, t.TempDir())

	resolveProj := filepath.Join(t.TempDir(), "ws")
	writeExtensionFile(t, filepath.Join(resolveProj, "vmake.json"), `{"roots":["//app"]}`)
	writeExtensionFile(t, filepath.Join(resolveProj, "app", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnRequire(func(ctx *api.RequireContext) { ctx.AddRequires("//missing") })
	p.OnBuild(func(ctx *api.BuildContext) { ctx.Target("app").SetKind(api.TargetVoid) })
}
`)

	declProj := filepath.Join(t.TempDir(), "ws")
	writeExtensionFile(t, filepath.Join(declProj, "vmake.json"), `{"roots":["//app"]}`)
	writeExtensionFile(t, filepath.Join(declProj, "app", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("gate").SetType(api.OptionBool).SetDefault("maybe")
	})
	p.OnBuild(func(ctx *api.BuildContext) { ctx.Target("app").SetKind(api.TargetVoid) })
}
`)

	type tc struct {
		name       string
		project    string
		args       []string
		wantCode   int
		wantStderr bool
		wantPrefix bool
	}
	cases := []tc{
		{"inspect/usage", usageProj, []string{"inspect", "--unit", "nope"}, 2, true, true},
		{"inspect/option", usageProj, []string{"inspect", "-s", "//app:bogus=1"}, 1, true, true},
		{"inspect/resolve", resolveProj, []string{"inspect"}, 1, true, true},
		{"inspect/declaration", declProj, []string{"inspect"}, 1, true, true},

		{"query/usage", usageProj, []string{"query", "config", "//app", "--unit", "nope"}, 2, true, false},
		{"query/option", usageProj, []string{"query", "config", "//app", "-s", "//app:bogus=1"}, 2, true, false},
		{"query/resolve", resolveProj, []string{"query", "config", "//app"}, 1, true, true},
		{"query/declaration", declProj, []string{"query", "config", "//app"}, 1, true, true},

		{"graph/usage", usageProj, []string{"deps", "graph", "--unit", "nope"}, 2, true, true},
		{"graph/option", usageProj, []string{"deps", "graph", "-s", "//app:bogus=1"}, 2, true, true},
		{"graph/resolve", resolveProj, []string{"deps", "graph"}, 1, true, true},
		{"graph/declaration", declProj, []string{"deps", "graph"}, 1, true, true},

		{"why/usage", usageProj, []string{"deps", "why", "//leaf", "--unit", "nope"}, 2, true, true},
		{"why/option", usageProj, []string{"deps", "why", "//leaf", "-s", "//app:bogus=1"}, 2, true, true},
		{"why/resolve", resolveProj, []string{"deps", "why", "//app:app"}, 1, true, true},
		{"why/declaration", declProj, []string{"deps", "why", "//app:app"}, 1, true, true},

		{"check/usage", usageProj, []string{"deps", "check", "--nope"}, 2, true, true},
		{"check/option", usageProj, []string{"deps", "check", "-s", "//app:bogus=1"}, 2, true, true},
		{"check/resolve", resolveProj, []string{"deps", "check"}, 1, true, true},
		{"check/declaration", declProj, []string{"deps", "check"}, 1, true, true},

		{"symbols/usage", usageProj, []string{"check-symbols", "--unit", "nope"}, 2, true, false},
		{"symbols/option", usageProj, []string{"check-symbols", "-s", "//app:bogus=1"}, 1, true, true},
		{"symbols/resolve", resolveProj, []string{"check-symbols"}, 1, true, true},
		{"symbols/declaration", declProj, []string{"check-symbols"}, 1, true, true},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			_, stderr, code := runInspectCommand(t, tt.project, tt.args...)
			if code != tt.wantCode {
				t.Errorf("exit = %d, want %d (stderr %q)", code, tt.wantCode, stderr)
			}
			if tt.wantStderr && stderr == "" {
				t.Errorf("stderr is empty, want a diagnostic")
			}
			if tt.wantPrefix && !strings.Contains(stderr, "Error:") {
				t.Errorf("stderr = %q, want an Error: prefix", stderr)
			}
		})
	}
}
