package config

import (
	"context"

	"github.com/spock2300/vmake/pkg/api"
)

type WorkbenchPackage struct {
	Name   string
	Origin api.SourceOrigin
}

type WorkbenchContainer struct {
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

type WorkbenchScope struct {
	DisabledReason      string
	Name                string
	IsShared            bool
	CompilerIndependent bool
	InactiveUnit        bool
	Install             bool
	Roots               []string
	Extends             string
	Consumers           []string
	AllowedPackages     map[string]bool
	Inherited           []ConfigTier
	LeafConfig          *ConfigFile
	Values              map[string]map[string]any
	GlobalValues        map[string]any
	DerivedOptions      map[string]map[string]any
	DerivedOwners       map[string]map[string]string
	CurrentToolchain    string
	InitialPreview      Preview
	FocusActive         bool
	Preview             func(cfg *ConfigFile) (Preview, bool)
	InitialPresets      map[string]string
	InitialKConfigText  map[string]string
}

type DraftChecker func(context.Context, *ResolvedProjectConfig) ([]string, error)
type UnitActivityRefresher func(*ResolvedProjectConfig) (inactive map[string]bool, consumers map[string][]string)
type UnitPreviewRefresher func(*ResolvedProjectConfig) map[string]Preview

type Workbench struct {
	ValidateEdit        func(string, string, any) error
	PublicDiagnostic    func(string) string
	Check               DraftChecker
	RefreshUnitActivity UnitActivityRefresher
	RefreshUnitPreviews UnitPreviewRefresher
	Dependencies        func() *DependencyIndex
	Packages            []WorkbenchPackage
	SharedPackages      map[string]bool
	PackageDescriptions map[string]string
	HostPackages        map[string]bool
	Containers          map[string]WorkbenchContainer
	PackageContainer    map[string]string
	Deps                map[string][]string
	Options             map[string]map[string]*api.Option
	UnitRequires        map[string][]api.BindUnitRequire
	GlobalOptions       map[string]*api.Option
	ChipProfiles        map[string]api.ChipProfile
	KConfigs            map[string][]*api.KConfigEntry
	ConfigFile          string
	Description         string
	Eval                EvalFunc
	DisplayDefaults     func(toolchain string) map[string]any

	MultiUnit  bool
	Resolved   *ResolvedProjectConfig
	LeafConfig *ConfigFile
	Scopes     []WorkbenchScope
}

func (wb *Workbench) ScopeByName(name string) *WorkbenchScope {
	if wb == nil {
		return nil
	}
	for i := range wb.Scopes {
		if wb.Scopes[i].Name == name {
			return &wb.Scopes[i]
		}
	}
	return nil
}
