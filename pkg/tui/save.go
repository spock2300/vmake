package tui

import (
	"errors"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/spock2300/vmake/pkg/config"
)

func (m *Model) localized(en, zh string) string {
	if m.language == languageChinese {
		return zh
	}
	return en
}

func (m *Model) showFailure(err error) {
	m.saveError = err
	m.saved = false
	m.confirmReload = false
	m.overlay = overlayFailure
	m.detailOff = 0
}

func (m *Model) failureAction(action string) (tea.Model, tea.Cmd) {
	var conflict *config.ConfigConflict
	if !errors.As(m.saveError, &conflict) {
		return m, nil
	}
	switch action {
	case "q":
		m.saved = false
		return m, tea.Quit
	case "l":
		m.confirmReload = true
		m.detailOff = 0
	case "y":
		if !m.confirmReload || m.reload == nil {
			return m, nil
		}
		next, err := m.reload()
		if err != nil {
			m.showFailure(errors.Join(conflict, err))
			return m, nil
		}
		fresh := NewModel(next)
		fresh.width, fresh.height, fresh.language = m.width, m.height, m.language
		*m = fresh
	}
	return m, nil
}

func (m *Model) messageContent() string {
	if m.overlay == overlayHelp {
		mode := m.text(textPackages) + " · [ ] " + m.text(textStepDeps)
		if m.focusArea == 1 {
			mode = m.text(textOptions) + m.localized(" · ? details · r reset · R clear or mask", " · ? 详情 · r 恢复基准 · R 清除或遮断")
		}
		if m.guide.enabled {
			mode += m.localized("\ni conditions · v view · e analyze · U undo\nCtrl+K strict check · Enter review / apply", "\ni 条件 · v 切换视图 · e 分析 · U 撤销引导\nCtrl+K 严格校验 · Enter 确认 / 应用")
		}
		return mode + "\n" + m.localized("Tab switch panel · / search · a advanced\nu units · < > previous/next · D description\nCtrl+D changes · Ctrl+S save and exit · Esc back", "Tab 切换栏 · / 搜索 · a 高级选项\nu 单元列表 · < > 上下单元 · D 说明\nCtrl+D 差异 · Ctrl+S 保存退出 · Esc 返回")
	}
	var conflict *config.ConfigConflict
	title := m.localized("Save failed · Esc back · Ctrl+D changes", "保存失败 · Esc 返回 · Ctrl+D 查看差异")
	if errors.As(m.saveError, &conflict) {
		title = m.localized("Esc back · l reload · q quit without saving", "Esc 返回 · l 重载 · q 放弃并退出")
		if m.confirmReload {
			title = m.localized("Discard draft and reload? y confirm · Esc back", "放弃草稿并重载？y 确认 · Esc 返回")
		}
	}
	return title + "\n" + m.saveError.Error()
}

func intent(value any, explicit, cleared bool, source config.Provenance) string {
	leaf := "∅"
	if cleared {
		leaf = "null"
	} else if explicit {
		leaf = fmt.Sprintf("%v", value)
	}
	return fmt.Sprintf("%s [%s]", leaf, source)
}

func (m *Model) showChanges() {
	m.closeOverlay()
	m.overlay = overlayChanges
	m.choiceOpt = m.localized("Changes · Enter to locate", "修改 · Enter 定位")
	diffs := map[config.Change]config.OptionDiff{}
	for _, d := range m.sess().AllDiffs() {
		diffs[config.Change{Kind: config.ChangeOption, Unit: d.Unit, Package: d.Package, Option: d.Option}] = d
	}
	for _, c := range m.sess().Changes() {
		prefix := ""
		if c.Unit != "" {
			prefix = "@" + c.Unit + ":"
		}
		var line string
		switch c.Kind {
		case config.ChangeDescription:
			line = fmt.Sprintf("%s: %q → %q", m.text(textDescription), m.sess().OrigDescription(), m.sess().Description())
		case config.ChangeKConfig:
			scope := m.sess().Scope(c.Unit)
			before, after := scope.KConfigDiff(c.Package)
			line = fmt.Sprintf("%s Kconfig: %s (%d B) → %s (%d B)", c.Package, before.Preset, len(before.Text), after.Preset, len(after.Text))
		case config.ChangeOption:
			d := diffs[c]
			line = fmt.Sprintf("%s:%s  %s → %s", c.Package, c.Option, intent(d.Old, d.OldExplicit, d.OldCleared, d.OldProvenance), intent(d.New, d.NewExplicit, d.NewCleared, d.NewProvenance))
		}
		m.choiceValues = append(m.choiceValues, prefix+strings.ReplaceAll(line, "\n", "↵"))
	}
	if m.guide.enabled {
		for _, u := range m.sess().Scopes() {
			if !u.HasChanges() || u.DisabledReason() != "" {
				continue
			}
			for _, line := range m.impactLines(u.DraftImpact()) {
				m.choiceValues = append(m.choiceValues, "@"+u.Name()+" "+strings.ReplaceAll(line, "\n", "↵"))
			}
		}
	}
	if len(m.choiceValues) == 0 {
		m.choiceValues = []string{m.localized("No changes", "没有修改")}
	}
}

func (m *Model) locateChange() {
	changes := m.sess().Changes()
	index := m.choiceCursor
	m.closeOverlay()
	if index >= len(changes) {
		return
	}
	c := changes[index]
	if c.Kind == config.ChangeDescription {
		if m.layout().descRow.height > 0 {
			m.startDescriptionEdit()
		}
		return
	}
	for i, scope := range m.sess().Scopes() {
		if scope.Name() == c.Unit {
			m.SwitchScope(i)
			break
		}
	}
	pkg := c.Package
	if pkg == "" {
		pkg = GlobalPkgName
	}
	if m.jumpToMatch(pkg, c.Option) {
		if c.Kind == config.ChangeKConfig {
			m.optCursor = max(0, m.optionRowIndices().menuconfigIdx)
		}
		if c.Kind == config.ChangeKConfig || m.selectedOptionName() == c.Option {
			m.focusArea = 1
		}
	}
}
