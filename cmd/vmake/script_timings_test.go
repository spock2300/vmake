package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spock2300/vmake/internal/jsonio"
	"github.com/spock2300/vmake/pkg/buildreport"
)

func TestBuildAndTestReportsPublishScriptTimingsAndVerboseConsole(t *testing.T) {
	project := filepath.Join(canonicalTempDir(t), "script-timings-project")
	writeExtensionFile(t, filepath.Join(project, "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.AddRequires("//lib")
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("fast").SetDefault(true)
	})
	p.OnConfigureDeps(func(ctx *api.DepConfigContext) {
		if ctx.Bool("fast") {
			ctx.SetDefault("//lib", "level", 2)
		}
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetBinary).
			AddFiles("src/main.c").
			UseRequires()
		ctx.Target("smoke_test").SetKind(api.TargetBinary).SetTest(true).
			AddFiles("tests/smoke.c").
			UseRequires()
	})
}
`)
	writeExtensionFile(t, filepath.Join(project, "lib", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("level").SetDefault(1)
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("lib").SetKind(api.TargetStatic).
			AddFiles("lib.c").
			AddPublicIncludes(".")
	})
}
`)
	writeExtensionFile(t, filepath.Join(project, "lib", "lib.h"), "int lib_value(void);\n")
	writeExtensionFile(t, filepath.Join(project, "lib", "lib.c"), "#include \"lib.h\"\nint lib_value(void) { return 7; }\n")
	writeExtensionFile(t, filepath.Join(project, "src", "main.c"), "#include \"lib.h\"\nint main(void) { return lib_value() == 7 ? 0 : 1; }\n")
	writeExtensionFile(t, filepath.Join(project, "tests", "smoke.c"), "#include \"lib.h\"\nint main(void) { return lib_value() == 7 ? 0 : 1; }\n")

	// 1. Default Normal build: fast script phases (< 1s) stay quiet on console,
	//    while build/vmake-build.json records structured scriptTimings.
	stdout, stderr, code := runBuildCommand(t, project, "build")
	if code != 0 || stderr != "" {
		t.Fatalf("normal build exit=%d stderr=%q\n%s", code, stderr, stdout)
	}
	if strings.Contains(stdout, "[script-timings]") {
		t.Fatalf("expected Normal build (<1s) not to print [script-timings], got:\n%s", stdout)
	}
	var buildRep buildreport.Report
	if err := jsonio.Load(buildreport.ReportPath(project), &buildRep); err != nil {
		t.Fatalf("load vmake-build.json: %v", err)
	}
	if buildRep.ScriptTimings == nil {
		t.Fatal("vmake-build.json missing scriptTimings")
	}
	if buildRep.ScriptTimings.PackagesLoaded != 2 {
		t.Fatalf("scriptTimings.packagesLoaded = %d, want 2 (%+v)", buildRep.ScriptTimings.PackagesLoaded, buildRep.ScriptTimings)
	}
	if buildRep.ScriptTimings.ResolveMs < 0 || buildRep.ScriptTimings.CompileMs < 0 ||
		buildRep.ScriptTimings.MainMs < 0 || buildRep.ScriptTimings.OnConfigMs < 0 ||
		buildRep.ScriptTimings.OnConfigureDepsMs < 0 || buildRep.ScriptTimings.OnBuildMs < 0 {
		t.Fatalf("unexpected negative scriptTimings duration: %+v", buildRep.ScriptTimings)
	}

	// 2. Verbose build (-v): prints [script-timings] across resolve, OnConfig, OnConfigureDeps, and OnBuild.
	vStdout, vStderr, vCode := runBuildCommand(t, project, "build", "-v")
	if vCode != 0 || vStderr != "" {
		t.Fatalf("verbose build exit=%d stderr=%q\n%s", vCode, vStderr, vStdout)
	}
	for _, want := range []string{
		"[script-timings] resolve=",
		"[script-timings] OnConfig=",
		"[script-timings] OnConfigureDeps=",
		"[script-timings] OnBuild=",
	} {
		if !strings.Contains(vStdout, want) {
			t.Fatalf("verbose stdout missing %q:\n%s", want, vStdout)
		}
	}

	// 3. vmake test: publishes scriptTimings in build/vmake-test.json.
	tStdout, tStderr, tCode := runBuildCommand(t, project, "test")
	if tCode != 0 || tStderr != "" {
		t.Fatalf("vmake test exit=%d stderr=%q\n%s", tCode, tStderr, tStdout)
	}
	testRep := loadTestReport(t, project)
	if testRep.ScriptTimings == nil || testRep.ScriptTimings.PackagesLoaded != 2 {
		t.Fatalf("vmake-test.json scriptTimings = %+v, want packagesLoaded=2", testRep.ScriptTimings)
	}

	// 4. vmake inspect: remains pure JSON with zero [script-timings] output leakage.
	iStdout, iStderr, iCode := runBuildCommand(t, project, "inspect", "--no-targets")
	if iCode != 0 || iStderr != "" {
		t.Fatalf("vmake inspect exit=%d stderr=%q\n%s", iCode, iStderr, iStdout)
	}
	if strings.Contains(iStdout, "[script-timings]") {
		t.Fatalf("vmake inspect leaked [script-timings] into JSON stdout:\n%s", iStdout)
	}
	var inspDoc map[string]any
	if err := json.Unmarshal([]byte(iStdout), &inspDoc); err != nil {
		t.Fatalf("vmake inspect output is not valid JSON: %v\n%s", err, iStdout)
	}
	if _, leaked := inspDoc["scriptTimings"]; leaked {
		t.Fatalf("vmake inspect schema must not include scriptTimings: %v", inspDoc)
	}
}
