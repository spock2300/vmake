package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/build"
	"github.com/spock2300/vmake/pkg/pipeline"
)

func TestEncapsulationObjectCompositionAndPrivateDepsE2E(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell/ELF object composition E2E test")
	}
	dir := canonicalTempDir(t)
	state := canonicalTempDir(t)
	env := []string{"HOME=" + state}

	writeCLIFiles(t, dir, map[string]string{
		"vmake.json": `{"roots":["//app"]}`,
		"leaf/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("leaf").SetKind(api.TargetStatic).
			AddFiles("leaf.c").
			AddPublicIncludes("inc")
	})
}
`,
		"leaf/inc/leaf.h": `int leaf_val(void);
`,
		"leaf/leaf.c": `#include "leaf.h"
int leaf_val(void) { return 40; }
`,
		"core/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddRequires("//leaf")
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("part_a").SetKind(api.TargetObject).
			SetDefault(false).
			SetLinkable(false).
			AddFiles("part_a.c").
			AddPrivateDeps("//leaf:leaf")

		ctx.Target("part_b").SetKind(api.TargetObject).
			SetDefault(false).
			SetLinkable(false).
			AddFiles("part_b.c")

		ctx.Target("merged").SetKind(api.TargetObject).
			SetDefault(false).
			AddObjectInputs("part_a", "part_b").
			SetKeepGlobalSymbols("keep.syms")

		ctx.Target("bundle").SetKind(api.TargetStatic).
			AddObjectInputs("merged").
			AddPublicIncludes("inc").
			AddPrivateDeps("//leaf:leaf")

		ctx.Target("unused_obj").SetKind(api.TargetObject).
			SetDefault(false).
			AddFiles("unused.c")

		ctx.Target("test_helper").SetKind(api.TargetStatic).
			SetDefault(false).
			AddFiles("test_helper.c")

		ctx.Target("test_core").SetKind(api.TargetBinary).
			SetTest(true).
			AddFiles("test_core.c").
			AddDeps("bundle", "test_helper", "//leaf:leaf")
	})
}
`,
		"core/inc/core.h": `int core_api(void);
`,
		"core/keep.syms": "core_api\n",
		"core/part_a.c": `#include "leaf.h"
int secret_a(void);
int secret_a(void) { return leaf_val(); }
`,
		"core/part_b.c": `#include "inc/core.h"
extern int secret_a(void);
int secret_b(void);
int secret_b(void) { return 2; }
int core_api(void) { return secret_a() + secret_b(); }
`,
		"core/unused.c": `#error unused on-demand object must never be compiled
`,
		"core/test_helper.c": `int test_helper_val(void);
int test_helper_val(void) { return 7; }
`,
		"core/test_core.c": `#include "core.h"
extern int test_helper_val(void);
int main(void) { return (core_api() + test_helper_val() == 49) ? 0 : 1; }
`,
		"app/gen.tmpl": "100\n",
		"app/build.go": `package main
import (
	"os"
	"path/filepath"
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	p.AddRequires("//core", "//leaf")
	p.OnBuild(func(ctx *api.BuildContext) {
		genOut := ctx.BuildPath("gen.c")
		ctx.Target("gen").SetKind(api.TargetVoid).
			SetDefault(false).
			AddInputs("gen.tmpl").
			AddOutputs(genOut).
			SetBuildFunc(func(_ *api.Package) error {
				if err := os.MkdirAll(filepath.Dir(genOut), 0755); err != nil {
					return err
				}
				return os.WriteFile(genOut, []byte("int gen_val(void);\nint gen_val(void) { return 100; }\n"), 0644)
			})

		app := ctx.Target("app").SetKind(api.TargetBinary)
		genSrc := app.UseTargetOutput("gen")
		app.AddFiles("main.c", genSrc).
			AddDeps("//core:bundle", "//leaf:leaf")
	})
}
`,
		"app/main.c": `#include <stdio.h>
#include "core.h"
extern int gen_val(void);
int main(void) {
	printf("%d\n", core_api() + gen_val());
	return 0;
}
`,
	})

	stdout, stderr, code := runCLI(t, dir, state, env, "inspect")
	if code != 0 {
		t.Fatalf("inspect failed (code=%d): stdout=%s stderr=%s", code, stdout, stderr)
	}
	var insp inspectEnvelope
	if err := json.Unmarshal([]byte(stdout), &insp); err != nil {
		t.Fatalf("decode inspect: %v\n%s", err, stdout)
	}
	findTarget := func(pkgName, targetName string) inspectTarget {
		t.Helper()
		for _, pkg := range insp.Data.Packages {
			if pkg.Name != pkgName {
				continue
			}
			for _, tgt := range pkg.Targets {
				if tgt.Name == targetName {
					return tgt
				}
			}
		}
		t.Fatalf("target %s:%s not found in inspect output", pkgName, targetName)
		return inspectTarget{}
	}
	appTgt := findTarget("//app", "app")
	if !slices.Contains(appTgt.PrivateDeps, "gen") {
		t.Fatalf("app privateDeps = %v, want gen from UseTargetOutput", appTgt.PrivateDeps)
	}
	if slices.Contains(appTgt.Deps, "gen") {
		t.Fatalf("app public deps unexpectedly contains gen: %v", appTgt.Deps)
	}
	mergedTgt := findTarget("//core", "merged")
	if !slices.Equal(mergedTgt.ObjectInputs, []string{"part_a", "part_b"}) {
		t.Fatalf("merged objectInputs = %v, want [part_a part_b]", mergedTgt.ObjectInputs)
	}
	bundleTgt := findTarget("//core", "bundle")
	if !slices.Equal(bundleTgt.ObjectInputs, []string{"merged"}) {
		t.Fatalf("bundle objectInputs = %v, want [merged]", bundleTgt.ObjectInputs)
	}
	if !slices.Equal(bundleTgt.PrivateDeps, []string{"//leaf:leaf"}) {
		t.Fatalf("bundle privateDeps = %v, want [//leaf:leaf]", bundleTgt.PrivateDeps)
	}

	stdout, stderr, code = runCLI(t, dir, state, env, "deps", "graph", "--json")
	if code != 0 {
		t.Fatalf("deps graph --json failed (code=%d): %s\n%s", code, stdout, stderr)
	}
	var graphEnv depsGraphEnvelope
	if err := json.Unmarshal([]byte(stdout), &graphEnv); err != nil {
		t.Fatalf("decode deps graph: %v\n%s", err, stdout)
	}
	edgeKinds := make(map[[2]string][]string)
	for _, e := range graphEnv.TargetEdges {
		edgeKinds[[2]string{e.From, e.To}] = e.Kinds
	}
	if !slices.Equal(edgeKinds[[2]string{"//app:app", "//app:gen"}], []string{"private"}) {
		t.Fatalf("edge app->gen kinds = %v, want [private]", edgeKinds[[2]string{"//app:app", "//app:gen"}])
	}
	if !slices.Equal(edgeKinds[[2]string{"//core:merged", "//core:part_a"}], []string{"object-input"}) {
		t.Fatalf("edge merged->part_a kinds = %v, want [object-input]", edgeKinds[[2]string{"//core:merged", "//core:part_a"}])
	}
	if !slices.Equal(edgeKinds[[2]string{"//app:app", "//core:bundle"}], []string{"public"}) {
		t.Fatalf("edge app->bundle kinds = %v, want [public]", edgeKinds[[2]string{"//app:app", "//core:bundle"}])
	}

	for _, tc := range []struct {
		format string
		want   []string
	}{
		{"text", []string{"//app:app //core:bundle\n", "//app:app //app:gen [private]\n", "//core:merged //core:part_a [object-input]\n"}},
		{"dot", []string{`"//app:app" -> "//core:bundle";`, `"//app:app" -> "//app:gen" [label="private", style=dashed];`, `"//core:merged" -> "//core:part_a" [label="object-input", style=dotted];`}},
		{"mermaid", []string{`-. "private" .->`, `-. "object-input" .->`}},
	} {
		stdout, stderr, code = runCLI(t, dir, state, env, "deps", "graph", "--targets", "--format", tc.format)
		if code != 0 {
			t.Fatalf("deps graph --targets --format %s failed (code=%d): %s\n%s", tc.format, code, stdout, stderr)
		}
		for _, want := range tc.want {
			if !strings.Contains(stdout, want) {
				t.Fatalf("deps graph (%s) missing %q in:\n%s", tc.format, want, stdout)
			}
		}
	}

	stdout, stderr, code = runCLI(t, dir, state, env, "deps", "why", "//core:unused_obj", "--json")
	if code != 0 {
		t.Fatalf("deps why unused_obj failed (code=%d): %s\n%s", code, stdout, stderr)
	}
	var whyUnused depsWhyEnvelope
	if err := json.Unmarshal([]byte(stdout), &whyUnused); err != nil {
		t.Fatalf("decode why unused: %v", err)
	}
	if !whyUnused.Exists || whyUnused.Needed || !strings.Contains(whyUnused.Reason, "SetDefault(false)") {
		t.Fatalf("unexpected why unused_obj: %+v", whyUnused)
	}

	stdout, stderr, code = runCLI(t, dir, state, env, "deps", "why", "//core:part_a", "--json")
	if code != 0 {
		t.Fatalf("deps why part_a failed (code=%d): %s\n%s", code, stdout, stderr)
	}
	var whyPartA depsWhyEnvelope
	if err := json.Unmarshal([]byte(stdout), &whyPartA); err != nil {
		t.Fatalf("decode why part_a: %v", err)
	}
	if !whyPartA.Exists || !whyPartA.Needed || len(whyPartA.Steps) == 0 {
		t.Fatalf("unexpected why part_a: %+v", whyPartA)
	}
	foundObjVia := false
	for _, s := range whyPartA.Steps[0] {
		if s.To == "//core:part_a" && slices.Contains(s.Via, "object-input") {
			foundObjVia = true
		}
	}
	if !foundObjVia {
		t.Fatalf("why part_a steps missing object-input via: %+v", whyPartA.Steps)
	}

	stdout, stderr, code = runCLI(t, dir, state, env, "deps", "why", "//core:test_helper", "--json")
	if code != 0 {
		t.Fatalf("deps why test_helper failed (code=%d): %s\n%s", code, stdout, stderr)
	}
	var whyTestHelper depsWhyEnvelope
	if err := json.Unmarshal([]byte(stdout), &whyTestHelper); err != nil {
		t.Fatalf("decode why test_helper: %v", err)
	}
	if !whyTestHelper.Exists || !strings.Contains(whyTestHelper.Reason, "test target") {
		t.Fatalf("unexpected why test_helper: %+v", whyTestHelper)
	}

	stdout, stderr, code = runCLI(t, dir, state, env, "deps", "check", "--json")
	if code != 0 {
		t.Fatalf("cold-tree deps check failed (code=%d): stdout=%s stderr=%s", code, stdout, stderr)
	}

	stdout, stderr, code = runCLI(t, dir, state, env, "build", "--tests", "-i", "--install-type", "sdk")
	if code != 0 {
		t.Fatalf("build --tests -i failed (code=%d): stdout=%s stderr=%s", code, stdout, stderr)
	}
	if _, err := os.Stat(filepath.Join(dir, "install", "lib", "libbundle.a")); err != nil {
		t.Fatalf("expected libbundle.a to be installed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "install", "lib", "libtest_helper.a")); !os.IsNotExist(err) {
		t.Fatalf("test-only on-demand helper libtest_helper.a MUST NOT be installed (stat err=%v)", err)
	}
	appBin := filepath.Join(dir, "install", "bin", "app")
	out, err := exec.Command(appBin).CombinedOutput()
	if err != nil {
		t.Fatalf("run installed app: %v\n%s", err, string(out))
	}
	if strings.TrimSpace(string(out)) != "142" {
		t.Fatalf("app output = %q, want 142", strings.TrimSpace(string(out)))
	}
	if runtime.GOOS == "linux" {
		if nmBin, err := exec.LookPath("nm"); err == nil {
			var mergedObj string
			_ = filepath.Walk(filepath.Join(dir, "core", "build"), func(p string, info os.FileInfo, err error) error {
				if err == nil && !info.IsDir() && info.Name() == "merged.o" {
					mergedObj = p
				}
				return nil
			})
			if mergedObj == "" {
				t.Fatalf("expected merged.o under core/build")
			}
			nmOut, err := exec.Command(nmBin, mergedObj).CombinedOutput()
			if err != nil {
				t.Fatalf("nm %s: %v\n%s", mergedObj, err, string(nmOut))
			}
			text := string(nmOut)
			if !strings.Contains(text, " T core_api") {
				t.Fatalf("expected global symbol core_api in merged.o, got:\n%s", text)
			}
			if strings.Contains(text, " T secret_a") || strings.Contains(text, " T secret_b") {
				t.Fatalf("expected secret_a/secret_b to be localized by SetKeepGlobalSymbols, got:\n%s", text)
			}
		}
	}
}

func TestEncapsulationPrivateDepCutoffAndValidationParity(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX C compiler E2E test")
	}

	t.Run("private_dep_blocks_hop2_header", func(t *testing.T) {
		dir := canonicalTempDir(t)
		state := canonicalTempDir(t)
		env := []string{"HOME=" + state}
		writeCLIFiles(t, dir, map[string]string{
			"vmake.json": `{"roots":["//app"]}`,
			"leaf/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("leaf").SetKind(api.TargetStatic).AddFiles("leaf.c").AddPublicIncludes("inc")
	})
}
`,
			"leaf/inc/leaf.h": `int leaf_val(void);
`,
			"leaf/leaf.c": `#include "leaf.h"
int leaf_val(void) { return 1; }
`,
			"mid/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddRequires("//leaf")
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("mid").SetKind(api.TargetStatic).
			AddFiles("mid.c").
			AddPublicIncludes("inc").
			AddPrivateDeps("//leaf:leaf")
	})
}
`,
			"mid/inc/mid.h": `int mid_val(void);
`,
			"mid/mid.c": `#include "mid.h"
#include "leaf.h"
int mid_val(void) { return leaf_val() + 1; }
`,
			"app/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddRequires("//mid")
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetBinary).AddFiles("main.c").AddDeps("//mid:mid")
	})
}
`,
			"app/main.c": `#include "mid.h"
#include "leaf.h"
int main(void) { return mid_val() + leaf_val(); }
`,
		})

		_, stderr, code := runCLI(t, dir, state, env, "build")
		if code == 0 {
			t.Fatalf("expected build to fail when //app includes private dep header leaf.h")
		}
		_ = stderr

		writeCLIFiles(t, dir, map[string]string{
			"app/main.c": `#include "mid.h"
#include "../leaf/inc/leaf.h"
int main(void) { return mid_val() + leaf_val(); }
`,
		})
		stdout, _, code := runCLI(t, dir, state, env, "deps", "check", "--json")
		if code == 0 {
			t.Fatalf("expected deps check to reject Hop-2 private header relative include, got ok:\n%s", stdout)
		}
		if !strings.Contains(stdout, "undeclared") {
			t.Fatalf("expected undeclared header diagnostic, got:\n%s", stdout)
		}
	})

	t.Run("cross_pkg_addfiles_target_output_rejected", func(t *testing.T) {
		dir := canonicalTempDir(t)
		state := canonicalTempDir(t)
		env := []string{"HOME=" + state}
		writeCLIFiles(t, dir, map[string]string{
			"vmake.json": `{"roots":["//app"]}`,
			"gen/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("g").SetKind(api.TargetVoid).AddOutputs("{build_dir}/g.c")
	})
}
`,
			"app/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddRequires("//gen")
	p.OnBuild(func(ctx *api.BuildContext) {
		app := ctx.Target("app").SetKind(api.TargetBinary)
		app.AddFiles("main.c", app.UseTargetOutput("//gen:g"))
	})
}
`,
			"app/main.c": `int main(void) { return 0; }
`,
		})

		stdout, _, code := runCLI(t, dir, state, env, "deps", "check", "--json")
		if code == 0 {
			t.Fatalf("expected deps check to reject cross-package AddFiles(UseTargetOutput), got ok:\n%s", stdout)
		}
		if !strings.Contains(stdout, "cross-package") {
			t.Fatalf("expected cross-package diagnostic, got:\n%s", stdout)
		}
	})

	t.Run("deps_check_reports_invalid_object_input_and_test_dep", func(t *testing.T) {
		dir := canonicalTempDir(t)
		state := canonicalTempDir(t)
		env := []string{"HOME=" + state}
		writeCLIFiles(t, dir, map[string]string{
			"vmake.json": `{"roots":["//app"]}`,
			"app/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("stat").SetKind(api.TargetStatic).AddFiles("a.c")
		ctx.Target("t").SetKind(api.TargetBinary).SetTest(true).AddFiles("a.c")
		ctx.Target("bad_obj").SetKind(api.TargetObject).AddObjectInputs("stat")
		ctx.Target("bad_dep").SetKind(api.TargetBinary).AddFiles("a.c").AddDeps("t")
	})
}
`,
			"app/a.c": `int main(void) { return 0; }
`,
		})

		stdout, _, code := runCLI(t, dir, state, env, "deps", "check", "--json")
		if code == 0 {
			t.Fatalf("expected deps check to fail, got ok:\n%s", stdout)
		}
		var envOut depsCheckEnvelope
		if err := json.Unmarshal([]byte(stdout), &envOut); err != nil {
			t.Fatalf("decode deps check: %v\n%s", err, stdout)
		}
		kinds := make(map[string]bool)
		for _, iss := range envOut.Issues {
			kinds[iss.Kind] = true
		}
		if !kinds[build.IssueKindInvalidObjectInput] {
			t.Fatalf("deps check missing %s issue, got %+v", build.IssueKindInvalidObjectInput, envOut.Issues)
		}
		if !kinds[build.IssueKindTestDependency] {
			t.Fatalf("deps check missing %s issue, got %+v", build.IssueKindTestDependency, envOut.Issues)
		}
	})
}

func TestEncapsulationMultiUnitCrossUnitActivationAndCheckSymbols(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("ELF shared library check-symbols multi-unit E2E test runs on linux")
	}
	dir := canonicalTempDir(t)
	state := canonicalTempDir(t)
	env := []string{"HOME=" + state}

	writeCLIFiles(t, dir, map[string]string{
		"vmake.json": `{"roots":["//lib","//app"]}`,
		"configs/default.json": `{
  "version": "1",
  "units": {
    "fw":  { "root": "//lib", "install": true },
    "app": { "root": "//app", "install": true }
  }
}`,
		"lib/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("on_demand_sh").SetKind(api.TargetShared).
			SetDefault(false).
			AddFiles("on_demand.c")

		ctx.Target("test_only_sh").SetKind(api.TargetShared).
			SetDefault(false).
			AddFiles("test_only.c")

		ctx.Target("unused_sh").SetKind(api.TargetShared).
			SetDefault(false).
			AddFiles("unused.c")
	})
}
`,
		"lib/on_demand.c": `int on_demand_sym(void);
int on_demand_sym(void) { return 11; }
`,
		"lib/test_only.c": `int test_only_sym(void);
int test_only_sym(void) { return 22; }
`,
		"lib/unused.c": `#error unused shared target must never compile
`,
		"app/build.go": `package main
import (
	"os"
	"path/filepath"
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		packOut := ctx.BuildPath("pack.txt")
		pack := ctx.Target("pack").SetKind(api.TargetVoid)
		shPath := pack.UseTargetOutput("@fw://lib:on_demand_sh")
		pack.AddInputs(shPath).
			AddOutputs(packOut).
			SetBuildFunc(func(_ *api.Package) error {
				if _, err := os.Stat(shPath); err != nil {
					return err
				}
				if err := os.MkdirAll(filepath.Dir(packOut), 0755); err != nil {
					return err
				}
				return os.WriteFile(packOut, []byte(shPath+"\n"), 0644)
			})

		tpackOut := ctx.BuildPath("tpack.txt")
		tpack := ctx.Target("test_pack").SetKind(api.TargetVoid).
			SetTest(true)
		tshPath := tpack.UseTargetOutput("@fw://lib:test_only_sh")
		tpack.AddInputs(tshPath).
			AddOutputs(tpackOut).
			SetBuildFunc(func(_ *api.Package) error {
				if _, err := os.Stat(tshPath); err != nil {
					return err
				}
				if err := os.MkdirAll(filepath.Dir(tpackOut), 0755); err != nil {
					return err
				}
				return os.WriteFile(tpackOut, []byte(tshPath+"\n"), 0644)
			})
	})
}
`,
	})

	stdout, stderr, code := runCLI(t, dir, state, env, "deps", "graph", "--json")
	if code != 0 {
		t.Fatalf("multi-unit deps graph --json failed (code=%d): %s\n%s", code, stdout, stderr)
	}
	var mg depsGraphEnvelope
	if err := json.Unmarshal([]byte(stdout), &mg); err != nil {
		t.Fatalf("decode multi-unit deps graph: %v\n%s", err, stdout)
	}
	if !slices.Contains(mg.Targets, "@fw://lib:on_demand_sh") || !slices.Contains(mg.Targets, "@app://app:pack") {
		t.Fatalf("unexpected multi-unit targets: %v", mg.Targets)
	}

	stdout, stderr, code = runCLI(t, dir, state, env, "deps", "why", "//lib:on_demand_sh", "--json")
	if code != 0 {
		t.Fatalf("deps why on_demand_sh failed (code=%d): %s\n%s", code, stdout, stderr)
	}
	var whyActive depsWhyEnvelope
	if err := json.Unmarshal([]byte(stdout), &whyActive); err != nil {
		t.Fatalf("decode why on_demand_sh: %v", err)
	}
	var fwUnit *pipeline.UnitWhyResult
	for i := range whyActive.Units {
		if whyActive.Units[i].Name == "fw" {
			fwUnit = &whyActive.Units[i]
		}
	}
	if fwUnit == nil || !fwUnit.Exists || !fwUnit.Needed || fwUnit.IsRoot || !strings.Contains(fwUnit.Reason, "cross-unit") {
		t.Fatalf("expected fw on_demand_sh cross-unit activated (IsRoot=false), got %+v", fwUnit)
	}

	stdout, stderr, code = runCLI(t, dir, state, env, "deps", "why", "//lib:on_demand_sh")
	if code != 0 {
		t.Fatalf("deps why on_demand_sh text failed (code=%d): %s\n%s", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "on-demand target activated by cross-unit reference") || strings.Contains(stdout, "(root)") {
		t.Fatalf("deps why on_demand_sh text should report cross-unit reason instead of (root), got:\n%s", stdout)
	}

	stdout, stderr, code = runCLI(t, dir, state, env, "deps", "why", "//lib:unused_sh", "--json")
	if code != 0 {
		t.Fatalf("deps why unused_sh failed (code=%d): %s\n%s", code, stdout, stderr)
	}
	var whyUnused depsWhyEnvelope
	if err := json.Unmarshal([]byte(stdout), &whyUnused); err != nil {
		t.Fatalf("decode why unused_sh: %v", err)
	}
	if !whyUnused.Exists || whyUnused.Needed {
		t.Fatalf("expected unused_sh exists=true needed=false, got %+v", whyUnused)
	}

	stdout, stderr, code = runCLI(t, dir, state, env, "build", "--tests", "-i")
	if code != 0 {
		t.Fatalf("multi-unit build --tests -i failed (code=%d): stdout=%s stderr=%s", code, stdout, stderr)
	}
	if _, err := os.Stat(filepath.Join(dir, "install", "lib", "libon_demand_sh.so")); err != nil {
		t.Fatalf("expected libon_demand_sh.so to be installed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "install", "lib", "libtest_only_sh.so")); !os.IsNotExist(err) {
		t.Fatalf("test-only cross-unit libtest_only_sh.so MUST NOT be installed (stat err=%v)", err)
	}

	stdout, stderr, code = runCLI(t, dir, state, env, "check-symbols")
	if code != 0 {
		t.Fatalf("check-symbols failed (code=%d): stdout=%s stderr=%s", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "on_demand_sh") || !strings.Contains(stdout, "1 artifacts") {
		t.Fatalf("expected check-symbols to audit exactly the 1 active on-demand shared lib, got:\n%s", stdout)
	}
	if strings.Contains(stdout, "unused_sh") || strings.Contains(stdout, "test_only_sh") {
		t.Fatalf("check-symbols unexpectedly scanned inactive/test-only shared lib:\n%s", stdout)
	}
}
