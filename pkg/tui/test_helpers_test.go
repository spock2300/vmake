package tui

import (
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
)

func testModel(
	packages []config.CatalogPackage,
	deps map[string][]string,
	options map[string]map[string]*api.Option,
	values map[string]map[string]any,
	workDir string,
	currentToolchain string,
	globalOptions map[string]*api.Option,
	globalValues map[string]any,
	kconfigs map[string][]*api.KConfigEntry,
) Model {
	var initialPresets map[string]string
	for pkg, entries := range kconfigs {
		if len(entries) > 0 {
			if def := api.BindKConfigSpec(entries[0]).DefaultPreset; def != "" {
				if initialPresets == nil {
					initialPresets = make(map[string]string)
				}
				initialPresets[pkg] = def
			}
		}
	}
	return NewModel(Input{
		WorkDir: workDir,
		Session: config.NewSession(config.SessionSpec{
			Catalog: &config.Catalog{
				Packages:      packages,
				Deps:          deps,
				Options:       options,
				GlobalOptions: globalOptions,
				KConfigs:      kconfigs,
			},
			Scopes: []config.ScopeSpec{{
				Name:             config.DefaultUnitName,
				Install:          true,
				Values:           values,
				GlobalValues:     globalValues,
				CurrentToolchain: currentToolchain,
				InitialPresets:   initialPresets,
			}},
		}),
	})
}

func overlayViewForTest(m *Model) string {
	switch m.overlay {
	case overlayChoice, overlayLanguage:
		layout, _ := m.choiceDialogLayout()
		return layout.view
	case overlayDetail:
		layout, _, _, _ := m.detailDialogLayout()
		return layout.view
	}
	return ""
}

func detailOverlayViewForTest(m *Model) string {
	layout, _, _, _ := m.detailDialogLayout()
	return layout.view
}
