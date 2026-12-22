package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/spock2300/vmake/pkg/api"
)

type dialogRect struct {
	x, y, width, height int
}

func (r dialogRect) contains(x, y int) bool {
	return x >= r.x && x < r.x+r.width && y >= r.y && y < r.y+r.height
}

type dialogTarget struct {
	bounds dialogRect
	index  int
}

type dialogLayout struct {
	view    string
	bounds  dialogRect
	targets []dialogTarget
}

func (m *Model) frameDialog(style lipgloss.Style, content string, targets []dialogTarget) dialogLayout {
	view := style.Render(content)
	width, height := lipgloss.Width(view), lipgloss.Height(view)
	x, y := max(0, (m.width-width)/2), max(0, (m.height-height)/2)
	for i := range targets {
		targets[i].bounds.x += x + style.GetBorderLeftSize() + style.GetPaddingLeft()
		targets[i].bounds.y += y + style.GetBorderTopSize() + style.GetPaddingTop()
	}
	return dialogLayout{view, dialogRect{x, y, width, height}, targets}
}

func (m *Model) dialogContentWidth(style lipgloss.Style, parts ...string) int {
	width := 1
	for _, part := range parts {
		width = max(width, lipgloss.Width(part))
	}
	if m.width > 0 {
		width = min(width, max(1, m.width-style.GetHorizontalFrameSize()-2))
	}
	return width
}

func dialogLines(text string, width int) []string {
	return strings.Split(ansi.Hardwrap(ansi.Wordwrap(text, width, ""), width, true), "\n")
}

func centerDialogLines(lines []string, width int) string {
	centered := make([]string, len(lines))
	for i, line := range lines {
		centered[i] = lipgloss.PlaceHorizontal(width, lipgloss.Center, line)
	}
	return strings.Join(centered, "\n")
}

func (m *Model) choiceDialogLayout() (dialogLayout, int) {
	titleText := m.choiceOpt
	current := ""
	if m.overlay == overlayChoice {
		current = formatValue(m.getValue(m.choiceOpt))
	}
	description := ""
	if m.overlay == overlayScopes {
		titleText = m.text(textUnitsLabel)
		pos := m.activeUnitPos()
		if pos >= 0 && pos < len(m.choiceValues) {
			current = m.choiceValues[pos]
		}
	} else if m.overlay == overlayProfiles {
		titleText = m.text(textProfilesTitle)
		for i, it := range m.profileItems {
			if (it.Active || (m.configFile != "" && it.Name == m.configFile)) && i < len(m.choiceValues) {
				current = m.choiceValues[i]
				break
			}
		}
	} else if m.overlay == overlayLanguage {
		titleText = m.text(textLanguage)
		current = m.languageLabel()
	} else if m.overlay == overlayChanges {
		current = ""
	} else if opt := m.detailOption(); opt != nil {
		description = opt.Description()
	}
	style := overlayStyle
	if m.height > 0 && m.height < 12 {
		style = style.Padding(0, 2)
	}
	widthParts := []string{titleText, description, m.text(textChoiceHint)}
	for _, value := range m.choiceValues {
		widthParts = append(widthParts, "    "+value)
	}
	width := m.dialogContentWidth(style, widthParts...)
	title := styleDangerBold.Render(ansi.Truncate(titleText, width, "..."))
	hint := dialogLines(styleMuted.Render(m.text(textChoiceHint)), width)
	available := m.height - style.GetVerticalFrameSize()
	if m.height == 0 {
		available = len(m.choiceValues) + len(hint) + 5
	}
	minimumRows := min(3, max(1, len(m.choiceValues)))
	spaced := available >= 1+len(hint)+minimumRows+2
	gaps := 0
	if spaced {
		gaps = 2
	}
	prefix := []string{title}
	if description != "" {
		lines := dialogLines(styleMuted.Render(description), width)
		limit := max(0, available-1-len(hint)-minimumRows-gaps)
		if len(lines) > limit && limit > 0 {
			lines[limit-1] = ansi.Truncate(lines[limit-1], max(1, width-3), "") + "..."
		}
		prefix = append(prefix, lines[:min(len(lines), limit)]...)
	}
	if spaced {
		prefix = append(prefix, "")
	}
	suffix := hint
	if spaced {
		suffix = append([]string{""}, suffix...)
	}
	visible := max(1, available-len(prefix)-len(suffix))
	visible = min(visible, max(1, len(m.choiceValues)))
	off := scrollOffset(m.choiceOff, m.choiceCursor, len(m.choiceValues), visible)
	listWidth := 1
	for _, value := range m.choiceValues {
		listWidth = max(listWidth, min(width, lipgloss.Width("    "+value)))
	}
	listX := (width - listWidth) / 2
	lines := append([]string(nil), prefix...)
	targets := make([]dialogTarget, 0, visible)
	for i := off; i < min(len(m.choiceValues), off+visible); i++ {
		marker := "  "
		if m.choiceValues[i] == current {
			marker = styleSuccess.Render("● ")
		}
		line := ansi.Truncate(" "+marker+" "+m.choiceValues[i], listWidth, "...")
		line = lipgloss.PlaceHorizontal(listWidth, lipgloss.Left, line)
		if i == m.choiceCursor {
			line = selectedRowStyle.Render(line)
		}
		targets = append(targets, dialogTarget{dialogRect{listX, len(lines), listWidth, 1}, i})
		lines = append(lines, line)
	}
	lines = append(lines, suffix...)
	return m.frameDialog(style, centerDialogLines(lines, width), targets), off
}

func (m *Model) confirmDialogLayout() dialogLayout {
	title := styleDangerBold.Render(m.text(textUnsavedChanges))
	msgID := textSaveBeforeExit
	if m.pendingProfile != "" {
		msgID = textSaveBeforeSwitch
	}
	message := styleMuted.Render(m.text(msgID))
	hint := styleMuted.Render(m.text(textConfirmHint))
	buttons := []string{
		styleMuted.Render("  " + m.text(textSave) + "  "),
		styleMuted.Render("  " + m.text(textDiscard) + "  "),
	}
	if m.confirmBtn == 0 {
		buttons[0] = stylePrimaryBold.Render("[ " + m.text(textSave) + " ]")
	} else {
		buttons[1] = stylePrimaryBold.Render("[ " + m.text(textDiscard) + " ]")
	}
	buttonRow := lipgloss.JoinHorizontal(lipgloss.Top, buttons[0], "  ", buttons[1])
	style := confirmStyle
	width := m.dialogContentWidth(style, title, message, hint, buttonRow)
	parts := [][]string{dialogLines(title, width), dialogLines(message, width), {buttonRow}, dialogLines(hint, width)}
	baseHeight := 0
	for _, part := range parts {
		baseHeight += len(part)
	}
	if m.height > 0 && baseHeight+3+style.GetVerticalFrameSize() > m.height {
		style = style.Padding(0, 3)
	}
	gapCount := 3
	if m.height > 0 {
		gapCount = clamp(m.height-style.GetVerticalFrameSize()-baseHeight, 0, 3)
	}
	lines := make([]string, 0, baseHeight+gapCount)
	var targets []dialogTarget
	for i, part := range parts {
		if i == 2 {
			x := (width - lipgloss.Width(buttonRow)) / 2
			for j, button := range buttons {
				buttonWidth := lipgloss.Width(button)
				targets = append(targets, dialogTarget{dialogRect{x, len(lines), buttonWidth, 1}, j})
				x += buttonWidth + 2
			}
		}
		lines = append(lines, part...)
		if i < gapCount {
			lines = append(lines, "")
		}
	}
	return m.frameDialog(style, centerDialogLines(lines, width), targets)
}

func (m *Model) detailDialogContent() string {
	opt := m.detailOption()
	if opt == nil {
		return styleMuted.Render(m.text(textNoDetails))
	}
	cur := m.getValue(m.choiceOpt)
	def := m.defaultFor(m.choiceOpt)

	isConflict := m.isToolchainConflict(m.choiceOpt)
	curText := formatValue(cur)
	defText := formatValue(def)
	if isConflict {
		curText = styleDangerBold.Render(m.text(textConflictValue))
		defText = m.text(textConflictValue)
	}

	type kv struct{ k, v string }
	rows := []kv{
		{m.text(textName), m.choiceOpt},
		{m.text(textType), opt.Type().String()},
		{m.text(textDefault), defText},
		{m.text(textCurrent), curText},
	}
	modified := m.isOptionModified(m.choiceOpt)
	status := m.text(textNo)
	if modified {
		status = styleWarningBold.Render(m.text(textYes))
	}
	rows = append(rows, kv{m.text(textModifiedLabel), status})
	state := m.ed().State(m.selectedPkg, m.choiceOpt)
	if state.LeafCleared {
		rows = append(rows, kv{m.localized("Mask", "遮断"), "null"})
	}
	var globalDetail string
	var hasGlobalDerived bool
	if m.selectedPkg == GlobalPkgName {
		_, globalDetail, hasGlobalDerived = m.globalOptionDerivedInfo(m.choiceOpt)
	}
	if isConflict {
		rows = append(rows, kv{m.text(textSource), styleDangerBold.Render(m.ed().ChipConflict())})
	} else if m.isMultiUnit() {
		srcDetail, resetHint := m.optionProvenanceDetail(m.selectedPkg, m.choiceOpt)
		if hasGlobalDerived && globalDetail != "" && !state.Explicit {
			rows = append(rows, kv{m.text(textSource), styleDropdown.Render(globalDetail)})
		} else if srcDetail != "" {
			rows = append(rows, kv{m.text(textSource), styleAccentBold.Render(srcDetail)})
		}
		if owner, ok := m.optionDerivedBy(m.selectedPkg, m.choiceOpt); ok && owner != "" {
			rows = append(rows, kv{m.text(textDerivedFrom), styleDropdown.Render(owner)})
		}
		if resetHint != "" {
			rows = append(rows, kv{m.text(textReset), styleMuted.Render(resetHint)})
		}
		if m.ed().TargetsShared(m.selectedPkg, m.choiceOpt) {
			var units []string
			if isRealPackage(m.selectedPkg) {
				units = m.ed().AbsorbingUnits(m.selectedPkg)
			} else {
				for _, sc := range m.nonSharedUnitScopes() {
					if !sc.CompilerIndependent() {
						units = append(units, sc.Name())
					}
				}
			}
			unitList := m.localized("(none)", "（无）")
			if len(units) > 0 {
				unitList = strings.Join(units, ", ")
			}
			rows = append(rows, kv{m.localized("Applies to units", "作用于单元"), unitList})
			if isRealPackage(m.selectedPkg) {
				if warnUnits := m.ed().DerivedWarningOptionUnits(m.selectedPkg, m.choiceOpt); len(warnUnits) > 0 {
					rows = append(rows, kv{m.localized("Derived risk", "派生覆盖风险"), styleWarningBold.Render(strings.Join(warnUnits, ", "))})
				}
			}
		}
	} else if m.ed().IsExplicit(m.selectedPkg, m.choiceOpt) {
		rows = append(rows, kv{m.text(textSource), styleAccentBold.Render(m.text(textExplicitSource))})
	} else if hasGlobalDerived && globalDetail != "" {
		rows = append(rows, kv{m.text(textSource), styleDropdown.Render(globalDetail)})
	} else if owner, ok := m.optionDerivedBy(m.selectedPkg, m.choiceOpt); ok && owner != "" {
		rows = append(rows, kv{m.text(textDerivedFrom), styleDropdown.Render(owner)})
	} else if state.Provenance != "" {
		rows = append(rows, kv{m.text(textSource), string(state.Provenance)})
	}

	keyW := 0
	for _, r := range rows {
		keyW = max(keyW, len(r.k))
	}

	var b strings.Builder
	b.WriteString(styleDangerBold.Render(m.choiceOpt) + "\n\n")
	for _, r := range rows {
		b.WriteString(fmt.Sprintf("  %-*s : %s\n", keyW, r.k, r.v))
	}
	if desc := opt.Description(); desc != "" {
		b.WriteString("\n  " + styleMuted.Render(desc) + "\n")
	}
	if opt.Type() == api.OptionChoice && len(opt.Values()) > 0 {
		b.WriteString("\n  " + styleMuted.Render(m.text(textChoices)+strings.Join(opt.Values(), ", ")) + "\n")
	}
	if m.isMultiUnit() {
		b.WriteString("\n  " + styleMuted.Render(m.text(textProvLeafSaveHint)) + "\n")
	}
	return b.String()
}

func (m *Model) detailDialogLayout() (dialogLayout, int, int, int) {
	style := overlayStyle
	if m.height > 0 && m.height < 12 {
		style = style.Padding(0, 2)
	}
	var content string
	if m.overlay == overlayFailure || m.overlay == overlayHelp {
		content = m.messageContent()
	} else {
		content = m.detailDialogContent()
	}
	closeHint := styleMuted.Render(m.text(textCloseDetails))
	width := m.dialogContentWidth(style, content, closeHint)
	lines := dialogLines(strings.TrimRight(content, "\n"), width)
	hint := dialogLines(closeHint, width)
	suffix := append([]string{""}, hint...)
	available := len(lines) + len(suffix)
	if m.height > 0 {
		available = max(1, m.height-style.GetVerticalFrameSize())
	}
	if len(lines)+len(suffix) > available {
		compact := make([]string, 0, len(lines))
		for _, line := range lines {
			if strings.TrimSpace(ansi.Strip(line)) != "" {
				compact = append(compact, line)
			}
		}
		lines = compact
		suffix = hint
		if len(lines)+len(suffix) > available {
			suffix = append(dialogLines(styleMuted.Render(m.text(textDetailScrollHint)), width), hint...)
		}
	}
	total := len(lines)
	rows := min(len(lines), max(1, available-len(suffix)))
	off := clampScrollOffset(m.detailOff, total, rows)
	visible := append([]string(nil), lines[off:off+rows]...)
	visible = append(visible, suffix...)
	for i, line := range visible {
		visible[i] = lipgloss.PlaceHorizontal(width, lipgloss.Left, line)
	}
	return m.frameDialog(style, strings.Join(visible, "\n"), nil), rows, total, off
}

func (m *Model) scrollDetail(key string) {
	_, rows, total, off := m.detailDialogLayout()
	if next, ok := stepListKey(key, off, rows, max(0, total-rows), true); ok {
		m.detailOff = next
	}
}

func (m *Model) handleOverlayMouse(msg tea.MouseMsg, s screen) (tea.Model, tea.Cmd) {
	delta := mouseWheel(msg)
	if delta != 0 {
		if delta < 0 {
			return m.overlayAction("up")
		}
		return m.overlayAction("down")
	}
	if !mouseLeftPress(msg) {
		return m, nil
	}
	if !s.overlay.bounds.contains(msg.X, msg.Y) {
		return m.overlayAction("esc")
	}
	for _, target := range s.overlay.targets {
		if target.bounds.contains(msg.X, msg.Y) {
			m.choiceCursor = target.index
			return m.overlayAction("enter")
		}
	}
	return m, nil
}

func (m *Model) saveAsDialogLayout() dialogLayout {
	title := styleAccentBold.Render(m.text(textSaveAsTitle))
	label := styleMuted.Render(m.text(textSaveAsPathLabel))
	inputRendered := styleInput.Render(" " + renderEditField(m.saveAsInput, m.saveAsCursor) + " ")
	chk := "[ ]"
	if m.saveAsSwitch {
		chk = styleSuccess.Bold(true).Render("[x]")
	}
	toggleLine := chk + " " + m.text(textSaveAsSwitchToggle)
	hint := styleMuted.Render(m.text(textSaveAsHint))
	var errLine string
	if m.saveAsErr != nil {
		errLine = styleDangerBold.Render(m.saveAsErr.Error())
	}
	style := overlayStyle
	if m.height > 0 && m.height < 12 {
		style = style.Padding(0, 2)
	}
	width := m.dialogContentWidth(style, title, label, "  "+m.saveAsInput+"▎  ", toggleLine, errLine, hint)
	width = max(width, min(48, max(1, m.width-style.GetHorizontalFrameSize()-2)))

	var lines []string
	lines = append(lines, dialogLines(title, width)...)
	lines = append(lines, "")
	lines = append(lines, dialogLines(label, width)...)
	lines = append(lines, truncateDisplay(inputRendered, width))
	toggleY := len(lines)
	lines = append(lines, truncateDisplay(toggleLine, width))
	if errLine != "" {
		lines = append(lines, dialogLines(errLine, width)...)
	}
	lines = append(lines, "")
	lines = append(lines, dialogLines(hint, width)...)
	for i := range lines {
		lines[i] = lipgloss.PlaceHorizontal(width, lipgloss.Left, lines[i])
	}
	targets := []dialogTarget{{bounds: dialogRect{x: 0, y: toggleY, width: width, height: 1}, index: 0}}
	return m.frameDialog(style, strings.Join(lines, "\n"), targets)
}

func (m *Model) handleSaveAsMouse(msg tea.MouseMsg, s screen) (tea.Model, tea.Cmd) {
	if !mouseLeftPress(msg) {
		return m, nil
	}
	if !s.overlay.bounds.contains(msg.X, msg.Y) {
		m.saveAsActive = false
		m.saveAsErr = nil
		return m, nil
	}
	for _, target := range s.overlay.targets {
		if target.bounds.contains(msg.X, msg.Y) {
			m.saveAsSwitch = !m.saveAsSwitch
			return m, nil
		}
	}
	return m, nil
}

func (m *Model) handleConfirmMouse(msg tea.MouseMsg, s screen) (tea.Model, tea.Cmd) {
	if !mouseLeftPress(msg) {
		return m, nil
	}
	if !s.confirm.bounds.contains(msg.X, msg.Y) {
		return m.confirmAction("esc")
	}
	for _, target := range s.confirm.targets {
		if target.bounds.contains(msg.X, msg.Y) {
			m.confirmBtn = target.index
			return m.confirmAction("enter")
		}
	}
	return m, nil
}
