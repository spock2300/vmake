package tui

import (
	"fmt"
	"runtime"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
)

func TestHostPackageTUI_TreeBadgeSummaryAndHiddenOptions(t *testing.T) {
	sess := config.NewSession(config.SessionSpec{
		Catalog: &config.Catalog{
			Packages:     mkSources("//app", "//tool"),
			HostPackages: map[string]bool{"//tool": true},
			Deps: map[string][]string{
				"//app": {"//tool"},
			},
			Options: map[string]map[string]*api.Option{
				"//app": {
					"debug": mkOpt("debug", api.OptionBool, true),
				},
				"//tool": {
					api.ToolchainOptionName:    mkOpt(api.ToolchainOptionName, api.OptionChoice, "host").SetValues("host", "host-clang"),
					api.TargetOSOptionName:     mkOpt(api.TargetOSOptionName, api.OptionString, ""),
					api.TargetTripleOptionName: mkOpt(api.TargetTripleOptionName, api.OptionString, ""),
					api.ChipOptionName:         mkOpt(api.ChipOptionName, api.OptionChoice, "stm32").SetValues("stm32", "nrf52"),
					api.OptimizationOptionName: mkOpt(api.OptimizationOptionName, api.OptionChoice, "2").SetValues("0", "2"),
					api.DebugInfoOptionName:    mkOpt(api.DebugInfoOptionName, api.OptionChoice, "on").SetValues("on", "off"),
					api.AssertionsOptionName:   mkOpt(api.AssertionsOptionName, api.OptionChoice, "on").SetValues("on", "off"),
					"verbose":                  mkOpt("verbose", api.OptionBool, false),
				},
			},
			GlobalOptions: map[string]*api.Option{
				api.ToolchainOptionName:    mkOpt(api.ToolchainOptionName, api.OptionChoice, "arm-gcc").SetValues("host", "arm-gcc"),
				api.ChipOptionName:         mkOpt(api.ChipOptionName, api.OptionChoice, "stm32").SetValues("stm32", "nrf52"),
				api.OptimizationOptionName: mkOpt(api.OptimizationOptionName, api.OptionChoice, "0").SetValues("0", "2"),
			},
		},
		Scopes: []config.ScopeSpec{{
			Name:             config.DefaultUnitName,
			Install:          true,
			Values:           map[string]map[string]any{},
			GlobalValues:     map[string]any{},
			CurrentToolchain: "arm-gcc",
		}},
	})

	m := NewModel(Input{Session: sess, WorkDir: "/work"})
	m.language = languageEnglish
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})

	// 1. Tree view marks host package with [host] and not ordinary package.
	initialView := m.View()
	if !strings.Contains(initialView, "[host]") {
		t.Fatalf("tree view should mark host package with [host], got:\n%s", initialView)
	}

	// 2. Navigate to //tool in the tree.
	if !m.jumpToMatch("//tool", "") {
		t.Fatal("failed to select //tool in tree")
	}

	// 3. Visible options for host package hide target_os, target_triple, chip, and target build axes.
	vis := m.visibleOptions()
	visNames := make(map[string]bool, len(vis))
	for _, item := range vis {
		visNames[item.Name] = true
	}
	for _, hidden := range []string{
		api.TargetOSOptionName,
		api.TargetTripleOptionName,
		api.ChipOptionName,
		api.OptimizationOptionName,
		api.DebugInfoOptionName,
		api.AssertionsOptionName,
	} {
		if visNames[hidden] {
			t.Errorf("host package should hide %q from visible options, got %v", hidden, visNames)
		}
	}
	if !visNames[api.ToolchainOptionName] || !visNames["verbose"] {
		t.Errorf("host package should keep toolchain and verbose options, got %v", visNames)
	}

	// 4. Host package summary line shows read-only host platform: host (<GOOS>/<GOARCH>).
	hostView := m.View()
	wantPlatform := fmt.Sprintf("host (%s/%s)", runtime.GOOS, runtime.GOARCH)
	if !strings.Contains(hostView, wantPlatform) {
		t.Fatalf("host package view should display read-only platform %q, got:\n%s", wantPlatform, hostView)
	}
	for _, hidden := range []string{api.TargetOSOptionName, api.TargetTripleOptionName} {
		if strings.Contains(hostView, hidden) {
			t.Errorf("host package view should not render editable %q, got:\n%s", hidden, hostView)
		}
	}

	// 5. Open toolchain choice overlay on host package and verify only host-compatible choices appear.
	m.Update(tea.KeyMsg{Type: tea.KeyTab}) // focus options
	tcIdx := -1
	for i, item := range m.visibleOptions() {
		if item.Name == api.ToolchainOptionName {
			tcIdx = i
			break
		}
	}
	if tcIdx < 0 {
		t.Fatal("toolchain option not found in visible options")
	}
	m.optCursor = tcIdx
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.overlay != overlayChoice {
		t.Fatalf("expected overlayChoice when pressing Enter on toolchain, got %v", m.overlay)
	}
	overlayStr := overlayViewForTest(&m)
	if !strings.Contains(overlayStr, "host") || !strings.Contains(overlayStr, "host-clang") {
		t.Fatalf("toolchain choice overlay missing host toolchains, got:\n%s", overlayStr)
	}
	if strings.Contains(overlayStr, "arm-gcc") {
		t.Fatalf("toolchain choice overlay must not include cross toolchain arm-gcc, got:\n%s", overlayStr)
	}
}

func TestHostPackageTUI_NoOptionsStillShowsReadOnlyPlatformSummary(t *testing.T) {
	sess := config.NewSession(config.SessionSpec{
		Catalog: &config.Catalog{
			Packages:      mkSources("//tool"),
			HostPackages:  map[string]bool{"//tool": true},
			Deps:          map[string][]string{},
			Options:       map[string]map[string]*api.Option{},
			GlobalOptions: map[string]*api.Option{},
		},
	})

	m := NewModel(Input{Session: sess, WorkDir: "/work"})
	m.language = languageEnglish
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	if !m.jumpToMatch("//tool", "") {
		t.Fatal("failed to select //tool in tree")
	}
	view := m.View()
	wantPlatform := fmt.Sprintf("host (%s/%s)", runtime.GOOS, runtime.GOARCH)
	if !strings.Contains(view, wantPlatform) {
		t.Fatalf("host package with no options should still show %q, got:\n%s", wantPlatform, view)
	}
}

func TestHostPackageTUI_MouseClickAccountsForHostSummaryRow(t *testing.T) {
	sess := config.NewSession(config.SessionSpec{
		Catalog: &config.Catalog{
			Packages:     mkSources("//tool"),
			HostPackages: map[string]bool{"//tool": true},
			Deps:         map[string][]string{},
			Options: map[string]map[string]*api.Option{
				"//tool": {
					"verbose": mkOpt("verbose", api.OptionBool, false),
				},
			},
			GlobalOptions: map[string]*api.Option{},
		},
	})

	m := NewModel(Input{Session: sess, WorkDir: "/work"})
	m.language = languageEnglish
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	if !m.jumpToMatch("//tool", "") {
		t.Fatal("failed to select //tool in tree")
	}

	s := m.layout()
	var optRow *panelRowTarget
	for i := range s.optionRows {
		if s.optionRows[i].index == 0 {
			optRow = &s.optionRows[i]
			break
		}
	}
	if optRow == nil {
		t.Fatalf("option row 0 not found in layout: %+v", s.optionRows)
	}

	m.Update(tea.MouseMsg{
		X:      s.optionsLeft + 4,
		Y:      optRow.y,
		Button: tea.MouseButtonLeft,
		Action: tea.MouseActionPress,
	})
	if got := m.ed().Get("//tool", "verbose"); got != true {
		t.Fatalf("clicking verbose row should toggle it to true, got %v", got)
	}
}
