package tui

import "github.com/charmbracelet/lipgloss"

func fg(c lipgloss.Color) lipgloss.Style {
	return lipgloss.NewStyle().Foreground(c)
}

func fgBold(c lipgloss.Color) lipgloss.Style {
	return fg(c).Bold(true)
}

func focusBorderColor(focused bool) lipgloss.Color {
	if focused {
		return colorAccent
	}
	return colorDimBorder
}

var (
	colorPrimary   = lipgloss.Color("#7D56F4")
	colorAccent    = lipgloss.Color("#00D4AA")
	colorSuccess   = lipgloss.Color("#04B575")
	colorWarning   = lipgloss.Color("#FF8C00")
	colorDanger    = lipgloss.Color("#FF6B6B")
	colorMuted     = lipgloss.Color("#626262")
	colorDimBorder = lipgloss.Color("#3C3C3C")
	colorHighlight = lipgloss.Color("#2A2A3C")
	colorInput     = lipgloss.Color("#F25D94")
	colorDropdown  = lipgloss.Color("#00D9FF")

	titleStyle       = fgBold(colorPrimary).Padding(0, 1)
	selectedRowStyle = lipgloss.NewStyle().Background(colorHighlight)
	confirmStyle     = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(colorDanger).Padding(1, 3)
	overlayStyle     = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(colorPrimary).Padding(1, 2)

	styleMuted          = fg(colorMuted)
	styleMutedBold      = fgBold(colorMuted)
	stylePrimaryBold    = fgBold(colorPrimary)
	styleAccent         = fg(colorAccent)
	styleAccentBold     = fgBold(colorAccent)
	styleSuccess        = fg(colorSuccess)
	styleWarningBold    = fgBold(colorWarning)
	styleDangerBold     = fgBold(colorDanger)
	styleDimBorder      = fg(colorDimBorder)
	styleInput          = fg(colorInput)
	styleDropdown       = fg(colorDropdown)
	styleDropdownBold   = fgBold(colorDropdown)
	styleUpstreamDim    = fg("#3D7A8A")
	styleDownstreamDim  = fg("#3B7A62")
	styleBranch         = fg("#4E5166")
	styleCyanMid        = fg("#00A8CC")
	styleLightText      = fg("#BAC2DE")
	styleNoOptIcon      = fg("#5E9E8A")
	styleNoOptName      = fg("#A6ADC8")
	styleInactiveDim    = fg("#585B70")
	styleFocalHex       = fgBold("#9D65FF")
	styleEgoActiveLabel = fgBold("#E8EAF6")
	styleEgoNormalLabel = fg("#CDD6F4")
)

func treePanelStyle(focused bool, width int) lipgloss.Style {
	return lipgloss.NewStyle().
		Width(width).
		Padding(0, 1).
		BorderForeground(focusBorderColor(focused))
}

func egoGraphPanelStyle(focused bool, width int) lipgloss.Style {
	return lipgloss.NewStyle().
		Width(width).
		Padding(0, 1).
		Border(lipgloss.NormalBorder(), false, false, true, true).
		BorderForeground(focusBorderColor(focused))
}

func optionsPanelStyle(focused bool, width int) lipgloss.Style {
	return lipgloss.NewStyle().
		Width(width).
		Padding(0, 1).
		Border(lipgloss.RoundedBorder(), false, false, false, true).
		BorderForeground(focusBorderColor(focused))
}

func headerBorderStyle(focused bool) lipgloss.Style {
	return lipgloss.NewStyle().
		Border(lipgloss.NormalBorder(), false, false, true, false).
		BorderForeground(focusBorderColor(focused)).
		Padding(0, 1)
}

func footerBorderStyle() lipgloss.Style {
	return lipgloss.NewStyle().
		Border(lipgloss.NormalBorder(), true, false, false, false).
		BorderForeground(colorDimBorder).
		Padding(0, 1)
}

func clamp(v, lo, hi int) int {
	return max(lo, min(v, hi))
}
