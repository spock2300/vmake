package config

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
)

type CheckStatus string

const (
	CheckUnchecked CheckStatus = "unchecked"
	CheckPassed    CheckStatus = "passed"
	CheckFailed    CheckStatus = "failed"
)

type AnalysisStatus string

const (
	StatusSatisfied    AnalysisStatus = "satisfied"
	StatusSuggestions  AnalysisStatus = "suggestions"
	StatusBlocked      AnalysisStatus = "blocked"
	StatusManual       AnalysisStatus = "manual"
	StatusNoSuggestion AnalysisStatus = "no-suggestion"
)

var draftRevisionSeq atomic.Uint64

func nextDraftRevision() uint64 { return draftRevisionSeq.Add(1) }

type Suggestion struct {
	Unit     string      `json:"unit"`
	Package  string      `json:"package"`
	Active   bool        `json:"active"`
	Edits    []Edit      `json:"edits"`
	Impact   Impact      `json:"impact"`
	Check    CheckStatus `json:"check"`
	Blocked  string      `json:"blocked,omitempty"`
	revision uint64
	checked  *atomic.Bool
	proof    [32]byte
}
type Analysis struct {
	Status      AnalysisStatus `json:"status"`
	Complete    bool           `json:"complete"`
	Trials      int            `json:"trials"`
	Suggestions []Suggestion   `json:"suggestions,omitempty"`
}
type guidedEdit struct {
	before           *ConfigFile
	beforeSuperseded map[string]bool
	edits            []Edit
}

type ToggleOutcome uint8

const (
	ToggleApplied ToggleOutcome = iota
	ToggleMandatory
	ToggleNeedsChoice
)

type ToggleResult struct {
	Outcome    ToggleOutcome
	Analysis   Analysis
	Suggestion Suggestion
}

func (s *ConfigSession) Snapshot() *ConfigSession {
	copy := *s
	copy.lastDraftValid = false
	copy.scopes = nil
	copy.scopeMap = make(map[string]*ScopeSession, len(s.scopes))
	for _, u := range s.scopes {
		v := *u
		v.parent = &copy
		v.undo = nil
		v.explainView = ExplanationView{}
		v.draftLeaf = u.draftLeaf.Clone()
		v.overrideCfg = u.overrideCfg.Clone()
		v.inheritedTiers = cloneConfigTiers(u.inheritedTiers)
		v.inheritedCfg = u.inheritedCfg.Clone()
		v.consumers = slices.Clone(u.consumers)
		v.initialPresets = maps.Clone(u.initialPresets)
		v.initialKConfigText = maps.Clone(u.initialKConfigText)
		v.kconfigDraft = maps.Clone(u.kconfigDraft)
		v.supersededOverrides = maps.Clone(u.supersededOverrides)
		v.captureErrors = maps.Clone(u.captureErrors)
		v.changes = slices.Clone(u.changes)
		copy.scopes = append(copy.scopes, &v)
		copy.scopeMap[u.name] = &v
	}
	return &copy
}
func (s *ConfigSession) SameDraft(snapshot *ConfigSession) bool {
	return snapshot != nil && s.revision == snapshot.revision
}

func (u *ScopeSession) Analyze(ctx context.Context, pkg string, active bool) (Analysis, error) {
	if err := ctx.Err(); err != nil {
		return Analysis{}, err
	}
	e, err := u.Explain(pkg)
	if err != nil {
		return Analysis{}, err
	}
	a := Analysis{Complete: true, Status: StatusNoSuggestion}
	if e.Active == active {
		a.Status = StatusSatisfied
		return a, nil
	}
	if e.Root {
		a.Status = StatusManual
		return a, nil
	}
	solver := search{scope: u}
	plans := solver.candidates(pkg, active)
	var deletionProbe [maxTrials]bool
	var verified []plan
	for a.Trials < len(plans) && a.Trials < maxTrials {
		p := plans[a.Trials]
		if err := ctx.Err(); err != nil {
			return Analysis{}, err
		}
		a.Trials++
		var evidence attribution
		result, trial := u.trial(pkg, active, p, &evidence)
		solver.truncated = solver.truncated || evidence.truncated
		if err := ctx.Err(); err != nil {
			return Analysis{}, err
		}
		if deletionProbe[a.Trials-1] && result.Blocked != "" {
			continue
		}
		if trial != nil && trial.preview.ActivePackages[pkg] != active {
			previous := len(plans)
			plans = solver.refine(plans, p, trial, pkg, active)
			if len(plans) > previous && a.Trials < maxTrials {
				continue
			}
		}
		if result.Blocked == "" {
			verified = append(verified, p)
		}
		if evidence.indirect && len(p) > 1 {
			var covered bool
			first := len(plans)
			plans, covered = solver.reduce(plans, p)
			for i := first; i < min(len(plans), maxTrials); i++ {
				deletionProbe[i] = true
			}
			if !covered {
				continue
			}
		}
		a.Suggestions = append(a.Suggestions, result)
	}
	a.Complete = !solver.truncated && a.Trials == len(plans)
	slices.SortStableFunc(a.Suggestions, func(x, y Suggestion) int {
		if (x.Blocked == "") != (y.Blocked == "") {
			if x.Blocked == "" {
				return -1
			}
			return 1
		}
		return cmp.Compare(x.cost(), y.cost())
	})
	var minimal []Suggestion
	for _, candidate := range a.Suggestions {
		if !slices.ContainsFunc(verified, func(other plan) bool {
			return len(other) < len(candidate.Edits) && plan(candidate.Edits).includes(other)
		}) {
			minimal = append(minimal, candidate)
		}
	}
	a.Suggestions = minimal
	if len(a.Suggestions) > maxResults {
		a.Suggestions = a.Suggestions[:maxResults]
		a.Complete = false
	}
	if len(a.Suggestions) != 0 {
		a.Status = StatusSuggestions
		if a.Suggestions[0].Blocked != "" {
			a.Status = StatusBlocked
		}
	}
	return a, nil
}
func (sug Suggestion) cost() int {
	cost := plan(sug.Edits).cost() + len(sug.Impact.Added) + len(sug.Impact.Removed)
	if sug.Impact.Before.Chip != sug.Impact.After.Chip || sug.Impact.Before.Toolchain != sug.Impact.After.Toolchain {
		cost += 20
	}
	return cost
}
func (sug Suggestion) digest() [32]byte { b, _ := json.Marshal(sug); return sha256.Sum256(b) }

func (u *ScopeSession) trial(pkg string, active bool, p plan, evidence *attribution) (Suggestion, *ScopeSession) {
	result := Suggestion{Unit: u.name, Package: pkg, Active: active, Edits: slices.Clone(p), revision: u.parent.revision, checked: new(atomic.Bool), Check: CheckUnchecked}
	snap := u.parent.Snapshot()
	v := snap.Scope(u.name)
	for _, e := range p {
		if err := v.parent.ValidateHostOption(e.Package, e.Option, e.Value); err != nil {
			result.Blocked = v.parent.diagnostic(err.Error())
			return result, nil
		}
		v.setGuidedOption(e.Package, e.Option, e.Value)
	}
	err := v.evaluateTrial()
	result.Impact = v.impactFrom(u)
	if err != nil {
		result.Blocked = v.parent.diagnostic(err.Error())
		return result, nil
	}
	for _, d := range result.Impact.After.Diagnostics {
		if d.Blocking {
			result.Blocked = d.Message
			return result, nil
		}
	}
	for _, e := range p {
		visible, err := v.visibility(e.Package, v.option(e.Package, e.Option))
		if err != nil || !visible || !SameValue(v.Get(e.Package, e.Option), e.Value) {
			result.Blocked = fmt.Sprintf("option %s:%s is not editable in this configuration", e.Package, e.Option)
			return result, nil
		}
	}
	if v.preview.ActivePackages[pkg] != active {
		result.Blocked = "preview did not reach the requested package state"
		return result, v
	}
	if active {
		for i, e := range p {
			reason, direct := v.changedSource(pkg, e, u, maxDepth, true, evidence)
			result.Edits[i].Reason = reason
			evidence.indirect = evidence.indirect || !direct || reason != e.Reason
			evidence.truncated = evidence.truncated || reason == ""
		}
	}
	result.proof = result.digest()
	return result, v
}
func (u *ScopeSession) evaluateTrial() error {
	u.reeval()
	if err := u.parent.CaptureError(); err != nil {
		return err
	}
	err := u.parent.RefreshDraft(false)
	if err != nil || !u.PreviewAvailable() {
		if u.previewFailure != nil {
			return u.previewFailure
		}
		if err != nil {
			return err
		}
		return fmt.Errorf("configuration preview unavailable")
	}
	return nil
}
func (u *ScopeSession) revalidate(sug Suggestion) (*ScopeSession, error) {
	if sug.revision != u.parent.revision || u.name != sug.Unit || sug.Blocked != "" || sug.proof != sug.digest() {
		return nil, fmt.Errorf("stale or blocked suggestion; analyze again")
	}
	fresh, v := u.trial(sug.Package, sug.Active, sug.Edits, &attribution{})
	if v == nil || fresh.Blocked != "" || !reflect.DeepEqual(sug.Edits, fresh.Edits) || !reflect.DeepEqual(sug.Impact, fresh.Impact) {
		return nil, fmt.Errorf("configuration impact changed; analyze and confirm again")
	}
	return v, nil
}
func (u *ScopeSession) publishTrial(v *ScopeSession) {
	parent := u.parent
	v.parent = parent
	*u = *v
	u.parent.revision = nextDraftRevision()
	u.parent.lastDraftValid = false
	_ = u.parent.RefreshDraft(true)
	u.explainView.Refresh(u)
}
func (s *ConfigSession) CheckDraft(ctx context.Context) (issues []string, err error) {
	defer func() {
		for i, msg := range issues {
			issues[i] = s.diagnostic(msg)
		}
		if err != nil && s.diagnostic(err.Error()) != err.Error() {
			err = fmt.Errorf("%s", s.diagnostic(err.Error()))
		}
	}()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.ports.CheckDraft == nil {
		return nil, fmt.Errorf("strict configuration check unavailable")
	}
	for _, u := range s.scopes {
		if u.disabledReason != "" {
			return nil, fmt.Errorf("%s: %s", u.name, u.disabledReason)
		}
	}
	if err := s.CaptureError(); err != nil {
		return nil, err
	}
	next, err := s.draftResolved()
	if err != nil {
		return nil, err
	}
	issues, err = s.ports.CheckDraft(ctx, next, CheckStrict)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return issues, err
}
func (u *ScopeSession) CheckAnalysis(ctx context.Context, a *Analysis) error {
	if len(a.Suggestions) == 0 {
		return nil
	}
	checked := slices.Clone(a.Suggestions)
	for i, sug := range checked {
		if sug.Blocked != "" {
			continue
		}
		result, err := u.CheckSuggestion(ctx, sug)
		if err != nil {
			return err
		}
		checked[i] = result
	}
	a.Suggestions = checked
	if !slices.ContainsFunc(checked, func(sug Suggestion) bool { return sug.Blocked == "" }) {
		a.Status = StatusBlocked
	}
	return nil
}

func (u *ScopeSession) CheckSuggestion(ctx context.Context, sug Suggestion) (Suggestion, error) {
	if err := ctx.Err(); err != nil {
		return Suggestion{}, err
	}
	v, err := u.revalidate(sug)
	if err != nil {
		return Suggestion{}, err
	}
	sug.checked.Store(true)
	issues, err := v.parent.CheckDraft(ctx)
	if err != nil {
		return Suggestion{}, err
	}
	sug.Check = CheckPassed
	if len(issues) > 0 {
		sug.Check = CheckFailed
		sug.Blocked = strings.Join(issues, "; ")
	}
	sug.proof = sug.digest()
	return sug, nil
}

func (u *ScopeSession) ApplySuggestion(sug Suggestion) error {
	v, err := u.revalidate(sug)
	if err != nil {
		return err
	}
	if sug.Check == CheckUnchecked && sug.checked.Load() {
		return fmt.Errorf("use the strict check result or analyze again")
	}
	if sug.Check == CheckPassed {
		issues, err := v.parent.CheckDraft(context.Background())
		if err != nil {
			return err
		}
		if len(issues) != 0 {
			return fmt.Errorf("strict check changed: %s", strings.Join(issues, "; "))
		}
	}
	v.undo = &guidedEdit{
		before:           u.draftLeaf.Clone(),
		beforeSuperseded: maps.Clone(u.supersededOverrides),
		edits:            slices.Clone(sug.Edits),
	}
	u.publishTrial(v)
	return nil
}
func (u *ScopeSession) UndoSuggestion() error {
	undo := u.undo
	if undo == nil {
		return fmt.Errorf("no guided edit to undo in this unit")
	}
	snap := u.parent.Snapshot()
	v := snap.Scope(u.name)
	for _, e := range undo.edits {
		cfgPkg := normalizeScopePkg(e.Package)
		val, exp, _ := leafKeyState(v.draftLeaf, cfgPkg, e.Option)
		if exp && SameValue(val, e.Value) {
			applyDraftLeafKey(v.draftLeaf, "", undo.before, cfgPkg, e.Option)
			if undo.beforeSuperseded[FormatOptionKey("", cfgPkg, e.Option)] {
				v.markOverrideSuperseded(cfgPkg, e.Option)
			} else if len(v.supersededOverrides) > 0 {
				delete(v.supersededOverrides, FormatOptionKey("", cfgPkg, e.Option))
			}
			continue
		}
		return fmt.Errorf("cannot undo: %s:%s has changed", e.Package, e.Option)
	}
	if err := v.evaluateTrial(); err != nil {
		return fmt.Errorf("%s", u.parent.diagnostic(err.Error()))
	}
	u.publishTrial(v)
	return nil
}

func (u *ScopeSession) TogglePackage(ctx context.Context, pkg string) (ToggleResult, error) {
	if u == nil || pkg == "" || pkg == GlobalScope {
		return ToggleResult{Outcome: ToggleMandatory}, nil
	}
	if u.Catalog().Dependencies == nil || u.PackageActivity(pkg) == PackageMandatory {
		return ToggleResult{Outcome: ToggleMandatory}, nil
	}
	wantActive := !u.preview.ActivePackages[pkg]
	analysis, err := u.Analyze(ctx, pkg, wantActive)
	if err != nil {
		return ToggleResult{}, err
	}
	if analysis.Status == StatusManual {
		return ToggleResult{Outcome: ToggleMandatory, Analysis: analysis}, nil
	}
	if sug, ok := u.uniqueDirectSuggestion(pkg, wantActive, analysis); ok {
		if err := u.ApplySuggestion(sug); err != nil {
			return ToggleResult{}, err
		}
		return ToggleResult{Outcome: ToggleApplied, Analysis: analysis, Suggestion: sug}, nil
	}
	return ToggleResult{Outcome: ToggleNeedsChoice, Analysis: analysis}, nil
}

func (u *ScopeSession) uniqueDirectSuggestion(pkg string, wantActive bool, analysis Analysis) (Suggestion, bool) {
	if analysis.Status != StatusSuggestions {
		return Suggestion{}, false
	}
	var unblocked []Suggestion
	for _, s := range analysis.Suggestions {
		if s.Blocked == "" {
			unblocked = append(unblocked, s)
		}
	}
	if wantActive && len(unblocked) > 1 {
		var selfOnly []Suggestion
		for _, s := range unblocked {
			if len(s.Impact.Removed) == 0 && len(s.Impact.Added) == 1 && s.Impact.Added[0] == pkg {
				selfOnly = append(selfOnly, s)
			}
		}
		if len(selfOnly) == 1 {
			unblocked = selfOnly
		}
	}
	if len(unblocked) != 1 {
		return Suggestion{}, false
	}
	sug := unblocked[0]
	if sug.Impact.Before.Chip != sug.Impact.After.Chip || sug.Impact.Before.Toolchain != sug.Impact.After.Toolchain {
		return Suggestion{}, false
	}
	if wantActive {
		if len(sug.Impact.Removed) > 0 {
			return Suggestion{}, false
		}
	} else {
		if len(sug.Impact.Added) > 0 {
			return Suggestion{}, false
		}
		callers := make(map[string]bool)
		for _, e := range sug.Edits {
			callers[e.Package] = true
		}
		if len(callers) > 1 {
			return Suggestion{}, false
		}
		owned := u.activeSubtreeOf(pkg)
		for _, rem := range sug.Impact.Removed {
			if !owned[rem] {
				return Suggestion{}, false
			}
		}
	}
	return sug, true
}

func (u *ScopeSession) activeSubtreeOf(pkg string) map[string]bool {
	out := map[string]bool{pkg: true}
	activeDeps := u.preview.ActiveDeps
	queue := []string{pkg}
	for i := 0; i < len(queue); i++ {
		cur := queue[i]
		for _, dep := range activeDeps[cur] {
			if !out[dep] {
				out[dep] = true
				queue = append(queue, dep)
			}
		}
	}
	return out
}
