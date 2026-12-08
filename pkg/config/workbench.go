package config

import (
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/buildscript"
)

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
	Roots          []string
	ActivePackages map[string]bool
	ActiveDeps     map[string][]string
	DerivedOptions map[string]map[string]any
	DerivedOwners  map[string]map[string]string
	ActiveChip     ActiveChipState
}

type WorkbenchUnit struct {
	Name                string
	Install             bool
	Roots               []string
	Extends             string
	Consumers           []string
	Inherited           *ConfigFile
	InheritedProvenance OptionProvenance
	Workbench           *Workbench
	Provenance          OptionProvenance
}

type Workbench struct {
	Packages         []buildscript.Source
	HostPackages     map[string]bool
	Containers       map[string]WorkbenchContainer
	PackageContainer map[string]string
	Deps             map[string][]string
	Options          map[string]map[string]*api.Option
	Values           map[string]map[string]any
	DerivedOptions   map[string]map[string]any
	FocusActive      bool
	InitialPreview   Preview
	BaseConfig       *ConfigFile
	Preview          func(cfg *ConfigFile) (Preview, bool)
	CurrentToolchain string
	GlobalOptions    map[string]*api.Option
	GlobalValues     map[string]any
	ChipProfiles     map[string]api.ChipProfile
	KConfigs         map[string][]*api.KConfigEntry
	ConfigFile       string
	Description      string
	DisplayDefaults  func(toolchain string) map[string]any

	MultiUnit  bool
	Resolved   *ResolvedProjectConfig
	Units      []*WorkbenchUnit
	Provenance OptionProvenance
}
