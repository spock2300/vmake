package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	iexec "github.com/spock2300/vmake/internal/exec"
	"github.com/spock2300/vmake/internal/jsonio"
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
	"github.com/spock2300/vmake/pkg/buildreport"
	"github.com/spock2300/vmake/pkg/version"
)

func TestBuildReportActualInstallsAndInvalidation(t *testing.T) {
	dir := canonicalTempDir(t)
	state, root := filepath.Join(dir, "state"), filepath.Join(dir, "project")
	writeHealthyDefinition(t, filepath.Join(state, "extensions", "fixture", "healthy", "toolchain.json"), "healthy")
	writeExtensionFile(t, filepath.Join(root, "build.go"), `package main
import ("os"; "fmt"; "github.com/spock2300/vmake/pkg/api")
func Main(p *api.Package) {
 p.OnInstall(func(c *api.InstallContext) { prefix, err := os.ReadFile("install-prefix"); if err != nil { panic(err) }; c.SetPrefix(string(prefix)) })
 p.OnConfig(func(c *api.ConfigContext) { c.Option("assets").SetType(api.OptionBool).SetDefault(true) })
 p.OnBuild(func(c *api.BuildContext) {
  c.Target("bindings").SetKind(api.TargetObject).SetPrebuilt("bindings-input")
  c.Target("runtime").SetKind(api.TargetStatic).SetPrebuilt("library-input").AddPublicIncludes("include", "@*.h")
  c.Target("firmware").SetKind(api.TargetBinary).SetPrebuilt("firmware-input").AddPostLinkOutputs("metadata.bin")
  c.Target("bundle").SetKind(api.TargetVoid).AddPostLinkOutputs("payload").SetBuildFunc(func(p *api.Package) error {
   if _, e := os.Stat("fail"); e == nil { return fmt.Errorf("fixture failure") }
   if _, e := os.Stat("change-config"); e == nil { if e := os.WriteFile("configs/default.json", []byte("{}"), 0644); e != nil { return e } }
   return os.WriteFile("payload", []byte("built bytes"), 0644)
  })
  if c.Bool("assets") { c.AddInstalls("resources", "share") }
 })
}
`)
	cfg := `{"version":"1","global":{"toolchain":"healthy"},"entries":{"//":{"options":{"assets":true}}}}`
	writeExtensionFile(t, filepath.Join(root, "configs", "default.json"), cfg)
	writeExtensionFile(t, filepath.Join(root, "configs", "plain.json"), strings.Replace(cfg, "true", "false", 1))
	writeExtensionFile(t, filepath.Join(root, "resources", "asset.elf"), "asset bytes")
	writeExtensionFile(t, filepath.Join(root, "bindings-input"), "object bytes")
	writeExtensionFile(t, filepath.Join(root, "library-input"), "library bytes")
	writeExtensionFile(t, filepath.Join(root, "firmware-input"), "firmware bytes")
	writeExtensionFile(t, filepath.Join(root, "metadata.bin"), "post-link bytes")
	writeExtensionFile(t, filepath.Join(root, "include", "api.h"), "header bytes")
	writeExtensionFile(t, filepath.Join(root, "include", "notes.txt"), "not a header")
	prefix := filepath.Join(dir, "custom-install")
	writeExtensionFile(t, filepath.Join(root, "install-prefix"), prefix)
	writeExtensionFile(t, filepath.Join(prefix, installOwnershipMarker), "vmake\n")
	writeExtensionFile(t, filepath.Join(prefix, "share", "stale.elf"), "old bytes")
	run := func(ok bool, args ...string) {
		t.Helper()
		out, err := extensionCommand(t, state, root, args...)
		if (err == nil) != ok {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
	}
	read := func() buildreport.Report {
		t.Helper()
		var report buildreport.Report
		if err := jsonio.Load(buildreport.ReportPath(root), &report); err != nil {
			t.Fatal(err)
		}
		return report
	}
	run(true, "build", "-iV")
	first := read()
	if _, err := os.Stat(filepath.Join(prefix, "share", "stale.elf")); err != nil {
		t.Fatal("fixture must retain stale destination", err)
	}
	if first.Status != "succeeded" || len(first.Artifacts) != 3 {
		t.Fatalf("%+v", first)
	}
	objectFound := false
	for _, target := range first.Targets {
		if target.Target == "bindings" {
			objectFound = true
			if target.Kind != "object" || len(target.Outputs) != 0 {
				t.Fatalf("object target published intermediate outputs: %+v", target)
			}
		}
	}
	if !objectFound {
		t.Fatal("object target was not executed")
	}
	rawReport, err := os.ReadFile(buildreport.ReportPath(root))
	if err != nil {
		t.Fatal(err)
	}
	var rawDocument struct {
		Targets []struct {
			Target  string `json:"target"`
			Kind    string `json:"kind"`
			Outputs []any  `json:"outputs"`
		} `json:"targets"`
	}
	if err := json.Unmarshal(rawReport, &rawDocument); err != nil {
		t.Fatal(err)
	}
	for _, target := range rawDocument.Targets {
		if target.Target == "bindings" && (target.Kind != "object" || target.Outputs == nil || len(target.Outputs) != 0) {
			t.Fatalf("object target outputs must be an empty JSON array: %+v", target)
		}
	}
	for _, item := range first.Artifacts {
		if strings.Contains(item.BuildPath, "stale") || item.SHA256 == "" || item.InstallPath == "" || strings.HasSuffix(item.BuildPath, ".a") || filepath.Base(item.BuildPath) == "payload" {
			t.Fatalf("%+v", item)
		}
		hash, size, err := buildreport.FileDigest(item.InstallPath)
		if err != nil || hash != item.SHA256 || size != item.Size {
			t.Fatalf("installed file identity: %+v, %v", item, err)
		}
		if strings.HasSuffix(item.BuildPath, "asset.elf") && (item.InstallPath != filepath.Join(prefix, "share", "asset.elf") || item.Target != "") {
			t.Fatalf("%+v", item)
		}
		if filepath.Base(item.BuildPath) == "metadata.bin" && (item.InstallPath != filepath.Join(prefix, "bin", "metadata.bin") || item.Target != "firmware") {
			t.Fatalf("%+v", item)
		}
	}
	run(true, "build", "-i")
	second := read()
	if second.BuildID == first.BuildID || len(second.Artifacts) != 3 {
		t.Fatalf("%+v", second)
	}
	run(true, "build")
	third := read()
	if third.Status != "succeeded" || third.Artifacts == nil || len(third.Artifacts) != 0 || len(third.Targets) == 0 {
		t.Fatalf("%+v", third)
	}
	run(true, "rebuild", "-i")
	if rebuilt := read(); rebuilt.Status != "succeeded" || len(rebuilt.Artifacts) != 3 {
		t.Fatalf("%+v", rebuilt)
	}
	run(true, "build", "-i", "--install-type", "sdk")
	sdk := read()
	if sdk.Status != "succeeded" || len(sdk.Artifacts) != 5 {
		t.Fatalf("%+v", sdk)
	}
	headerFound := false
	for _, item := range sdk.Artifacts {
		if filepath.Base(item.BuildPath) == "notes.txt" {
			t.Fatalf("filtered public include in artifacts: %+v", item)
		}
		if filepath.Base(item.BuildPath) == "api.h" {
			headerFound = true
			if item.Target != "runtime" || item.InstallPath != filepath.Join(prefix, "include", "api.h") {
				t.Fatalf("public include artifact: %+v", item)
			}
		}
	}
	if !headerFound {
		t.Fatal("public include was not recorded")
	}
	run(true, "config", "use", "plain.json")
	run(true, "build", "-i")
	plain := read()
	if plain.ConfigFile != "configs/plain.json" || len(plain.Artifacts) != 2 {
		t.Fatalf("%+v", plain)
	}
	writeExtensionFile(t, filepath.Join(root, "fail"), "")
	run(false, "build")
	failed := read()
	if failed.Status != "failed" || len(failed.Artifacts) != 0 || failed.BuildID == plain.BuildID {
		t.Fatalf("%+v", failed)
	}
	if err := os.Remove(filepath.Join(root, "fail")); err != nil {
		t.Fatal(err)
	}
	run(true, "config", "use", "default.json")
	writeExtensionFile(t, filepath.Join(root, "change-config"), "")
	run(false, "build")
	if changed := read(); changed.Status != "failed" || !strings.Contains(changed.Error, "configuration changed") {
		t.Fatalf("%+v", changed)
	}
	run(true, "distclean")
	if _, err := os.Stat(buildreport.ReportPath(root)); !os.IsNotExist(err) {
		t.Fatalf("report survived clean: %v", err)
	}
}

func TestBuildReportNeverSucceedsBeforeCompletion(t *testing.T) {
	for _, failure := range []error{context.Canceled, errors.New("failed"), nil} {
		r := &buildreport.Report{Root: canonicalTempDir(t), Status: "running"}
		result := failure
		r.Finish(&result)
		if result == nil || r.Status == "succeeded" {
			t.Fatalf("%+v / %v", r, result)
		}
		if errors.Is(failure, context.Canceled) && (r.Status != "cancelled" || r.Error != "build cancelled") {
			t.Fatalf("cancelled report = %+v", r)
		}
		data, err := os.ReadFile(buildreport.ReportPath(r.Root))
		if err != nil {
			t.Fatal(err)
		}
		var saved buildreport.Report
		if err := json.Unmarshal(data, &saved); err != nil {
			t.Fatal(err)
		}
		if saved.Status != r.Status || len(saved.Artifacts) != 0 || saved.Diagnostics == nil {
			t.Fatalf("%+v", saved)
		}
	}
}

func TestBuildReportPanicCannotPublishSuccess(t *testing.T) {
	r := &buildreport.Report{Root: canonicalTempDir(t), Completed: true}
	func() {
		defer func() {
			if recover() == nil {
				t.Error("panic was swallowed")
			}
		}()
		var err error
		defer r.Finish(&err)
		panic("unexpected interruption")
	}()
	var saved buildreport.Report
	if err := jsonio.Load(buildreport.ReportPath(r.Root), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Status != "failed" || len(saved.Artifacts) != 0 {
		t.Fatalf("%+v", saved)
	}
}

func runBuildCommand(t *testing.T, projectDir string, args ...string) (string, string, int) {
	t.Helper()
	return runBuildCommandEnv(t, projectDir, nil, args...)
}

func runBuildCommandEnv(t *testing.T, projectDir string, extraEnv []string, args ...string) (string, string, int) {
	t.Helper()
	env := append([]string{"VMAKE_CACHE=" + canonicalTempDir(t)}, extraEnv...)
	return runCLI(t, projectDir, canonicalTempDir(t), env, args...)
}

func writeBuildReportProject(t *testing.T, source string) string {
	t.Helper()
	project := filepath.Join(canonicalTempDir(t), "scratch")
	writeExtensionFile(t, filepath.Join(project, "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetBinary).AddFiles("src/main.c")
	})
}
`)
	writeExtensionFile(t, filepath.Join(project, "src", "main.c"), source)
	return project
}

func loadBuildReport(t *testing.T, project string) buildreport.Report {
	t.Helper()
	var report buildreport.Report
	if err := jsonio.Load(buildreport.ReportPath(project), &report); err != nil {
		t.Fatal(err)
	}
	return report
}

func TestBuildReportV2Success(t *testing.T) {
	project := writeBuildReportProject(t, "int main(void) { return 0; }\n")
	stdout, stderr, code := runBuildCommand(t, project, "build")
	if code != 0 || stderr != "" {
		t.Fatalf("build exit = %d, stderr = %q", code, stderr)
	}
	if !strings.Contains(stdout, "Build succeeded: ") {
		t.Fatalf("success stdout changed:\n%s", stdout)
	}
	report := loadBuildReport(t, project)
	if report.SchemaVersion != 2 || report.Status != "succeeded" || report.Error != "" {
		t.Fatalf("report = %+v", report)
	}
	if report.VMakeVersion != version.Version || report.VMakeCommit != version.GitCommit {
		t.Fatalf("vmake provenance = %q/%q, want %q/%q", report.VMakeVersion, report.VMakeCommit, version.Version, version.GitCommit)
	}
	if report.DurationMs <= 0 {
		t.Fatalf("durationMs = %d", report.DurationMs)
	}
	if report.Diagnostics == nil || len(report.Diagnostics) != 0 {
		t.Fatalf("diagnostics = %#v, want []", report.Diagnostics)
	}
	if report.BuildID == "" || report.Root != project || report.Optimization == "" || report.Toolchain == "" || len(report.Targets) == 0 {
		t.Fatalf("v1 fields lost: %+v", report)
	}
	if report.Command != buildreport.CommandBuild {
		t.Fatalf("command = %q, want %q", report.Command, buildreport.CommandBuild)
	}
	if len(report.Global) == 0 || report.Global["toolchain"] != report.Toolchain {
		t.Fatalf("global identity = %+v (toolchain %q)", report.Global, report.Toolchain)
	}
	if report.Tests == nil || len(report.Tests) != 0 {
		t.Fatalf("tests = %#v, want []", report.Tests)
	}
	if report.Summary == nil {
		t.Fatal("successful report has no summary")
	}
	summary := report.Summary
	if summary.TargetsTotal != 1 || summary.TargetsBuilt != 1 || summary.TargetsUpToDate != 0 || summary.TargetsFailed != 0 ||
		summary.TestsFound != 0 || summary.TestsPassed != 0 || summary.TestsFailed != 0 ||
		summary.FilesCompiled != 1 || summary.FilesLinked != 1 || summary.ArtifactsInstalled != 0 ||
		!slices.Equal(summary.ChangedFiles, []string{"//:src/main.c"}) {
		t.Fatalf("summary = %+v", summary)
	}
	if summary.Callbacks != 0 || summary.NoOp {
		t.Fatalf("compiled build reported callbacks/no-op: %+v", summary)
	}
	if summary.DurationMs <= 0 || summary.DurationMs != report.DurationMs {
		t.Fatalf("summary duration = %d, report duration = %d", summary.DurationMs, report.DurationMs)
	}
	if len(report.Targets) != 1 || report.Targets[0].Status != build.TargetStatusBuilt || report.Targets[0].DurationMs < 0 {
		t.Fatalf("target result = %+v", report.Targets)
	}
	if !strings.Contains(stdout, "Build succeeded: 1 targets (1 built, 0 up to date), 1 compiled, 1 linked, 0 installed in ") ||
		!strings.Contains(stdout, "(buildId="+report.BuildID+")") {
		t.Fatalf("success summary line missing or wrong:\n%s", stdout)
	}
	raw, err := os.ReadFile(buildreport.ReportPath(project))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"diagnostics": []`) {
		t.Fatalf("success report diagnostics are not an empty JSON array:\n%s", raw)
	}
}

func TestBuildReportV2CompileFailure(t *testing.T) {
	project := writeBuildReportProject(t, "int main(void) {\n\tint value = ;\n\treturn value;\n}\n")
	writeExtensionFile(t, filepath.Join(project, "configs", "default.json"), `{"version":"1","global":{"options":{"optimization":"2","debug_info":"off","assertions":"off"}}}`)
	stdout, stderr, code := runBuildCommand(t, project, "build")
	if code != 1 {
		t.Fatalf("build exit = %d, want 1 (stdout %q, stderr %q)", code, stdout, stderr)
	}
	report := loadBuildReport(t, project)
	if report.SchemaVersion != 2 || report.Status != "failed" {
		t.Fatalf("report = %+v", report)
	}
	if report.Error == "" || len(report.Error) >= 300 || strings.Contains(report.Error, "\n") || strings.Contains(report.Error, " -I") {
		t.Fatalf("concise error = %q", report.Error)
	}
	if !strings.Contains(report.Error, "src/main.c:2:") {
		t.Fatalf("error does not point at the source: %q", report.Error)
	}
	if len(report.Diagnostics) != 1 {
		t.Fatalf("diagnostics = %+v", report.Diagnostics)
	}
	diagnostic := report.Diagnostics[0]
	if diagnostic.Severity != "error" || diagnostic.Code != "VMAKE_E_COMPILE" ||
		diagnostic.File != "src/main.c" || diagnostic.Line != 2 || diagnostic.Column == 0 {
		t.Fatalf("diagnostic = %+v", diagnostic)
	}
	if diagnostic.Package != "//" || diagnostic.Target != "//:app" || diagnostic.Message == "" {
		t.Fatalf("diagnostic context = %+v", diagnostic)
	}
	if strings.Count(stderr, "error: expected expression") != 1 {
		t.Fatalf("compiler diagnostic on stderr %d times:\n%s", strings.Count(stderr, "error: expected expression"), stderr)
	}
	lines := strings.Split(strings.TrimSuffix(stderr, "\n"), "\n")
	final := lines[len(lines)-1]
	if !strings.HasPrefix(final, "Error: ") {
		t.Fatalf("final stderr line = %q", final)
	}
	summarized := strings.TrimPrefix(final, "Error: ")
	if summarized != report.Error || len(summarized) >= 300 {
		t.Fatalf("final line %q != report error %q", summarized, report.Error)
	}
	if report.Toolchain == "" || len(report.Global) == 0 || report.Global[api.ToolchainOptionName] != report.Toolchain {
		t.Fatalf("failure identity = %+v (toolchain %q)", report.Global, report.Toolchain)
	}
	if report.Optimization != "2" || report.DebugInfo || report.Assertions || report.ConfigFile != "configs/default.json" {
		t.Fatalf("failure identity ignored the selected config: axes %+v, configFile %q", report, report.ConfigFile)
	}
	wantDatabase := filepath.Join(project, "build", "compile_commands.json")
	if report.CompileDatabase != wantDatabase {
		t.Fatalf("compileDatabase = %q, want %q", report.CompileDatabase, wantDatabase)
	}
	if _, err := os.Stat(report.CompileDatabase); err != nil {
		t.Fatalf("compile database missing: %v", err)
	}
	if len(report.Targets) != 0 || len(report.Artifacts) != 0 || report.Summary == nil {
		t.Fatalf("failed build report lost its partial summary: %+v", report)
	}
	if summary := report.Summary; summary.TargetsTotal != 0 || summary.TargetsBuilt != 0 ||
		summary.TargetsUpToDate != 0 || summary.TargetsFailed != 1 || summary.FilesLinked != 0 ||
		summary.ArtifactsInstalled != 0 {
		t.Fatalf("partial failure summary = %+v", summary)
	}
	if report.CompileDatabase == "" || len(report.Packages) == 0 {
		t.Fatalf("failed build report lost partial identity: %+v", report)
	}
}

func writeTwoTargetBuildReportProject(t *testing.T, firstSource, secondSource string) string {
	t.Helper()
	project := filepath.Join(canonicalTempDir(t), "partial-failure")
	writeExtensionFile(t, filepath.Join(project, "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("first").SetKind(api.TargetBinary).AddFiles("src/first.c")
		ctx.Target("second").SetKind(api.TargetBinary).AddFiles("src/second.c")
	})
}
`)
	writeExtensionFile(t, filepath.Join(project, "src", "first.c"), firstSource)
	writeExtensionFile(t, filepath.Join(project, "src", "second.c"), secondSource)
	return project
}

func TestBuildReportPartialMultiUnitKeepsPackageValues(t *testing.T) {
	project := canonicalTempDir(t)
	writeExtensionFile(t, filepath.Join(project, "vmake.json"), `{"roots":["//a","//b"]}`)
	writeExtensionFile(t, filepath.Join(project, "configs/default.json"), `{"units":{"a":{"root":"//a"},"b":{"root":"//b"}}}`)
	for _, name := range []string{"a", "b"} {
		writeExtensionFile(t, filepath.Join(project, name, "build.go"), fmt.Sprintf(`package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
 p.OnConfig(func(c *api.ConfigContext) { c.Option("label").SetDefault(%q) })
 p.OnBuild(func(c *api.BuildContext) { c.Target("app").SetKind(api.TargetBinary).AddFiles("main.c") })
}`, name))
	}
	writeExtensionFile(t, filepath.Join(project, "a/main.c"), "int main(void) {return 0;}\n")
	writeExtensionFile(t, filepath.Join(project, "b/main.c"), "#error partial_build_test\n")
	_, stderr, code := runBuildCommand(t, project, "build")
	if code != 1 || !strings.Contains(stderr, "partial_build_test") {
		t.Fatalf("code=%d stderr=%s", code, stderr)
	}
	packages := loadBuildReport(t, project).Packages
	for _, name := range []string{"a", "b"} {
		if got := packages[name+"://"+name]["label"]; got != name {
			t.Errorf("%s package label = %v, want %s", name, got, name)
		}
	}
}

func TestBuildReportPartialFailureKeepsCompletedTargets(t *testing.T) {
	project := writeTwoTargetBuildReportProject(t,
		"int main(void) { return 0; }\n",
		"int main(void) {\n\tint value = ;\n\treturn value;\n}\n")
	stdout, stderr, code := runBuildCommand(t, project, "build")
	if code != 1 {
		t.Fatalf("build exit = %d, want 1 (stdout %q, stderr %q)", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "Build failed: src/second.c:2:") {
		t.Fatalf("failure summary missing:\n%s", stdout)
	}
	report := loadBuildReport(t, project)
	if report.Status != "failed" || len(report.Diagnostics) != 1 {
		t.Fatalf("report = %+v", report)
	}
	diagnostic := report.Diagnostics[0]
	if diagnostic.Code != "VMAKE_E_COMPILE" || diagnostic.File != "src/second.c" ||
		diagnostic.Line != 2 || diagnostic.Target != "//:second" {
		t.Fatalf("diagnostic = %+v", diagnostic)
	}
	if len(report.Targets) != 1 || report.Targets[0].Target != "first" || report.Targets[0].Status != build.TargetStatusBuilt {
		t.Fatalf("completed targets = %+v", report.Targets)
	}
	if len(report.Artifacts) != 0 {
		t.Fatalf("failed build kept artifacts: %+v", report.Artifacts)
	}
	summary := report.Summary
	if summary == nil || summary.TargetsTotal != 1 || summary.TargetsBuilt != 1 ||
		summary.TargetsUpToDate != 0 || summary.TargetsFailed != 1 ||
		summary.FilesCompiled < 1 || summary.FilesLinked != 1 || summary.ArtifactsInstalled != 0 {
		t.Fatalf("partial summary = %+v", summary)
	}
	if !slices.Contains(summary.ChangedFiles, "//:src/first.c") {
		t.Fatalf("partial changed files = %v", summary.ChangedFiles)
	}
	if report.Toolchain == "" || len(report.Global) == 0 ||
		report.Global[api.ToolchainOptionName] != report.Toolchain ||
		len(report.Packages) == 0 || report.Packages["//"] == nil {
		t.Fatalf("partial identity = %+v (toolchain %q)", report.Global, report.Toolchain)
	}
	wantDatabase := filepath.Join(project, "build", "compile_commands.json")
	if report.CompileDatabase != wantDatabase {
		t.Fatalf("compileDatabase = %q, want %q", report.CompileDatabase, wantDatabase)
	}
	if _, err := os.Stat(report.CompileDatabase); err != nil {
		t.Fatalf("compile database missing: %v", err)
	}
	if !strings.Contains(stderr, "error: expected expression") {
		t.Fatalf("raw diagnostic missing from stderr:\n%s", stderr)
	}
}

func TestBuildReportKeepGoingKeepsBothDiagnostics(t *testing.T) {
	project := writeTwoTargetBuildReportProject(t,
		"int main(void) {\n\tint first = ;\n\treturn first;\n}\n",
		"int main(void) {\n\tint second = ;\n\treturn second;\n}\n")
	stdout, stderr, code := runBuildCommand(t, project, "build", "-k")
	if code != 1 {
		t.Fatalf("build -k exit = %d, want 1 (stdout %q, stderr %q)", code, stdout, stderr)
	}
	report := loadBuildReport(t, project)
	if report.Status != "failed" || len(report.Diagnostics) != 2 {
		t.Fatalf("keep-going report = %+v", report)
	}
	failedTargets := map[string]bool{}
	for _, diagnostic := range report.Diagnostics {
		if diagnostic.Code != "VMAKE_E_COMPILE" || diagnostic.File == "" || diagnostic.Line != 2 {
			t.Fatalf("keep-going diagnostic = %+v", diagnostic)
		}
		failedTargets[diagnostic.Target] = true
	}
	if !failedTargets["//:first"] || !failedTargets["//:second"] {
		t.Fatalf("keep-going targets = %v", failedTargets)
	}
	if len(report.Targets) != 0 || len(report.Artifacts) != 0 {
		t.Fatalf("keep-going report invented completed work: %+v", report)
	}
	if report.Summary == nil || report.Summary.TargetsFailed != 2 || report.Summary.TargetsBuilt != 0 {
		t.Fatalf("keep-going summary = %+v", report.Summary)
	}
}

func TestBuildReportKeepGoingKeepsLaterSuccess(t *testing.T) {
	project := writeTwoTargetBuildReportProject(t,
		"int main(void) {\n\tint first = ;\n\treturn first;\n}\n",
		"int main(void) { return 0; }\n")
	_, _, code := runBuildCommand(t, project, "build", "-k")
	if code != 1 {
		t.Fatalf("build -k exit = %d, want 1", code)
	}
	report := loadBuildReport(t, project)
	if report.Status != "failed" || len(report.Diagnostics) != 1 || report.Diagnostics[0].Target != "//:first" {
		t.Fatalf("keep-going report = %+v", report)
	}
	if len(report.Targets) != 1 || report.Targets[0].Target != "second" || report.Targets[0].Status != build.TargetStatusBuilt {
		t.Fatalf("keep-going completed targets = %+v", report.Targets)
	}
	if report.Summary == nil || report.Summary.TargetsBuilt != 1 || report.Summary.TargetsFailed != 1 ||
		report.Summary.FilesLinked != 1 {
		t.Fatalf("keep-going summary = %+v", report.Summary)
	}
}

func TestBuildReportV2LinkFailure(t *testing.T) {
	project := writeBuildReportProject(t, "extern int missing_function(void);\nint main(void) { return missing_function(); }\n")
	_, stderr, code := runBuildCommand(t, project, "build")
	if code != 1 {
		t.Fatalf("build exit = %d, want 1 (stderr %q)", code, stderr)
	}
	report := loadBuildReport(t, project)
	if report.Status != "failed" || len(report.Diagnostics) != 1 {
		t.Fatalf("report = %+v", report)
	}
	diagnostic := report.Diagnostics[0]
	if diagnostic.Code != "VMAKE_E_LINK" || diagnostic.Severity != "error" {
		t.Fatalf("link diagnostic = %+v", diagnostic)
	}
	if runtime.GOOS != "darwin" {
		if filepath.Base(diagnostic.File) != "main.c" || diagnostic.Line != 2 {
			t.Fatalf("link diagnostic = %+v", diagnostic)
		}
		if !strings.Contains(diagnostic.Message, "undefined reference to") || !strings.Contains(diagnostic.Message, "missing_function") {
			t.Fatalf("link diagnostic message = %q", diagnostic.Message)
		}
	}
	if diagnostic.Package != "//" || diagnostic.Target != "//:app" || diagnostic.Message == "" {
		t.Fatalf("link context = %+v", diagnostic)
	}
	if report.Error == "" || len(report.Error) >= 300 || strings.Contains(report.Error, "\n") {
		t.Fatalf("link summary = %q", report.Error)
	}
	if runtime.GOOS != "darwin" {
		if !strings.Contains(report.Error, "undefined reference to") || !strings.Contains(report.Error, "missing_function") {
			t.Fatalf("link summary does not name the unresolved symbol: %q", report.Error)
		}
	}
	if strings.Contains(report.Error, "/object/") || strings.Contains(report.Error, filepath.Join(project, "build")) {
		t.Fatalf("link summary leaked build-key paths: %q", report.Error)
	}
}

func TestBuildReportV2ScriptError(t *testing.T) {
	project := filepath.Join(canonicalTempDir(t), "scratch")
	writeExtensionFile(t, filepath.Join(project, "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Bool("definitely_not_an_option")
	})
}
`)
	_, stderr, code := runBuildCommand(t, project, "build")
	if code != 1 {
		t.Fatalf("build exit = %d, want 1 (stderr %q)", code, stderr)
	}
	report := loadBuildReport(t, project)
	if report.Status != "failed" || len(report.Diagnostics) != 1 {
		t.Fatalf("report = %+v", report)
	}
	diagnostic := report.Diagnostics[0]
	if diagnostic.Code != "VMAKE_E_SCRIPT" || diagnostic.Severity != "error" || diagnostic.Package != "//" {
		t.Fatalf("script diagnostic = %+v", diagnostic)
	}
	if !strings.Contains(diagnostic.Message, "unknown option") || report.Error != diagnostic.Message {
		t.Fatalf("script summary = %q / %q", report.Error, diagnostic.Message)
	}
	if report.Toolchain == "" || report.Optimization == "" || len(report.Global) == 0 {
		t.Fatalf("script failure identity = %+v (toolchain %q, optimization %q)", report.Global, report.Toolchain, report.Optimization)
	}
	if report.CompileDatabase != "" {
		t.Fatalf("script failure before target execution recorded compileDatabase %q", report.CompileDatabase)
	}
	if len(report.Targets) != 0 || len(report.Artifacts) != 0 || report.Summary != nil {
		t.Fatalf("script failure invented results: %+v", report)
	}
	raw, err := os.ReadFile(buildreport.ReportPath(project))
	if err != nil {
		t.Fatal(err)
	}
	var rawDocument struct {
		Summary *buildreport.Summary `json:"summary"`
	}
	if err := json.Unmarshal(raw, &rawDocument); err != nil {
		t.Fatal(err)
	}
	if rawDocument.Summary != nil || strings.Contains(string(raw), `"noOp"`) {
		t.Fatalf("pre-scheduling script failure claims a summary/no-op:\n%s", raw)
	}
	lines := strings.Split(strings.TrimSuffix(stderr, "\n"), "\n")
	if !strings.HasPrefix(lines[len(lines)-1], "Error: ") {
		t.Fatalf("final stderr line = %q", lines[len(lines)-1])
	}
}

func TestBuildFailureDetails(t *testing.T) {
	commandErr := &iexec.CommandError{
		Command: "gcc -c src/main.c",
		Output:  "src/main.c:7:3: warning: unused variable\nsrc/main.c:9:11: error: expected ';' before '}' token\n",
		Err:     errors.New("exit status 1"),
	}
	targetErr := &build.TargetError{Target: "firmware:firmware", Stage: "compile", Err: commandErr}
	diagnostics, summary := buildreport.FailureDetails(targetErr)
	if len(diagnostics) != 2 {
		t.Fatalf("diagnostics = %+v", diagnostics)
	}
	if diagnostics[0].Severity != "warning" || diagnostics[0].Line != 7 || diagnostics[0].Column != 3 {
		t.Fatalf("warning diagnostic = %+v", diagnostics[0])
	}
	errorDiagnostic := diagnostics[1]
	if errorDiagnostic.Code != "VMAKE_E_COMPILE" || errorDiagnostic.File != "src/main.c" || errorDiagnostic.Line != 9 ||
		errorDiagnostic.Column != 11 || errorDiagnostic.Package != "firmware" || errorDiagnostic.Target != "firmware:firmware" {
		t.Fatalf("error diagnostic = %+v", errorDiagnostic)
	}
	if summary != "src/main.c:9:11: expected ';' before '}' token" {
		t.Fatalf("summary = %q", summary)
	}

	fallback := &build.TargetError{Target: "app", Stage: "link", Err: &iexec.CommandError{Command: "ld", Output: "collect2: fatal: cannot find ld\n", Err: errors.New("exit status 1")}}
	diagnostics, summary = buildreport.FailureDetails(fallback)
	if len(diagnostics) != 1 || diagnostics[0].Code != "VMAKE_E_LINK" || diagnostics[0].Severity != "error" ||
		diagnostics[0].Message != "collect2: fatal: cannot find ld" || diagnostics[0].Package != "app" || diagnostics[0].Target != "app" {
		t.Fatalf("fallback = %+v", diagnostics)
	}
	if summary != "collect2: fatal: cannot find ld" {
		t.Fatalf("fallback summary = %q", summary)
	}

	scriptErr := &api.BuildScriptError{Package: "firmware", Op: "Bool", Err: errors.New(`unknown option "nope"`)}
	diagnostics, summary = buildreport.FailureDetails(scriptErr)
	if len(diagnostics) != 1 || diagnostics[0].Code != "VMAKE_E_SCRIPT" || diagnostics[0].Package != "firmware" {
		t.Fatalf("script = %+v", diagnostics)
	}
	if summary != `package firmware: Bool: unknown option "nope"` {
		t.Fatalf("script summary = %q", summary)
	}

	diagnostics, summary = buildreport.FailureDetails(context.Canceled)
	if len(diagnostics) != 0 || summary != "build cancelled" {
		t.Fatalf("cancellation = %+v / %q", diagnostics, summary)
	}

	long := strings.Repeat("x", 500)
	diagnostics, summary = buildreport.FailureDetails(errors.New(long + "\nsecond line"))
	if len(diagnostics) != 0 || len(summary) >= 300 || strings.HasSuffix(summary, "second line") {
		t.Fatalf("long summary = %q", summary)
	}

	longPath := "/tmp/" + strings.Repeat("object-hash", 40) + "/main.o"
	symbolFallback := &build.TargetError{Target: "firmware:app", Stage: "link", Err: &iexec.CommandError{
		Command: "ld",
		Output:  longPath + ": in function `call':\n/usr/bin/ld: main.o: undefined reference to `wanted_symbol'\ncollect2: error: ld returned 1 exit status\n",
		Err:     errors.New("exit status 1"),
	}}
	diagnostics, summary = buildreport.FailureDetails(symbolFallback)
	if len(diagnostics) != 1 || diagnostics[0].Code != "VMAKE_E_LINK" || diagnostics[0].File != "" ||
		!strings.Contains(diagnostics[0].Message, "undefined reference to `wanted_symbol'") {
		t.Fatalf("symbol fallback = %+v", diagnostics)
	}
	if summary != "/usr/bin/ld: main.o: undefined reference to `wanted_symbol'" {
		t.Fatalf("symbol fallback summary = %q", summary)
	}

	errorFallback := &build.TargetError{Target: "firmware:app", Stage: "link", Err: &iexec.CommandError{
		Command: "ld",
		Output:  longPath + ": cannot open\ncollect2: error: ld returned 1 exit status\n",
		Err:     errors.New("exit status 1"),
	}}
	diagnostics, summary = buildreport.FailureDetails(errorFallback)
	if len(diagnostics) != 1 || summary != "collect2: error: ld returned 1 exit status" {
		t.Fatalf("error fallback = %+v / %q", diagnostics, summary)
	}
}

func TestGNUDiagnosticsParsesLinkerSymbols(t *testing.T) {
	output := strings.Join([]string{
		"/usr/bin/ld: /tmp/build/key/object/hash/main.o: in function `call':",
		"/tmp/project/src/main.c:15: undefined reference to `missing_symbol'",
		"src/generated.c:9:(.text.call+0x5): undefined reference to `other_symbol'",
		"src/duplicate.c:7: multiple definition of `duplicate_symbol'",
		"collect2: error: ld returned 1 exit status",
	}, "\n")
	diagnostics := buildreport.ParseGNUDiagnostics(output)
	if len(diagnostics) != 3 {
		t.Fatalf("diagnostics = %+v", diagnostics)
	}
	for i, want := range []struct {
		file    string
		line    int
		message string
	}{
		{"/tmp/project/src/main.c", 15, "undefined reference to `missing_symbol'"},
		{"src/generated.c", 9, "undefined reference to `other_symbol'"},
		{"src/duplicate.c", 7, "multiple definition of `duplicate_symbol'"},
	} {
		got := diagnostics[i]
		if got.Severity != "error" || got.Code != "" || got.Column != 0 || got.File != want.file || got.Line != want.line || got.Message != want.message {
			t.Fatalf("diagnostic %d = %+v, want file %q line %d message %q", i, got, want.file, want.line, want.message)
		}
	}
}

func TestBuildFailureDetailsLinkerDiagnostic(t *testing.T) {
	output := strings.Join([]string{
		"/usr/bin/ld: /tmp/build/key/object/hash/main.o: in function `call':",
		"/tmp/project/src/main.c:15:(.text.call+0x5): undefined reference to `missing_symbol'",
		"collect2: error: ld returned 1 exit status",
	}, "\n")
	targetErr := &build.TargetError{Target: "firmware:app", Stage: "link", Err: &iexec.CommandError{Command: "gcc", Output: output, Err: errors.New("exit status 1")}}
	diagnostics, summary := buildreport.FailureDetails(targetErr)
	if len(diagnostics) != 1 {
		t.Fatalf("diagnostics = %+v", diagnostics)
	}
	diagnostic := diagnostics[0]
	if diagnostic.Code != "VMAKE_E_LINK" || diagnostic.Severity != "error" ||
		diagnostic.File != "/tmp/project/src/main.c" || diagnostic.Line != 15 ||
		diagnostic.Package != "firmware" || diagnostic.Target != "firmware:app" ||
		diagnostic.Message != "undefined reference to `missing_symbol'" {
		t.Fatalf("diagnostic = %+v", diagnostic)
	}
	if summary != "/tmp/project/src/main.c:15: undefined reference to `missing_symbol'" {
		t.Fatalf("summary = %q", summary)
	}
}

func TestBuildReportFinishV2(t *testing.T) {
	root := canonicalTempDir(t)
	report := &buildreport.Report{
		SchemaVersion: 2,
		Root:          root,
		Status:        "running",
		Started:       time.Now().Add(-25 * time.Millisecond).UTC().Format(time.RFC3339Nano),
		Artifacts:     []buildreport.Artifact{{Package: "stale"}},
	}
	var result error = &build.TargetError{
		Target: "firmware:firmware",
		Stage:  "compile",
		Err:    &iexec.CommandError{Command: "gcc", Output: "src/main.c:4:2: error: boom\n", Err: errors.New("exit status 1")},
	}
	report.Finish(&result)
	if report.Status != "failed" || report.Error != "src/main.c:4:2: boom" || len(report.Diagnostics) != 1 || report.DurationMs <= 0 {
		t.Fatalf("report = %+v", report)
	}
	if len(report.Artifacts) != 0 {
		t.Fatalf("failed report kept artifacts: %+v", report.Artifacts)
	}
	var targetErr *build.TargetError
	if !errors.As(result, &targetErr) {
		t.Fatalf("finish dropped the error tree: %v", result)
	}
	var saved buildreport.Report
	if err := jsonio.Load(buildreport.ReportPath(root), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.SchemaVersion != 2 || saved.Status != "failed" || saved.Error != report.Error || len(saved.Diagnostics) != 1 {
		t.Fatalf("saved report = %+v", saved)
	}
	if saved.DurationMs <= 0 {
		t.Fatalf("saved duration = %d", saved.DurationMs)
	}
}

func TestBuildReportPartialFailureNeverNoOp(t *testing.T) {
	root := canonicalTempDir(t)
	report := &buildreport.Report{
		SchemaVersion: 2,
		Root:          root,
		Status:        "running",
		Started:       time.Now().Add(-25 * time.Millisecond).UTC().Format(time.RFC3339Nano),
	}
	result := &BuildResult{
		Targets:      []build.TargetResult{},
		GlobalValues: map[string]any{"optimization": "0", "toolchain": "host"},
		TcName:       "host",
		Axes:         api.ResolveBuildAxes(nil),
	}
	failure := &build.TargetError{
		Target: "cmake-cfail:cmake_build",
		Stage:  "link",
		Err:    &api.BuildScriptError{Package: "cmake-cfail", Op: "CMakeConfigure", Err: errors.New("configure exploded: missing foo dependency")},
	}
	report.Partial(reportFacts(&RuntimeContext{}, result), failure)
	if report.Summary == nil {
		t.Fatal("partial failure lost its summary")
	}
	if report.Summary.NoOp {
		t.Fatalf("partial failure summary claims no-op: %+v", report.Summary)
	}
	if report.Summary.TargetsFailed != 1 {
		t.Fatalf("partial failure targetsFailed = %d, want 1", report.Summary.TargetsFailed)
	}
	var finishErr error = failure
	report.Finish(&finishErr)
	if report.Status != "failed" || report.Summary == nil || report.Summary.NoOp {
		t.Fatalf("finished report = %+v (summary %+v)", report, report.Summary)
	}
	var saved buildreport.Report
	if err := jsonio.Load(buildreport.ReportPath(root), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Summary == nil || saved.Summary.NoOp || saved.Summary.TargetsFailed != 1 {
		t.Fatalf("saved failure summary = %+v", saved.Summary)
	}
}

func TestBuildReportFinishFailedSummaryNeverNoOp(t *testing.T) {
	root := canonicalTempDir(t)
	report := &buildreport.Report{
		SchemaVersion: 2,
		Root:          root,
		Status:        "running",
		Started:       time.Now().Add(-25 * time.Millisecond).UTC().Format(time.RFC3339Nano),
		Summary:       &buildreport.Summary{TargetsTotal: 1, TargetsUpToDate: 1, NoOp: true},
	}
	var result error = errors.New("failure after results were collected")
	report.Finish(&result)
	if report.Status != "failed" || report.Summary == nil || report.Summary.NoOp {
		t.Fatalf("finished report = %+v (summary %+v)", report, report.Summary)
	}
	raw, err := os.ReadFile(buildreport.ReportPath(root))
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		Status  string               `json:"status"`
		Summary *buildreport.Summary `json:"summary"`
	}
	if err := json.Unmarshal(raw, &document); err != nil {
		t.Fatal(err)
	}
	if document.Status != "failed" || document.Summary == nil || document.Summary.NoOp {
		t.Fatalf("saved failure document = %+v (summary %+v)", document, document.Summary)
	}
}

func TestBuildReportFailedTargetNeverNoOp(t *testing.T) {
	project := filepath.Join(canonicalTempDir(t), "target-failure")
	writeExtensionFile(t, filepath.Join(project, "build.go"), `package main

import (
	"fmt"

	"github.com/spock2300/vmake/pkg/api"
)

func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("task").SetKind(api.TargetVoid).SetBuildFunc(func(pkg *api.Package) error {
			return fmt.Errorf("target callback exploded")
		})
	})
}
`)
	stdout, stderr, code := runBuildCommand(t, project, "build")
	if code != 1 {
		t.Fatalf("build exit = %d, want 1 (stdout %q, stderr %q)", code, stdout, stderr)
	}
	report := loadBuildReport(t, project)
	if report.Status != "failed" {
		t.Fatalf("failure report = %+v", report)
	}
	summary := report.Summary
	if summary == nil || summary.NoOp || summary.TargetsFailed != 1 {
		t.Fatalf("failed target summary = %+v", summary)
	}
	if len(report.Targets) != 0 {
		t.Fatalf("failed target was recorded as completed: %+v", report.Targets)
	}
}

func TestBuildReportCMakeConfigureFailureNeverNoOp(t *testing.T) {
	for _, tool := range []string{"cmake", "ninja"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not available: %v", tool, err)
		}
	}
	project := filepath.Join(canonicalTempDir(t), "cmake-fail")
	writeExtensionFile(t, filepath.Join(project, "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("cmake_build").SetKind(api.TargetVoid).SetBuildFunc(func(pkg *api.Package) error {
			ctx.CMakeConfigure("-G", "Ninja")
			return nil
		})
	})
}
`)
	writeExtensionFile(t, filepath.Join(project, "CMakeLists.txt"), `cmake_minimum_required(VERSION 3.16)
project(CMakeFail LANGUAGES NONE)
message(FATAL_ERROR "configure exploded: missing foo dependency")
`)
	stdout, stderr, code := runBuildCommand(t, project, "build")
	if code != 1 {
		t.Fatalf("build exit = %d, want 1 (stdout %q, stderr %q)", code, stdout, stderr)
	}
	report := loadBuildReport(t, project)
	if report.Status != "failed" || report.Summary == nil {
		t.Fatalf("cmake failure report = %+v", report)
	}
	if report.Summary.NoOp {
		t.Fatalf("cmake configure failure claims no-op: %+v", report.Summary)
	}
	if report.Summary.ExternalStages != 1 {
		t.Fatalf("cmake configure failure external stages = %d, want 1", report.Summary.ExternalStages)
	}
	if !strings.Contains(report.Error, "CMakeConfigure") || len(report.Diagnostics) == 0 {
		t.Fatalf("cmake configure failure lost its diagnostic: error %q, diagnostics %+v", report.Error, report.Diagnostics)
	}
}

func TestBuildReportCMakeOnlyExternalStages(t *testing.T) {
	for _, tool := range []string{"cmake", "ninja"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not available: %v", tool, err)
		}
	}
	project := filepath.Join(canonicalTempDir(t), "cmake-only")
	writeExtensionFile(t, filepath.Join(project, "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("external").SetKind(api.TargetVoid).SetBuildFunc(func(pkg *api.Package) error {
			ctx.CMakeConfigure("-G", "Ninja")
			ctx.CMakeBuild()
			return nil
		})
	})
}
`)
	writeExtensionFile(t, filepath.Join(project, "CMakeLists.txt"), `cmake_minimum_required(VERSION 3.16)
project(CMakeOnly LANGUAGES NONE)
add_custom_target(work ALL COMMAND ${CMAKE_COMMAND} -E touch "${CMAKE_BINARY_DIR}/external.txt")
`)
	humanOut, humanErr, code := runBuildCommand(t, project, "-q", "build")
	if code != 0 {
		t.Fatalf("build exit = %d (stdout %q, stderr %q)", code, humanOut, humanErr)
	}
	if strings.Contains(humanOut, "no compilation") {
		t.Fatalf("CMake-only build claimed no compilation:\n%s", humanOut)
	}
	if !strings.Contains(humanOut, "1 targets (1 built, 0 up to date)") || !strings.Contains(humanOut, ", 2 external stages in ") {
		t.Fatalf("CMake-only summary = %q, want one target and two external stages", humanOut)
	}
	report := loadBuildReport(t, project)
	if report.Summary == nil || report.Summary.NoOp || report.Summary.ExternalStages != 2 {
		t.Fatalf("CMake-only summary = %+v, want noOp false and two external stages", report.Summary)
	}
	if report.Summary.TargetsTotal != 1 || report.Summary.Callbacks != 1 || len(report.Targets) != 1 {
		t.Fatalf("CMake-only build lost callback: %+v", report.Summary)
	}
	if out, stderr, code := runBuildCommand(t, project, "-q", "build"); code != 0 {
		t.Fatalf("second build: %s %s", out, stderr)
	}
	report = loadBuildReport(t, project)
	if report.Summary == nil || report.Summary.NoOp || report.Summary.Callbacks != 1 || report.Summary.ExternalStages != 1 {
		t.Fatalf("expected cached configure and executed build: %+v", report.Summary)
	}
}

func TestBuildSummaryErrorPreservesCause(t *testing.T) {
	err := &buildreport.SummaryError{Summary: "build cancelled", Err: &buildInterrupted{code: 130}}
	if err.Error() != "build cancelled" {
		t.Fatalf("Error() = %q", err.Error())
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatal("context.Canceled is not discoverable through the summary wrapper")
	}
	var interrupted *buildInterrupted
	if !errors.As(err, &interrupted) || interrupted.code != 130 {
		t.Fatalf("buildInterrupted is not discoverable through the summary wrapper: %v", err)
	}
}

// captureProcessStdout collects what interpreted buildscript code prints. The
// interpreter binds the stdlib fmt package, so script output goes to the process
// stream, not to the invocation writer cliApp owns.
func captureProcessStdout(t *testing.T, fn func()) string {
	t.Helper()
	previous := os.Stdout
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = writer
	drained := make(chan string, 1)
	go func() {
		data, _ := io.ReadAll(reader)
		drained <- string(data)
	}()
	fn()
	os.Stdout = previous
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return <-drained
}

func writeBuildSummaryProject(t *testing.T, source string) string {
	t.Helper()
	project := filepath.Join(canonicalTempDir(t), "summary")
	writeExtensionFile(t, filepath.Join(project, "build.go"), `package main

import (
	"fmt"

	"github.com/spock2300/vmake/pkg/api"
)

func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		fmt.Println("SCRIPT NOISE")
		ctx.Target("app").SetKind(api.TargetBinary).AddFiles("src/main.c")
	})
}
`)
	writeExtensionFile(t, filepath.Join(project, "src", "main.c"), source)
	return project
}

func TestBuildOutputTargetHeadersVerboseOnly(t *testing.T) {
	project := writeBuildReportProject(t, "int main(void) { return 0; }\n")
	stdout, stderr, code := runBuildCommand(t, project, "build")
	if code != 0 || stderr != "" {
		t.Fatalf("build exit = %d, stderr = %q", code, stderr)
	}
	report := loadBuildReport(t, project)
	if len(report.Targets) == 0 {
		t.Fatalf("report has no targets")
	}
	header := fmt.Sprintf("[%s:%s]", report.Targets[0].Package, report.Targets[0].Target)
	if strings.Contains(stdout, header) {
		t.Fatalf("default stdout contains target header %q:\n%s", header, stdout)
	}
	if strings.Contains(stdout, "Build succeeded!") {
		t.Fatalf("default stdout contains the removed progress line:\n%s", stdout)
	}
	lines := strings.Split(strings.TrimSuffix(stdout, "\n"), "\n")
	if !strings.HasPrefix(lines[len(lines)-1], "Build succeeded: ") || strings.Count(stdout, "Build succeeded") != 1 {
		t.Fatalf("default stdout does not end with exactly one summary:\n%s", stdout)
	}

	verbose, stderr, code := runBuildCommand(t, project, "-v", "build")
	if code != 0 || stderr != "" {
		t.Fatalf("verbose build exit = %d, stderr = %q", code, stderr)
	}
	if !strings.Contains(verbose, header) {
		t.Fatalf("verbose stdout missing target header %q:\n%s", header, verbose)
	}
}

func TestBuildQuietSummaryAndReportCounts(t *testing.T) {
	project := writeBuildSummaryProject(t, "int main(void) { return 0; }\n")
	quietBuild := func(args ...string) string {
		t.Helper()
		stdout, stderr, code := runBuildCommand(t, project, append([]string{"-q", "build"}, args...)...)
		if code != 0 {
			t.Fatalf("quiet build exit = %d, stderr = %q", code, stderr)
		}
		if stderr != "" {
			t.Fatalf("quiet success stderr = %q", stderr)
		}
		lines := strings.Split(strings.TrimSuffix(stdout, "\n"), "\n")
		if len(lines) != 1 || !strings.HasPrefix(lines[0], "Build succeeded: ") {
			t.Fatalf("quiet stdout = %q, want one summary line", stdout)
		}
		if strings.Contains(stdout, "SCRIPT NOISE") {
			t.Fatalf("buildscript stdout leaked into quiet output: %q", stdout)
		}
		return lines[0]
	}

	cold := quietBuild("-i")
	for _, want := range []string{"1 targets (1 built, 0 up to date)", "1 compiled, 1 linked, 1 installed", "(buildId="} {
		if !strings.Contains(cold, want) {
			t.Fatalf("cold summary %q missing %q", cold, want)
		}
	}
	report := loadBuildReport(t, project)
	if report.Summary == nil || report.Summary.TargetsBuilt != 1 || report.Summary.TargetsUpToDate != 0 ||
		report.Summary.FilesCompiled != 1 || report.Summary.FilesLinked != 1 || report.Summary.ArtifactsInstalled != 1 {
		t.Fatalf("cold summary report = %+v", report.Summary)
	}
	if !slices.Equal(report.Summary.ChangedFiles, []string{"//:src/main.c"}) {
		t.Fatalf("cold changed files = %v", report.Summary.ChangedFiles)
	}
	if report.Summary.Callbacks != 0 || report.Summary.NoOp || report.Summary.ExternalStages != 0 {
		t.Fatalf("cold summary callbacks/no-op/external stages = %+v", report.Summary)
	}
	if len(report.Targets) != 1 || report.Targets[0].Status != build.TargetStatusBuilt || report.Targets[0].DurationMs < 0 {
		t.Fatalf("cold target results = %+v", report.Targets)
	}

	noop := quietBuild("-i")
	if !strings.HasPrefix(noop, "Build succeeded: no compilation (1 targets, 1 up to date, 0 callbacks,") {
		t.Fatalf("no-op summary = %q", noop)
	}
	report = loadBuildReport(t, project)
	if report.Summary == nil || report.Summary.TargetsBuilt != 0 || report.Summary.TargetsUpToDate != 1 ||
		report.Summary.FilesCompiled != 0 || report.Summary.FilesLinked != 0 || len(report.Summary.ChangedFiles) != 0 {
		t.Fatalf("no-op summary report = %+v", report.Summary)
	}
	if !report.Summary.NoOp || report.Summary.Callbacks != 0 || report.Summary.ExternalStages != 0 {
		t.Fatalf("no-op summary callbacks/no-op/external stages = %+v", report.Summary)
	}
	if report.Summary.ActivitiesUpToDate < 2 {
		t.Fatalf("no-op actionsUpToDate = %d", report.Summary.ActivitiesUpToDate)
	}
	if report.Summary.ChangedFiles == nil {
		t.Fatal("no-op changedFiles is null, want []")
	}
	if report.Targets[0].Status != build.TargetStatusUpToDate {
		t.Fatalf("no-op target status = %q", report.Targets[0].Status)
	}

	writeExtensionFile(t, filepath.Join(project, "src", "main.c"), "int main(void) { return 1; }\n")
	incremental := quietBuild("-i")
	if !strings.Contains(incremental, "(1 built, 0 up to date)") || !strings.Contains(incremental, "1 compiled, 1 linked") {
		t.Fatalf("incremental summary = %q", incremental)
	}
	report = loadBuildReport(t, project)
	if report.Summary == nil || report.Summary.TargetsBuilt != 1 || report.Summary.FilesCompiled != 1 ||
		report.Summary.FilesLinked != 1 || !slices.Equal(report.Summary.ChangedFiles, []string{"//:src/main.c"}) {
		t.Fatalf("incremental summary report = %+v", report.Summary)
	}
	if report.Summary.NoOp || report.Summary.Callbacks != 0 {
		t.Fatalf("incremental summary callbacks/no-op = %+v", report.Summary)
	}
	if report.Targets[0].Status != build.TargetStatusBuilt {
		t.Fatalf("incremental target status = %q", report.Targets[0].Status)
	}

	var stdout, stderr string
	var code int
	scriptOutput := captureProcessStdout(t, func() {
		stdout, stderr, code = runBuildCommand(t, project, "build")
	})
	if code != 0 || stderr != "" {
		t.Fatalf("default build exit = %d, stderr = %q", code, stderr)
	}
	if !strings.Contains(scriptOutput, "SCRIPT NOISE") {
		t.Fatalf("default output suppressed buildscript stdout: %q", scriptOutput)
	}
	lines := strings.Split(strings.TrimSuffix(stdout, "\n"), "\n")
	if !strings.HasPrefix(lines[len(lines)-1], "Build succeeded: ") {
		t.Fatalf("default stdout does not end with the summary: %q", lines[len(lines)-1])
	}

	writeExtensionFile(t, filepath.Join(project, "src", "main.c"), "int main(void) {\n\tint value = ;\n\treturn value;\n}\n")
	stdout, stderr, code = runBuildCommand(t, project, "-q", "build")
	if code != 1 {
		t.Fatalf("quiet failure exit = %d, stderr = %q", code, stderr)
	}
	lines = strings.Split(strings.TrimSuffix(stdout, "\n"), "\n")
	if len(lines) != 1 || !strings.HasPrefix(lines[0], "Build failed: src/main.c:2:") {
		t.Fatalf("quiet failure stdout = %q", stdout)
	}
	if strings.Contains(stdout, "SCRIPT NOISE") {
		t.Fatalf("quiet failure leaked buildscript stdout: %q", stdout)
	}
	if strings.Count(stderr, "error: expected expression") != 1 {
		t.Fatalf("compiler diagnostic count = %d:\n%s", strings.Count(stderr, "error: expected expression"), stderr)
	}
	stderrLines := strings.Split(strings.TrimSuffix(stderr, "\n"), "\n")
	if !strings.HasPrefix(stderrLines[len(stderrLines)-1], "Error: src/main.c:2:") {
		t.Fatalf("final stderr line = %q", stderrLines[len(stderrLines)-1])
	}
	report = loadBuildReport(t, project)
	if report.Status != "failed" || report.Summary == nil || report.Summary.TargetsFailed != 1 || len(report.Diagnostics) != 1 {
		t.Fatalf("failure report = %+v (summary %+v)", report, report.Summary)
	}
}

func TestBuildReportVoidTargetStatus(t *testing.T) {
	project := filepath.Join(canonicalTempDir(t), "tasks")
	writeExtensionFile(t, filepath.Join(project, "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetBinary).AddFiles("src/main.c")
		ctx.Target("task").SetKind(api.TargetVoid).SetBuildFunc(func(pkg *api.Package) error { return nil })
	})
}
`)
	writeExtensionFile(t, filepath.Join(project, "src", "main.c"), "int main(void) { return 0; }\n")
	stdout, stderr, code := runBuildCommand(t, project, "-q", "build")
	if code != 0 || stderr != "" {
		t.Fatalf("build exit = %d, stderr = %q", code, stderr)
	}
	lines := strings.Split(strings.TrimSuffix(stdout, "\n"), "\n")
	if len(lines) != 1 || !strings.Contains(lines[0], "(2 built, 0 up to date), 1 callbacks, 1 compiled, 1 linked, 0 installed") {
		t.Fatalf("void summary = %q", stdout)
	}
	report := loadBuildReport(t, project)
	if report.Summary == nil || report.Summary.TargetsBuilt != 2 || report.Summary.TargetsUpToDate != 0 ||
		report.Summary.FilesCompiled != 1 || report.Summary.FilesLinked != 1 || report.Summary.Callbacks != 1 ||
		report.Summary.NoOp || !slices.Equal(report.Summary.ChangedFiles, []string{"//:src/main.c"}) {
		t.Fatalf("void summary report = %+v", report.Summary)
	}
	if len(report.Targets) != 2 {
		t.Fatalf("void target results = %+v", report.Targets)
	}
	foundTask := false
	for _, target := range report.Targets {
		if target.DurationMs < 0 || target.Status != build.TargetStatusBuilt {
			t.Fatalf("target result = %+v", target)
		}
		if target.Target == "task" {
			foundTask = true
			if target.Kind != string(api.TargetVoid) {
				t.Fatalf("void target kind = %+v", target)
			}
		}
	}
	if !foundTask {
		t.Fatal("void target was not executed")
	}

	stdout, stderr, code = runBuildCommand(t, project, "-q", "build")
	if code != 0 || stderr != "" {
		t.Fatalf("no-op build exit = %d, stderr = %q", code, stderr)
	}
	lines = strings.Split(strings.TrimSuffix(stdout, "\n"), "\n")
	if len(lines) != 1 || !strings.HasPrefix(lines[0], "Build succeeded: no compilation (2 targets, 1 up to date, 1 callbacks,") {
		t.Fatalf("void no-op summary = %q", stdout)
	}
	report = loadBuildReport(t, project)
	if report.Summary == nil || report.Summary.TargetsBuilt != 1 || report.Summary.TargetsUpToDate != 1 ||
		report.Summary.FilesCompiled != 0 || report.Summary.FilesLinked != 0 || report.Summary.Callbacks != 1 ||
		!report.Summary.NoOp || len(report.Summary.ChangedFiles) != 0 {
		t.Fatalf("void no-op summary report = %+v", report.Summary)
	}
	for _, target := range report.Targets {
		want := build.TargetStatusUpToDate
		if target.Target == "task" {
			want = build.TargetStatusBuilt
		}
		if target.Status != want {
			t.Fatalf("target result = %+v, want status %q", target, want)
		}
	}
}

func TestTestReportCapturesPassingOutput(t *testing.T) {
	project := writeTestCommandProject(t, `#include <stdio.h>
int main(void) {
	printf("captured pass output\n");
	return 0;
}
`)
	stdout, stderr, code := runBuildCommand(t, project, "test")
	if code != 0 {
		t.Fatalf("test exit = %d, stderr = %q\n%s", code, stderr, stdout)
	}
	if !strings.Contains(stdout, "captured pass output") {
		t.Fatalf("test stdout was not streamed:\n%s", stdout)
	}
	report := loadTestReport(t, project)
	if len(report.Tests) != 1 {
		t.Fatalf("tests = %+v", report.Tests)
	}
	test := report.Tests[0]
	if !test.Passed || test.ExitCode != 0 || !strings.Contains(test.Output, "captured pass output") {
		t.Fatalf("passing test entry = %+v", test)
	}
	if strings.Contains(test.Output, "PASS //:tests") {
		t.Fatalf("test output captured vmake progress: %q", test.Output)
	}
}

func TestTestReportCapturesFailureOutputAndExitCode(t *testing.T) {
	project := writeTestCommandProject(t, `#include <stdio.h>
int main(void) {
	printf("failing stdout marker\n");
	fprintf(stderr, "failing stderr marker\n");
	return 3;
}
`)
	stdout, stderr, code := runBuildCommand(t, project, "test")
	if code != 1 {
		t.Fatalf("test exit = %d, want 1 (stdout %q, stderr %q)", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "failing stdout marker") || !strings.Contains(stderr, "failing stderr marker") {
		t.Fatalf("test output was not streamed (stdout %q, stderr %q)", stdout, stderr)
	}
	if !strings.Contains(stderr, "FAIL //:tests") {
		t.Fatalf("FAIL line missing from stderr:\n%s", stderr)
	}
	report := loadTestReport(t, project)
	if len(report.Tests) != 1 {
		t.Fatalf("tests = %+v", report.Tests)
	}
	test := report.Tests[0]
	if test.Passed || test.ExitCode != 3 {
		t.Fatalf("failed test entry = %+v", test)
	}
	if !strings.Contains(test.Output, "failing stdout marker") || !strings.Contains(test.Output, "failing stderr marker") {
		t.Fatalf("failed test output = %q", test.Output)
	}
}

func TestTestReportTruncatesLongOutput(t *testing.T) {
	project := writeTestCommandProject(t, `#include <stdio.h>
int main(void) {
	for (int i = 0; i < 10000; i++) {
		putchar('x');
	}
	return 1;
}
`)
	_, _, code := runBuildCommand(t, project, "test")
	if code != 1 {
		t.Fatalf("test exit = %d, want 1", code)
	}
	report := loadTestReport(t, project)
	if len(report.Tests) != 1 || report.Tests[0].ExitCode != 1 {
		t.Fatalf("tests = %+v", report.Tests)
	}
	output := report.Tests[0].Output
	if len(output) > buildTestOutputLimit {
		t.Fatalf("test output is not bounded: %d bytes", len(output))
	}
	if !strings.HasPrefix(output, buildTestOutputMarker) {
		t.Fatalf("test output has no truncation marker: %q", output[:min(len(output), 64)])
	}
	raw, err := os.ReadFile(buildreport.TestReportPath(project))
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) > 16*1024 {
		t.Fatalf("report with one test output is %d bytes", len(raw))
	}
}

func TestTestBuildFailureKeepsCompletedTargets(t *testing.T) {
	project := writeTestCommandProject(t, "int main(void) {\n\tint value = ;\n\treturn value;\n}\n")
	stdout, stderr, code := runBuildCommand(t, project, "test")
	if code != 1 {
		t.Fatalf("test exit = %d, want 1 (stdout %q, stderr %q)", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "Tests failed: tests/test_app.c:2:") {
		t.Fatalf("build-phase failure summary missing:\n%s", stdout)
	}
	report := loadTestReport(t, project)
	if report.Status != "failed" || report.Command != buildreport.CommandTest {
		t.Fatalf("build-phase failure report = %+v", report)
	}
	if len(report.Targets) != 1 || report.Targets[0].Target != "app" || report.Targets[0].Status != build.TargetStatusBuilt {
		t.Fatalf("completed targets = %+v", report.Targets)
	}
	summary := report.Summary
	if summary == nil || summary.TargetsTotal != 1 || summary.TargetsBuilt != 1 ||
		summary.TargetsFailed != 1 || summary.FilesLinked != 1 || summary.FilesCompiled < 1 ||
		summary.ArtifactsInstalled != 0 {
		t.Fatalf("partial summary = %+v", summary)
	}
	if report.Artifacts == nil || len(report.Artifacts) != 0 || len(report.Tests) != 0 {
		t.Fatalf("build-phase failure results = %+v (tests %+v)", report.Artifacts, report.Tests)
	}
	if report.CompileDatabase == "" {
		t.Fatal("build-phase failure lost the compile database")
	}
}

func TestExitCodeMatrix(t *testing.T) {
	project := writeBuildReportProject(t, "int main(void) { return 0; }\n")
	stdout, stderr, code := runBuildCommand(t, project, "build")
	if code != 0 {
		t.Fatalf("success exit = %d, stderr = %q", code, stderr)
	}
	if !strings.Contains(stdout, "Build succeeded: ") {
		t.Fatalf("success stdout = %q", stdout)
	}

	stdout, stderr, code = runBuildCommand(t, project, "build", "--bad-flag")
	if code != 2 {
		t.Fatalf("unknown flag exit = %d, want 2 (stdout %q, stderr %q)", code, stdout, stderr)
	}
	if stdout != "" {
		t.Fatalf("unknown flag stdout = %q, want empty", stdout)
	}
	if !strings.Contains(stderr, "Error: unknown flag: --bad-flag") {
		t.Fatalf("unknown flag stderr = %q", stderr)
	}

	broken := writeBuildReportProject(t, "int main(void) {\n\tint value = ;\n\treturn value;\n}\n")
	stdout, stderr, code = runBuildCommand(t, broken, "build")
	if code != 1 {
		t.Fatalf("compile failure exit = %d, want 1 (stderr %q)", code, stderr)
	}
	if !strings.Contains(stdout, "Build failed:") {
		t.Fatalf("compile failure stdout = %q", stdout)
	}

	outside := canonicalTempDir(t)
	stdout, stderr, code = runBuildCommand(t, outside, "build")
	if code != 2 {
		t.Fatalf("outside project exit = %d, want 2 (stdout %q, stderr %q)", code, stdout, stderr)
	}
	if !strings.Contains(stderr, "not inside a vmake project") {
		t.Fatalf("outside project stderr = %q", stderr)
	}

	if _, stderr, code = runBuildCommand(t, project, "--help"); code != 0 {
		t.Fatalf("--help exit = %d, stderr = %q", code, stderr)
	}
	if _, stderr, code = runBuildCommand(t, project, "version"); code != 0 {
		t.Fatalf("version exit = %d, stderr = %q", code, stderr)
	}
	if _, stderr, code = runBuildCommand(t, project, "cache", "remove"); code != 2 {
		t.Fatalf("missing argument exit = %d, want 2 (stderr %q)", code, stderr)
	}
}

func TestParseBerkeleySizeAndBuildReportSize(t *testing.T) {
	sample := "   text\t   data\t    bss\t    dec\t    hex\tfilename\n  12345\t    678\t    901\t  13924\t   3664\tbuild/app.elf\n"
	sz := build.TargetSize{Text: 12345, Data: 678, Bss: 901, Total: 13924}
	project := filepath.Join(canonicalTempDir(t), "sizeproj")
	writeExtensionFile(t, filepath.Join(project, "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetBinary).AddFiles("src/main.c").AddPostLinkSize()
	})
}
`)
	writeExtensionFile(t, filepath.Join(project, "src", "main.c"), "static int global_data = 42;\nstatic int global_bss;\nint main(void) { return global_data + global_bss; }\n")
	stdout, stderr, code := runBuildCommand(t, project, "build")
	if code != 0 {
		t.Fatalf("build exit = %d, stderr = %q\n%s", code, stderr, stdout)
	}
	report := loadBuildReport(t, project)
	if len(report.Targets) != 1 || report.Targets[0].Size == nil {
		t.Fatalf("targets = %+v, want non-nil Size", report.Targets)
	}
	gotSize := report.Targets[0].Size
	if gotSize.Text <= 0 || gotSize.Total <= 0 {
		t.Fatalf("target size = %+v (sample=%+v, raw=%q)", gotSize, sz, sample)
	}
	// macOS size reports Mach-O sections whose text/data/bss do not sum to the
	// decimal total it also prints.
	if runtime.GOOS != "darwin" && gotSize.Total != gotSize.Text+gotSize.Data+gotSize.Bss {
		t.Fatalf("target size = %+v (sample=%+v, raw=%q)", gotSize, sz, sample)
	}
}

func TestEphemeralSetFlagAndQueryConfigGlobalDefines(t *testing.T) {
	project := filepath.Join(canonicalTempDir(t), "setproj")
	writeExtensionFile(t, filepath.Join(project, "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.GlobalOption("chip").SetValues("A", "B").SetDefault("A")
		ctx.Option("greeting").SetType(api.OptionString).SetDefault("hello")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.GenerateConfigDefines()
		ctx.Target("app").SetKind(api.TargetBinary).AddFiles("src/main.c")
		if ctx.String("greeting") == "override" {
			ctx.Target("extra").SetKind(api.TargetStatic).AddFiles("src/extra.c")
		}
	})
}
`)
	writeExtensionFile(t, filepath.Join(project, "src", "main.c"), `
#ifndef CONFIG_CHIP_B
#error "expected CONFIG_CHIP_B"
#endif
int main(void) { return 0; }
`)
	writeExtensionFile(t, filepath.Join(project, "src", "extra.c"), "int extra(void);\nint extra(void) { return 1; }\n")
	cfgPath := filepath.Join(project, "configs", "default.json")
	origCfg := `{"version":"1","global":{"options":{"chip":"A"}},"entries":{"//":{"options":{"greeting":"hello"}}}}`
	writeExtensionFile(t, cfgPath, origCfg)

	qOut, qErr, code := runBuildCommand(t, project, "query", "config", "//", "-s", "chip=B", "-s", "//:greeting=override")
	if code != 0 {
		t.Fatalf("query config exit = %d, stderr = %q\n%s", code, qErr, qOut)
	}
	if !strings.Contains(qOut, "-DCONFIG_CHIP_B=1") || !strings.Contains(qOut, `-DCONFIG_GREETING="override"`) {
		t.Fatalf("query config output missing expected defines:\n%s", qOut)
	}

	qtOut, qtErr, code := runBuildCommand(t, project, "query", "targets", "-s", "//:greeting=override")
	if code != 0 || !strings.Contains(qtOut, "//:extra (static)") {
		t.Fatalf("query targets exit = %d, stderr = %q, stdout = %q", code, qtErr, qtOut)
	}

	bOut, bErr, code := runBuildCommand(t, project, "build", "-s", "chip=B", "-s", "//:greeting=override")
	if code != 0 {
		t.Fatalf("build -s exit = %d, stderr = %q\n%s", code, bErr, bOut)
	}
	diskCfg, err := os.ReadFile(cfgPath)
	if err != nil || string(diskCfg) != origCfg {
		t.Fatalf("config.json modified on disk: %q, err=%v", string(diskCfg), err)
	}

	_, badErr, badCode := runBuildCommand(t, project, "build", "-s", "chip=INVALID")
	if badCode == 0 || !strings.Contains(badErr, "invalid choice") {
		t.Fatalf("expected invalid choice failure, got code=%d stderr=%q", badCode, badErr)
	}
}

func TestActionInputsExplainVoidInstallAndBuildReport(t *testing.T) {
	project := filepath.Join(canonicalTempDir(t), "void_install_proj")
	writeExtensionFile(t, filepath.Join(project, "vmake.json"), `{
	"roots": ["//app"]
}
`)
	writeExtensionFile(t, filepath.Join(project, "tools", "gen", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.SetHostPackage(true)
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("gen").SetKind(api.TargetBinary).AddFiles("main.c")
	})
}
`)
	writeExtensionFile(t, filepath.Join(project, "tools", "gen", "main.c"), `int main(void) { return 0; }`)

	writeExtensionFile(t, filepath.Join(project, "app", "input.txt"), "seed-payload\n")
	writeExtensionFile(t, filepath.Join(project, "app", "build.go"), `package main

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/spock2300/vmake/pkg/api"
)

func Main(p *api.Package) {
	p.AddRequires("//tools/gen")
	p.OnBuild(func(ctx *api.BuildContext) {
		rawTag, err := os.ReadFile("tag.txt")
		if err != nil {
			panic(err)
		}
		tag := strings.TrimSpace(string(rawTag))
		// Host package target is depended on, should default to NoInstall=true.
		pack := ctx.Target("pack").
			SetKind(api.TargetVoid).
			AddDeps("//tools/gen:gen").
			AddInputs("input.txt").
			AddOutputs("$builddir/bundle/fw.bin", "$builddir/bundle/fw.meta").
			AddActionInput("tag", tag).
			AddActionInput("flags", []string{"release", "signed"}).
			SetInstall(true).
			SetBuildFunc(func(p *api.Package) error {
				// Parent directory $builddir/bundle must be auto-created.
				if err := os.WriteFile(filepath.Join(ctx.BuildDir(), "bundle", "fw.bin"), []byte("bin:"+tag), 0644); err != nil {
					return err
				}
				return os.WriteFile(filepath.Join(ctx.BuildDir(), "bundle", "fw.meta"), []byte("meta:"+tag), 0644)
			})
		_ = pack

		ctx.Target("pack_sub").
			SetKind(api.TargetVoid).
			AddInputs("input.txt").
			AddOutputs("$builddir/sub/extra.bin").
			SetInstallDir("images").
			SetInstall(true).
			SetBuildFunc(func(p *api.Package) error {
				return os.WriteFile(filepath.Join(ctx.BuildDir(), "sub", "extra.bin"), []byte("extra"), 0644)
			})

		ctx.Target("scratch").
			SetKind(api.TargetVoid).
			AddInputs("input.txt").
			AddOutputs("$builddir/tmp/scratch.txt").
			SetBuildFunc(func(p *api.Package) error {
				return os.WriteFile(filepath.Join(ctx.BuildDir(), "tmp", "scratch.txt"), []byte("tmp"), 0644)
			})
	})
}
`)
	writeExtensionFile(t, filepath.Join(project, "app", "tag.txt"), "v1\n")

	// 1. First build + install
	out1, err1, code1 := runBuildCommand(t, project, "build", "--install", "--explain")
	if code1 != 0 {
		t.Fatalf("first build --install failed (code=%d): %s\n%s", code1, err1, out1)
	}

	// Verify installed files:
	// - pack outputs in install root (fw.bin, fw.meta)
	// - pack_sub output in install/images/extra.bin
	// - scratch (default TargetVoid) NOT installed
	// - host tool //tools/gen:gen NOT installed
	installDir := filepath.Join(project, "install")
	for _, want := range []string{
		filepath.Join(installDir, "fw.bin"),
		filepath.Join(installDir, "fw.meta"),
		filepath.Join(installDir, "images", "extra.bin"),
	} {
		if _, err := os.Stat(want); err != nil {
			t.Fatalf("expected installed file %s: %v", want, err)
		}
	}
	if _, err := os.Stat(filepath.Join(installDir, "scratch.txt")); !os.IsNotExist(err) {
		t.Fatalf("default TargetVoid scratch.txt should not be installed: %v", err)
	}
	hostExe := api.TargetFilename(api.TargetBinary, "gen", runtime.GOOS)
	if _, err := os.Stat(filepath.Join(installDir, "bin", hostExe)); !os.IsNotExist(err) {
		t.Fatalf("host package binary %s should not be installed by default: %v", hostExe, err)
	}

	// Verify build/vmake-build.json schema v2:
	// - TargetVoid targets have their expanded Outputs populated
	// - Artifacts contains hashed records for all 3 installed void outputs
	var report buildreport.Report
	if err := jsonio.Load(buildreport.ReportPath(project), &report); err != nil {
		t.Fatalf("load build report: %v", err)
	}
	if report.SchemaVersion != 2 || report.Status != "succeeded" {
		t.Fatalf("report header = schema %d status %q", report.SchemaVersion, report.Status)
	}
	var packTarget *build.TargetResult
	for i := range report.Targets {
		if report.Targets[i].Package == "//app" && report.Targets[i].Target == "pack" {
			packTarget = &report.Targets[i]
			break
		}
	}
	if packTarget == nil {
		t.Fatalf("missing //app:pack in report targets: %+v", report.Targets)
	}
	if len(packTarget.Outputs) != 2 {
		t.Fatalf("//app:pack outputs = %v, want 2 outputs", packTarget.Outputs)
	}
	if len(report.Artifacts) != 3 {
		t.Fatalf("report artifacts count = %d, want 3: %+v", len(report.Artifacts), report.Artifacts)
	}
	for _, art := range report.Artifacts {
		if art.SHA256 == "" || art.Size <= 0 {
			t.Fatalf("artifact missing hash/size: %+v", art)
		}
	}

	// 2. Second build with identical action inputs -> up-to-date
	out2, err2, code2 := runBuildCommand(t, project, "build", "--explain")
	if code2 != 0 {
		t.Fatalf("second build failed (code=%d): %s\n%s", code2, err2, out2)
	}
	if strings.Contains(out2+err2, "EXPLAIN //app:pack:") {
		t.Fatalf("unchanged //app:pack should not explain rerun:\nstdout=%s\nstderr=%s", out2, err2)
	}

	// 3. Third build with changed action input (tag.txt v1 -> v2, same BuildDir and same build.go) -> EXPLAIN action inputs changed
	writeExtensionFile(t, filepath.Join(project, "app", "tag.txt"), "v2\n")
	out3, err3, code3 := runBuildCommand(t, project, "build", "--install", "--explain")
	if code3 != 0 {
		t.Fatalf("third build failed (code=%d): %s\n%s", code3, err3, out3)
	}
	combined3 := out3 + err3
	if !strings.Contains(combined3, "EXPLAIN //app:pack: action inputs changed") {
		t.Fatalf("expected 'EXPLAIN //app:pack: action inputs changed', got:\n%s", combined3)
	}
	if strings.Contains(combined3, "build script or imported helper changed") {
		t.Fatalf("unexpected script digest explain when only action inputs changed:\n%s", combined3)
	}
	gotBin, err := os.ReadFile(filepath.Join(installDir, "fw.bin"))
	if err != nil || string(gotBin) != "bin:v2" {
		t.Fatalf("installed fw.bin after action input change = %q, err=%v", string(gotBin), err)
	}
}

func TestQueryConfigEscapesStringMacroValues(t *testing.T) {
	project := filepath.Join(canonicalTempDir(t), "escapeproj")
	writeExtensionFile(t, filepath.Join(project, "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("label").SetType(api.OptionString).SetDefault("hello")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.GenerateConfigDefines()
		ctx.Target("ready").SetKind(api.TargetVoid)
	})
}
`)
	out, errOut, code := runBuildCommand(t, project, "query", "config", "//", "-s", `//:label=a"b\c
#define EVIL 1`)
	if code != 0 {
		t.Fatalf("query config exit = %d, stderr = %q\n%s", code, errOut, out)
	}
	const want = `-DCONFIG_LABEL="a\"b\\c\n#define EVIL 1"`
	if !strings.Contains(out, want) {
		t.Fatalf("query config missing escaped define %s:\n%s", want, out)
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "#define EVIL") {
			t.Fatalf("query config injected define line: %q", line)
		}
	}
}

func TestConfigGenerationFailureDoesNotWriteHeaderOrBadDefines(t *testing.T) {
	project := filepath.Join(canonicalTempDir(t), "badmacroproj")
	writeExtensionFile(t, filepath.Join(project, "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.Option("label").SetType(api.OptionString).SetDefault("OK").SetMacroName("PREFIX%s")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.GenerateConfigHeader()
		ctx.GenerateConfigDefines()
		ctx.Target("ready").SetKind(api.TargetVoid)
	})
}
`)
	out, errOut, code := runBuildCommand(t, project, "query", "config", "//", "-s", "//:label=a b")
	if code == 0 {
		t.Fatalf("query config accepted invalid rendered macro:\n%s", out)
	}
	if strings.Contains(out, "-DPREFIX") || strings.Contains(errOut, "-DPREFIX") {
		t.Fatalf("query config emitted bad define:\n%s\n%s", out, errOut)
	}
	out, errOut, code = runBuildCommand(t, project, "build", "-s", "//:label=a b")
	if code == 0 {
		t.Fatalf("build accepted invalid rendered macro:\n%s", out)
	}
	for _, path := range []string{"generated/autoconf.h", "build/autoconf.h"} {
		if _, err := os.Stat(filepath.Join(project, filepath.FromSlash(path))); !os.IsNotExist(err) {
			t.Fatalf("failed build wrote %s: %v", path, err)
		}
	}
}
