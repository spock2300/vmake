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
	before       *ConfigFile
	beforeShared *ConfigFile
	edits        []Edit
}

func (s *ConfigSession) Snapshot() *ConfigSession {
	copy := *s
	copy.scopes = nil
	copy.scopeMap = make(map[string]*ScopeSession, len(s.scopes))
	for _, u := range s.scopes {
		v := *u
		v.parent = &copy
		v.undo = nil
		v.draftLeaf = u.draftLeaf.Clone()
		v.inheritedTiers = cloneConfigTiers(u.inheritedTiers)
		v.inheritedCfg = u.inheritedCfg.Clone()
		v.consumers = slices.Clone(u.consumers)
		v.initialPresets = maps.Clone(u.initialPresets)
		v.initialKConfigText = maps.Clone(u.initialKConfigText)
		v.kconfigDraft = maps.Clone(u.kconfigDraft)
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
	vShared := snap.Scope(SharedScopeName)
	for _, e := range p {
		if validate := v.parent.validateEdit; validate != nil {
			if err := validate(e.Package, e.Option, e.Value); err != nil {
				result.Blocked = v.parent.diagnostic(err.Error())
				return result, nil
			}
		}
		if vShared != nil && v.TargetsShared(e.Package, e.Option) {
			vShared.Set(e.Package, e.Option, e.Value)
		} else {
			v.draftLeaf.SetOption(e.Package, e.Option, e.Value)
		}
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
	if err := u.parent.CaptureError(); err != nil {
		return err
	}
	u.lastPreviewInput = nil
	prev, ok := u.RefreshPreview()
	if !ok || prev.ActivePackages == nil {
		if prev.Err != nil {
			return prev.Err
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
	sharedChanged := false
	if vShared := v.parent.Scope(SharedScopeName); vShared != nil {
		if curShared := parent.Scope(SharedScopeName); curShared != nil {
			sharedChanged = curShared.evalDigest() != vShared.evalDigest()
			vShared.parent = parent
			*curShared = *vShared
		}
	}
	if sharedChanged {
		parent.syncSharedToUnits()
	}
	v.parent = parent
	*u = *v
	if sharedChanged {
		for _, sc := range parent.scopes {
			if sc != u && !sc.isShared && sc.DisabledReason() == "" {
				sc.lastPreviewInput = nil
				sc.RefreshPreview()
			}
		}
	}
	u.parent.revision = nextDraftRevision()
}
func (s *ConfigSession) CheckDraft(ctx context.Context) (issues []string, err error) {
	return s.runDraftCheck(ctx, s.check, true)
}

func (s *ConfigSession) CheckSave(ctx context.Context) (issues []string, err error) {
	return s.runDraftCheck(ctx, s.validateSave, false)
}

func (s *ConfigSession) runDraftCheck(ctx context.Context, checker DraftChecker, requireChecker bool) (issues []string, err error) {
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
	if checker == nil {
		if requireChecker {
			return nil, fmt.Errorf("strict configuration check unavailable")
		}
		return nil, nil
	}
	for _, u := range s.scopes {
		if u.disabledReason != "" {
			return nil, fmt.Errorf("%s: %s", u.name, u.disabledReason)
		}
	}
	snapshot := s.Snapshot()
	leaf, err := snapshot.Commit(nil)
	if err != nil {
		return nil, err
	}
	next := snapshot.resolved
	if next == nil {
		if snapshot.multiUnit {
			return nil, fmt.Errorf("missing resolved units")
		}
		next = &ResolvedProjectConfig{Leaf: leaf, Units: []*ResolvedUnit{{Name: DefaultUnitName, Install: true, Config: snapshot.Active().MergedDraftConfig()}}}
	}
	issues, err = checker(ctx, next)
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
	var beforeShared *ConfigFile
	if sh := u.SharedScope(); sh != nil && sh.draftLeaf != nil {
		beforeShared = sh.draftLeaf.Clone()
	}
	v.undo = &guidedEdit{before: u.draftLeaf.Clone(), beforeShared: beforeShared, edits: slices.Clone(sug.Edits)}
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
	vShared := snap.Scope(SharedScopeName)
	sharedTouched := false
	for _, e := range undo.edits {
		val, exp, _ := leafKeyState(v.draftLeaf, e.Package, e.Option)
		if exp && SameValue(val, e.Value) {
			applyDraftLeafKey(v.draftLeaf, "", undo.before, e.Package, e.Option)
			continue
		}
		if vShared != nil && undo.beforeShared != nil {
			sVal, sExp, _ := leafKeyState(vShared.draftLeaf, e.Package, e.Option)
			if sExp && SameValue(sVal, e.Value) {
				applyDraftLeafKey(vShared.draftLeaf, "", undo.beforeShared, e.Package, e.Option)
				sharedTouched = true
				continue
			}
		}
		return fmt.Errorf("cannot undo: %s:%s has changed", e.Package, e.Option)
	}
	if sharedTouched && vShared != nil {
		vShared.lastEvalKey = ""
		vShared.reeval()
	}
	if err := v.evaluateTrial(); err != nil {
		return fmt.Errorf("%s", u.parent.diagnostic(err.Error()))
	}
	u.publishTrial(v)
	return nil
}
