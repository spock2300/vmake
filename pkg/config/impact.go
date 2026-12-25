package config

import (
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/spock2300/vmake/pkg/api"
)

type OptionImpact struct {
	Package string         `json:"package"`
	Option  string         `json:"option"`
	Before  ResolvedOption `json:"before"`
	After   ResolvedOption `json:"after"`
}
type BuildSettings struct {
	Unavailable bool          `json:"unavailable,omitempty"`
	Chip        string        `json:"chip"`
	Toolchain   string        `json:"toolchain"`
	Platform    api.Platform  `json:"platform"`
	Axes        api.BuildAxes `json:"axes"`
	Diagnostics []Diagnostic  `json:"diagnostics,omitempty"`
}
type Impact struct {
	Options []OptionImpact `json:"options,omitempty"`
	Added   []string       `json:"added,omitempty"`
	Removed []string       `json:"removed,omitempty"`
	Before  BuildSettings  `json:"before"`
	After   BuildSettings  `json:"after"`
}

func (s *ConfigSession) diagnostic(message string) string {
	if s != nil && s.ports.SanitizeDiagnostic != nil {
		return s.ports.SanitizeDiagnostic(message)
	}
	return message
}
func (u *ScopeSession) settings() BuildSettings {
	if u.previewFailure != nil {
		return BuildSettings{Unavailable: true, Diagnostics: []Diagnostic{{Kind: DiagEvaluation, Blocking: true, Message: u.parent.diagnostic(u.previewFailure.Error())}}}
	}
	platform, _ := u.curEC.ProjectPlatform()
	ds := slices.Clone(u.Diagnostics())
	for i, d := range ds {
		msg := u.parent.diagnostic(d.Message)
		if msg != d.Message || u.parent.diagnostic(d.Package) != d.Package {
			ds[i] = Diagnostic{Kind: d.Kind, Blocking: d.Blocking, Message: "configuration issue in a private package or option"}
		}
	}
	return BuildSettings{Chip: u.preview.ActiveChip.Profile.Name, Toolchain: u.preview.Toolchain, Platform: platform, Axes: u.curEC.BuildAxes(), Diagnostics: ds}
}
func (u *ScopeSession) publicValue(pkg, name string) ResolvedOption {
	return u.visibleOwner(u.Value(Ref{Pkg: pkg, Option: name}))
}
func (u *ScopeSession) visibleOwner(v ResolvedOption) ResolvedOption {
	if v.Owner != "" && u.Catalog().Dependencies != nil {
		ownerPkg := v.Owner
		if strings.HasPrefix(ownerPkg, "@") {
			if _, rest, ok := strings.Cut(ownerPkg[1:], ":"); ok {
				ownerPkg = rest
			}
		}
		if _, ok := u.Catalog().Dependencies().outgoing[ownerPkg]; !ok {
			v.Owner = ""
		}
	}
	return v
}
func (u *ScopeSession) impactFrom(base *ScopeSession) Impact {
	impact := Impact{Before: base.settings(), After: u.settings()}
	if u.previewFailure != nil {
		return impact
	}
	for pkg, on := range u.preview.ActivePackages {
		if on && !base.preview.ActivePackages[pkg] {
			impact.Added = append(impact.Added, pkg)
		}
	}
	for pkg, on := range base.preview.ActivePackages {
		if on && !u.preview.ActivePackages[pkg] {
			impact.Removed = append(impact.Removed, pkg)
		}
	}
	slices.Sort(impact.Added)
	slices.Sort(impact.Removed)
	diff := func(pkg string, opts map[string]*api.Option) {
		for _, key := range slices.Sorted(maps.Keys(opts)) {
			if pkg != "" && opts[key].IsGlobal() {
				continue
			}
			a, b := base.publicValue(pkg, key), u.publicValue(pkg, key)
			if !reflect.DeepEqual(a, b) {
				impact.Options = append(impact.Options, OptionImpact{pkg, key, a, b})
			}
		}
	}
	diff("", u.GlobalOptions())
	for _, pkg := range slices.Sorted(maps.Keys(u.Options())) {
		diff(pkg, u.Options()[pkg])
	}
	return impact
}
func (u *ScopeSession) DraftImpact() Impact {
	base := *u
	base.preview, base.curEC, base.previewFailure = u.origPreview, u.origEC, nil
	return u.impactFrom(&base)
}
