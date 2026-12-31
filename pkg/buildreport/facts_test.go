package buildreport

import (
	"testing"

	"github.com/spock2300/vmake/pkg/build"
)

func TestNewSummaryCountsFactsTargets(t *testing.T) {
	facts := Facts{
		Targets: []build.TargetResult{
			{Status: build.TargetStatusBuilt},
			{Status: build.TargetStatusBuilt},
			{Status: build.TargetStatusUpToDate},
			{Status: build.TargetStatusUpToDate, Reused: true},
		},
		Stats:          build.StatsSnapshot{Compiled: 2, Linked: 1, Callbacks: 3, UpToDate: 4, CompiledFiles: []string{"a.c", "b.c"}},
		ExternalStages: 2,
	}
	summary := NewSummary(facts, 5)
	if summary.TargetsTotal != 3 || summary.TargetsBuilt != 2 || summary.TargetsUpToDate != 1 {
		t.Fatalf("target counts = %+v, want total 3 built 2 upToDate 1", summary)
	}
	if summary.FilesCompiled != 2 || summary.FilesLinked != 1 || summary.Callbacks != 3 || summary.ActivitiesUpToDate != 4 {
		t.Fatalf("file counts = %+v", summary)
	}
	if summary.ArtifactsInstalled != 5 || summary.ExternalStages != 2 || len(summary.ChangedFiles) != 2 {
		t.Fatalf("summary = %+v", summary)
	}
	if summary.NoOp {
		t.Fatal("summary with compilation claims no-op")
	}
}

func TestNewSummaryNoOpAndEmptyChangedFiles(t *testing.T) {
	summary := NewSummary(Facts{}, 0)
	if !summary.NoOp {
		t.Fatalf("empty facts summary = %+v, want no-op", summary)
	}
	if summary.ChangedFiles == nil {
		t.Fatal("ChangedFiles = nil, want an empty slice for JSON output")
	}
	if summary.ExternalStages != 0 {
		t.Fatalf("ExternalStages = %d, want 0", summary.ExternalStages)
	}
}

func TestBindRendersFacts(t *testing.T) {
	root := t.TempDir()
	r, err := Begin(root, CommandBuild, "")
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	facts := Facts{
		ConfigPath:   "configs/default.json",
		ConfigDigest: "sha",
		Toolchain:    "host",
		Global:       map[string]any{"optimization": "2"},
	}
	if err := r.Bind(facts); err != nil {
		t.Fatalf("Bind: %v", err)
	}
	if r.ConfigSHA256 != "sha" || r.Toolchain != "host" || r.Optimization != "2" {
		t.Fatalf("report = %+v", r)
	}
	if r.ConfigFile == "" {
		t.Fatal("ConfigFile is empty")
	}
}

func TestBindAndPartialCloneScriptTimings(t *testing.T) {
	root := t.TempDir()
	r, err := Begin(root, CommandBuild, "")
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	slow := []ScriptCallbackTiming{
		{Phase: "Main", Package: "//app", DurationMs: 42},
	}
	facts := Facts{
		ConfigPath:   "configs/default.json",
		ConfigDigest: "sha",
		Toolchain:    "host",
		Global:       map[string]any{"optimization": "2"},
		ScriptTimings: &ScriptTimings{
			PackagesLoaded:    3,
			ResolveMs:         55,
			CompileMs:         10,
			MainMs:            42,
			OnConfigMs:        2,
			OnConfigureDepsMs: 1,
			OnBuildMs:         4,
			Slowest:           slow,
		},
	}
	if err := r.Bind(facts); err != nil {
		t.Fatalf("Bind: %v", err)
	}
	slow[0].Package = "//mutated"
	if r.ScriptTimings == nil || r.ScriptTimings.PackagesLoaded != 3 || r.ScriptTimings.MainMs != 42 {
		t.Fatalf("report.ScriptTimings = %+v", r.ScriptTimings)
	}
	if len(r.ScriptTimings.Slowest) != 1 || r.ScriptTimings.Slowest[0].Package != "//app" {
		t.Fatalf("ScriptTimings.Slowest aliased caller slice: %+v", r.ScriptTimings.Slowest)
	}
}
