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
		"configs/default.json": `{"version":"1","units":{"a":{"roots":["//a"]},"b":{"roots":["//b"]}}}`,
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
