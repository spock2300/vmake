package buildreport

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	iexec "github.com/spock2300/vmake/internal/exec"
	"github.com/spock2300/vmake/internal/jsonio"
	"github.com/spock2300/vmake/pkg/build"
)

func TestFailureDetailsExtractsGNUDiagnosticsAndFormatsSummary(t *testing.T) {
	cmdErr := &iexec.CommandError{
		Output: "src/main.c:12:5: error: unknown type name 'foo'\n",
		Err:    errors.New("exit status 1"),
	}
	targetErr := &build.TargetError{
		Target: "app:main",
		Stage:  "compile",
		Err:    cmdErr,
	}
	diags, summary := FailureDetails(targetErr)
	if len(diags) != 1 {
		t.Fatalf("diagnostics = %+v, want 1", diags)
	}
	if diags[0].Code != "VMAKE_E_COMPILE" || diags[0].File != "src/main.c" || diags[0].Line != 12 || diags[0].Column != 5 {
		t.Fatalf("diag = %+v", diags[0])
	}
	if summary != "src/main.c:12:5: unknown type name 'foo'" {
		t.Fatalf("summary = %q", summary)
	}
}

func TestFinishPreservesFirstTerminalReport(t *testing.T) {
	for _, first := range []error{context.Canceled, errors.New("script timed out"), nil} {
		r, err := Begin(t.TempDir(), CommandTest, "")
		if err != nil {
			t.Fatal(err)
		}
		r.Completed = true
		r.Finish(&first)
		read := func() []byte {
			data, err := os.ReadFile(r.ReportPath())
			if err != nil {
				t.Fatal(err)
			}
			return data
		}
		before := read()
		var second error
		r.Finish(&second)
		if !bytes.Equal(before, read()) {
			t.Fatal("second Finish overwrote a terminal report")
		}
		var wg sync.WaitGroup
		for _, result := range []error{context.Canceled, errors.New("late failure"), nil} {
			wg.Go(func() {
				r.Finish(&result)
				if !errors.Is(result, first) {
					t.Errorf("Finish returned %v, want %v", result, first)
				}
			})
		}
		wg.Wait()
		if !bytes.Equal(before, read()) {
			t.Fatal("concurrent Finish changed a terminal report")
		}
	}
}

func TestFinishedReportRejectsLateUpdates(t *testing.T) {
	r, err := Begin(t.TempDir(), CommandBuild, "")
	if err != nil {
		t.Fatal(err)
	}
	failure := errors.New("script timed out after 10ms")
	r.Finish(&failure)
	before, err := os.ReadFile(r.ReportPath())
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Bind(Facts{}); !errors.Is(err, failure) {
		t.Errorf("Bind after finish: %v", err)
	}
	r.Partial(Facts{}, nil)
	r.SetTestResults([]TestFacts{{FullName: "late"}})
	if err := r.Complete(Facts{}); !errors.Is(err, failure) {
		t.Errorf("Complete after finish: %v", err)
	}
	after, err := os.ReadFile(r.ReportPath())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("late report updates overwrote the terminal state")
	}
}

func TestConcurrentFinishAgreesOnDisk(t *testing.T) {
	r, err := Begin(t.TempDir(), CommandBuild, "")
	if err != nil {
		t.Fatal(err)
	}
	r.Completed = true
	r.Artifacts = []Artifact{{Target: "application"}}
	results := []error{nil, errors.New("timeout"), context.Canceled}
	var wg sync.WaitGroup
	for i := range results {
		wg.Go(func() { r.Finish(&results[i]) })
	}
	wg.Wait()
	for _, result := range results {
		if !errors.Is(result, results[0]) {
			t.Fatalf("different finalization outcomes: %v", results)
		}
	}
	var saved Report
	if err := jsonio.Load(r.ReportPath(), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Status != r.Status || saved.Status == "running" || saved.Finished != r.Finished || (len(saved.Artifacts) != 0) != (results[0] == nil) {
		t.Fatalf("inconsistent terminal report: %+v, errors: %v", saved, results)
	}
}

func TestStageRecordsConfigWithoutPersisting(t *testing.T) {
	root := t.TempDir()
	r, err := Begin(root, CommandBuild, "")
	if err != nil {
		t.Fatal(err)
	}
	facts := Facts{
		ConfigPath:   filepath.Join(root, "configs", "default.json"),
		ConfigDigest: "0123456789abcdef",
		Toolchain:    "host",
		Global: map[string]any{
			"optimization": "2",
			"debug_info":   "off",
			"assertions":   "off",
			"toolchain":    "host",
		},
	}
	r.Stage(facts)
	if _, err := os.Stat(filepath.Join(root, "build")); !os.IsNotExist(err) {
		t.Fatalf("Stage created build/: %v", err)
	}
	if r.ConfigFile != "configs/default.json" || r.ConfigSHA256 != facts.ConfigDigest ||
		r.Toolchain != "host" || r.Optimization != "2" || r.DebugInfo || r.Assertions || len(r.Global) == 0 {
		t.Fatalf("staged identity = %+v", r)
	}
	failure := errors.New("script timed out during preflight")
	r.Finish(&failure)
	var saved Report
	if err := jsonio.Load(r.ReportPath(), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Status != "failed" || saved.ConfigFile != "configs/default.json" || saved.ConfigSHA256 != facts.ConfigDigest ||
		saved.Toolchain != "host" || saved.Optimization != "2" || saved.DebugInfo || saved.Assertions || len(saved.Global) == 0 {
		t.Fatalf("finished report lost staged identity: %+v", saved)
	}
}

func TestBeginFinishAndInvalidateReports(t *testing.T) {
	root := t.TempDir()
	r, err := Begin(root, CommandBuild, "")
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	var runErr error
	r.Summary = &Summary{TargetsTotal: 1, TargetsUpToDate: 1, NoOp: true}
	r.Completed = true
	r.Finish(&runErr)
	if runErr != nil || r.Status != "succeeded" {
		t.Fatalf("Finish: err=%v, status=%s", runErr, r.Status)
	}
	var buf bytes.Buffer
	PrintSummary(&buf, r, nil)
	if buf.Len() == 0 {
		t.Fatal("PrintSummary produced empty output")
	}
	if err := InvalidateReports(root); err != nil {
		t.Fatalf("InvalidateReports: %v", err)
	}
}
