package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVmakeTestTargetPackageFilterAndSkipExitCode(t *testing.T) {
	dir := canonicalTempDir(t)
	state := canonicalTempDir(t)

	writeCLIFiles(t, dir, map[string]string{
		"vmake.json": `{"roots":["//a","//b"]}`,
		"a/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("pass_test").SetKind(api.TargetBinary).SetTest(true).AddFiles("pass.c")
		ctx.Target("skip_test").SetKind(api.TargetBinary).SetTest(true).AddFiles("skip.c")
	})
}
`,
		"a/pass.c": `#include <stdio.h>
int main(void) { puts("PASS_A"); return 0; }
`,
		"a/skip.c": `#include <stdio.h>
int main(void) { puts("SKIP_A"); return 77; }
`,
		"b/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("fail_test").SetKind(api.TargetBinary).SetTest(true).AddFiles("fail.c")
	})
}
`,
		"b/fail.c": `int main(void) { return 9; }
`,
	})

	stdout, stderr, code := runCLI(t, dir, state, []string{"HOME=" + state}, "test", "--target", "//a:pass_test")
	if code != 0 {
		t.Fatalf("vmake test --target failed (code=%d): out=%s err=%s", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "1/1 passed") {
		t.Fatalf("unexpected summary for --target: %s", stdout)
	}

	stdout, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state}, "test", "--package", "//a")
	if code != 0 {
		t.Fatalf("vmake test --package //a failed (code=%d): out=%s err=%s", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "1/2 passed (1 skipped)") {
		t.Fatalf("unexpected summary for --package //a: %s", stdout)
	}

	raw, err := os.ReadFile(filepath.Join(dir, "build", "vmake-test.json"))
	if err != nil {
		t.Fatalf("read vmake-test.json: %v", err)
	}
	var rep struct {
		Status  string `json:"status"`
		Summary struct {
			TestsFound  int `json:"testsFound"`
			TestsPassed int `json:"testsPassed"`
			TestsFailed int `json:"testsFailed"`
		} `json:"summary"`
		Tests []struct {
			Name       string `json:"name"`
			Passed     bool   `json:"passed"`
			NotRun     bool   `json:"notRun"`
			SkipReason string `json:"skipReason"`
			ExitCode   int    `json:"exitCode"`
		} `json:"tests"`
	}
	if err := json.Unmarshal(raw, &rep); err != nil {
		t.Fatalf("parse vmake-test.json: %v", err)
	}
	if rep.Status != "succeeded" || rep.Summary.TestsFound != 2 || rep.Summary.TestsPassed != 1 || rep.Summary.TestsFailed != 0 {
		t.Fatalf("unexpected report summary: %+v", rep)
	}
}

func TestVmakeTestSetSkipParallelAndSourceRequires(t *testing.T) {
	dir := canonicalTempDir(t)
	state := canonicalTempDir(t)

	writeCLIFiles(t, dir, map[string]string{
		"vmake.json":           `{"roots":["//tests"]}`,
		"configs/default.json": `{"version":"1","root":"//tests"}`,
		"baredep/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddRequires("//nonexistent_bare_dep")
	p.AddRequiresIf(api.Enabled("extra"), "//broken_bare")
	p.OnConfig(func(ctx *api.ConfigContext) {
		panic("baredep OnConfig must not run when consumed via AddSourceRequires")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		panic("baredep OnBuild must not run when consumed via AddSourceRequires")
	})
}
`,
		"baredep/include/bare_magic.h": `#define BARE_SOURCE_MAGIC 42
int bare_helper_val(void);
`,
		"baredep/src/bare_priv.h": `#define BARE_INTERNAL_OFFSET 0
`,
		"baredep/src/bare_helper.c": `#include "bare_magic.h"
#include "bare_priv.h"
int bare_helper_val(void) { return BARE_SOURCE_MAGIC + BARE_INTERNAL_OFFSET; }
`,
		"broken_bare/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.SetChipProfile(api.ChipProfile{Name: "fakechip", PreferredToolchain: "nonexistent-arm-tc", TargetOS: "none", TargetTriple: "arm-none-eabi"})
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		panic("broken_bare OnBuild must not run")
	})
}
`,
		"wrapper/build.go": `package main
import (
	"path/filepath"
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	p.AddSourceRequires("//baredep")
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.SetHostPackage(true)
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		if pkgDir := ctx.DepPackageDir("//baredep"); pkgDir == "" {
			panic("expected non-empty DepPackageDir for present local //baredep")
		}
		up := ctx.DepSrcDir("//baredep")
		if up == "" {
			panic("expected non-empty DepSrcDir for present local //baredep")
		}
		ctx.Target("bare_bundle").SetKind(api.TargetStatic).SetDefault(false).
			AddFiles(filepath.Join(up, "src/bare_helper.c")).
			AddIncludes(filepath.Join(up, "include")).
			AddPublicIncludes(filepath.Join(up, "include"))
	})
}
`,
		"tests/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddRequires("//wrapper")
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.SetHostPackage(true)
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("par_one").SetKind(api.TargetBinary).SetTest(true).SetTestTimeout(30).
			AddFiles("par_one.c").AddDeps("//wrapper:bare_bundle")
		ctx.Target("par_two").SetKind(api.TargetBinary).SetTest(true).AddFiles("par_two.c")
		ctx.Target("ser_one").SetKind(api.TargetBinary).SetTest(true).SetTestSerial(true).AddFiles("ser_one.c")
		ctx.Target("decl_skip").SetKind(api.TargetBinary).SetTest(true).SetSkip("unsupported host feature").AddFiles("does_not_exist.c")
	})
}
`,
		"tests/par_one.c": `#include "bare_magic.h"
int main(void) { return bare_helper_val() == 42 ? 0 : 1; }
`,
		"tests/par_two.c": `int main(void) { return 0; }
`,
		"tests/ser_one.c": `int main(void) { return 0; }
`,
	})

	stdout, stderr, code := runCLI(t, dir, state, []string{"HOME=" + state}, "deps", "check")
	if code != 0 {
		t.Fatalf("cold vmake deps check failed (code=%d): out=%s err=%s", code, stdout, stderr)
	}
	stdout, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state}, "inspect")
	if code != 0 {
		t.Fatalf("vmake inspect failed (code=%d): out=%s err=%s", code, stdout, stderr)
	}
	stdout, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state}, "config", "check", "--all")
	if code != 0 {
		t.Fatalf("cold vmake config check --all failed (code=%d): out=%s err=%s", code, stdout, stderr)
	}

	stdout, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state}, "test", "-j", "2")
	if code != 0 {
		t.Fatalf("vmake test -j 2 failed (code=%d): out=%s err=%s", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "3/4 passed (1 skipped)") {
		t.Fatalf("unexpected summary: %s", stdout)
	}

	stdout, stderr, code = runCLI(t, dir, state, []string{"HOME=" + state}, "deps", "check")
	if code != 0 {
		t.Fatalf("warm vmake deps check failed (code=%d): out=%s err=%s", code, stdout, stderr)
	}

	raw, err := os.ReadFile(filepath.Join(dir, "build", "vmake-test.json"))
	if err != nil {
		t.Fatalf("read vmake-test.json: %v", err)
	}
	var rep struct {
		Status  string `json:"status"`
		Summary struct {
			TargetsSkipped int `json:"targetsSkipped"`
			TestsFound     int `json:"testsFound"`
			TestsPassed    int `json:"testsPassed"`
			TestsFailed    int `json:"testsFailed"`
		} `json:"summary"`
		Targets []struct {
			Target     string `json:"target"`
			Status     string `json:"status"`
			SkipReason string `json:"skipReason"`
		} `json:"targets"`
		Tests []struct {
			Target     string `json:"target"`
			Passed     bool   `json:"passed"`
			NotRun     bool   `json:"notRun"`
			SkipReason string `json:"skipReason"`
		} `json:"tests"`
	}
	if err := json.Unmarshal(raw, &rep); err != nil {
		t.Fatalf("parse vmake-test.json: %v", err)
	}
	if rep.Status != "succeeded" || rep.Summary.TestsFound != 4 || rep.Summary.TestsPassed != 3 || rep.Summary.TargetsSkipped != 1 {
		t.Fatalf("unexpected report: %+v", rep)
	}
	foundSkipTarget := false
	for _, tg := range rep.Targets {
		if tg.Target == "decl_skip" && tg.Status == "skipped" && tg.SkipReason == "unsupported host feature" {
			foundSkipTarget = true
		}
	}
	if !foundSkipTarget {
		t.Fatalf("missing skipped target record in %+v", rep.Targets)
	}
}

func TestSourceRequiresBoundariesCyclesAndConditions(t *testing.T) {
	state := canonicalTempDir(t)

	// 1. Transitive SourceRequires cannot bypass internal/ or direct-dep rules, nor leak unexposed private headers.
	encapDir := canonicalTempDir(t)
	writeCLIFiles(t, encapDir, map[string]string{
		"vmake.json": `{"roots":["//app"]}`,
		"mid/internal/secret/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {}
`,
		"mid/internal/secret/sec.h": `#define SEC 1
`,
		"mid/pub/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddSourceRequires("//mid/internal/secret")
}
`,
		"app/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddSourceRequires("//mid/pub")
	p.OnBuild(func(ctx *api.BuildContext) {
		_ = ctx.DepSrcDir("//mid/internal/secret")
		ctx.Target("app").SetKind(api.TargetBinary).AddFiles("main.c")
	})
}
`,
		"app/main.c": `int main(void) { return 0; }
`,
	})
	_, stderr, code := runCLI(t, encapDir, state, []string{"HOME=" + state}, "build")
	if code == 0 || !strings.Contains(stderr, "internal") {
		t.Fatalf("expected internal/ visibility failure on transitive DepSrcDir, got code=%d stderr=%s", code, stderr)
	}

	// 2. Private header of a direct SourceRequires (not added via AddIncludes/AddPublicIncludes) is rejected.
	privHeaderDir := canonicalTempDir(t)
	writeCLIFiles(t, privHeaderDir, map[string]string{
		"vmake.json": `{"roots":["//app"]}`,
		"raw/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {}
`,
		"raw/priv/secret.h": `#define SECRET 7
`,
		"app/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddSourceRequires("//raw")
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetBinary).AddFiles("main.c")
	})
}
`,
		"app/main.c": `#include "../raw/priv/secret.h"
int main(void) { return SECRET; }
`,
	})
	out, stderr, code := runCLI(t, privHeaderDir, state, []string{"HOME=" + state}, "deps", "check")
	if code == 0 || !strings.Contains(out+stderr, "private header inclusion") {
		t.Fatalf("expected private header inclusion failure, got code=%d out=%s stderr=%s", code, out, stderr)
	}

	// 3. Root vmake.json visibility policy audits transitive SourceRequires edges too.
	visDir := canonicalTempDir(t)
	writeCLIFiles(t, visDir, map[string]string{
		"vmake.json": `{
			"roots": ["//app"],
			"visibility": {
				"default": "allow",
				"rules": [{"name": "no-raw", "from": ["//mid/..."], "deny": ["//raw/..."]}]
			}
		}`,
		"raw/sub/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {}
`,
		"mid/bridge/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddSourceRequires("//raw/sub")
}
`,
		"app/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddSourceRequires("//mid/bridge")
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetBinary).AddFiles("main.c")
	})
}
`,
		"app/main.c": `int main(void) { return 0; }
`,
	})
	out, stderr, code = runCLI(t, visDir, state, []string{"HOME=" + state}, "deps", "check")
	if code == 0 || !strings.Contains(out+stderr, "VMAKE_E_VISIBILITY") {
		t.Fatalf("expected VMAKE_E_VISIBILITY on transitive SourceRequires edge, got code=%d out=%s err=%s", code, out, stderr)
	}

	// 4. Cross-edge cycle (//a --AddSourceRequires--> //b and active //b --AddRequires--> //a) is rejected.
	cycleDir := canonicalTempDir(t)
	writeCLIFiles(t, cycleDir, map[string]string{
		"vmake.json": `{"roots":["//a","//b"]}`,
		"a/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddSourceRequires("//b")
}
`,
		"b/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddRequires("//a")
}
`,
	})
	out, stderr, code = runCLI(t, cycleDir, state, []string{"HOME=" + state}, "deps", "check")
	if code == 0 || (!strings.Contains(out+stderr, "cycle") && !strings.Contains(out+stderr, "circular")) {
		t.Fatalf("expected dependency cycle error across SourceRequires+Requires, got code=%d out=%s stderr=%s", code, out, stderr)
	}

	// 5. Invalid condition option on a SourceOnly package's AddSourceRequiresIf fails static validation.
	condDir := canonicalTempDir(t)
	writeCLIFiles(t, condDir, map[string]string{
		"vmake.json": `{"roots":["//app"]}`,
		"leaf/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {}
`,
		"mid/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddSourceRequiresIf(api.Enabled("nonexistent_opt"), "//leaf")
}
`,
		"app/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddSourceRequires("//mid")
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetBinary).AddFiles("main.c")
	})
}
`,
		"app/main.c": `int main(void) { return 0; }
`,
	})
	out, stderr, code = runCLI(t, condDir, state, []string{"HOME=" + state}, "deps", "check")
	if code == 0 || !strings.Contains(out+stderr, `unknown option "nonexistent_opt"`) {
		t.Fatalf("expected unknown option validation failure on SourceOnly AddSourceRequiresIf, got code=%d out=%s stderr=%s", code, out, stderr)
	}
}

func TestVmakeTestTimeoutPrecedenceSkipValidationAndMixedPreflight(t *testing.T) {
	state := canonicalTempDir(t)

	// 1. CLI --test-timeout overrides per-target SetTestTimeout(30), and negative --test-timeout fails.
	dir := canonicalTempDir(t)
	writeCLIFiles(t, dir, map[string]string{
		"build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("hang_test").SetKind(api.TargetBinary).SetTest(true).SetTestTimeout(30).AddFiles("hang.c")
	})
}
`,
		"hang.c": `int main(void) { for (;;) {} return 0; }
`,
	})

	_, stderr, code := runCLI(t, dir, state, []string{"HOME=" + state}, "test", "--test-timeout", "-1s")
	if code == 0 || !strings.Contains(stderr, "--test-timeout must be >= 0") {
		t.Fatalf("expected negative --test-timeout rejection, got code=%d stderr=%s", code, stderr)
	}

	_, _, code = runCLI(t, dir, state, []string{"HOME=" + state}, "test", "--test-timeout", "100ms")
	if code == 0 {
		t.Fatalf("expected timeout failure overriding SetTestTimeout(30), got code=0")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "build", "vmake-test.json"))
	if err != nil {
		t.Fatalf("read vmake-test.json: %v", err)
	}
	var rep struct {
		Status string `json:"status"`
		Tests  []struct {
			Target   string `json:"target"`
			Passed   bool   `json:"passed"`
			ExitCode int    `json:"exitCode"`
		} `json:"tests"`
	}
	if err := json.Unmarshal(raw, &rep); err != nil {
		t.Fatalf("parse vmake-test.json: %v", err)
	}
	if rep.Status != "failed" || len(rep.Tests) != 1 || rep.Tests[0].ExitCode != 124 || rep.Tests[0].Passed {
		t.Fatalf("unexpected timeout report: %+v", rep)
	}

	// 2. Non-test SetSkip, empty SetSkip(""), non-binary SetSkip, and depending on a skipped test target all fail.
	for _, tc := range []struct {
		name   string
		script string
		want   string
	}{
		{
			name: "non-test",
			script: `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetBinary).SetSkip("not a test").AddFiles("app.c")
	})
}`,
			want: "SetSkip requires SetTest(true)",
		},
		{
			name: "empty-reason",
			script: `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("t").SetKind(api.TargetBinary).SetTest(true).SetSkip("   ").AddFiles("app.c")
	})
}`,
			want: "skip reason must not be empty",
		},
		{
			name: "non-binary",
			script: `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("helper").SetKind(api.TargetStatic).SetTest(true).SetSkip("no neon").AddFiles("app.c")
	})
}`,
			want: "SetSkip requires SetKind(api.TargetBinary)",
		},
		{
			name: "depend-on-skipped",
			script: `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("t1").SetKind(api.TargetBinary).SetTest(true).SetSkip("unavailable").AddFiles("app.c")
		ctx.Target("t2").SetKind(api.TargetBinary).SetTest(true).AddDeps("t1").AddFiles("app.c")
	})
}`,
			want: "cannot depend on skipped test target",
		},
	} {
		badDir := canonicalTempDir(t)
		writeCLIFiles(t, badDir, map[string]string{
			"build.go": tc.script,
			"app.c":    `int main(void) { return 0; }` + "\n",
		})
		_, stderr, code := runCLI(t, badDir, state, []string{"HOME=" + state}, "build", "--tests")
		if code == 0 || !strings.Contains(stderr, tc.want) {
			t.Fatalf("%s: expected %q, got code=%d stderr=%s", tc.name, tc.want, code, stderr)
		}
	}

	// 3. Mixed bare-metal root + host tool package: plain vmake test fails preflight, while --package //host_tool runs host tests.
	mixedDir := canonicalTempDir(t)
	writeCLIFiles(t, mixedDir, map[string]string{
		"vmake.json":           `{"roots":["//fw"]}`,
		"configs/default.json": `{"version":"1","global":{"options":{"target_os":"none","target_triple":"arm-none-eabi"}}}`,
		"fw/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddRequires("//host_tool")
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("fw").SetKind(api.TargetVoid).SetBuildFunc(func(*api.Package) error { return nil })
	})
}
`,
		"host_tool/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.SetHostPackage(true)
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("tool_test").SetKind(api.TargetBinary).SetTest(true).AddFiles("tool_test.c")
	})
}
`,
		"host_tool/tool_test.c": `int main(void) { return 0; }
`,
	})
	out, stderr, code := runCLI(t, mixedDir, state, []string{"HOME=" + state}, "test")
	if code == 0 || !strings.Contains(out+stderr, "cannot run tests for project target") {
		t.Fatalf("expected bare-metal preflight rejection without filter, got code=%d out=%s err=%s", code, out, stderr)
	}
	out, stderr, code = runCLI(t, mixedDir, state, []string{"HOME=" + state}, "test", "--package", "//host_tool")
	if code != 0 || !strings.Contains(out, "1/1 passed") {
		t.Fatalf("expected filtered host package test to succeed, got code=%d out=%s err=%s", code, out, stderr)
	}
}
