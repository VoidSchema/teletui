// view.go renders the credentials wizard, authentication prompts, chat workspace, and status bar.
package ui

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/deira/teletui/internal/telegram"
)

// View implements tea.Model.
func (m *Model) View() tea.View {
	w, h := m.width, m.height
	if w <= 0 {
		w = defaultWidth
	}
	if h <= 0 {
		h = defaultHeight
	}
	var content string
	switch m.phase {
	case phaseCredentials:
		content = m.renderCredentials(w, h)
	case phaseAuth:
		content = m.renderAuth(w, h)
	default:
		content = m.renderChat(w, h)
	}
	v := tea.NewView(content)
	v.AltScreen = true
	return v
}

func (m *Model) renderChat(w, h int) string {
	bodyH := m.bodyHeight()
	sidebar := m.renderSidebar(bodyH)
	main := m.renderMain(bodyH)
	body := lipgloss.JoinHorizontal(lipgloss.Top, sidebar, main)
	status := m.renderStatus(w)
	return lipgloss.JoinVertical(lipgloss.Top, body, status)
}

func (m *Model) renderCredentials(w, h int) string {
	title := styleTitle.Render("teletui") + styleSubtitle.Render("  ·  first-run setup")
	intro := styleMuted.Render("Telegram API credentials are required. Create an application at https://my.telegram.org/apps, then paste the API ID and API hash below.")
	introWrapped := lipgloss.NewStyle().Width(max(20, min(60, w-12))).Render(intro)

	appLabel := styleLabel.Render("API ID")
	hashLabel := styleLabel.Render("API Hash")
	hashHelp := styleHint.Render("The API hash is stored in the local config file, not in the session database.")

	var b strings.Builder
	b.WriteString(title + "\n\n")
	b.WriteString(introWrapped + "\n\n")
	b.WriteString(appLabel + "\n" + m.credAppID.View() + "\n\n")
	b.WriteString(hashLabel + "\n" + m.credHash.View() + "\n")
	if m.credErr != "" {
		b.WriteString("\n" + styleError.Render(m.credErr) + "\n")
	} else {
		b.WriteString("\n" + hashHelp + "\n")
	}
	if m.starting {
		b.WriteString("\n" + styleWarn.Render("Starting client…") + "\n")
	} else {
		b.WriteString("\n" + styleHint.Render("Tab / Enter: next field  ·  Enter on API Hash: continue  ·  Ctrl+C: quit") + "\n")
	}
	card := styleCard.Width(max(28, min(68, w-4))).Render(b.String())
	return lipgloss.Place(w, h, lipgloss.Center, lipgloss.Center, card)
}

func (m *Model) renderAuth(w, h int) string {
	title := styleTitle.Render("teletui") + styleSubtitle.Render("  ·  sign in")
	cardW := max(28, min(68, w-4))
	innerW := max(20, cardW-8)

	var b strings.Builder
	b.WriteString(title + "\n\n")
	b.WriteString(m.connLine() + "\n")

	switch {
	case m.authError != "":
		b.WriteString("\n" + styleError.Render(m.authError) + "\n")
		b.WriteString("\n" + styleHint.Render("Press Esc to quit, or Ctrl+C at any time.") + "\n")
	case m.authPrompt != nil:
		p := m.authPrompt
		b.WriteString("\n" + styleAccent.Render(p.Title) + "\n")
		if p.Description != "" {
			b.WriteString(styleMuted.Render(lipgloss.NewStyle().Width(innerW).Render(p.Description)) + "\n")
		}
		b.WriteString("\n" + m.authInput.View() + "\n")
		b.WriteString("\n" + styleHint.Render("Enter: submit  ·  Esc: cancel  ·  Ctrl+C: quit") + "\n")
	default:
		b.WriteString("\n" + styleWarn.Render("Waiting for Telegram…") + "\n")
		b.WriteString("\n" + styleHint.Render("Ctrl+C: quit") + "\n")
	}

	card := styleCard.Width(cardW).Render(b.String())
	return lipgloss.Place(w, h, lipgloss.Center, lipgloss.Center, card)
}

func (m *Model) connLine() string {
	switch m.conn {
	case telegram.ConnReady:
		return styleGood.Render("● connected")
	case telegram.ConnConnecting:
		return styleWarn.Render("● connecting")
	default:
		return styleBad.Render("● disconnected — retrying")
	}
}

func (m *Model) renderSidebar(h int) string {
	sw := m.sidebarWidth()
	var lines []string

	header := styleTitle.Render(" teletui") + styleMuted.Render(fmt.Sprintf("  %d unread", m.totalUnread()))
	lines = append(lines, ansi.Truncate(header, sw, "…"))

	var tabs strings.Builder
	for i, f := range []filterKind{filterAll, filterUnread, filterChannels} {
		label := f.String()
		if i > 0 {
			tabs.WriteString(" ")
		}
		if f == m.filter {
			tabs.WriteString(styleAccent.Render("[" + label + "]"))
		} else {
			tabs.WriteString(styleMuted.Render(" " + label + " "))
		}
	}
	lines = append(lines, ansi.Truncate(" "+tabs.String(), sw, "…"))
	lines = append(lines, styleHint.Render(strings.Repeat("─", sw)))

	avail := h - len(lines)
	if avail < 1 {
		avail = 1
	}
	vis := m.visibleDialogs()

	selIdx := -1
	for i, d := range vis {
		if d.Peer.Key == m.selected {
			selIdx = i
			break
		}
	}

	if len(vis) == 0 {
		msg := " No chats yet."
		switch {
		case m.loadingDialogs && !m.dialogsLoaded:
			msg = " Loading chats…"
		case m.dialogsErr != "":
			msg = " Could not load chats."
		case m.filter == filterUnread:
			msg = " No unread chats."
		case m.filter == filterChannels:
			msg = " No channels."
		}
		lines = append(lines, ansi.Truncate(styleMuted.Render(msg), sw, "…"))
	}

	rowH := 2
	maxItems := avail / rowH
	if maxItems < 1 && len(vis) > 0 {
		maxItems = 1
	}
	start := 0
	if selIdx >= 0 && maxItems > 0 && selIdx >= maxItems {
		start = selIdx - maxItems + 1
	}
	if start > 0 && len(vis)-start < maxItems {
		start = max(0, len(vis)-maxItems)
	}
	end := min(len(vis), start+maxItems)

	for i := start; i < end; i++ {
		lines = append(lines, m.renderDialogRow(vis[i], sw, i == selIdx)...)
	}

	for len(lines) < h {
		lines = append(lines, strings.Repeat(" ", sw))
	}
	if len(lines) > h {
		lines = lines[:h]
	}
	body := strings.Join(lines, "\n")
	return lipgloss.NewStyle().Width(sw).MaxHeight(h).Render(body)
}

func (m *Model) renderDialogRow(d telegram.Dialog, sw int, selected bool) []string {
	titleStyle := lipgloss.NewStyle().Foreground(colorText)
	previewStyle := lipgloss.NewStyle().Foreground(colorMuted)
	badgeStyle := lipgloss.NewStyle().Foreground(colorMuted)
	if selected {
		titleStyle = titleStyle.Background(colorSelBg).Foreground(colorText).Bold(true)
		previewStyle = previewStyle.Background(colorSelBg)
		badgeStyle = badgeStyle.Background(colorSelBg).Foreground(colorAccent).Bold(true)
	}

	badge := ""
	if d.Unread > 0 {
		n := d.Unread
		if n > 99 {
			badge = " 99+ "
		} else {
			badge = fmt.Sprintf(" %d ", n)
		}
	}
	badgeW := ansi.StringWidth(badge)
	titleW := max(1, sw-badgeW-1)
	title := truncate(d.Peer.Title, titleW)
	if title == "" {
		title = "Unnamed"
	}
	line1 := titleStyle.Width(sw - badgeW).Render(" " + title)
	if badge != "" {
		line1 += badgeStyle.Render(badge)
	} else {
		line1 = titleStyle.Width(sw).Render(" " + title)
	}

	preview := d.LastMessage
	preview = strings.ReplaceAll(preview, "\n", " ")
	if d.LastFrom != "" && preview != "" {
		preview = d.LastFrom + ": " + preview
	}
	if preview == "" {
		preview = " "
	}
	ts := shortTime(d.LastDate)
	tsW := ansi.StringWidth(ts)
	previewW := max(1, sw-2-tsW)
	text := truncate(preview, previewW)
	line2 := previewStyle.Width(sw).Render("  " + text)
	if ts != "" {
		line2 = previewStyle.Width(sw-tsW-1).Render("  "+text) + previewStyle.Render(ts+" ")
	}
	return []string{line1, line2}
}

func shortTime(t time.Time) string {
	if t.IsZero() || t.Unix() <= 0 {
		return ""
	}
	now := time.Now()
	if t.Year() == now.Year() && t.YearDay() == now.YearDay() {
		return t.Format("15:04")
	}
	if t.Year() == now.Year() {
		return t.Format("Jan 2")
	}
	return t.Format("2006-01-02")
}

func (m *Model) renderMain(h int) string {
	mw := m.mainWidth()

	title := "No chat selected"
	if m.selected != (telegram.PeerKey{}) {
		title = m.peerTitle(m.selected)
	}
	header := styleTitle.Render(" " + title)
	if d := m.dialogByKey(m.selected); d != nil && d.Peer.Username != "" {
		header += styleMuted.Render("  @" + d.Peer.Username)
	}
	headerLine := ansi.Truncate(header, mw, "…")

	vp := m.vp.View()
	vpBlock := lipgloss.NewStyle().Width(mw).Padding(0, 1).Render(vp)

	boxStyle := styleInputBox
	if m.focus == focusInput {
		boxStyle = styleInputBoxHot
	}
	inputView := m.input.View()
	inputBox := boxStyle.Width(mw).Padding(0, 1).Render(inputView)

	block := lipgloss.JoinVertical(lipgloss.Top, headerLine, vpBlock, inputBox)
	lines := strings.Split(block, "\n")
	if len(lines) > h {
		lines = lines[:h]
	}
	for len(lines) < h {
		lines = append(lines, strings.Repeat(" ", mw))
	}
	return strings.Join(lines, "\n")
}

func (m *Model) renderMessages() string {
	if m.selected == (telegram.PeerKey{}) {
		return lipgloss.NewStyle().Foreground(colorMuted).Render("Pick a chat from the sidebar to view messages.")
	}
	conv, ok := m.convs[m.selected]
	if !ok || conv == nil {
		return ""
	}
	cw := m.contentWidth()
	var parts []string

	if conv.loadingOlder {
		parts = append(parts, styleHint.Render("Loading older messages…"))
	}
	if conv.initialLoading && len(conv.messages) == 0 {
		parts = append(parts, styleWarn.Render("Loading messages…"))
	}
	if conv.err != "" && len(conv.messages) == 0 {
		parts = append(parts, styleError.Render("Could not load messages: "+conv.err))
		parts = append(parts, styleHint.Render("Check your connection and select the chat again."))
	}
	if conv.loaded && len(conv.messages) == 0 && conv.err == "" {
		parts = append(parts, styleMuted.Render("No messages yet. Say hello."))
	}

	wrapStyle := lipgloss.NewStyle().Width(max(10, cw-2))
	for i, msg := range conv.messages {
		if i > 0 {
			parts = append(parts, "")
		}
		header := formatMessageHeader(msg)
		parts = append(parts, header)
		text := msg.Text
		if text == "" {
			text = "(empty message)"
		}
		for _, line := range strings.Split(wrapStyle.Render(text), "\n") {
			parts = append(parts, " "+line)
		}
	}
	return strings.Join(parts, "\n")
}

func formatMessageHeader(msg telegram.Message) string {
	name := msg.SenderName
	if msg.Out {
		name = "You"
	} else if name == "" {
		name = msg.PeerTitle
	}
	if name == "" {
		name = "Unknown"
	}
	nameStyle := lipgloss.NewStyle().Foreground(colorAccent).Bold(true)
	if msg.Out {
		nameStyle = lipgloss.NewStyle().Foreground(colorOwn).Bold(true)
	}
	ts := shortTime(msg.Date)
	if !msg.Date.IsZero() && msg.Date.Unix() > 0 && ts == "" {
		ts = msg.Date.Format("Jan 2 15:04")
	}
	out := nameStyle.Render(name)
	if ts != "" {
		out += styleHint.Render("  " + ts)
	}
	if msg.Edited {
		out += styleHint.Render("  (edited)")
	}
	if msg.ID < 0 {
		out += styleHint.Render("  sending…")
	}
	return out
}

func (m *Model) renderStatus(w int) string {
	var parts []string
	parts = append(parts, m.connLine())

	chat := "—"
	if m.selected != (telegram.PeerKey{}) {
		chat = m.peerTitle(m.selected)
	}
	parts = append(parts, styleAccent.Render(chat))
	parts = append(parts, styleMuted.Render(fmt.Sprintf("%d unread", m.totalUnread())))

	var hint string
	if m.notice != "" {
		if m.noticeIsErr {
			hint = styleNoticeErr.Render(m.notice)
		} else {
			hint = styleNotice.Render(m.notice)
		}
	} else {
		switch m.focus {
		case focusSidebar:
			hint = styleMuted.Render("↑↓ chat · Enter open · f filter · r refresh · Tab focus · Ctrl+L logout")
		case focusMessages:
			hint = styleMuted.Render("↑↓ PgUp PgDn scroll · Enter reply · Tab focus · Esc sidebar")
		default:
			hint = styleMuted.Render("Enter send · Shift+Enter newline · Tab focus · Esc back")
		}
	}

	left := " " + strings.Join(parts, styleHint.Render("  │  ")) + "  "
	leftW := ansi.StringWidth(left)
	hintW := w - leftW - 1
	line := left
	if hintW > 4 {
		line += ansi.Truncate(hint, hintW, "…")
	}
	line = ansi.Truncate(line, w, "…")
	pad := max(0, w-ansi.StringWidth(line))
	line += strings.Repeat(" ", pad)
	return styleStatusBar.Render(line)
}

func truncate(s string, w int) string {
	if w <= 0 {
		return ""
	}
	s = strings.ReplaceAll(s, "\t", " ")
	return ansi.Truncate(s, w, "…")
}
