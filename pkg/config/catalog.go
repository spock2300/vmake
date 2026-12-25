package config

import (
	"context"
	"maps"
	"slices"

	"github.com/spock2300/vmake/pkg/api"
)

type CatalogPackage struct {
	Name   string
	Origin api.SourceOrigin
}

type CatalogContainer struct {
	ID       string
	Kind     string
	Version  string
	Commit   string
	LinkPath string
}

type ActiveChipState struct {
	Known    bool
	Profile  api.ChipProfile
	Owner    string
	Conflict string
}

type Preview struct {
	filter         *EffectiveConfig
	Diagnostics    []Diagnostic
	Err            error
	Roots          []string
	ActivePackages map[string]bool
	ActiveDeps     map[string][]string
	DerivedOptions map[string]map[string]any
	DerivedOwners  map[string]map[string]string
	ActiveChip     ActiveChipState
	Toolchain      string
}

type CheckMode uint8

const (
	CheckCommit CheckMode = iota
	CheckStrict
)

type UnitSnapshot struct {
	Preview      Preview
	HasPreview   bool
	InactiveUnit bool
	Consumers    []string
	Presets      map[string]string
}

type DraftSnapshot struct {
	Units map[string]UnitSnapshot
}

type Ports struct {
	EvaluateDraft      func(next *ResolvedProjectConfig, includeActivity bool) (DraftSnapshot, error)
	CheckDraft         func(ctx context.Context, next *ResolvedProjectConfig, mode CheckMode) ([]string, error)
	LookupToolchain    func(name string) ToolchainInfo
	SanitizeDiagnostic func(string) string
}

type Catalog struct {
	ConfigFile          string
	DefaultToolchain    string
	ToolchainOverride   string
	Packages            []CatalogPackage
	LocalPackages       []string
	LocalPackageSet     map[string]bool
	PackageDescriptions map[string]string
	VisibilityErrors    map[string]error
	InGraph             map[string]bool
	HostPackages        map[string]bool
	CompilerIndependent map[string]bool
	Containers          map[string]CatalogContainer
	PackageContainer    map[string]string
	Deps                map[string][]string
	Schemas             map[string]PackageSchema
	Options             map[string]map[string]*api.Option
	AllOptions          map[string]map[string]*api.Option
	InternalOptions     map[string]map[string]string
	GlobalOptions       map[string]*api.Option
	ChipProfiles        map[string]api.ChipProfile
	KConfigs            map[string][]*api.KConfigEntry
	UnitRequires        map[string][]api.BindUnitRequire
	Dependencies        func() *DependencyIndex
}

type ScopeSpec struct {
	Name                string
	DisabledReason      string
	CompilerIndependent bool
	InactiveUnit        bool
	Install             bool
	Roots               []string
	Extends             string
	Consumers           []string
	AllowedPackages     map[string]bool
	Inherited           []ConfigTier
	LeafConfig          *ConfigFile
	OverrideConfig      *ConfigFile
	Values              map[string]map[string]any
	GlobalValues        map[string]any
	DerivedOptions      map[string]map[string]any
	DerivedOwners       map[string]map[string]string
	CurrentToolchain    string
	InitialPreview      Preview
	FocusActive         bool
	InitialPresets      map[string]string
	InitialKConfigText  map[string]string
}

type SessionSpec struct {
	Catalog     *Catalog
	Ports       Ports
	MultiUnit   bool
	Resolved    *ResolvedProjectConfig
	BaseLeaf    *ConfigFile
	Description string
	Clear       ClearPolicy
	Scopes      []ScopeSpec
}

func NormalizeCatalogDeps(packages []CatalogPackage, deps map[string][]string) map[string][]string {
	out := make(map[string][]string, len(deps)+len(packages))
	for _, pkg := range packages {
		if pkg.Name != "" {
			out[pkg.Name] = nil
		}
	}
	for from, list := range deps {
		if from == "" {
			continue
		}
		seen := make(map[string]bool, len(list))
		var clean []string
		for _, to := range list {
			if to == "" || to == from || seen[to] {
				continue
			}
			seen[to] = true
			clean = append(clean, to)
		}
		out[from] = clean
	}
	return out
}

func ExtractLocalPackages(packages []CatalogPackage) ([]string, map[string]bool) {
	localSet := make(map[string]bool, len(packages))
	localOrder := make([]string, 0, len(packages))
	for _, pkg := range packages {
		if pkg.Origin != api.SourceRemote && pkg.Name != "" && !localSet[pkg.Name] {
			localSet[pkg.Name] = true
			localOrder = append(localOrder, pkg.Name)
		}
	}
	return localOrder, localSet
}

func NormalizeCatalog(in *Catalog) *Catalog {
	var out Catalog
	if in != nil {
		out = *in
	}
	if out.Options == nil {
		out.Options = make(map[string]map[string]*api.Option)
	}
	if out.AllOptions == nil {
		out.AllOptions = out.Options
	}
	if out.GlobalOptions == nil {
		out.GlobalOptions = make(map[string]*api.Option)
	}
	if out.ChipProfiles == nil {
		out.ChipProfiles = make(map[string]api.ChipProfile)
	}
	if out.KConfigs == nil {
		out.KConfigs = make(map[string][]*api.KConfigEntry)
	}
	if out.HostPackages == nil {
		out.HostPackages = make(map[string]bool)
	}
	if out.PackageDescriptions == nil {
		out.PackageDescriptions = make(map[string]string)
	}
	if out.Containers == nil {
		out.Containers = make(map[string]CatalogContainer)
	}
	if out.PackageContainer == nil {
		out.PackageContainer = make(map[string]string)
	}
	out.UnitRequires = cloneUnitRequiresMap(out.UnitRequires)
	out.LocalPackages, out.LocalPackageSet = ExtractLocalPackages(out.Packages)
	out.Deps = NormalizeCatalogDeps(out.Packages, out.Deps)

	schemas := make(map[string]PackageSchema, max(len(out.Schemas), len(out.Options)))
	if len(out.Schemas) > 0 {
		maps.Copy(schemas, out.Schemas)
	}
	for name, opts := range out.Options {
		sc, exists := schemas[name]
		if !exists {
			sc = PackageSchema{
				Name:    name,
				Local:   out.LocalPackageSet[name] || api.IsLocalPackageID(name),
				Host:    out.HostPackages[name],
				Deps:    slices.Clone(out.Deps[name]),
				Options: opts,
			}
		} else if sc.Options == nil {
			sc.Options = opts
		}
		if out.HostPackages[name] {
			sc.Host = true
		}
		schemas[name] = sc
	}
	for name := range out.HostPackages {
		if !out.HostPackages[name] {
			continue
		}
		sc := schemas[name]
		sc.Name = name
		sc.Host = true
		if sc.Options == nil {
			sc.Options = out.Options[name]
		}
		schemas[name] = sc
	}
	out.Schemas = schemas
	return &out
}
