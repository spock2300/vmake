package config

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/spock2300/vmake/pkg/api"
)

type ChangeKind uint8

const (
	ChangeDescription ChangeKind = iota
	ChangeKConfig
	ChangeOption
)

type Change struct {
	Kind                  ChangeKind
	Unit, Package, Option string
}

type kconfigValue struct{ preset, text string }

func (u *ScopeSession) refreshChanges() {
	u.parent.revision = nextDraftRevision()
	unit := ""
	if u.parent.multiUnit {
		unit = u.name
	}
	u.changes = u.changes[:0]
	options := func(pkg string, keys []string) {
		for _, name := range keys {
			if u.IsModified(pkg, name) {
				u.changes = append(u.changes, Change{ChangeOption, unit, pkg, name})
			}
		}
	}
	options("", u.allLeafGlobalKeys())
	for _, pkg := range u.allLeafPackages() {
		if _, ok := u.kconfigDraft[pkg]; ok {
			u.changes = append(u.changes, Change{ChangeKConfig, unit, pkg, ""})
		}
		options(pkg, u.allLeafPkgKeys(pkg))
	}
}

func (s *ConfigSession) descriptionChanged() bool { return s.desc != s.origDesc }

func (s *ConfigSession) Changes() []Change {
	if s == nil {
		return nil
	}
	var changes []Change
	if s.descriptionChanged() {
		changes = append(changes, Change{Kind: ChangeDescription})
	}
	for _, u := range s.scopes {
		changes = append(changes, u.changes...)
	}
	slices.SortStableFunc(changes, func(a, b Change) int { return strings.Compare(a.Unit, b.Unit) })
	return changes
}

func (s *ConfigSession) HasChanges() bool { return s.TotalModifiedCount() != 0 }
func (s *ConfigSession) TotalModifiedCount() int {
	if s == nil {
		return 0
	}
	n := 0
	if s.descriptionChanged() {
		n++
	}
	for _, u := range s.scopes {
		n += u.ModifiedCount()
	}
	return n
}

func (s *ConfigSession) AllDiffs() []OptionDiff {
	var all []OptionDiff
	if s != nil {
		for _, u := range s.scopes {
			all = append(all, u.Diff()...)
		}
	}
	return all
}

func (u *ScopeSession) Diff() []OptionDiff {
	var diffs []OptionDiff
	for _, c := range u.changes {
		if c.Kind != ChangeOption {
			continue
		}
		pkg, name := c.Package, c.Option
		ref := Ref{Pkg: pkg, Option: name}
		_, oldExplicit, oldCleared := leafKeyState(u.origLeaf, pkg, name)
		_, newExplicit, newCleared := leafKeyState(u.draftLeaf, pkg, name)
		diffs = append(diffs, OptionDiff{
			Unit: c.Unit, Package: pkg, Option: name,
			Old: u.Orig(pkg, name), New: u.Get(pkg, name),
			OldExplicit: oldExplicit, NewExplicit: newExplicit,
			OldCleared: oldCleared, NewCleared: newCleared,
			OldProvenance: u.origEC.Value(ref).Provenance, NewProvenance: u.curEC.Value(ref).Provenance,
			DerivedOwner: u.derivedOwners[pkg][name],
		})
	}
	return diffs
}

func (u *ScopeSession) HasChanges() bool               { return u.ModifiedCount() != 0 }
func (u *ScopeSession) ModifiedCount() int             { return len(u.changes) }
func (u *ScopeSession) PkgHasModified(pkg string) bool { return u.PkgModifiedCount(pkg) != 0 }
func (u *ScopeSession) PkgModifiedCount(pkg string) int {
	pkg = normalizeScopePkg(pkg)
	n := 0
	for _, change := range u.changes {
		if change.Package == pkg {
			n++
		}
	}
	return n
}

func (u *ScopeSession) kconfigValue(pkg string) kconfigValue {
	if value, ok := u.kconfigDraft[pkg]; ok {
		return value
	}
	return kconfigValue{u.baselinePreset(pkg), u.initialKConfigText[pkg]}
}

type KConfigInput struct {
	Preset, Text string
	ForcePreset  bool
}

func (u *ScopeSession) KConfigDiff(pkg string) (KConfigInput, KConfigInput) {
	return KConfigInput{Preset: u.baselinePreset(pkg), Text: u.initialKConfigText[pkg]}, u.KConfigInput(pkg)
}

func (u *ScopeSession) KConfigInput(pkg string) KConfigInput {
	v := u.kconfigValue(pkg)
	explicit := v.preset != u.baselinePreset(pkg)
	if !explicit {
		e, ok := u.origLeaf.Entries[pkg]
		if !u.origLeaf.ClearedFields["entries"] && (!ok || e != nil && e.SelectedPreset == "" && !e.ClearedFields["selected_preset"]) {
			e = u.inheritedCfg.Entries[pkg]
		}
		explicit = e != nil && e.SelectedPreset != ""
	}
	return KConfigInput{Preset: v.preset, Text: v.text, ForcePreset: v.text == "" && v.preset != "" && explicit}
}

func (u *ScopeSession) CurrentPreset(pkg string) string  { return u.kconfigValue(pkg).preset }
func (u *ScopeSession) KConfigTextFor(pkg string) string { return u.kconfigValue(pkg).text }
func (u *ScopeSession) SelectPreset(pkg, name string) {
	if u.DisabledReason() != "" || name == u.CurrentPreset(pkg) {
		return
	}
	if name == u.baselinePreset(pkg) {
		delete(u.kconfigDraft, pkg)
	} else {
		u.kconfigDraft[pkg] = kconfigValue{preset: name}
	}
	u.refreshChanges()
}

func (u *ScopeSession) SetKConfigText(pkg, text string) {
	if u.DisabledReason() != "" {
		return
	}
	delete(u.captureErrors, pkg)
	v := kconfigValue{u.CurrentPreset(pkg), text}
	if v.preset == u.baselinePreset(pkg) && text == u.initialKConfigText[pkg] {
		delete(u.kconfigDraft, pkg)
	} else {
		u.kconfigDraft[pkg] = v
	}
	u.refreshChanges()
}

func (u *ScopeSession) RecordKConfigError(pkg string, err error) {
	u.parent.revision = nextDraftRevision()
	if err == nil {
		delete(u.captureErrors, pkg)
	} else {
		u.captureErrors[pkg] = err
	}
}
func (s *ConfigSession) CaptureError() error {
	for _, u := range s.scopes {
		for _, pkg := range slices.Sorted(maps.Keys(u.captureErrors)) {
			return fmt.Errorf("%s: %s: %w", u.name, pkg, u.captureErrors[pkg])
		}
	}
	return nil
}

func (u *ScopeSession) expandDraftMasks() {
	leaf := u.draftLeaf
	u.expandMask(leaf, Change{Kind: ChangeOption})
	for pkg := range u.inheritedCfg.Entries {
		u.expandMask(leaf, Change{Kind: ChangeOption, Package: pkg})
	}
}

func maskedKeys(inherited map[string]any) map[string]any {
	options := make(map[string]any, len(inherited))
	for key := range inherited {
		options[key] = nil
	}
	return options
}

func (u *ScopeSession) expandMask(out *ConfigFile, c Change) {
	if c.Unit == SharedScopeName && out != nil && out.ClearedFields["shared"] {
		delete(out.ClearedFields, "shared")
		out.Shared = &SharedConfig{
			Entries:       make(map[string]*EntryConfig),
			ClearedFields: map[string]bool{"global": true, "entries": true},
		}
	}
	pkg := c.Package
	if pkg == "" {
		parent := u.inheritedCfg.Global
		if parent == nil {
			return
		}
		scope, ok := out.optionScope(c.Unit, false)
		if !ok {
			return
		}
		if scope.cleared["global"] {
			delete(scope.cleared, "global")
			*scope.global = &GlobalConfig{ClearedFields: map[string]bool{"options": true}}
			if parent.Toolchain != "" {
				(*scope.global).ClearedFields["toolchain"] = true
			}
		}
		if g := *scope.global; c.Option != api.ToolchainOptionName && g != nil && g.ClearedFields["options"] {
			g.Options = maskedKeys(parent.Options)
			delete(g.ClearedFields, "options")
		}
		return
	}
	scope, ok := out.optionScope(c.Unit, c.Unit != "")
	if !ok {
		return
	}
	entries := *scope.entries
	if scope.cleared["entries"] {
		entries = scope.ensureEntries()
		for name := range u.inheritedCfg.Entries {
			entries[name] = nil
		}
		delete(scope.cleared, "entries")
	}
	inherited := u.inheritedCfg.Entries[pkg]
	entry, ok := entries[pkg]
	if inherited == nil || !ok {
		return
	}
	if entry == nil {
		entry = newEntryConfig()
		entries[pkg] = entry
		entry.ClearedFields = map[string]bool{}
		if inherited.SelectedPreset != "" {
			entry.ClearedFields["selected_preset"] = true
		}
		if inherited.KConfig != "" {
			entry.ClearedFields["kconfig"] = true
		}
		if len(inherited.Options) > 0 {
			entry.ClearedFields["options"] = true
		}
	}
	if c.Kind == ChangeOption && entry.ClearedFields["options"] {
		entry.Options = maskedKeys(inherited.Options)
		delete(entry.ClearedFields, "options")
	}
}

func (u *ScopeSession) applyKConfig(out *ConfigFile, c Change) {
	pkg := c.Package
	value := u.kconfigDraft[pkg]
	entry := getOrCreateTargetEntry(out, c.Unit, pkg)
	if value.preset != u.baselinePreset(pkg) {
		entry.SelectedPreset = value.preset
		delete(entry.ClearedFields, "selected_preset")
	}
	entry.KConfig = value.text
	delete(entry.ClearedFields, "kconfig")
	if inherited := u.inheritedCfg.Entries[pkg]; value.text == "" && inherited != nil && inherited.KConfig != "" {
		if entry.ClearedFields == nil {
			entry.ClearedFields = make(map[string]bool)
		}
		entry.ClearedFields["kconfig"] = true
	}
	setTargetEntry(out, c.Unit, pkg, entry)
}

func (s *ConfigSession) Commit(publish func(*ResolvedProjectConfig) error) (*ConfigFile, error) {
	if s == nil {
		return newConfigFile(), nil
	}
	if !s.CanEdit() {
		return nil, fmt.Errorf("no editable configuration scopes")
	}
	if err := s.CaptureError(); err != nil {
		return nil, err
	}
	var out *ConfigFile
	switch {
	case s.baseLeaf != nil:
		out = s.baseLeaf.Clone()
	case s.resolved != nil && s.resolved.Leaf != nil:
		out = s.resolved.Leaf.Clone()
	case !s.multiUnit && len(s.scopes) == 1:
		out = s.scopes[0].origLeaf.Clone()
	default:
		out = newConfigFile()
	}
	if s.multiUnit {
		out.HasUnitsField = true
		if out.Units == nil {
			out.Units = make(map[string]*UnitConfig)
		}
	}
	for _, c := range s.Changes() {
		if c.Kind != ChangeDescription {
			s.Scope(c.Unit).expandMask(out, c)
		}
		switch c.Kind {
		case ChangeDescription:
			out.Description = s.desc
		case ChangeOption:
			applyDraftLeafKey(out, c.Unit, s.Scope(c.Unit).draftLeaf, c.Package, c.Option)
		case ChangeKConfig:
			s.Scope(c.Unit).applyKConfig(out, c)
		}
	}
	PruneEmptyEntries(out)
	for _, u := range s.scopes {
		if u.disabledReason != "" && !u.isShared && s.multiUnit && s.baseLeaf != nil {
			if original, ok := s.baseLeaf.Units[u.name]; ok {
				out.Units[u.name] = original.Clone()
			}
		}
	}
	next := s.resolved
	if next != nil {
		basis := configBasis{}
		if next.basis != nil {
			basis = *next.basis
		}
		var err error
		next, err = basis.resolve(next.Path, out)
		if err != nil {
			return nil, err
		}
	}
	if publish != nil {
		for _, scope := range s.scopes {
			if scope.HasChanges() && scope.previewFn != nil && scope.DisabledReason() == "" {
				if preview, ok := scope.RefreshPreview(); !ok {
					if preview.Err != nil {
						return nil, fmt.Errorf("%s: %w", scope.Name(), preview.Err)
					}
					return nil, fmt.Errorf("%s: cannot evaluate configuration draft; check dependencies and derived options", scope.Name())
				}
				for _, d := range scope.Diagnostics() {
					if d.Blocking {
						return nil, fmt.Errorf("%s: %s", scope.Name(), d.Message)
					}
				}
			}
		}
		if next == nil {
			return nil, fmt.Errorf("cannot publish without a resolved project")
		}
		if err := publish(next); err != nil {
			return nil, err
		}
	}
	s.revision = nextDraftRevision()
	s.resolved, s.baseLeaf, s.origDesc = next, out.Clone(), s.desc
	for _, u := range s.scopes {
		for pkg, v := range u.kconfigDraft {
			u.initialPresets[pkg], u.initialKConfigText[pkg] = v.preset, v.text
		}
		clear(u.kconfigDraft)
		if next != nil {
			var unit *ResolvedUnit
			if u.isShared {
				unit = next.Shared
			} else {
				unit = next.UnitMap[u.name]
			}
			if unit != nil {
				u.draftLeaf = unit.Leaf.Clone()
				u.inheritedTiers = cloneConfigTiers(unit.Inherited)
				u.inheritedCfg, u.inheritedProv = foldEvalTiers(u.inheritedTiers, nil)
			} else {
				u.draftLeaf = newConfigFile()
			}
			if u.draftLeaf == nil {
				u.draftLeaf = newConfigFile()
			}
			u.expandDraftMasks()
			u.lastEvalKey = ""
			u.reeval()
		} else {
			for _, c := range u.changes {
				if c.Kind == ChangeKConfig {
					SetEntry(u.draftLeaf, c.Package, getOrCreateTargetEntry(out, c.Unit, c.Package).Clone())
				}
			}
		}
		u.undo = nil
		u.origPreview = u.preview
		u.origLeaf, u.origEC, u.changes = u.draftLeaf.Clone(), u.curEC, nil
	}
	return out, nil
}
