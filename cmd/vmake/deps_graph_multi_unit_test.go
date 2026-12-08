package main

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func writeDepsMultiUnitProject(t *testing.T) string {
	t.Helper()
	dir := canonicalTempDir(t)
	writeCLIFiles(t, dir, map[string]string{
		"vmake.json": `{"roots":["//a","//b"]}`,
		"sdk/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("sdk").SetKind(api.TargetStatic).AddFiles("sdk.c")
	})
}
`,
		"a/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddRequires("//sdk")
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("a").SetKind(api.TargetBinary).AddFiles("main.c").AddDeps("//sdk:sdk")
	})
}
`,
		"b/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddRequires("//sdk")
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("b").SetKind(api.TargetBinary).AddFiles("main.c").AddDeps("//sdk:sdk")
	})
}
`,
		"configs/default.json": `{"version":"1","units":{"a":{"root":"//a"},"b":{"root":"//b"}}}`,
	})
	return dir
}

func TestDepsGraphMultiUnit(t *testing.T) {
	dir := writeDepsMultiUnitProject(t)
	state := canonicalTempDir(t)

	stdout, stderr, code := runCLI(t, dir, state, []string{"HOME=" + state}, "deps", "graph", "--json")
	if code != 0 {
		t.Fatalf("deps graph --json failed (code=%d): %s\n%s", code, stdout, stderr)
	}
	var env depsGraphEnvelope
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		t.Fatalf("parse deps graph json: %v\n%s", err, stdout)
	}
	if strings.Join(env.Units, ",") != "a,b" {
		t.Fatalf("deps graph units = %v, want [a b]", env.Units)
	}
	for _, pkg := range env.Packages {
		if !strings.HasPrefix(pkg, "@a:") && !strings.HasPrefix(pkg, "@b:") {
			t.Fatalf("deps graph package %q lacks a unit prefix", pkg)
		}
	}
	if !slices.Contains(env.Packages, "@a://sdk") || !slices.Contains(env.Packages, "@b://sdk") {
		t.Fatalf("deps graph packages = %v, want @a://sdk and @b://sdk", env.Packages)
	}
	if !slices.Contains(env.Targets, "@a://sdk:sdk") || !slices.Contains(env.Targets, "@b://sdk:sdk") {
		t.Fatalf("deps graph targets = %v, want per-unit sdk targets", env.Targets)
	}
	for _, e := range env.PackageEdges {
		if !strings.HasPrefix(e.From, "@") || !strings.HasPrefix(e.To, "@") {
			t.Fatalf("deps graph edge %v lacks unit prefixes", e)
		}
	}

	stdout, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state}, "deps", "graph", "--json", "--unit", "a")
	if code != 0 {
		t.Fatalf("deps graph --unit a failed (code=%d): %s\n%s", code, stdout, stderr)
	}
	env = depsGraphEnvelope{}
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		t.Fatalf("parse filtered deps graph json: %v", err)
	}
	if strings.Join(env.Units, ",") != "a" {
		t.Fatalf("filtered units = %v, want [a]", env.Units)
	}
	for _, pkg := range env.Packages {
		if !strings.HasPrefix(pkg, "@a:") {
			t.Fatalf("filtered deps graph leaked %q", pkg)
		}
	}
}

func TestDepsWhyMultiUnit(t *testing.T) {
	dir := writeDepsMultiUnitProject(t)
	state := canonicalTempDir(t)

	stdout, stderr, code := runCLI(t, dir, state, []string{"HOME=" + state}, "deps", "why", "//sdk", "--json")
	if code != 0 {
		t.Fatalf("deps why --json failed (code=%d): %s\n%s", code, stdout, stderr)
	}
	var env depsWhyEnvelope
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		t.Fatalf("parse deps why json: %v\n%s", err, stdout)
	}
	if !env.Exists || !env.Needed {
		t.Fatalf("deps why result = %+v, want exists+needed", env)
	}
	if len(env.Units) != 2 || env.Units[0].Name != "a" || env.Units[1].Name != "b" {
		t.Fatalf("deps why units = %+v, want a then b", env.Units)
	}
	for _, u := range env.Units {
		if u.Query != "@"+u.Name+"://sdk" {
			t.Fatalf("unit %s query = %q, want @%s://sdk", u.Name, u.Query, u.Name)
		}
		if len(u.Paths) == 0 || !strings.HasPrefix(u.Paths[0][0], "@"+u.Name+":") {
			t.Fatalf("unit %s paths = %v, want prefixed path", u.Name, u.Paths)
		}
	}

	stdout, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state}, "deps", "why", "@b://sdk", "--json")
	if code != 0 {
		t.Fatalf("deps why @b: failed (code=%d): %s\n%s", code, stdout, stderr)
	}
	env = depsWhyEnvelope{}
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		t.Fatalf("parse unit-qualified why json: %v", err)
	}
	if len(env.Units) != 1 || env.Units[0].Name != "b" {
		t.Fatalf("unit-qualified why units = %+v, want only b", env.Units)
	}

	stdout, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state}, "deps", "why", "@nope://sdk")
	if code == 0 || !strings.Contains(stderr, "unknown build unit") && !strings.Contains(stderr, "invalid build unit") {
		t.Fatalf("unknown query unit should fail, code=%d stderr=%s stdout=%s", code, stderr, stdout)
	}
}

func TestDepsGraphRejectsUnitOnSingleUnitConfig(t *testing.T) {
	dir := canonicalTempDir(t)
	state := canonicalTempDir(t)
	writeCLIFiles(t, dir, map[string]string{
		"build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetVoid)
	})
}
`,
	})
	_, stderr, code := runCLI(t, dir, state, []string{"HOME=" + state}, "deps", "graph", "--unit", "app")
	if code == 0 || !strings.Contains(stderr, "only valid for multi-unit") {
		t.Fatalf("expected --unit rejection, code=%d stderr=%s", code, stderr)
	}
}
