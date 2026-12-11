package main

import (
	"path/filepath"
	"testing"
)

// Usage failures are one category: every inspection command must report them
// with exit code 2, and none may diverge on which flag produced them.
func TestUsageFailuresExitWithTwoEverywhere(t *testing.T) {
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
