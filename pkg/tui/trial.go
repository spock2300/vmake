package tui

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"sync"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/spock2300/vmake/pkg/config"
)

type trialView struct {
	analysis   config.Analysis
	index, off int
	confirm    bool
	message    string
}

func (v *trialView) selected() *config.Suggestion {
	if v == nil || v.index >= len(v.analysis.Suggestions) {
		return nil
	}
	return &v.analysis.Suggestions[v.index]
}

type guideJob struct {
	ctx      context.Context
	cancel   context.CancelFunc
	run      sync.Once
	snapshot *config.ConfigSession
	target   guideKey
	title    string
}
type guideDone struct {
	job    *guideJob
	result trialView
	err    error
}

func (m *Model) stopGuideJob() {
	if j := m.guide.job; j != nil {
		j.cancel()
		j.run.Do(func() {})
	}
}
func (m *Model) startGuide(check bool) tea.Cmd {
	if m.guide.job != nil {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	job := &guideJob{ctx: ctx, cancel: cancel, snapshot: m.sess().Snapshot(), target: m.guideID(), title: m.localized("Analyzing…", "正在分析…")}
	if check {
		job.title = m.localized("Checking configuration…", "正在校验配置…")
	}
	m.guide.job = job
	var v trialView
	if m.guide.trial != nil {
		v = *m.guide.trial
		v.analysis.Suggestions = append([]config.Suggestion(nil), v.analysis.Suggestions...)
		v.off = 0
		v.confirm = false
	}
	passed := m.localized("Draft check passed · not built", "草稿校验通过 · 未构建")
	return func() tea.Msg {
		done := guideDone{job: job, result: v}
		job.run.Do(func() {
			scope := job.snapshot.Active()
			switch {
			case !check:
				done.result.analysis, done.err = scope.Analyze(ctx, job.target.pkg, !scope.Preview().ActivePackages[job.target.pkg])
			case v.selected() != nil:
				done.result.analysis.Suggestions[v.index], done.err = scope.CheckSuggestion(ctx, *v.selected())
			default:
				issues, err := job.snapshot.CheckDraft(ctx)
				done.err = err
				done.result.message = passed
				if len(issues) > 0 {
					done.result.message = strings.Join(issues, "\n")
				}
			}
		})
		return done
	}
}
func (m *Model) finishGuide(done guideDone) {
	j := done.job
	if m.guide.job != j {
		return
	}
	m.guide.job = nil
	defer j.cancel()
	if j.ctx.Err() != nil || !m.sess().SameDraft(j.snapshot) || m.guideID() != j.target {
		m.guide.trial = nil
		return
	}
	if done.err != nil {
		m.guide.trial = &trialView{message: done.err.Error()}
		return
	}
	m.guide.trial = &done.result
}
func (m *Model) refreshConditions() {
	if !m.guide.enabled {
		return
	}
	for _, sc := range m.sess().Scopes() {
		if sc != nil && !sc.IsShared() {
			if v := m.guide.explain[sc.Name()]; v != nil {
				v.Refresh(sc)
			}
		}
	}
}

func (m *Model) triggerDirectToggle(pkg string) {
	if !isRealPackage(pkg) || m.ed().IsShared() {
		return
	}
	state := m.pkgState(pkg)
	switch state {
	case pkgStateUnwired:
		m.statusNotice = m.textf(textUnwiredNotice, pkg)
		return
	case pkgStateMandatory:
		m.statusNotice = m.text(textMandatoryNotice)
		return
	}
	if !m.guide.enabled {
		m.statusNotice = m.text(textMandatoryNotice)
		return
	}
	wantActive := !m.isActivePkg(pkg)
	analysis, err := m.ed().Analyze(context.Background(), pkg, wantActive)
	if err != nil {
		m.guide.trial = &trialView{message: err.Error()}
		return
	}
	if analysis.Status == config.StatusManual {
		m.statusNotice = m.text(textMandatoryNotice)
		return
	}
	if sug, ok := m.uniqueDirectSuggestion(pkg, wantActive, analysis); ok {
		if err := m.ed().ApplySuggestion(sug); err != nil {
			m.guide.trial = &trialView{message: err.Error()}
			return
		}
		prevFocus := m.focusArea
		m.sess().RefreshUnitActivity()
		m.refreshConditions()
		m.guide.trial = nil
		m.guide.back = nil
		m.saved = false
		m.statusNotice = ""
		m.expandToPkg(pkg)
		m.rebuildFlat()
		if idx := m.findFlatPkg(pkg); idx >= 0 {
			m.treeCursor = idx
			m.selectCurrentNode()
		}
		if m.guide.pages == nil {
			m.guide.pages = map[guideKey]guidePage{}
		}
		m.guide.pages[m.guideID()] = guideOptions
		m.focusArea = prevFocus
		m.ensureTreeCursorVisible()
		return
	}
	m.guide.trial = &trialView{analysis: analysis}
}

func (m *Model) uniqueDirectSuggestion(pkg string, wantActive bool, analysis config.Analysis) (config.Suggestion, bool) {
	if analysis.Status != config.StatusSuggestions {
		return config.Suggestion{}, false
	}
	var unblocked []config.Suggestion
	for _, s := range analysis.Suggestions {
		if s.Blocked == "" {
			unblocked = append(unblocked, s)
		}
	}
	if wantActive && len(unblocked) > 1 {
		var selfOnly []config.Suggestion
		for _, s := range unblocked {
			if len(s.Impact.Removed) == 0 && len(s.Impact.Added) == 1 && s.Impact.Added[0] == pkg {
				selfOnly = append(selfOnly, s)
			}
		}
		if len(selfOnly) == 1 {
			unblocked = selfOnly
		}
	}
	if len(unblocked) != 1 {
		return config.Suggestion{}, false
	}
	sug := unblocked[0]
	if sug.Impact.Before.Chip != sug.Impact.After.Chip || sug.Impact.Before.Toolchain != sug.Impact.After.Toolchain {
		return config.Suggestion{}, false
	}
	if wantActive {
		if len(sug.Impact.Removed) > 0 {
			return config.Suggestion{}, false
		}
	} else {
		if len(sug.Impact.Added) > 0 {
			return config.Suggestion{}, false
		}
		callers := make(map[string]bool)
		for _, e := range sug.Edits {
			callers[e.Package] = true
		}
		if len(callers) > 1 {
			return config.Suggestion{}, false
		}
		owned := m.activeSubtreeOf(pkg)
		for _, rem := range sug.Impact.Removed {
			if !owned[rem] {
				return config.Suggestion{}, false
			}
		}
	}
	return sug, true
}

func (m *Model) activeSubtreeOf(pkg string) map[string]bool {
	out := map[string]bool{pkg: true}
	activeDeps := m.activePreview().ActiveDeps
	queue := []string{pkg}
	for i := 0; i < len(queue); i++ {
		cur := queue[i]
		for _, dep := range activeDeps[cur] {
			if !out[dep] {
				out[dep] = true
				queue = append(queue, dep)
			}
		}
	}
	return out
}

func (m *Model) publishGuide(undo bool) {
	pkg := m.selectedPkg
	var err error
	if undo {
		err = m.ed().UndoSuggestion()
	} else {
		p := m.guide.trial.selected()
		if p == nil || p.Blocked != "" {
			return
		}
		pkg = p.Package
		err = m.ed().ApplySuggestion(*p)
	}
	if err != nil {
		m.guide.trial = &trialView{message: err.Error()}
		return
	}
	m.sess().RefreshUnitActivity()
	m.refreshConditions()
	m.guide.trial = nil
	m.guide.back = nil
	m.saved = false
	m.rebuildFlat()
	m.jumpToMatch(pkg, "")
}
func (m *Model) trialAction(key string) tea.Cmd {
	if m.guide.job != nil {
		if key == "esc" || key == "ctrl+c" {
			m.guide.job.cancel()
			m.guide.trial = nil
		}
		return nil
	}
	v := m.guide.trial
	if key == "esc" || key == "ctrl+c" {
		if v.confirm {
			v.confirm = false
		} else {
			m.guide.trial = nil
		}
		return nil
	}
	s := m.layout()
	maxOff := max(0, s.detailTotal-s.detailRows)
	if next, ok := stepListKey(key, s.detailOff, s.detailRows, maxOff, false); ok {
		v.off = next
		return nil
	}
	switch key {
	case "left", "right":
		if !v.confirm && len(v.analysis.Suggestions) > 1 {
			delta := 1
			if key == "left" {
				delta = -1
			}
			v.index = wrapIndex(v.index+delta, len(v.analysis.Suggestions))
			v.off = 0
		}
	case "ctrl+k":
		if p := v.selected(); p != nil && p.Blocked == "" && !v.confirm {
			return m.startGuide(true)
		}
	case "enter":
		if s.detailOff < maxOff {
			v.off = min(maxOff, s.detailOff+s.detailRows)
			return nil
		}
		if p := v.selected(); p == nil || p.Blocked != "" {
			return nil
		}
		if !v.confirm {
			v.confirm = true
		} else {
			m.publishGuide(false)
		}
	}
	return nil
}
func (m *Model) trialMouse(msg tea.MouseMsg) tea.Cmd {
	if delta := mouseWheel(msg); delta != 0 {
		if delta > 0 {
			return m.trialAction("down")
		}
		return m.trialAction("up")
	}
	if mouseLeftPress(msg) {
		for _, hit := range m.layout().guideHits {
			if hit.rect.contains(msg.X, msg.Y) {
				return m.trialAction(hit.action)
			}
		}
	}
	return nil
}
func (m *Model) impactLines(d config.Impact) []string {
	var lines []string
	for _, o := range d.Options {
		lines = append(lines, fmt.Sprintf("%s:%s  %v [%s] → %v [%s]", o.Package, o.Option, o.Before.Value, o.Before.Provenance, o.After.Value, o.After.Provenance))
	}
	for _, p := range d.Added {
		lines = append(lines, "+ "+p)
	}
	for _, p := range d.Removed {
		lines = append(lines, "− "+p)
	}
	a, b := d.Before, d.After
	if b.Unavailable {
		for _, diag := range b.Diagnostics {
			lines = append(lines, "! "+diag.Message)
		}
		return lines
	}
	change := func(name string, x, y any) {
		if !reflect.DeepEqual(x, y) {
			lines = append(lines, fmt.Sprintf("! %s: %+v → %+v", name, x, y))
		}
	}
	change(m.localized("Chip", "芯片"), a.Chip, b.Chip)
	change(m.localized("Toolchain", "工具链"), a.Toolchain, b.Toolchain)
	change(m.localized("Platform", "平台"), a.Platform, b.Platform)
	change(m.localized("Build axes", "构建轴"), a.Axes, b.Axes)
	if !reflect.DeepEqual(a.Diagnostics, b.Diagnostics) {
		for _, diag := range a.Diagnostics {
			lines = append(lines, "− ! "+diag.Message)
		}
		for _, diag := range b.Diagnostics {
			lines = append(lines, "+ ! "+diag.Message)
		}
	}
	return lines
}
func (m *Model) trialContent() (string, []string) {
	if j := m.guide.job; j != nil {
		if j.ctx.Err() != nil {
			return m.localized("Cancelled", "已取消"), []string{m.localized("Ignoring the result. Waiting for the current callback to return.", "结果将被忽略，等待当前回调返回。")}
		}
		return j.title, nil
	}
	v := m.guide.trial
	if v.message != "" {
		return m.localized("Configuration", "配置"), []string{v.message}
	}
	a := v.analysis
	title := m.localized("Analysis", "分析")
	if !a.Complete {
		title += m.localized(" · partial", " · 不完整")
	}
	p := v.selected()
	if p == nil {
		reason := string(a.Status)
		switch a.Status {
		case config.StatusManual:
			reason = m.localized("Build root: change the configuration roots manually.", "构建入口：需手动调整配置根。")
		case config.StatusNoSuggestion:
			reason = m.localized("No verified suggestion found.", "未找到已验证的建议。")
		}
		return title, []string{m.selectedPkg, reason}
	}
	goal := m.localized("Deactivate", "停用")
	if p.Active {
		goal = m.localized("Activate", "启用")
	}
	title += fmt.Sprintf("  %d/%d · %s · %s", v.index+1, len(a.Suggestions), goal, p.Check)
	if v.confirm {
		title = m.localized("Apply to draft only?", "仅应用到草稿？") + " · " + string(p.Check)
	}
	lines := []string{"@" + p.Unit + ":" + p.Package}
	if p.Blocked != "" {
		lines = append(lines, m.localized("Blocked: ", "阻塞：")+p.Blocked)
	} else if p.Check == config.CheckUnchecked {
		lines = append(lines, m.localized("Preview only · not strictly checked or built", "仅预览 · 未严格校验或构建"))
	} else {
		lines = append(lines, m.localized("Checked · not built", "已校验 · 未构建"))
	}
	for _, e := range p.Edits {
		label := e.Option
		if e.Package != "" {
			label = e.Package + ":" + label
		}
		line := fmt.Sprintf("%s: %v → %v [%s]", label, e.Before.Value, e.Value, e.Before.Provenance)
		if e.Reason != "" {
			line += " ← " + e.Reason
		}
		if e.Before.Explicit {
			line = "! " + m.localized("Override ", "覆盖 ") + line
		}
		lines = append(lines, line)
	}
	lines = append(lines, m.localized("Impact vs draft", "相对当前草稿的影响"))
	lines = append(lines, m.impactLines(p.Impact)...)
	return title, lines
}
func (m *Model) trialLayout(s *screen) {
	title, lines := m.trialContent()
	w := m.width - 4
	body := strings.Split(ansi.Hardwrap(strings.Join(lines, "\n"), w, true), "\n")
	s.detailTotal = len(body)
	s.detailRows = m.height - 4
	v := m.guide.trial
	var bar string
	button := func(key, label string) {
		s.appendGuideButton(&bar, m.height-1, m.width, key, label)
	}
	if m.guide.job == nil {
		s.detailOff = clampScrollOffset(v.off, s.detailTotal, s.detailRows)
		p := v.selected()
		if s.detailOff+s.detailRows < len(body) {
			button("enter", m.localized("Enter More", "Enter 更多"))
		} else if p != nil && p.Blocked == "" {
			if v.confirm {
				button("enter", m.localized("Enter Apply", "Enter 应用"))
			} else {
				button("enter", m.localized("Enter Review", "Enter 确认"))
			}
		}
		if p != nil && !v.confirm {
			if len(v.analysis.Suggestions) > 1 {
				button("left", "←")
				button("right", "→")
			}
			if p.Blocked == "" {
				button("ctrl+k", m.localized("^K Check", "^K 校验"))
			}
		}
	}
	button("esc", m.localized("Esc Back", "Esc 返回"))
	start := s.detailOff
	end := min(len(body), start+s.detailRows)
	rows := []string{"  " + styleAccentBold.Render(truncateDisplay(title, w)), strings.Repeat("─", m.width)}
	for _, line := range body[start:end] {
		rows = append(rows, "  "+line)
	}
	for len(rows) < m.height-2 {
		rows = append(rows, "")
	}
	rows = append(rows, fmt.Sprintf("  ↑↓ %d/%d", end, len(body)), strings.TrimSpace(bar))
	s.view = strings.Join(rows, "\n")
}
