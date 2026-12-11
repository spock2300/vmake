package main

import (
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
)

type singleSessionInput struct {
	Options          map[string]map[string]*api.Option
	Values           map[string]map[string]any
	DerivedOptions   map[string]map[string]any
	DerivedOwners    map[string]map[string]string
	CurrentToolchain string
	GlobalOptions    map[string]*api.Option
	GlobalValues     map[string]any
	ChipProfiles     map[string]api.ChipProfile
	ActiveChip       config.ActiveChipState
	KConfigs         map[string][]*api.KConfigEntry
	Description      string
	DisplayDefaults  func(toolchain string) map[string]any
	BaseLeaf         *config.ConfigFile
	Inherited        []config.ConfigTier
	InitialPreview   config.Preview
	FocusActive      bool
	Preview          func(cfg *config.ConfigFile) (config.Preview, bool)
}

func testSingleSession(in singleSessionInput) *config.ConfigSession {
	preview := in.InitialPreview
	if in.ActiveChip.Known && !preview.ActiveChip.Known {
		preview.ActiveChip = in.ActiveChip
	}
	scope := config.WorkbenchScope{
		Name:             config.DefaultUnitName,
		Install:          true,
		Inherited:        in.Inherited,
		LeafConfig:       in.BaseLeaf,
		Values:           in.Values,
		GlobalValues:     in.GlobalValues,
		DerivedOptions:   in.DerivedOptions,
		DerivedOwners:    in.DerivedOwners,
		CurrentToolchain: in.CurrentToolchain,
		InitialPreview:   preview,
		FocusActive:      in.FocusActive,
		Preview:          in.Preview,
	}
	return config.NewSession(config.SessionInput{
		MultiUnit:       false,
		BaseLeaf:        in.BaseLeaf,
		Description:     in.Description,
		Options:         in.Options,
		GlobalOptions:   in.GlobalOptions,
		ChipProfiles:    in.ChipProfiles,
		KConfigs:        in.KConfigs,
		DisplayDefaults: in.DisplayDefaults,
		Scopes:          []config.WorkbenchScope{scope},
	})
}
