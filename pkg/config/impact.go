package config

import (
	"maps"
	"slices"

	"github.com/spock2300/vmake/pkg/api"
)

type OptionImpact struct {
	Package string         `json:"package"`
	Option  string         `json:"option"`
	Before  ResolvedOption `json:"before"`
	After   ResolvedOption `json:"after"`
}
type BuildSettings struct {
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

func (u *ScopeSession) settings() BuildSettings {
	platform, _ := u.curEC.ProjectPlatform()
	return BuildSettings{Chip: u.preview.ActiveChip.Profile.Name, Toolchain: u.preview.Toolchain, Platform: platform, Axes: u.curEC.BuildAxes(), Diagnostics: u.Diagnostics()}
}
func (u *ScopeSession) publicValue(pkg, name string) ResolvedOption {
	v := u.Value(Ref{Pkg: pkg, Option: name})
	if v.Owner != "" && u.parent.dependencies != nil {
		if _, ok := u.parent.dependencies().outgoing[v.Owner]; !ok {
			v.Owner = ""
		}
	}
	return v
}
func (u *ScopeSession) impactFrom(base *ScopeSession) Impact {
	impact := Impact{Before: base.settings(), After: u.settings()}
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
			if a != b {
				impact.Options = append(impact.Options, OptionImpact{pkg, key, a, b})
			}
		}
	}
	diff("", u.GlobalOptions)
	for _, pkg := range slices.Sorted(maps.Keys(u.Options)) {
		diff(pkg, u.Options[pkg])
	}
	return impact
}
func (u *ScopeSession) DraftImpact() Impact {
	base := *u
	base.preview, base.curEC = u.origPreview, u.origEC
	return u.impactFrom(&base)
}
