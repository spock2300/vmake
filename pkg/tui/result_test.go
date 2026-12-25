package tui

import (
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
)

func TestNewModelDescriptionAndDisplayDefaults(t *testing.T) {
	values := map[string]map[string]any{}
	globals := map[string]any{api.ToolchainOptionName: "host"}
	called := ""
	m := NewModel(Input{
		WorkDir: "/w",
		Session: config.NewSession(config.SessionSpec{
			Catalog:     &config.Catalog{Packages: mkSources("app")},
			Description: "desc",
			Ports: config.Ports{
				LookupToolchain: func(name string) config.ToolchainInfo {
					called = name
					return config.ToolchainInfo{TargetOS: "linux"}
				},
			},
			Scopes: []config.ScopeSpec{{
				Name:         config.DefaultUnitName,
				Install:      true,
				Values:       values,
				GlobalValues: globals,
			}},
		}),
	})
	if m.sess().Description() != "desc" || m.sess().OrigDescription() != "desc" {
		t.Fatalf("description = %q / %q, want desc/desc", m.sess().Description(), m.sess().OrigDescription())
	}
	if m.sess().HasChanges() {
		t.Error("construction should not report changes")
	}
	if got := m.result().Session.Description(); got != "desc" {
		t.Errorf("result description = %q, want desc", got)
	}
	if got := m.displayFallback(api.TargetOSOptionName); got != "linux" {
		t.Errorf("display fallback = %v, want linux", got)
	}
	if called != "host" {
		t.Errorf("LookupToolchain called with %q, want host", called)
	}
}

func TestModelResult(t *testing.T) {
	m := testModel(mkSources("app"), nil, nil, map[string]map[string]any{}, "/w", "gcc", nil, nil, nil)
	m.saved = true
	m.sess().SetDescription("desc")
	m.ed().SelectPreset("app", "default")
	m.ed().SetKConfigText("app", "CONFIG_NET=y\n")

	result := m.result()
	if !result.Saved || result.Session.Description() != "desc" {
		t.Fatalf("unexpected result metadata: %+v", result)
	}
	active := result.Session.Active()
	if active.SelectedToolchain() != "gcc" {
		t.Errorf("Toolchain = %q, want gcc", active.SelectedToolchain())
	}
	if active.SparseValues() == nil || active.SparseGlobalValues() == nil {
		t.Fatal("result should expose the model maps")
	}
	if active.KConfigTextFor("app") != "CONFIG_NET=y\n" || active.CurrentPreset("app") != "default" {
		t.Errorf("unexpected kconfig result: text=%q preset=%v", active.KConfigTextFor("app"), active.CurrentPreset("app"))
	}
}

func TestModelResultSparseExplicitAndDerivedDefaults(t *testing.T) {
	opts := map[string]map[string]*api.Option{
		"app": {
			"demo":  mkOpt("demo", api.OptionChoice, "widgets").SetValues("widgets", "music"),
			"debug": mkOpt("debug", api.OptionBool, false),
		},
		"board": {
			"graphics": mkOpt("graphics", api.OptionBool, false),
			"sdcard":   mkOpt("sdcard", api.OptionBool, false),
		},
	}
	globalOpts := map[string]*api.Option{
		"mode": mkOpt("mode", api.OptionChoice, "release").SetValues("debug", "release"),
	}
	m := NewModel(Input{
		WorkDir: "/w",
		Session: config.NewSession(config.SessionSpec{
			Catalog: &config.Catalog{
				Packages:      mkSources("app", "board"),
				Deps:          map[string][]string{"app": {"board"}},
				Options:       opts,
				GlobalOptions: globalOpts,
			},
			Scopes: []config.ScopeSpec{{
				Name:           config.DefaultUnitName,
				Install:        true,
				Values:         map[string]map[string]any{"app": {"demo": "music"}},
				DerivedOptions: map[string]map[string]any{"board": {"graphics": true}},
				GlobalValues:   map[string]any{},
			}},
		}),
	})

	m.selectedPkg = "board"
	m.buildOptionItems()
	if got := m.getValue("graphics"); got != true {
		t.Fatalf("derived graphics display = %v, want true", got)
	}
	if got := m.defaultFor("graphics"); got != true {
		t.Fatalf("derived graphics defaultFor = %v, want true", got)
	}

	res := m.result()
	vals := res.Session.Active().SparseValues()
	if len(vals) != 1 || vals["app"]["demo"] != "music" {
		t.Fatalf("initial sparse result should only contain explicit app/demo, got %v", vals)
	}
	if _, ok := vals["board"]; ok {
		t.Fatalf("untouched derived/default board options must not be saved, got %v", vals)
	}
	if gvals := res.Session.Active().SparseGlobalValues(); len(gvals) != 0 {
		t.Fatalf("untouched global defaults must not be saved, got %v", gvals)
	}

	m.setValue("sdcard", true)
	vals = m.result().Session.Active().SparseValues()
	if vals["board"]["sdcard"] != true {
		t.Fatalf("edited board/sdcard should become explicit, got %v", vals)
	}

	m.selectedPkg = "app"
	m.buildOptionItems()
	m.resetOptionToDefault("demo")
	if !m.ed().HasChanges() || !m.isOptionModified("demo") {
		t.Fatal("resetting explicit app/demo to default should mark it modified")
	}
	vals = m.result().Session.Active().SparseValues()
	if _, ok := vals["app"]["demo"]; ok {
		t.Fatalf("resetting explicit app/demo should remove it from sparse values, got %v", vals)
	}

	m.resetOption("demo")
	vals = m.result().Session.Active().SparseValues()
	if vals["app"]["demo"] != "music" {
		t.Fatalf("restoring app/demo should keep original explicit override, got %v", vals)
	}
}
