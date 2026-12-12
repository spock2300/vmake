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

type Suggestion struct {
	Unit     string `json:"unit"`
	Package  string `json:"package"`
	Active   bool   `json:"active"`
	Edits    []Edit `json:"edits"`
	Impact   Impact `json:"impact"`
	Check    string `json:"check"`
	Blocked  string `json:"blocked,omitempty"`
	revision *byte
	checked  *atomic.Bool
	proof    [32]byte
}
type Analysis struct {
	Status      string       `json:"status"`
	Complete    bool         `json:"complete"`
	Trials      int          `json:"trials"`
	Suggestions []Suggestion `json:"suggestions,omitempty"`
}
type guidedEdit struct {
	unit   string
	before *ConfigFile
	edits  []Edit
}

func (s *ConfigSession) Snapshot() *ConfigSession {
	copy := *s
	copy.undo = nil
	copy.scopes = nil
	copy.scopeMap = make(map[string]*ScopeSession, len(s.scopes))
	for _, u := range s.scopes {
		v := *u
		v.parent = &copy
		v.draftLeaf = u.draftLeaf.Clone()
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
	a := Analysis{Complete: true, Status: "no-suggestion"}
	if e.Active == active {
		a.Status = "satisfied"
		return a, nil
	}
	if e.Root {
		a.Status = "manual"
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
		a.Status = "suggestions"
		if a.Suggestions[0].Blocked != "" {
			a.Status = "blocked"
		}
	}
	return a, nil
}
func (p Suggestion) cost() int {
	cost := plan(p.Edits).cost() + len(p.Impact.Added) + len(p.Impact.Removed)
	if p.Impact.Before.Chip != p.Impact.After.Chip || p.Impact.Before.Toolchain != p.Impact.After.Toolchain {
		cost += 20
	}
	return cost
}
func (p Suggestion) digest() [32]byte { b, _ := json.Marshal(p); return sha256.Sum256(b) }

func (u *ScopeSession) trial(pkg string, active bool, p plan, evidence *attribution) (Suggestion, *ScopeSession) {
	result := Suggestion{Unit: u.name, Package: pkg, Active: active, Edits: slices.Clone(p), revision: u.parent.revision, checked: new(atomic.Bool), Check: "unchecked"}
	v := u.parent.Snapshot().Scope(u.name)
	for _, e := range p {
		if validate := v.parent.validateEdit; validate != nil {
			if err := validate(e.Package, e.Option, e.Value); err != nil {
				result.Blocked = v.parent.diagnostic(err.Error())
				return result, nil
			}
		}
		v.draftLeaf.SetOption(e.Package, e.Option, e.Value)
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
func (u *ScopeSession) revalidate(p Suggestion) (*ScopeSession, error) {
	if p.revision != u.parent.revision || u.name != p.Unit || p.Blocked != "" || p.proof != p.digest() {
		return nil, fmt.Errorf("stale or blocked suggestion; analyze again")
	}
	fresh, v := u.trial(p.Package, p.Active, p.Edits, &attribution{})
	if v == nil || fresh.Blocked != "" || !reflect.DeepEqual(p.Edits, fresh.Edits) || !reflect.DeepEqual(p.Impact, fresh.Impact) {
		return nil, fmt.Errorf("configuration impact changed; analyze and confirm again")
	}
	return v, nil
}
func (u *ScopeSession) publishTrial(v *ScopeSession) {
	v.parent = u.parent
	*u = *v
	u.parent.revision = new(byte)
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
	if s.check == nil {
		return nil, fmt.Errorf("strict configuration check unavailable")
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
	issues, err = s.check(ctx, next)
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
	for i, p := range checked {
		if p.Blocked != "" {
			continue
		}
		result, err := u.CheckSuggestion(ctx, p)
		if err != nil {
			return err
		}
		checked[i] = result
	}
	a.Suggestions = checked
	if !slices.ContainsFunc(checked, func(p Suggestion) bool { return p.Blocked == "" }) {
		a.Status = "blocked"
	}
	return nil
}

func (u *ScopeSession) CheckSuggestion(ctx context.Context, p Suggestion) (Suggestion, error) {
	if err := ctx.Err(); err != nil {
		return Suggestion{}, err
	}
	v, err := u.revalidate(p)
	if err != nil {
		return Suggestion{}, err
	}
	p.checked.Store(true)
	issues, err := v.parent.CheckDraft(ctx)
	if err != nil {
		return Suggestion{}, err
	}
	p.Check = "passed"
	if len(issues) > 0 {
		p.Check = "failed"
		p.Blocked = strings.Join(issues, "; ")
	}
	p.proof = p.digest()
	return p, nil
}

func (u *ScopeSession) ApplySuggestion(p Suggestion) error {
	v, err := u.revalidate(p)
	if err != nil {
		return err
	}
	if p.Check == "unchecked" && p.checked.Load() {
		return fmt.Errorf("use the strict check result or analyze again")
	}
	if p.Check == "passed" {
		issues, err := v.parent.CheckDraft(context.Background())
		if err != nil {
			return err
		}
		if len(issues) != 0 {
			return fmt.Errorf("strict check changed: %s", strings.Join(issues, "; "))
		}
	}
	u.parent.undo = &guidedEdit{unit: u.name, before: u.draftLeaf, edits: slices.Clone(p.Edits)}
	u.publishTrial(v)
	return nil
}
func (u *ScopeSession) UndoSuggestion() error {
	undo := u.parent.undo
	if undo == nil || undo.unit != u.name {
		return fmt.Errorf("no guided edit to undo in this unit")
	}
	v := u.parent.Snapshot().Scope(u.name)
	for _, e := range undo.edits {
		value, explicit, _ := leafKeyState(v.draftLeaf, e.Package, e.Option)
		if !explicit || !SameValue(value, e.Value) {
			return fmt.Errorf("cannot undo: %s:%s has changed", e.Package, e.Option)
		}
		applyDraftLeafKey(v.draftLeaf, "", undo.before, e.Package, e.Option)
	}
	if err := v.evaluateTrial(); err != nil {
		return fmt.Errorf("%s", u.parent.diagnostic(err.Error()))
	}
	u.publishTrial(v)
	u.parent.undo = nil
	return nil
}
