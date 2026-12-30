// styles.go defines the Lip Gloss palette and text styles used by every teletui screen.
package ui

import "charm.land/lipgloss/v2"

var (
	colorAccent = lipgloss.Color("#7aa2f7")
	colorMuted  = lipgloss.Color("#7a8296")
	colorText   = lipgloss.Color("#d7dce8")
	colorDim    = lipgloss.Color("#565f77")
	colorGood   = lipgloss.Color("#73daca")
	colorWarn   = lipgloss.Color("#e0af68")
	colorBad    = lipgloss.Color("#f7768e")
	colorSelBg  = lipgloss.Color("#2a3350")
	colorOwn    = lipgloss.Color("#9ece6a")
	colorBorder = lipgloss.Color("#3b4261")
	colorBarBg  = lipgloss.Color("#1b2030")

	colorBubbleOther = lipgloss.Color("#202838")
	colorBubbleOwn   = lipgloss.Color("#2f4b7c")
	colorBubbleText  = lipgloss.Color("#eef3ff")
	colorBubbleMeta  = lipgloss.Color("#b8c2d8")
)

var (
	styleTitle       = lipgloss.NewStyle().Foreground(colorAccent).Bold(true)
	styleSubtitle    = lipgloss.NewStyle().Foreground(colorMuted)
	styleError       = lipgloss.NewStyle().Foreground(colorBad)
	styleHint        = lipgloss.NewStyle().Foreground(colorDim)
	styleLabel       = lipgloss.NewStyle().Foreground(colorMuted)
	styleGood        = lipgloss.NewStyle().Foreground(colorGood)
	styleWarn        = lipgloss.NewStyle().Foreground(colorWarn)
	styleBad         = lipgloss.NewStyle().Foreground(colorBad)
	styleAccent      = lipgloss.NewStyle().Foreground(colorAccent).Bold(true)
	styleMuted       = lipgloss.NewStyle().Foreground(colorMuted)
	styleSelected    = lipgloss.NewStyle().Background(colorSelBg)
	styleNoticeErr   = lipgloss.NewStyle().Foreground(colorBad).Bold(true)
	styleNotice      = lipgloss.NewStyle().Foreground(colorGood)
	styleStatusBar   = lipgloss.NewStyle().Background(colorBarBg).Foreground(colorText)
	styleDateRule    = lipgloss.NewStyle().Foreground(colorBorder)
	styleDateLabel   = lipgloss.NewStyle().Foreground(colorBubbleMeta)
	styleTyping      = lipgloss.NewStyle().Foreground(colorMuted).Italic(true)
	styleCard        = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(colorBorder).Padding(1, 2)
	styleInputBox    = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(colorBorder)
	styleInputBoxHot = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(colorAccent)
)
