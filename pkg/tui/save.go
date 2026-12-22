package tui

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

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

type saveOutcome uint8

const (
	saveKeep saveOutcome = iota
	saveSucceeded
	saveCancelled
	saveFailed
)

func (m *Model) discardDraft() saveOutcome {
	m.saved = false
	return saveCancelled
}

func (m *Model) cancelEdit() saveOutcome {
	m.pendingProfile = ""
	if m.hasAnyMultiUnitChanges() {
		m.confirmQuit = true
		m.confirmBtn = 0
		return saveKeep
	}
	return m.discardDraft()
}

func (m *Model) applySaveOutcome(outcome saveOutcome, err error) (tea.Model, tea.Cmd) {
	switch outcome {
	case saveFailed:
		m.showFailure(err)
		return m, nil
	case saveSucceeded, saveCancelled:
		return m, tea.Quit
	default:
		return m, nil
	}
}

func (m *Model) requestCancel() (tea.Model, tea.Cmd) {
	return m.applySaveOutcome(m.cancelEdit(), nil)
}

func (m *Model) saveDraft() (saveOutcome, error) {
	if !m.sess().CanEdit() {
		return saveKeep, nil
	}
	if err := m.sess().CaptureError(); err != nil {
		m.menuconfigErr = err
		return saveFailed, err
	}
	for _, scope := range m.sess().Scopes() {
		if !scope.HasChanges() || scope.DisabledReason() != "" {
			continue
		}
		for _, d := range scope.Diagnostics() {
			if d.Blocking {
				return saveFailed, fmt.Errorf("%s %s: %s", scope.Name(), d.Package, d.Message)
			}
		}
	}
	if m.save != nil {
		if err := m.save(m.result()); err != nil {
			return saveFailed, err
		}
	}
	m.saved = true
	return saveSucceeded, nil
}

func (m *Model) requestSave() (tea.Model, tea.Cmd) {
	m.confirmQuit = false
	outcome, err := m.saveDraft()
	return m.applySaveOutcome(outcome, err)
}

func (m *Model) confirmAction(action string) (tea.Model, tea.Cmd) {
	if m.pendingProfile != "" {
		return m.confirmProfileSwitchAction(action)
	}
	switch action {
	case "y", "Y":
		return m.requestSave()
	case "n", "N":
		return m.applySaveOutcome(m.discardDraft(), nil)
	case "tab", "right", "l":
		m.confirmBtn = (m.confirmBtn + 1) % 2
		return m, nil
	case "shift+tab", "left", "h":
		m.confirmBtn = (m.confirmBtn - 1 + 2) % 2
		return m, nil
	case "enter":
		if m.confirmBtn == 0 {
			return m.requestSave()
		}
		return m.applySaveOutcome(m.discardDraft(), nil)
	case "esc":
		m.confirmQuit = false
		return m, nil
	}
	return m, nil
}

func (m *Model) confirmProfileSwitchAction(action string) (tea.Model, tea.Cmd) {
	saveAndSwitch := func() (tea.Model, tea.Cmd) {
		m.confirmQuit = false
		target := m.pendingProfile
		m.pendingProfile = ""
		outcome, err := m.saveDraft()
		if outcome == saveFailed {
			m.showFailure(err)
			return m, nil
		}
		m.saved = false
		return m.executeProfileSwitch(target)
	}
	discardAndSwitch := func() (tea.Model, tea.Cmd) {
		m.confirmQuit = false
		target := m.pendingProfile
		m.pendingProfile = ""
		m.saved = false
		return m.executeProfileSwitch(target)
	}
	switch action {
	case "y", "Y":
		return saveAndSwitch()
	case "n", "N":
		return discardAndSwitch()
	case "tab", "right", "l":
		m.confirmBtn = (m.confirmBtn + 1) % 2
		return m, nil
	case "shift+tab", "left", "h":
		m.confirmBtn = (m.confirmBtn - 1 + 2) % 2
		return m, nil
	case "enter":
		if m.confirmBtn == 0 {
			return saveAndSwitch()
		}
		return discardAndSwitch()
	case "esc":
		m.confirmQuit = false
		m.pendingProfile = ""
		return m, nil
	}
	return m, nil
}

func (m *Model) replaceModelFromInput(next Input) {
	fresh := NewModel(next)
	fresh.width, fresh.height, fresh.language = m.width, m.height, m.language
	*m = fresh
}

func (m *Model) openProfileSwitcher() {
	listFn := m.listProfiles
	if listFn == nil && m.workDir != "" {
		listFn = func() ([]config.ProjectConfigInfo, error) {
			return config.ListProjectConfigs(m.workDir)
		}
	}
	if listFn == nil {
		return
	}
	items, err := listFn()
	if err != nil {
		m.showFailure(err)
		return
	}
	m.profileItems = items
	if len(items) == 0 {
		m.showFailure(fmt.Errorf("no configuration profiles found under configs/"))
		return
	}
	values := make([]string, 0, len(items))
	cursor := 0
	for i, item := range items {
		line := item.Name
		if item.Unsaved {
			line += " (not saved yet)"
		} else if item.Error != nil {
			line += fmt.Sprintf(" (invalid: %v)", item.Error)
		} else if desc := sanitizeDescription(item.Description); desc != "" {
			line += " — " + desc
		}
		if item.Active || (m.configFile != "" && item.Name == m.configFile) {
			cursor = i
		}
		values = append(values, line)
	}
	m.openListOverlay(overlayProfiles, m.text(textProfilesTitle), values, cursor)
}

func (m *Model) selectProfileChoice() (tea.Model, tea.Cmd) {
	idx := m.choiceCursor
	m.closeOverlay()
	if idx < 0 || idx >= len(m.profileItems) {
		return m, nil
	}
	target := m.profileItems[idx]
	if target.Error != nil {
		m.showFailure(target.Error)
		return m, nil
	}
	if target.Unsaved {
		return m, nil
	}
	if m.hasAnyMultiUnitChanges() {
		m.pendingProfile = target.Name
		m.confirmQuit = true
		m.confirmBtn = 0
		return m, nil
	}
	return m.executeProfileSwitch(target.Name)
}

func (m *Model) executeProfileSwitch(selector string) (tea.Model, tea.Cmd) {
	if m.switchProfile != nil {
		next, err := m.switchProfile(selector)
		if err != nil {
			m.showFailure(err)
			return m, nil
		}
		m.replaceModelFromInput(next)
		return m, nil
	}
	if m.workDir == "" {
		return m, nil
	}
	sel, err := config.UseProjectConfig(m.workDir, selector)
	if err != nil {
		m.showFailure(err)
		return m, nil
	}
	if m.reload != nil {
		next, err := m.reload()
		if err != nil {
			m.showFailure(err)
			return m, nil
		}
		m.replaceModelFromInput(next)
		return m, nil
	}
	m.configFile = sel
	return m, nil
}

func (m *Model) openSaveAsDialog() {
	if !m.sess().CanEdit() {
		return
	}
	suggested := "custom"
	if m.configFile != "" {
		rel := strings.TrimPrefix(m.configFile, config.ConfigsDirName+"/")
		rel = strings.TrimSuffix(rel, ".json")
		if rel != "" {
			suggested = rel + "-copy"
		}
	}
	m.saveAsActive = true
	m.saveAsInput = suggested
	m.saveAsCursor = len(suggested)
	m.saveAsSwitch = true
	m.saveAsErr = nil
}

func (m *Model) handleSaveAsKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	s := msg.String()
	switch s {
	case "esc":
		m.saveAsActive = false
		m.saveAsErr = nil
		return m, nil
	case "tab", "shift+tab":
		m.saveAsSwitch = !m.saveAsSwitch
		return m, nil
	case "enter":
		return m.executeSaveAs()
	}
	if applyLineEditKey(s, &m.saveAsInput, &m.saveAsCursor) {
		m.saveAsErr = nil
		return m, nil
	}
	if msg.Type != tea.KeyRunes {
		return m, nil
	}
	ch := string(descRunes(msg.Runes))
	if ch == "" || utf8.RuneCountInString(m.saveAsInput)+utf8.RuneCountInString(ch) > 120 {
		return m, nil
	}
	insertAtCursor(&m.saveAsInput, &m.saveAsCursor, ch)
	m.saveAsErr = nil
	return m, nil
}

func (m *Model) preflightDraftErrors() error {
	if err := m.sess().CaptureError(); err != nil {
		return err
	}
	for _, scope := range m.sess().Scopes() {
		if !scope.HasChanges() || scope.DisabledReason() != "" {
			continue
		}
		for _, d := range scope.Diagnostics() {
			if d.Blocking {
				return fmt.Errorf("%s %s: %s", scope.Name(), d.Package, d.Message)
			}
		}
	}
	return nil
}

func (m *Model) executeSaveAs() (tea.Model, tea.Cmd) {
	if err := m.preflightDraftErrors(); err != nil {
		m.saveAsErr = err
		return m, nil
	}
	dst := strings.TrimSpace(m.saveAsInput)
	if dst == "" {
		m.saveAsErr = fmt.Errorf("empty configuration path")
		return m, nil
	}
	if m.saveAs != nil {
		next, err := m.saveAs(m.result(), dst, m.saveAsSwitch)
		if err != nil {
			m.saveAsErr = err
			return m, nil
		}
		sw := m.saveAsSwitch
		m.saveAsActive = false
		m.saveAsErr = nil
		if sw && next.Workbench != nil {
			m.replaceModelFromInput(next)
		}
		return m, nil
	}
	if m.workDir == "" {
		m.saveAsErr = fmt.Errorf("project working directory is not set")
		return m, nil
	}
	snap := m.sess().Snapshot()
	leaf, err := snap.Commit(nil)
	if err != nil {
		m.saveAsErr = err
		return m, nil
	}
	sel, _, err := config.SaveProjectConfigAs(m.workDir, dst, leaf)
	if err != nil {
		m.saveAsErr = err
		return m, nil
	}
	sw := m.saveAsSwitch
	m.saveAsActive = false
	m.saveAsErr = nil
	if sw {
		return m.executeProfileSwitch(sel)
	}
	return m, nil
}

func (m *Model) failureAction(action string) (tea.Model, tea.Cmd) {
	var conflict *config.ConfigConflict
	if !errors.As(m.saveError, &conflict) {
		return m, nil
	}
	switch action {
	case "q":
		return m.applySaveOutcome(m.discardDraft(), nil)
	case "l":
		m.confirmReload = true
		m.detailOff = 0
		return m, nil
	case "y":
		return m.reloadConflict(conflict)
	}
	return m, nil
}

func (m *Model) reloadConflict(conflict *config.ConfigConflict) (tea.Model, tea.Cmd) {
	if !m.confirmReload || m.reload == nil {
		return m, nil
	}
	next, err := m.reload()
	if err != nil {
		m.showFailure(errors.Join(conflict, err))
		return m, nil
	}
	m.replaceModelFromInput(next)
	return m, nil
}

func (m *Model) messageContent() string {
	if m.overlay == overlayHelp {
		mode := m.text(textPackages) + " · [ ] " + m.text(textStepDeps)
		if m.focusArea == 1 {
			mode = m.text(textOptions) + m.localized(" · ? details · r reset · R clear or mask", " · ? 详情 · r 恢复基准 · R 清除或遮断")
			if m.isMultiUnit() {
				mode += m.localized(" · w scope", " · w 作用域")
			}
		}
		if m.guide.enabled {
			mode += m.localized("\ni conditions · v view · e analyze · U undo\nCtrl+K strict check · Enter review / apply", "\ni 条件 · v 切换视图 · e 分析 · U 撤销引导\nCtrl+K 严格校验 · Enter 确认 / 应用")
		}
		return mode + "\n" + m.localized("Tab switch panel · / search · a advanced\nu units · < > previous/next · P profiles · S save as · D description\nCtrl+D changes · Ctrl+S save and exit · q/Esc cancel", "Tab 切换栏 · / 搜索 · a 高级选项\nu 单元列表 · < > 上下单元 · P 切换档案 · S 另存为 · D 说明\nCtrl+D 差异 · Ctrl+S 保存退出 · q/Esc 取消")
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
	var values []string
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
		values = append(values, prefix+strings.ReplaceAll(line, "\n", "↵"))
	}
	if m.guide.enabled {
		for _, u := range m.sess().Scopes() {
			if !u.HasChanges() || u.DisabledReason() != "" {
				continue
			}
			for _, line := range m.impactLines(u.DraftImpact()) {
				values = append(values, "@"+u.Name()+" "+strings.ReplaceAll(line, "\n", "↵"))
			}
		}
	}
	if len(values) == 0 {
		values = []string{m.localized("No changes", "没有修改")}
	}
	m.openListOverlay(overlayChanges, m.localized("Changes · Enter to locate", "修改 · Enter 定位"), values, 0)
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
	pkg := c.Package
	if pkg == "" {
		pkg = GlobalPkgName
	}
	if c.Unit == config.SharedScopeName {
		canStay := m.ed() != nil && !m.ed().IsShared() && m.ed().DisabledReason() == "" &&
			((pkg == GlobalPkgName && !m.ed().CompilerIndependent()) || (pkg != GlobalPkgName && m.ed().AllowsPackage(pkg)))
		if !canStay {
			for pos, sessIdx := range m.unitScopeIndices() {
				sc := m.sess().Scopes()[sessIdx]
				if sc == nil || sc.DisabledReason() != "" {
					continue
				}
				if (pkg == GlobalPkgName && !sc.CompilerIndependent()) || (pkg != GlobalPkgName && sc.AllowsPackage(pkg)) {
					m.SwitchScope(pos)
					break
				}
			}
		}
	} else {
		m.switchToScopeByName(c.Unit)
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
