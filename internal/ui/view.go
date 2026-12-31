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
		return styleBad.Render("● disconnected, retrying")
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
		parts = append(parts, styleMuted.Render("No messages yet. Type below and press Enter to send the first one."))
	}

	lastDay := ""
	for i, msg := range conv.messages {
		day := messageDay(msg.Date)
		if day != "" && day != lastDay {
			if len(parts) > 0 {
				parts = append(parts, "")
			}
			parts = append(parts, renderDateSeparator(dateLabel(msg.Date), cw), "")
			lastDay = day
		} else if i > 0 || len(parts) > 0 {
			parts = append(parts, "")
		}
		parts = append(parts, renderMessageBubble(msg, cw)...)
	}

	if typers := m.activeTypers(m.selected); len(typers) > 0 {
		if len(parts) > 0 {
			parts = append(parts, "")
		}
		parts = append(parts, styleTyping.Render(renderTypingLine(typers, cw)))
	}
	return strings.Join(parts, "\n")
}

var typingActions = map[string][2]string{
	"typing":          {"is typing…", "are typing…"},
	"record_audio":    {"is recording a voice message…", "are recording voice messages…"},
	"record_video":    {"is recording a video…", "are recording videos…"},
	"record_round":    {"is recording a video message…", "are recording video messages…"},
	"upload_audio":    {"is sending a voice message…", "are sending voice messages…"},
	"upload_photo":    {"is sending a photo…", "are sending photos…"},
	"upload_document": {"is sending a file…", "are sending files…"},
	"upload_video":    {"is sending a video…", "are sending videos…"},
	"upload_round":    {"is sending a video message…", "are sending video messages…"},
	"choose_sticker":  {"is choosing a sticker…", "are choosing stickers…"},
	"choose_contact":  {"is choosing a contact…", "are choosing contacts…"},
	"geo_location":    {"is sharing a location…", "are sharing locations…"},
	"game_play":       {"is playing a game…", "are playing games…"},
	"history_import":  {"is importing history…", "are importing history…"},
}

func typingParts(typers []typingEntry) (string, string) {
	if len(typers) == 0 {
		return "", ""
	}
	action := typers[0].action
	for _, t := range typers[1:] {
		if t.action != action {
			action = "typing"
			break
		}
	}
	forms, ok := typingActions[action]
	if !ok {
		forms = typingActions["typing"]
	}
	verb := forms[0]
	if len(typers) > 1 {
		verb = forms[1]
	}
	return joinTypingNames(typers), verb
}

// renderTypingLine truncates long name lists before the verb so the activity stays readable on narrow panes.
func renderTypingLine(typers []typingEntry, width int) string {
	names, verb := typingParts(typers)
	if names == "" {
		return ""
	}
	if width <= 0 {
		width = 1
	}
	full := names + " " + verb
	if ansi.StringWidth(full) <= width {
		return full
	}
	budget := width - ansi.StringWidth(verb) - 1
	if budget >= 4 {
		return truncate(names, budget) + " " + verb
	}
	return truncate(full, width)
}

func joinTypingNames(typers []typingEntry) string {
	switch len(typers) {
	case 1:
		return typers[0].senderName
	case 2:
		return typers[0].senderName + " and " + typers[1].senderName
	default:
		return fmt.Sprintf("%s, %s and %d more", typers[0].senderName, typers[1].senderName, len(typers)-2)
	}
}

func renderDateSeparator(label string, width int) string {
	if label == "" || width <= 0 {
		return ""
	}
	text := " " + label + " "
	if ansi.StringWidth(text) >= width {
		return styleDateLabel.Render(truncate(label, width))
	}
	rem := width - ansi.StringWidth(text)
	left := rem / 2
	right := rem - left
	return styleDateRule.Render(strings.Repeat("─", left)) +
		styleDateLabel.Render(text) +
		styleDateRule.Render(strings.Repeat("─", right))
}

func messageDay(t time.Time) string {
	if t.IsZero() || t.Unix() <= 0 {
		return ""
	}
	return t.Format("2006-01-02")
}

func dateLabel(t time.Time) string {
	if t.IsZero() || t.Unix() <= 0 {
		return ""
	}
	now := time.Now()
	ty, tm, td := t.Date()
	ny, nm, nd := now.Date()
	if ty == ny && tm == nm && td == nd {
		return "Today"
	}
	yesterday := now.AddDate(0, 0, -1)
	yy, ym, yd := yesterday.Date()
	if ty == yy && tm == ym && td == yd {
		return "Yesterday"
	}
	if ty == now.Year() {
		return t.Format("Mon, Jan 2")
	}
	return t.Format("Mon, Jan 2, 2006")
}

func messageTime(t time.Time) string {
	if t.IsZero() || t.Unix() <= 0 {
		return ""
	}
	return t.Format("15:04")
}

func renderMessageBubble(msg telegram.Message, cw int) []string {
	if cw < 1 {
		cw = 1
	}
	bubbleMax := cw
	if cw >= 34 {
		bubbleMax = cw * 3 / 4
		if bubbleMax > 68 {
			bubbleMax = 68
		}
	}
	innerMax := max(1, bubbleMax-2)

	bg := colorBubbleOther
	nameColor := colorAccent
	textFg := colorText
	if msg.Out {
		bg = colorBubbleOwn
		nameColor = colorOwn
		textFg = colorBubbleText
	}
	nameStyle := lipgloss.NewStyle().Foreground(nameColor).Bold(true).Background(bg)
	metaStyle := lipgloss.NewStyle().Foreground(colorBubbleMeta).Background(bg)
	textStyle := lipgloss.NewStyle().Foreground(textFg).Background(bg)

	name := "You"
	if !msg.Out {
		name = msg.SenderName
		if name == "" {
			name = msg.PeerTitle
		}
		if name == "" {
			name = "Unknown"
		}
	}
	header := nameStyle.Render(name)
	var meta []string
	if ts := messageTime(msg.Date); ts != "" {
		meta = append(meta, ts)
	}
	if msg.Edited {
		meta = append(meta, "(edited)")
	}
	if msg.ID < 0 {
		meta = append(meta, "sending…")
	}
	if len(meta) > 0 {
		header += metaStyle.Render("  " + strings.Join(meta, "  "))
	}
	header = ansi.Truncate(header, innerMax, "…")

	text := strings.ReplaceAll(msg.Text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	text = strings.ReplaceAll(text, "\t", "    ")
	if text == "" {
		text = "(empty message)"
	}
	bodyLines := strings.Split(ansi.Wrap(text, innerMax, ""), "\n")
	innerW := ansi.StringWidth(header)
	for _, line := range bodyLines {
		if w := ansi.StringWidth(line); w > innerW {
			innerW = w
		}
	}
	if innerW < 1 {
		innerW = 1
	}
	for i, line := range bodyLines {
		bodyLines[i] = textStyle.Render(line)
	}
	bubbleW := min(cw, innerW+2)

	content := strings.Join(append([]string{header}, bodyLines...), "\n")
	bubble := lipgloss.NewStyle().Background(bg).Width(bubbleW).Padding(0, 1).Render(content)
	lines := strings.Split(bubble, "\n")
	if msg.Out {
		prefix := strings.Repeat(" ", max(0, cw-bubbleW))
		for i, line := range lines {
			lines[i] = prefix + line
		}
	}
	return lines
}

func (m *Model) renderStatus(w int) string {
	var parts []string
	parts = append(parts, m.connLine())

	chat := "no chat"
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
