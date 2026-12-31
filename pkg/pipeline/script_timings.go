package pipeline

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/spock2300/vmake/pkg/buildscript"
	vlog "github.com/spock2300/vmake/pkg/log"
)

const (
	slowScriptPhaseNoticeThreshold = time.Second
	maxReportedSlowScriptCallbacks = 15
	maxConsoleSlowScriptCallbacks  = 5
)

// ScriptCallbackTiming records cumulative wall time spent in one build-script
// phase ("compile", "Main", "OnConfig", "OnConfigureDeps", or "OnBuild") for a
// package (optionally scoped to a build unit on multi-unit configurations).
type ScriptCallbackTiming struct {
	Phase      string
	Unit       string
	Package    string
	DurationMs int64
}

// ScriptTimings summarizes script loading and lifecycle callback execution
// durations across a LoadedWorkspace invocation.
type ScriptTimings struct {
	PackagesLoaded    int
	ResolveMs         int64
	ImportCheckMs     int64
	DigestMs          int64
	CompileMs         int64
	MainMs            int64
	OnConfigMs        int64
	OnConfigureDepsMs int64
	OnBuildMs         int64
	Slowest           []ScriptCallbackTiming
}

type scriptCallbackKey struct {
	phase string
	unit  string
	pkg   string
}

type scriptTimingPass struct {
	ws        *workspaceScriptTimings
	phase     string
	closed    bool
	callbacks int
	total     time.Duration
	byKey     map[scriptCallbackKey]time.Duration
}

type workspaceScriptTimings struct {
	mu              sync.Mutex
	packagesLoaded  int
	resolve         time.Duration
	importCheck     time.Duration
	digest          time.Duration
	compile         time.Duration
	main            time.Duration
	onConfig        time.Duration
	onConfigureDeps time.Duration
	onBuild         time.Duration
	callbacks       map[scriptCallbackKey]time.Duration
	passes          []*scriptTimingPass
}

func (ws *LoadedWorkspace) ensureTimings() *workspaceScriptTimings {
	if ws == nil {
		return nil
	}
	if ws.timings == nil {
		ws.timings = &workspaceScriptTimings{
			callbacks: make(map[scriptCallbackKey]time.Duration),
		}
	}
	return ws.timings
}

func (ctx *RuntimeContext) timingUnitLabel() string {
	if ctx == nil || ctx.unitName == "" {
		return ""
	}
	if ctx.peerUnits != nil {
		return ctx.unitName
	}
	if ctx.ws != nil && ctx.ws.root != nil && ctx.ws.root.ResolvedConfig != nil && ctx.ws.root.ResolvedConfig.MultiUnit {
		return ctx.unitName
	}
	if ctx.ResolvedConfig != nil && ctx.ResolvedConfig.MultiUnit {
		return ctx.unitName
	}
	return ""
}

func (ctx *RuntimeContext) beginScriptTimingPass(phase string) *scriptTimingPass {
	if ctx == nil || ctx.isDraftTrial() {
		return nil
	}
	return ctx.Workspace().beginTimingPass(phase)
}

func (ws *LoadedWorkspace) beginTimingPass(phase string) *scriptTimingPass {
	if ws == nil || ws.draftCheck {
		return nil
	}
	t := ws.ensureTimings()
	p := &scriptTimingPass{
		ws:    t,
		phase: phase,
		byKey: make(map[scriptCallbackKey]time.Duration),
	}
	t.mu.Lock()
	t.passes = append(t.passes, p)
	t.mu.Unlock()
	return p
}

func (p *scriptTimingPass) pop() (int, time.Duration, []ScriptCallbackTiming) {
	if p == nil || p.ws == nil {
		return 0, 0, nil
	}
	t := p.ws
	t.mu.Lock()
	defer t.mu.Unlock()
	if p.closed {
		return 0, 0, nil
	}
	p.closed = true
	for i := len(t.passes) - 1; i >= 0; i-- {
		if t.passes[i] == p {
			t.passes = slices.Delete(t.passes, i, i+1)
			break
		}
	}
	entries := make([]ScriptCallbackTiming, 0, len(p.byKey))
	for k, dur := range p.byKey {
		ms := dur.Milliseconds()
		if ms < 1 {
			continue
		}
		entries = append(entries, ScriptCallbackTiming{
			Phase:      k.phase,
			Unit:       k.unit,
			Package:    k.pkg,
			DurationMs: ms,
		})
	}
	sortSlowCallbacks(entries)
	return p.callbacks, p.total, entries
}

func (p *scriptTimingPass) discard() {
	_, _, _ = p.pop()
}

func (p *scriptTimingPass) emit(unit, scope, countLabel string, emitWhenZero bool) {
	count, total, entries := p.pop()
	if p == nil || (count == 0 && !emitWhenZero) {
		return
	}
	parts := make([]string, 0, 3)
	if unit != "" {
		parts = append(parts, "unit="+unit)
	}
	if scope != "" {
		parts = append(parts, "scope="+scope)
	}
	parts = append(parts, fmt.Sprintf("%s=%d", countLabel, count))
	summary := fmt.Sprintf("%s=%dms (%s)", p.phase, total.Milliseconds(), strings.Join(parts, ", "))
	emitScriptTimingLine(summary, total, formatTopCallbacks(entries, false, maxConsoleSlowScriptCallbacks))
}

func (ctx *RuntimeContext) isDraftTrial() bool {
	return ctx != nil && ctx.ws != nil && ctx.ws.draftCheck
}

// ScriptTimings returns a snapshot of recorded script phase timings for ctx's
// workspace, or nil when no workspace script metrics were recorded.
func (ctx *RuntimeContext) ScriptTimings() *ScriptTimings {
	if ctx == nil {
		return nil
	}
	ws := ctx.ws
	if ws == nil {
		return nil
	}
	return ws.ScriptTimings()
}

// ScriptTimings returns a snapshot of recorded script phase timings on ws.
func (ws *LoadedWorkspace) ScriptTimings() *ScriptTimings {
	if ws == nil || ws.timings == nil {
		return nil
	}
	return ws.timings.snapshot()
}

func (t *workspaceScriptTimings) addCallbackLocked(phase, unit, pkg string, dur time.Duration) {
	if pkg == "" || dur <= 0 {
		return
	}
	if t.callbacks == nil {
		t.callbacks = make(map[scriptCallbackKey]time.Duration)
	}
	t.callbacks[scriptCallbackKey{phase: phase, unit: unit, pkg: pkg}] += dur
}

func (t *workspaceScriptTimings) recordResolve(resolveDur time.Duration, loads []buildscript.PackageLoadTiming) (scriptDur time.Duration, entries []ScriptCallbackTiming) {
	if t == nil {
		return 0, nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()

	t.resolve = resolveDur
	t.packagesLoaded = len(loads)
	t.importCheck = 0
	t.digest = 0
	t.compile = 0
	t.main = 0

	local := make([]ScriptCallbackTiming, 0, len(loads)*2)
	for _, ld := range loads {
		t.importCheck += ld.ImportCheck
		t.digest += ld.Digest
		t.compile += ld.Compile
		t.main += ld.Main
		t.addCallbackLocked("compile", "", ld.Package, ld.Compile)
		t.addCallbackLocked("Main", "", ld.Package, ld.Main)
		if ms := ld.Compile.Milliseconds(); ms >= 1 {
			local = append(local, ScriptCallbackTiming{Phase: "compile", Package: ld.Package, DurationMs: ms})
		}
		if ms := ld.Main.Milliseconds(); ms >= 1 {
			local = append(local, ScriptCallbackTiming{Phase: "Main", Package: ld.Package, DurationMs: ms})
		}
	}
	sortSlowCallbacks(local)
	return t.importCheck + t.digest + t.compile + t.main, local
}

func (t *workspaceScriptTimings) recordPhaseCallback(phase, unit, pkg string, dur time.Duration) {
	if t == nil {
		return
	}
	if dur < 0 {
		dur = 0
	}
	t.mu.Lock()
	switch phase {
	case "OnConfig":
		t.onConfig += dur
	case "OnConfigureDeps":
		t.onConfigureDeps += dur
	case "OnBuild":
		t.onBuild += dur
	}
	if dur > 0 {
		t.addCallbackLocked(phase, unit, pkg, dur)
	}
	for i := len(t.passes) - 1; i >= 0; i-- {
		if p := t.passes[i]; p.phase == phase {
			p.callbacks++
			p.total += dur
			if pkg != "" && dur > 0 {
				p.byKey[scriptCallbackKey{phase: phase, unit: unit, pkg: pkg}] += dur
			}
			break
		}
	}
	t.mu.Unlock()
}

func (t *workspaceScriptTimings) snapshot() *ScriptTimings {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.packagesLoaded == 0 && t.resolve == 0 && t.onConfig == 0 && t.onConfigureDeps == 0 && t.onBuild == 0 && len(t.callbacks) == 0 {
		return nil
	}
	slow := make([]ScriptCallbackTiming, 0, len(t.callbacks))
	for k, dur := range t.callbacks {
		ms := dur.Milliseconds()
		if ms < 1 {
			continue
		}
		slow = append(slow, ScriptCallbackTiming{
			Phase:      k.phase,
			Unit:       k.unit,
			Package:    k.pkg,
			DurationMs: ms,
		})
	}
	sortSlowCallbacks(slow)
	if len(slow) > maxReportedSlowScriptCallbacks {
		slow = slow[:maxReportedSlowScriptCallbacks]
	}
	return &ScriptTimings{
		PackagesLoaded:    t.packagesLoaded,
		ResolveMs:         t.resolve.Milliseconds(),
		ImportCheckMs:     t.importCheck.Milliseconds(),
		DigestMs:          t.digest.Milliseconds(),
		CompileMs:         t.compile.Milliseconds(),
		MainMs:            t.main.Milliseconds(),
		OnConfigMs:        t.onConfig.Milliseconds(),
		OnConfigureDepsMs: t.onConfigureDeps.Milliseconds(),
		OnBuildMs:         t.onBuild.Milliseconds(),
		Slowest:           slow,
	}
}

func sortSlowCallbacks(list []ScriptCallbackTiming) {
	slices.SortFunc(list, func(a, b ScriptCallbackTiming) int {
		if c := cmp.Compare(b.DurationMs, a.DurationMs); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Package, b.Package); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Phase, b.Phase); c != 0 {
			return c
		}
		return cmp.Compare(a.Unit, b.Unit)
	})
}

func formatTopCallbacks(entries []ScriptCallbackTiming, includePhase bool, limit int) string {
	if len(entries) == 0 {
		return ""
	}
	sorted := slices.Clone(entries)
	sortSlowCallbacks(sorted)
	if len(sorted) > limit {
		sorted = sorted[:limit]
	}
	parts := make([]string, 0, len(sorted))
	for _, e := range sorted {
		label := e.Package
		if e.Unit != "" {
			label = "@" + e.Unit + ":" + label
		}
		if includePhase && e.Phase != "" {
			parts = append(parts, fmt.Sprintf("%s %s %dms", label, e.Phase, e.DurationMs))
		} else {
			parts = append(parts, fmt.Sprintf("%s %dms", label, e.DurationMs))
		}
	}
	return strings.Join(parts, ", ")
}

func emitScriptTimingLine(summary string, scriptDur time.Duration, top string) {
	line := "  [script-timings] " + summary
	if top != "" {
		line += "; slowest: " + top
	}
	if vlog.IsVerbose() {
		vlog.Verbose("%s", line)
		return
	}
	if scriptDur >= slowScriptPhaseNoticeThreshold {
		vlog.Info("%s", line)
	}
}
