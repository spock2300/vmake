package buildreport

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
	"github.com/spock2300/vmake/pkg/config"
)

func TestSummaryErrorAndSetters(t *testing.T) {
	inner := errors.New("inner")
	err := &SummaryError{Summary: "summary", Err: inner}
	if err.Error() != "summary" || !errors.Is(err, inner) {
		t.Fatalf("SummaryError = %q / %v", err.Error(), errors.Unwrap(err))
	}
	r, beginErr := Begin(t.TempDir(), CommandBuild, "")
	if beginErr != nil {
		t.Fatalf("Begin: %v", beginErr)
	}
	r.SetLocation("/tmp/report.json")
	r.SetConfigSelector("configs/x.json")
	if got := r.ReportPath(); got != "/tmp/report.json" {
		t.Fatalf("ReportPath = %q", got)
	}
}

func TestFirstErrorLineAndBoundDiagnosticMessage(t *testing.T) {
	if got := FirstErrorLine(errors.New("first\nsecond")); got != "first" {
		t.Fatalf("FirstErrorLine = %q", got)
	}
	short := "short message"
	if got := BoundDiagnosticMessage(short); got != short {
		t.Fatalf("BoundDiagnosticMessage(short) = %q", got)
	}
	long := strings.Repeat("x", DiagnosticMessageLimit+50)
	bounded := BoundDiagnosticMessage(long)
	if len([]rune(bounded)) > DiagnosticMessageLimit {
		t.Fatalf("bounded length = %d, want <= %d", len([]rune(bounded)), DiagnosticMessageLimit)
	}
	if !strings.Contains(bounded, "...[truncated]") {
		t.Fatalf("bounded = %q, want the truncation marker", bounded)
	}
}

func TestFileDigestReadsAndRejects(t *testing.T) {
	path := filepath.Join(t.TempDir(), "artifact.bin")
	if err := os.WriteFile(path, []byte("payload"), 0644); err != nil {
		t.Fatal(err)
	}
	hash, size, err := FileDigest(path)
	if err != nil || hash == "" || size != int64(len("payload")) {
		t.Fatalf("FileDigest = %q %d %v", hash, size, err)
	}
	if _, _, err := FileDigest(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("FileDigest(missing) = nil error")
	}
}

func TestPartialRendersFactsAndCountsFailedTargets(t *testing.T) {
	root := t.TempDir()
	r, err := Begin(root, CommandBuild, "")
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	facts := Facts{
		Toolchain: "host",
		Axes:      api.ResolveBuildAxes(map[string]any{"optimization": "1"}),
		Global:    map[string]any{"optimization": "1"},
		Packages:  map[string]map[string]any{"//app": {"level": "high"}},
		Targets:   []build.TargetResult{{Status: build.TargetStatusBuilt}},
		Stats:     build.StatsSnapshot{Compiled: 1},
	}
	targetErr := &build.TargetError{Target: "//app:app", Stage: "compile", Err: errors.New("boom")}
	r.Partial(facts, targetErr)
	if r.Summary == nil || r.Summary.TargetsFailed != 1 {
		t.Fatalf("partial summary = %+v", r.Summary)
	}
	if r.Packages["//app"]["level"] != "high" || r.Toolchain != "host" || r.Optimization != "1" {
		t.Fatalf("partial report = %+v", r)
	}
	if r.Summary.NoOp {
		t.Fatal("partial failure claims no-op")
	}
}

func TestCompleteWritesArtifactsAndRejectsMutations(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "build"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "build", "compile_commands.json"), []byte("[]"), 0644); err != nil {
		t.Fatal(err)
	}
	_, path, digest, err := config.LoadProjectSnapshotWithOverride(root, "")
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	source := filepath.Join(root, "app.bin")
	if err := os.WriteFile(source, []byte("binary"), 0644); err != nil {
		t.Fatal(err)
	}
	installed := filepath.Join(root, "install", "app.bin")
	if err := os.MkdirAll(filepath.Dir(installed), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(installed, []byte("binary"), 0644); err != nil {
		t.Fatal(err)
	}
	r, err := Begin(root, CommandBuild, "")
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	facts := Facts{
		ConfigPath:   path,
		ConfigDigest: digest,
		Toolchain:    "host",
		Targets:      []build.TargetResult{{Status: build.TargetStatusBuilt}},
		InstallFiles: []build.InstalledFile{{Source: source, Destination: installed, Package: "//app", Target: "app"}},
	}
	if err := r.Complete(facts); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if !r.Completed || len(r.Artifacts) != 1 || r.Artifacts[0].SHA256 == "" || r.CompileDatabase == "" {
		t.Fatalf("completed report = %+v", r)
	}
	r2, _ := Begin(root, CommandBuild, "")
	facts.ConfigDigest = "other"
	if err := r2.Complete(facts); err == nil || !strings.Contains(err.Error(), "configuration changed") {
		t.Fatalf("Complete(mutated digest) = %v", err)
	}
}

func TestCompleteRejectsADifferentInstalledContent(t *testing.T) {
	root := t.TempDir()
	_, path, digest, err := config.LoadProjectSnapshotWithOverride(root, "")
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	source := filepath.Join(root, "app.bin")
	if err := os.WriteFile(source, []byte("binary"), 0644); err != nil {
		t.Fatal(err)
	}
	installed := filepath.Join(root, "installed.bin")
	if err := os.WriteFile(installed, []byte("different"), 0644); err != nil {
		t.Fatal(err)
	}
	r, _ := Begin(root, CommandBuild, "")
	err = r.Complete(Facts{
		ConfigPath:   path,
		ConfigDigest: digest,
		InstallFiles: []build.InstalledFile{{Source: source, Destination: installed}},
	})
	if err == nil || !strings.Contains(err.Error(), "installed artifact differs") {
		t.Fatalf("Complete(mismatched install) = %v", err)
	}
}

func TestSetTestResultsAndPrintTestSummary(t *testing.T) {
	root := t.TempDir()
	r, err := Begin(root, CommandTest, "")
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	r.Summary = &Summary{}
	r.SetTestResults([]TestFacts{
		{Unit: "app", FullName: "TestA", Passed: true, ElapsedMs: 12},
		{Unit: "app", FullName: "TestB", Passed: false, ExitCode: 1, Output: "boom"},
		{Unit: "app", FullName: "TestC", NotRun: true, SkipReason: "skipped"},
	})
	if r.Summary.TestsFound != 3 || r.Summary.TestsPassed != 1 || r.Summary.TestsFailed != 1 {
		t.Fatalf("test summary = %+v", r.Summary)
	}
	if len(r.Tests) != 3 || r.Tests[0].ElapsedMs != 12 || r.Tests[1].ExitCode != 1 {
		t.Fatalf("tests = %+v", r.Tests)
	}
	var buf bytes.Buffer
	PrintTestSummary(&buf, r, nil)
	if buf.Len() == 0 {
		t.Fatal("PrintTestSummary produced no output")
	}
	buf.Reset()
	PrintTestSummary(&buf, r, errors.New("boom"))
	if !strings.Contains(buf.String(), "boom") {
		t.Fatalf("PrintTestSummary(failure) = %q", buf.String())
	}
	buf.Reset()
	PrintSummary(&buf, r, nil)
	if !strings.Contains(buf.String(), "Test") && buf.Len() == 0 {
		t.Fatalf("PrintSummary(test) = %q", buf.String())
	}
	_ = api.BuildAxes{}
}
