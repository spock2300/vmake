package pipeline

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/spock2300/vmake/pkg/buildscript"
	vlog "github.com/spock2300/vmake/pkg/log"
)

func withCapturedLog(t *testing.T, level vlog.Level, fn func()) string {
	t.Helper()
	prevLevel := vlog.GetLevel()
	var buf bytes.Buffer
	vlog.SetOutput(&buf)
	vlog.SetLevel(level)
	defer func() {
		vlog.SetLevel(prevLevel)
		vlog.SetOutput(nil)
	}()
	fn()
	return buf.String()
}

func TestWorkspaceScriptTimingsNestedPassesAndSnapshot(t *testing.T) {
	ws := &LoadedWorkspace{}
	scriptDur, slowLoads := ws.ensureTimings().recordResolve(250*time.Millisecond, []buildscript.PackageLoadTiming{
		{
			Package:     "//app",
			ImportCheck: 3 * time.Millisecond,
			Digest:      7 * time.Millisecond,
			Compile:     40 * time.Millisecond,
			Main:        120 * time.Millisecond,
		},
		{
			Package:     "//lib",
			ImportCheck: 1 * time.Millisecond,
			Digest:      2 * time.Millisecond,
			Compile:     5 * time.Millisecond,
			Main:        15 * time.Millisecond,
		},
	})
	if scriptDur != 193*time.Millisecond {
		t.Fatalf("scriptDur = %v, want 193ms", scriptDur)
	}
	if len(slowLoads) != 4 || slowLoads[0].Package != "//app" || slowLoads[0].Phase != "Main" || slowLoads[0].DurationMs != 120 {
		t.Fatalf("slowLoads = %+v", slowLoads)
	}

	// Simulate re-entrant cross-unit OnBuild: outer unit "app" enters OnBuild,
	// triggers inner unit "boot" OnBuild mid-flight, then finishes "app".
	outer := ws.beginTimingPass("OnBuild")
	ws.ensureTimings().recordPhaseCallback("OnBuild", "app", "//app", 30*time.Millisecond)

	inner := ws.beginTimingPass("OnBuild")
	ws.ensureTimings().recordPhaseCallback("OnBuild", "boot", "//boot", 12*time.Millisecond)
	innerCount, innerDur, innerSlow := inner.pop()
	if innerCount != 1 || innerDur != 12*time.Millisecond || len(innerSlow) != 1 || innerSlow[0].Unit != "boot" {
		t.Fatalf("inner pass = (%d, %v, %+v)", innerCount, innerDur, innerSlow)
	}

	ws.ensureTimings().recordPhaseCallback("OnBuild", "app", "//lib", 8*time.Millisecond)
	outerCount, outerDur, outerSlow := outer.pop()
	if outerCount != 2 || outerDur != 38*time.Millisecond || len(outerSlow) != 2 {
		t.Fatalf("outer pass = (%d, %v, %+v), want 2 callbacks / 38ms without inner double-count", outerCount, outerDur, outerSlow)
	}

	ws.ensureTimings().recordPhaseCallback("OnConfig", "", "//app", 6*time.Millisecond)
	ws.ensureTimings().recordPhaseCallback("OnConfigureDeps", "app", "//app", 4*time.Millisecond)

	snap := ws.ScriptTimings()
	if snap == nil {
		t.Fatal("ScriptTimings() = nil")
	}
	if snap.PackagesLoaded != 2 || snap.ResolveMs != 250 || snap.ImportCheckMs != 4 || snap.DigestMs != 9 ||
		snap.CompileMs != 45 || snap.MainMs != 135 || snap.OnConfigMs != 6 || snap.OnConfigureDepsMs != 4 || snap.OnBuildMs != 50 {
		t.Fatalf("snapshot = %+v", snap)
	}
	if len(snap.Slowest) == 0 || snap.Slowest[0].Package != "//app" || snap.Slowest[0].Phase != "Main" || snap.Slowest[0].DurationMs != 120 {
		t.Fatalf("slowest = %+v", snap.Slowest)
	}
}

func TestDraftWorkspaceDoesNotRecordScriptTimings(t *testing.T) {
	draftWS := &LoadedWorkspace{draftCheck: true}
	if pass := draftWS.beginTimingPass("OnBuild"); pass != nil {
		t.Fatalf("draft workspace returned non-nil timing pass: %+v", pass)
	}
	ctx := &RuntimeContext{ws: draftWS}
	if !ctx.isDraftTrial() {
		t.Fatal("expected draftCheck workspace to report isDraftTrial() == true")
	}
	if ctx.beginScriptTimingPass("OnConfigureDeps") != nil {
		t.Fatal("draft RuntimeContext returned non-nil timing pass")
	}
	if draftWS.ScriptTimings() != nil {
		t.Fatalf("draft ScriptTimings() = %+v, want nil", draftWS.ScriptTimings())
	}
}

func TestScriptTimingConsoleThresholdAndVerboseMode(t *testing.T) {
	// Fast phase (< 1s) stays silent in Normal mode.
	normalFast := withCapturedLog(t, vlog.Normal, func() {
		ws := &LoadedWorkspace{}
		p := ws.beginTimingPass("OnConfig")
		ws.ensureTimings().recordPhaseCallback("OnConfig", "", "//pkg", 25*time.Millisecond)
		p.emit("", "", "packages", true)
	})
	if normalFast != "" {
		t.Fatalf("expected Normal mode to suppress <1s script timing line, got %q", normalFast)
	}

	// Slow phase (>= 1s pure script time) prints automatically in Normal mode.
	normalSlow := withCapturedLog(t, vlog.Normal, func() {
		ws := &LoadedWorkspace{}
		p := ws.beginTimingPass("OnBuild")
		ws.ensureTimings().recordPhaseCallback("OnBuild", "app", "//firmware", 1250*time.Millisecond)
		p.emit("app", "", "packages", true)
	})
	if !strings.Contains(normalSlow, "[script-timings] OnBuild=1250ms (unit=app, packages=1); slowest: @app://firmware 1250ms") {
		t.Fatalf("unexpected Normal slow timing output: %q", normalSlow)
	}

	// Verbose mode (-v) always prints even when < 1s, while suppressing zero-callback optional passes.
	verboseOut := withCapturedLog(t, vlog.VerboseLevel, func() {
		ws := &LoadedWorkspace{}
		empty := ws.beginTimingPass("OnConfigureDeps")
		empty.emit("", "", "callbacks", false)

		p := ws.beginTimingPass("OnConfig")
		ws.ensureTimings().recordPhaseCallback("OnConfig", "", "//board", 14*time.Millisecond)
		p.emit("", "", "packages", true)
	})
	if strings.Contains(verboseOut, "OnConfigureDeps") {
		t.Fatalf("expected 0-callback OnConfigureDeps pass to be suppressed, got %q", verboseOut)
	}
	if !strings.Contains(verboseOut, "[script-timings] OnConfig=14ms (packages=1); slowest: //board 14ms") {
		t.Fatalf("unexpected Verbose timing output: %q", verboseOut)
	}
}
