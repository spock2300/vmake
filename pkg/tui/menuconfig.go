package tui

import (
	tea "github.com/charmbracelet/bubbletea"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/kconfig"
)

type menuconfigDone struct {
	unit, pkgName string
	input         config.KConfigInput
	text          string
	err           error
}

func toKConfigStageInput(in config.KConfigInput) kconfig.StageInput {
	return kconfig.StageInput{
		Preset:      in.Preset,
		Text:        in.Text,
		ForcePreset: in.ForcePreset,
	}
}

func (m *Model) runMenuconfig(entry *api.KConfigEntry) tea.Cmd {
	pkg, ed := m.selectedPkg, m.ed()
	done := menuconfigDone{unit: ed.Name(), pkgName: pkg, input: ed.KConfigInput(pkg)}
	edit, err := kconfig.NewExternalEditor(m.workDir, entry, m.workDir, toKConfigStageInput(done.input), m.resolveMake())
	if err != nil {
		done.err = err
		return func() tea.Msg { return done }
	}
	return tea.Exec(edit, func(err error) tea.Msg {
		done.text = edit.Text()
		done.err = err
		return done
	})
}
