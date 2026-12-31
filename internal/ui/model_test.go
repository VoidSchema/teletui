// model_test.go drives the Bubble Tea model through the credentials wizard, auth prompts, chat navigation, filtering, scrolling, sending, updates, and logout.
package ui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"charm.land/bubbles/v2/cursor"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/deira/teletui/internal/telegram"
)

var (
	peerAlice = telegram.PeerKey{Type: telegram.PeerUser, ID: 1}
	peerBob   = telegram.PeerKey{Type: telegram.PeerUser, ID: 2}
	peerNews  = telegram.PeerKey{Type: telegram.PeerChannel, ID: 100}
)

type sentCall struct {
	peer telegram.PeerKey
	text string
}

type readCall struct {
	peer  telegram.PeerKey
	maxID int
}

type fakeController struct {
	dialogs      []telegram.Dialog
	dialogsErr   error
	dialogsCalls int

	historyCalls []telegram.HistoryRequest
	historyFn    func(req telegram.HistoryRequest) (telegram.HistoryResult, error)

	sendCalls []sentCall
	sendFn    func(peer telegram.PeerKey, text string) (telegram.Message, error)

	typingCalls []typingCall
	typingFn    func(peer telegram.PeerKey, action string) error

	readCalls   []readCall
	logoutCalls int
	logoutErr   error
}

type typingCall struct {
	peer   telegram.PeerKey
	action string
}

func (f *fakeController) LoadDialogs(context.Context) ([]telegram.Dialog, error) {
	f.dialogsCalls++
	if f.dialogsErr != nil {
		return nil, f.dialogsErr
	}
	return append([]telegram.Dialog(nil), f.dialogs...), nil
}

func (f *fakeController) LoadHistory(_ context.Context, req telegram.HistoryRequest) (telegram.HistoryResult, error) {
	f.historyCalls = append(f.historyCalls, req)
	if f.historyFn != nil {
		return f.historyFn(req)
	}
	return telegram.HistoryResult{Peer: req.Peer}, nil
}

func (f *fakeController) SendMessage(_ context.Context, peer telegram.PeerKey, text string) (telegram.Message, error) {
	f.sendCalls = append(f.sendCalls, sentCall{peer: peer, text: text})
	if f.sendFn != nil {
		return f.sendFn(peer, text)
	}
	return telegram.Message{ID: 900 + len(f.sendCalls), Peer: peer, Out: true, Text: text, SenderName: "You", Date: time.Unix(1700000000, 0)}, nil
}

func (f *fakeController) SendTyping(_ context.Context, peer telegram.PeerKey, action string) error {
	f.typingCalls = append(f.typingCalls, typingCall{peer: peer, action: action})
	if f.typingFn != nil {
		return f.typingFn(peer, action)
	}
	return nil
}

func (f *fakeController) MarkRead(_ context.Context, peer telegram.PeerKey, maxID int) error {
	f.readCalls = append(f.readCalls, readCall{peer: peer, maxID: maxID})
	return nil
}

func (f *fakeController) Logout(context.Context) error {
	f.logoutCalls++
	return f.logoutErr
}

func keyOf(code rune) tea.KeyPressMsg {
	return tea.KeyPressMsg{Code: code, Text: string(code)}
}

func specialKey(code rune, mod tea.KeyMod) tea.KeyPressMsg {
	return tea.KeyPressMsg{Code: code, Mod: mod}
}

func typeText(t *testing.T, m *Model, s string) {
	t.Helper()
	for _, r := range s {
		m.Update(keyOf(r))
	}
}

func resize(t *testing.T, m *Model, w, h int) {
	t.Helper()
	m.Update(tea.WindowSizeMsg{Width: w, Height: h})
}

// pump executes a command tree (including batches) and feeds every resulting message back to the model.
func pump(t *testing.T, m *Model, cmd tea.Cmd, limit int) []tea.Msg {
	t.Helper()
	var all []tea.Msg
	queue := make([]tea.Cmd, 0, 8)
	if cmd != nil {
		queue = append(queue, cmd)
	}
	for len(queue) > 0 {
		if len(all) >= limit {
			t.Fatalf("pump exceeded %d messages; possible command loop", limit)
		}
		c := queue[0]
		queue = queue[1:]
		msg := c()
		if msg == nil {
			continue
		}
		if batch, ok := msg.(tea.BatchMsg); ok {
			queue = append(queue, batch...)
			continue
		}
		if _, ok := msg.(cursor.BlinkMsg); ok {
			// Cursor blink commands re-arm themselves on a timer; running them
			// synchronously in tests would spin forever.
			continue
		}
		all = append(all, msg)
		_, next := m.Update(msg)
		if next != nil {
			queue = append(queue, next)
		}
	}
	return all
}

func baseDialogs() []telegram.Dialog {
	t0 := time.Unix(1700000000, 0)
	return []telegram.Dialog{
		{
			Peer:          telegram.Peer{Key: peerAlice, AccessHash: 111, Title: "Alice", Username: "alice"},
			Unread:        2,
			LastMessage:   "hi from Alice",
			LastFrom:      "Alice",
			LastDate:      t0,
			LastMessageID: 12,
		},
		{
			Peer:          telegram.Peer{Key: peerBob, AccessHash: 222, Title: "Bob"},
			Unread:        0,
			LastMessage:   "yo",
			LastFrom:      "Bob",
			LastDate:      t0.Add(-time.Hour),
			LastMessageID: 8,
		},
		{
			Peer:          telegram.Peer{Key: peerNews, AccessHash: 333, Title: "News"},
			Unread:        5,
			LastMessage:   "headline",
			LastFrom:      "News",
			LastDate:      t0.Add(-2 * time.Hour),
			LastMessageID: 20,
		},
	}
}

func historyMessages(peer telegram.PeerKey, ids ...int) []telegram.Message {
	t0 := time.Unix(1700000000, 0)
	out := make([]telegram.Message, 0, len(ids))
	for i, id := range ids {
		out = append(out, telegram.Message{
			ID:         id,
			Peer:       peer,
			PeerTitle:  "Alice",
			SenderID:   peer.ID,
			SenderName: "Alice",
			Date:       t0.Add(time.Duration(i) * time.Minute),
			Text:       fmt.Sprintf("message %d", id),
		})
	}
	return out
}

// chatModel builds a model that is logged in with dialogs loaded, first dialog selected, and initial history fetched.
func chatModel(t *testing.T, ctrl *fakeController) *Model {
	t.Helper()
	if ctrl.dialogs == nil {
		ctrl.dialogs = baseDialogs()
	}
	if ctrl.historyFn == nil {
		ctrl.historyFn = func(req telegram.HistoryRequest) (telegram.HistoryResult, error) {
			if req.OffsetID == 0 {
				return telegram.HistoryResult{Peer: req.Peer, Messages: historyMessages(req.Peer, 10, 11, 12), HasMore: true}, nil
			}
			return telegram.HistoryResult{Peer: req.Peer}, nil
		}
	}
	m := NewModel(ctrl, nil)
	resize(t, m, 100, 30)
	m.Update(AuthResultMsg{Err: nil})
	if m.phase != phaseChat {
		t.Fatalf("phase = %v, want chat after successful auth", m.phase)
	}
	pump(t, m, loadDialogsCmd(ctrl), 50)
	if m.selected != peerAlice {
		t.Fatalf("selected = %v, want first dialog %v", m.selected, peerAlice)
	}
	return m
}

func TestCredentialsWizardFlow(t *testing.T) {
	var gotID int
	var gotHash string
	launched := false
	ctrl := &fakeController{dialogs: baseDialogs()}
	starter := func(appID int, apiHash string) (Controller, func(), error) {
		gotID, gotHash = appID, apiHash
		return ctrl, func() { launched = true }, nil
	}
	m := NewModel(nil, starter)
	if m.phase != phaseCredentials {
		t.Fatalf("phase = %v, want credentials", m.phase)
	}
	resize(t, m, 90, 26)
	view := m.View()
	if !view.AltScreen || !strings.Contains(view.Content, "first-run setup") || !strings.Contains(view.Content, "API ID") {
		t.Errorf("credentials view missing expected content: %q", view.Content)
	}

	// Invalid ID is rejected locally.
	typeText(t, m, "abc")
	m.Update(specialKey(tea.KeyEnter, 0))
	// Enter on the first field moves to the hash field; go back by tabbing twice.
	typeText(t, m, "notanumber")
	if m.credFocus != 1 {
		t.Fatalf("credFocus = %d, want hash field after Enter", m.credFocus)
	}
	m.Update(specialKey(tea.KeyEnter, 0))
	if m.credErr == "" || m.starting {
		t.Errorf("invalid ID: credErr=%q starting=%v, want validation error", m.credErr, m.starting)
	}

	// Start over with valid credentials.
	m = NewModel(nil, starter)
	resize(t, m, 90, 26)
	typeText(t, m, "12345")
	m.Update(specialKey(tea.KeyTab, 0))
	if m.credFocus != 1 {
		t.Fatalf("credFocus = %d, want 1 after Tab", m.credFocus)
	}
	typeText(t, m, "abcdef0123456789")
	m.Update(specialKey(tea.KeyEnter, 0))
	if !m.starting {
		t.Fatal("starting = false, want true after submitting valid credentials")
	}
	_, ignored := m.handleCredentialKey(specialKey(tea.KeyEnter, 0)) // ignored while starting
	if ignored != nil {
		t.Error("submit while starting should not produce another command")
	}
	// Re-run submission through the stored command path.
	m2 := NewModel(nil, starter)
	resize(t, m2, 90, 26)
	typeText(t, m2, "12345")
	m2.Update(specialKey(tea.KeyTab, 0))
	typeText(t, m2, "abcdef0123456789")
	_, startCmd := m2.handleCredentialKey(specialKey(tea.KeyEnter, 0))
	if startCmd == nil {
		t.Fatal("expected start command after submitting credentials")
	}
	msgs := pump(t, m2, startCmd, 20)
	if gotID != 12345 || gotHash != "abcdef0123456789" {
		t.Errorf("starter got id=%d hash=%q", gotID, gotHash)
	}
	if m2.phase != phaseAuth || !m2.waitingAuth || m2.ctrl != ctrl {
		t.Errorf("after start: phase=%v waiting=%v ctrl=%v", m2.phase, m2.waitingAuth, m2.ctrl)
	}
	if !launched {
		t.Error("launch callback was not invoked after start")
	}
	if len(msgs) == 0 {
		t.Error("expected start message to flow through Update")
	}
	if got := m2.View().Content; !strings.Contains(got, "Waiting for Telegram") {
		t.Errorf("auth wait view = %q", got)
	}
}

func TestCredentialsStarterErrorShown(t *testing.T) {
	starter := func(int, string) (Controller, func(), error) {
		return nil, nil, errors.New("boom: bad credentials")
	}
	m := NewModel(nil, starter)
	resize(t, m, 90, 26)
	typeText(t, m, "1")
	m.Update(specialKey(tea.KeyTab, 0))
	typeText(t, m, "hash")
	_, cmd := m.handleCredentialKey(specialKey(tea.KeyEnter, 0))
	pump(t, m, cmd, 10)
	if m.phase != phaseCredentials || m.credErr == "" || m.starting {
		t.Errorf("after starter error: phase=%v credErr=%q starting=%v", m.phase, m.credErr, m.starting)
	}
	if !strings.Contains(m.View().Content, "bad credentials") {
		t.Errorf("view should show starter error: %q", m.View().Content)
	}
}

func TestAuthPromptRepliesAndAuthError(t *testing.T) {
	ctrl := &fakeController{dialogs: baseDialogs()}
	ctrl.historyFn = func(req telegram.HistoryRequest) (telegram.HistoryResult, error) {
		return telegram.HistoryResult{Peer: req.Peer}, nil
	}
	m := NewModel(ctrl, nil)
	resize(t, m, 100, 30)
	reply := make(chan string, 1)
	m.Update(AuthPromptMsg{Prompt: telegram.AuthPrompt{
		Kind:        telegram.PromptPhone,
		Title:       "Phone number",
		Description: "Enter your phone number",
		Placeholder: "+15551234567",
		Reply:       reply,
	}})
	if m.authPrompt == nil || m.waitingAuth {
		t.Fatalf("authPrompt=%v waitingAuth=%v", m.authPrompt, m.waitingAuth)
	}
	if got := m.View().Content; !strings.Contains(got, "Phone number") || !strings.Contains(got, "Enter your phone number") {
		t.Errorf("auth prompt view = %q", got)
	}
	typeText(t, m, " +15551234567 ")
	m.Update(specialKey(tea.KeyEnter, 0))
	select {
	case got := <-reply:
		if got != "+15551234567" {
			t.Errorf("reply = %q, want trimmed phone", got)
		}
	default:
		t.Fatal("no reply sent to auth prompt")
	}
	if m.authPrompt != nil || !m.waitingAuth {
		t.Errorf("after reply: authPrompt=%v waiting=%v", m.authPrompt, m.waitingAuth)
	}

	// Cancelling with Esc sends an empty reply.
	reply2 := make(chan string, 1)
	m.Update(AuthPromptMsg{Prompt: telegram.AuthPrompt{Kind: telegram.PromptCode, Title: "Login code", Reply: reply2}})
	m.Update(specialKey(tea.KeyEscape, 0))
	if got := <-reply2; got != "" {
		t.Errorf("esc reply = %q, want empty", got)
	}

	// Password prompts mask input.
	pwReply := make(chan string, 1)
	m.Update(AuthPromptMsg{Prompt: telegram.AuthPrompt{Kind: telegram.PromptPassword, Title: "Two-factor password", Secret: true, Reply: pwReply}})
	typeText(t, m, "secret")
	if strings.Contains(m.View().Content, "secret") {
		t.Error("password prompt rendered plaintext secret")
	}
	m.Update(specialKey(tea.KeyEnter, 0))
	if got := <-pwReply; got != "secret" {
		t.Errorf("password reply = %q, want secret", got)
	}

	// Auth failure returns to an error state; Esc quits.
	m.Update(AuthResultMsg{Err: errors.New("PHONE_CODE_INVALID")})
	if m.phase != phaseAuth || m.authError == "" {
		t.Errorf("after auth error: phase=%v authError=%q", m.phase, m.authError)
	}
	if !strings.Contains(m.View().Content, "PHONE_CODE_INVALID") {
		t.Errorf("auth error view = %q", m.View().Content)
	}
	if _, cmd := m.handleKey(specialKey(tea.KeyEscape, 0)); cmd == nil {
		t.Error("Esc on auth error should return quit command")
	}
}

func TestChatLoadsDialogsAndHistory(t *testing.T) {
	ctrl := &fakeController{dialogs: baseDialogs()}
	ctrl.historyFn = func(req telegram.HistoryRequest) (telegram.HistoryResult, error) {
		return telegram.HistoryResult{Peer: req.Peer, Messages: historyMessages(req.Peer, 10, 11, 12), HasMore: true}, nil
	}
	m := chatModel(t, ctrl)

	conv := m.convs[peerAlice]
	if conv == nil || !conv.loaded || len(conv.messages) != 3 {
		t.Fatalf("alice conversation = %+v, want 3 loaded messages", conv)
	}
	if conv.messages[0].ID != 10 || conv.messages[2].ID != 12 {
		t.Errorf("message order = %d..%d, want ascending 10..12", conv.messages[0].ID, conv.messages[2].ID)
	}
	if len(ctrl.historyCalls) == 0 || ctrl.historyCalls[0].Peer != peerAlice || ctrl.historyCalls[0].OffsetID != 0 || ctrl.historyCalls[0].Limit != historyPageSize {
		t.Errorf("history request = %+v", ctrl.historyCalls)
	}
	if len(ctrl.readCalls) == 0 || ctrl.readCalls[0].peer != peerAlice || ctrl.readCalls[0].maxID != 12 {
		t.Errorf("read receipts = %+v, want alice up to 12", ctrl.readCalls)
	}
	if d := m.dialogByKey(peerAlice); d.Unread != 0 {
		t.Errorf("selected dialog unread = %d, want 0", d.Unread)
	}
	if got := m.totalUnread(); got != 5 {
		t.Errorf("total unread = %d, want 5 (News remains)", got)
	}

	view := m.View()
	lines := strings.Split(view.Content, "\n")
	if len(lines) != 30 {
		t.Errorf("chat view has %d lines, want 30", len(lines))
	}
	for _, want := range []string{"Alice", "message 12", "@alice", "unread", "Enter open"} {
		if !strings.Contains(view.Content, want) {
			t.Errorf("chat view missing %q", want)
		}
	}
}

func TestChatBubblesDistinguishOwnAndOtherMessages(t *testing.T) {
	ctrl := &fakeController{dialogs: baseDialogs()}
	now := time.Now()
	ctrl.historyFn = func(req telegram.HistoryRequest) (telegram.HistoryResult, error) {
		return telegram.HistoryResult{Peer: req.Peer, Messages: []telegram.Message{
			{ID: 1, Peer: peerAlice, PeerTitle: "Alice", SenderName: "Alice", Text: "hello from Alice", Date: now.Add(-2 * time.Minute)},
			{ID: 2, Peer: peerAlice, PeerTitle: "Alice", Out: true, SenderName: "You", Text: "reply from me", Date: now.Add(-time.Minute)},
			{ID: 3, Peer: peerAlice, PeerTitle: "Alice", SenderName: "Alice", Text: "long message " + strings.Repeat("word ", 30), Edited: true, Date: now},
			{ID: -1, Peer: peerAlice, PeerTitle: "Alice", Out: true, SenderName: "You", Text: "still sending", Date: now},
		}}, nil
	}
	m := chatModel(t, ctrl)

	plain := ansi.Strip(m.renderMessages())
	if !strings.Contains(plain, "Today") {
		t.Errorf("chat missing date separator: %q", plain)
	}
	if !strings.Contains(plain, "sending…") || !strings.Contains(plain, "(edited)") {
		t.Errorf("message status markers missing: %q", plain)
	}
	ownLeading, otherLeading := -1, -1
	for _, line := range strings.Split(plain, "\n") {
		trimmed := strings.TrimLeft(line, " ")
		switch {
		case strings.HasPrefix(trimmed, "You"):
			ownLeading = len(line) - len(trimmed)
		case strings.HasPrefix(trimmed, "Alice") && otherLeading < 0:
			otherLeading = len(line) - len(trimmed)
		}
	}
	if otherLeading != 1 {
		t.Errorf("incoming bubble leading spaces = %d, want 1", otherLeading)
	}
	if ownLeading <= otherLeading {
		t.Errorf("own bubble leading spaces = %d, want more than incoming %d", ownLeading, otherLeading)
	}

	for _, width := range []int{100, 44, 20} {
		resize(t, m, width, 24)
		cw := m.contentWidth()
		for _, line := range strings.Split(m.renderMessages(), "\n") {
			if w := ansi.StringWidth(line); w > cw {
				t.Errorf("width %d: line width %d exceeds content width %d: %q", width, w, cw, ansi.Strip(line))
			}
		}
	}
}

func TestTypingIndicatorShowsAndExpires(t *testing.T) {
	ctrl := &fakeController{dialogs: baseDialogs()}
	m := chatModel(t, ctrl)

	m.Update(TypingMsg{Event: telegram.TypingEvent{
		Peer: peerAlice, SenderID: 1, SenderName: "Alice", Action: "typing", Active: true,
	}})
	plain := ansi.Strip(m.renderMessages())
	if !strings.Contains(plain, "Alice is typing…") {
		t.Errorf("typing indicator missing: %q", plain)
	}

	// A different action replaces the verb.
	m.Update(TypingMsg{Event: telegram.TypingEvent{
		Peer: peerAlice, SenderID: 1, SenderName: "Alice", Action: "record_audio", Active: true,
	}})
	plain = ansi.Strip(m.renderMessages())
	if !strings.Contains(plain, "Alice is recording a voice message…") {
		t.Errorf("record indicator missing: %q", plain)
	}

	// Multiple typers collapse into one line.
	m.Update(TypingMsg{Event: telegram.TypingEvent{
		Peer: peerAlice, SenderID: 2, SenderName: "Bob", Action: "typing", Active: true,
	}})
	plain = ansi.Strip(m.renderMessages())
	if !strings.Contains(plain, "Alice and Bob are typing…") {
		t.Errorf("mixed-action multi-typer indicator missing: %q", plain)
	}

	// A cancel update removes one typer; the other stays visible.
	m.Update(TypingMsg{Event: telegram.TypingEvent{
		Peer: peerAlice, SenderID: 2, SenderName: "Bob", Active: false,
	}})
	plain = ansi.Strip(m.renderMessages())
	if strings.Contains(plain, "Bob") {
		t.Errorf("cancelled typer still shown: %q", plain)
	}
	if !strings.Contains(plain, "Alice") {
		t.Errorf("remaining typer dropped: %q", plain)
	}

	// An incoming message from the typer clears the indicator for user chats.
	m.Update(MessagesMsg{Messages: []telegram.Message{{
		ID: 99, Peer: peerAlice, PeerTitle: "Alice", SenderID: 1, SenderName: "Alice",
		Text: "hello", Date: time.Unix(1700000400, 0),
	}}})
	plain = ansi.Strip(m.renderMessages())
	if strings.Contains(plain, "typing") {
		t.Errorf("indicator survived incoming message: %q", plain)
	}

	// A typing event for another peer never shows in the selected chat.
	m.Update(TypingMsg{Event: telegram.TypingEvent{
		Peer: peerBob, SenderID: 2, SenderName: "Bob", Action: "typing", Active: true,
	}})
	plain = ansi.Strip(m.renderMessages())
	if strings.Contains(plain, "Bob is typing") {
		t.Errorf("other-peer indicator leaked into chat: %q", plain)
	}

	// Long group activity labels stay inside the content width at every size.
	m.Update(TypingMsg{Event: telegram.TypingEvent{
		Peer: peerAlice, SenderID: 1, SenderName: "Alexandria Montgomery", Action: "record_audio", Active: true,
	}})
	m.Update(TypingMsg{Event: telegram.TypingEvent{
		Peer: peerAlice, SenderID: 2, SenderName: "Bartholomew Fitzgerald", Action: "record_audio", Active: true,
	}})
	for _, width := range []int{100, 44, 20} {
		resize(t, m, width, 24)
		cw := m.contentWidth()
		for _, line := range strings.Split(m.renderMessages(), "\n") {
			if w := ansi.StringWidth(line); w > cw {
				t.Errorf("width %d: typing line width %d exceeds content width %d: %q", width, w, cw, ansi.Strip(line))
			}
		}
	}
}

func TestTypingIndicatorExpiresAfterTTL(t *testing.T) {
	ctrl := &fakeController{dialogs: baseDialogs()}
	m := chatModel(t, ctrl)

	m.Update(TypingMsg{Event: telegram.TypingEvent{
		Peer: peerAlice, SenderID: 1, SenderName: "Alice", Action: "typing", Active: true,
	}})
	if !strings.Contains(ansi.Strip(m.renderMessages()), "Alice is typing…") {
		t.Fatal("indicator missing before expiry")
	}

	// Force the entry to be stale, then drive the tick the model scheduled.
	for _, entries := range m.typing {
		for id := range entries {
			entries[id] = typingEntry{senderID: entries[id].senderID, senderName: entries[id].senderName, action: entries[id].action, updated: time.Now().Add(-typingTTL)}
		}
	}
	m.Update(typingTickMsg{gen: m.typingGen})
	if plain := ansi.Strip(m.renderMessages()); strings.Contains(plain, "typing") {
		t.Errorf("indicator survived TTL tick: %q", plain)
	}
}

func TestOwnTypingSentWhileComposing(t *testing.T) {
	ctrl := &fakeController{dialogs: baseDialogs()}
	m := chatModel(t, ctrl)

	m.setFocus(focusInput)
	_, cmd := m.Update(keyOf('h'))
	pump(t, m, cmd, 20)
	if got := len(ctrl.typingCalls); got != 1 {
		t.Fatalf("typing RPC calls = %d, want 1 after first keystroke", got)
	}
	if ctrl.typingCalls[0].action != "typing" || ctrl.typingCalls[0].peer != peerAlice {
		t.Errorf("first typing call = %+v, want typing on %v", ctrl.typingCalls[0], peerAlice)
	}

	// Typing again inside the throttle window does not fire another RPC.
	_, cmd = m.Update(keyOf('i'))
	pump(t, m, cmd, 20)
	if len(ctrl.typingCalls) != 1 {
		t.Errorf("typing RPC repeated inside throttle window: %+v", ctrl.typingCalls)
	}

	// Sending resets typing state so the next draft notifies immediately again.
	cmd = m.submitMessage()
	if cmd == nil {
		t.Fatal("submitMessage returned nil command")
	}
	pump(t, m, cmd, 20)
	if m.typingSent {
		t.Error("typing state not reset after send")
	}

	// Emptying a draft sends a cancel action.
	_, cmd = m.Update(keyOf('x'))
	pump(t, m, cmd, 20)
	if got := ctrl.typingCalls[len(ctrl.typingCalls)-1]; got.action != "typing" {
		t.Errorf("last call after new draft = %+v, want typing", got)
	}
	_, cmd = m.Update(specialKey(rune(tea.KeyBackspace), 0))
	pump(t, m, cmd, 20)
	if len(ctrl.typingCalls) != 3 {
		t.Fatalf("typing calls after emptying input = %+v, want typing + cancel", ctrl.typingCalls)
	}
	if last := ctrl.typingCalls[len(ctrl.typingCalls)-1]; last.action != "cancel" {
		t.Errorf("last typing call = %+v, want cancel", last)
	}

	// Switching chats cancels typing for the previous peer.
	_, cmd = m.Update(keyOf('y'))
	pump(t, m, cmd, 20)
	cmd = m.selectPeer(peerBob)
	pump(t, m, cmd, 20)
	last := ctrl.typingCalls[len(ctrl.typingCalls)-1]
	if last.action != "cancel" || last.peer != peerAlice {
		t.Errorf("selectPeer cancel = %+v, want cancel for %v", last, peerAlice)
	}
}

func TestSidebarFiltersAndNavigation(t *testing.T) {
	ctrl := &fakeController{dialogs: baseDialogs()}
	ctrl.historyFn = func(req telegram.HistoryRequest) (telegram.HistoryResult, error) {
		return telegram.HistoryResult{Peer: req.Peer, Messages: historyMessages(req.Peer, 10), HasMore: false}, nil
	}
	m := chatModel(t, ctrl)
	if m.focus != focusSidebar {
		t.Fatalf("initial focus = %v, want sidebar", m.focus)
	}

	// Unread filter only shows dialogs with unread counts.
	m.Update(keyOf('2'))
	if m.filter != filterUnread {
		t.Fatalf("filter = %v, want unread", m.filter)
	}
	// Alice was opened on startup, so only News still has unread messages.
	vis := m.visibleDialogs()
	if len(vis) != 1 || vis[0].Peer.Key != peerNews {
		t.Errorf("unread filter = %+v, want only News", vis)
	}
	// Channels filter only shows channels.
	m.Update(keyOf('3'))
	vis = m.visibleDialogs()
	if len(vis) != 1 || vis[0].Peer.Key != peerNews {
		t.Errorf("channels filter = %+v", vis)
	}
	// f cycles back to All.
	m.Update(keyOf('f'))
	if m.filter != filterAll || len(m.visibleDialogs()) != 3 {
		t.Errorf("filter after cycle = %v with %d visible", m.filter, len(m.visibleDialogs()))
	}

	// Move down to Bob; his history loads and read receipt is sent.
	_, cmd := m.handleChatKey(specialKey(tea.KeyDown, 0))
	pump(t, m, cmd, 30)
	if m.selected != peerBob {
		t.Fatalf("selected = %v, want Bob", m.selected)
	}
	if conv := m.convs[peerBob]; conv == nil || !conv.loaded || len(conv.messages) != 1 {
		t.Errorf("bob conversation not loaded: %+v", conv)
	}
	foundRead := false
	for _, rc := range ctrl.readCalls {
		if rc.peer == peerBob && rc.maxID == 8 {
			foundRead = true
		}
	}
	if !foundRead {
		t.Errorf("read receipts = %+v, want Bob up to 8", ctrl.readCalls)
	}

	// Enter on the sidebar opens the selected chat's input.
	m.Update(specialKey(tea.KeyEnter, 0))
	if m.focus != focusInput {
		t.Errorf("focus after Enter = %v, want input", m.focus)
	}

	// Tab cycles input -> sidebar -> messages -> input.
	m.Update(specialKey(tea.KeyTab, 0))
	if m.focus != focusSidebar {
		t.Errorf("focus after Tab = %v, want sidebar", m.focus)
	}
	m.Update(specialKey(tea.KeyTab, 0))
	if m.focus != focusMessages {
		t.Errorf("focus after second Tab = %v, want messages", m.focus)
	}
	m.Update(specialKey(tea.KeyTab, 0))
	if m.focus != focusInput {
		t.Errorf("focus after third Tab = %v, want input", m.focus)
	}
	m.Update(specialKey(tea.KeyEscape, 0))
	if m.focus != focusMessages {
		t.Errorf("focus after Esc = %v, want messages", m.focus)
	}
	m.Update(specialKey(tea.KeyEscape, 0))
	if m.focus != focusSidebar {
		t.Errorf("focus after second Esc = %v, want sidebar", m.focus)
	}

	// Refresh key reloads dialogs.
	before := ctrl.dialogsCalls
	_, cmd = m.handleChatKey(keyOf('r'))
	pump(t, m, cmd, 30)
	if ctrl.dialogsCalls != before+1 {
		t.Errorf("dialogsCalls = %d, want %d after refresh", ctrl.dialogsCalls, before+1)
	}
}

func TestSendMessageEnterAndShiftEnter(t *testing.T) {
	ctrl := &fakeController{dialogs: baseDialogs()}
	ctrl.historyFn = func(req telegram.HistoryRequest) (telegram.HistoryResult, error) {
		return telegram.HistoryResult{Peer: req.Peer, Messages: historyMessages(req.Peer, 10, 11, 12), HasMore: true}, nil
	}
	m := chatModel(t, ctrl)
	m.focus = focusInput
	m.input.Focus()

	// Shift+Enter inserts a newline instead of sending.
	typeText(t, m, "line one")
	m.Update(specialKey(tea.KeyEnter, tea.ModShift))
	typeText(t, m, "line two")
	if got := m.input.Value(); got != "line one\nline two" {
		t.Fatalf("textarea value = %q, want two lines", got)
	}
	if len(ctrl.sendCalls) != 0 {
		t.Fatalf("shift+enter sent a message: %+v", ctrl.sendCalls)
	}

	// Enter sends the multiline text with a pending entry until the server replies.
	_, cmd := m.handleChatKey(specialKey(tea.KeyEnter, 0))
	if cmd == nil {
		t.Fatal("Enter produced no send command")
	}
	if len(m.convs[peerAlice].messages) != 4 || m.convs[peerAlice].messages[3].ID >= 0 {
		t.Fatalf("pending message not appended: %+v", m.convs[peerAlice].messages)
	}
	if m.input.Value() != "" {
		t.Errorf("input not cleared after send: %q", m.input.Value())
	}
	pump(t, m, cmd, 20)
	if len(ctrl.sendCalls) != 1 || ctrl.sendCalls[0].peer != peerAlice || ctrl.sendCalls[0].text != "line one\nline two" {
		t.Fatalf("send calls = %+v", ctrl.sendCalls)
	}
	msgs := m.convs[peerAlice].messages
	if len(msgs) != 4 || msgs[3].ID != 901 || msgs[3].Text != "line one\nline two" || !msgs[3].Out {
		t.Errorf("server message not reconciled: %+v", msgs)
	}
	if m.noticeIsErr {
		t.Errorf("unexpected error notice: %q", m.notice)
	}

	// Blank input does nothing.
	m.Update(specialKey(tea.KeyTab, 0))
	m.Update(specialKey(tea.KeyTab, 0))
	m.Update(specialKey(tea.KeyTab, 0))
	if m.focus != focusInput {
		t.Fatalf("focus = %v, want input", m.focus)
	}
	typeText(t, m, "   ")
	if _, cmd := m.handleChatKey(specialKey(tea.KeyEnter, 0)); cmd != nil {
		t.Error("blank message should not send")
	}
	if len(ctrl.sendCalls) != 1 {
		t.Errorf("send calls after blank = %d, want 1", len(ctrl.sendCalls))
	}
}

func TestSendFailureRestoresInputAndDropsPending(t *testing.T) {
	ctrl := &fakeController{dialogs: baseDialogs()}
	ctrl.historyFn = func(req telegram.HistoryRequest) (telegram.HistoryResult, error) {
		return telegram.HistoryResult{Peer: req.Peer, Messages: historyMessages(req.Peer, 10), HasMore: false}, nil
	}
	ctrl.sendFn = func(peer telegram.PeerKey, text string) (telegram.Message, error) {
		return telegram.Message{}, errors.New("CHAT_WRITE_FORBIDDEN")
	}
	m := chatModel(t, ctrl)
	m.focus = focusInput
	m.input.Focus()
	typeText(t, m, "will fail")
	_, cmd := m.handleChatKey(specialKey(tea.KeyEnter, 0))
	pump(t, m, cmd, 20)

	if len(m.convs[peerAlice].messages) != 1 {
		t.Errorf("pending message not removed on failure: %+v", m.convs[peerAlice].messages)
	}
	if m.input.Value() != "will fail" {
		t.Errorf("input = %q, want restored text", m.input.Value())
	}
	if !m.noticeIsErr || !strings.Contains(m.notice, "CHAT_WRITE_FORBIDDEN") {
		t.Errorf("notice = %q isErr=%v", m.notice, m.noticeIsErr)
	}
	// Update of an errored send is not re-sent automatically; clearing the notice hides it.
	m.Update(specialKey(tea.KeyEscape, 0))
	if m.noticeIsErr || m.notice != "" {
		t.Errorf("Esc should clear error notice on focus change, got %q/%v", m.notice, m.noticeIsErr)
	}
}

func TestIncomingMessagesUpdateDialogsAndSelectedChat(t *testing.T) {
	ctrl := &fakeController{dialogs: baseDialogs()}
	ctrl.historyFn = func(req telegram.HistoryRequest) (telegram.HistoryResult, error) {
		return telegram.HistoryResult{Peer: req.Peer, Messages: historyMessages(req.Peer, 10, 11, 12), HasMore: false}, nil
	}
	m := chatModel(t, ctrl)
	readsBefore := len(ctrl.readCalls)

	// Incoming message for the selected chat: appended and marked read, no unread bump.
	_, cmd := m.Update(MessagesMsg{Messages: []telegram.Message{{
		ID: 13, Peer: peerAlice, PeerTitle: "Alice", SenderName: "Alice", Text: "fresh", Date: time.Unix(1700000100, 0),
	}}})
	if cmd == nil {
		t.Fatal("selected-chat message should return a mark-read command")
	}
	pump(t, m, cmd, 10)
	conv := m.convs[peerAlice]
	if len(conv.messages) != 4 || conv.messages[3].ID != 13 || conv.messages[3].Text != "fresh" {
		t.Errorf("selected conversation = %+v", conv.messages)
	}
	if d := m.dialogByKey(peerAlice); d.Unread != 0 || d.LastMessage != "fresh" || d.LastMessageID != 13 {
		t.Errorf("alice dialog after incoming = %+v", d)
	}
	if len(ctrl.readCalls) != readsBefore+1 || ctrl.readCalls[len(ctrl.readCalls)-1].maxID != 13 {
		t.Errorf("read receipts = %+v, want new max 13", ctrl.readCalls)
	}

	// Message for another peer bumps unread and updates the preview, plus loads its history.
	ctrl.historyFn = func(req telegram.HistoryRequest) (telegram.HistoryResult, error) {
		return telegram.HistoryResult{Peer: req.Peer, Messages: historyMessages(req.Peer, 50), HasMore: false}, nil
	}
	_, cmd = m.Update(MessagesMsg{Messages: []telegram.Message{{
		ID: 51, Peer: peerBob, PeerTitle: "Bob", SenderName: "Bob", Text: "hey there", Date: time.Unix(1700000200, 0),
	}}})
	pump(t, m, cmd, 20)
	bob := m.dialogByKey(peerBob)
	if bob == nil || bob.Unread != 1 || bob.LastMessage != "hey there" || bob.LastFrom != "Bob" || bob.LastMessageID != 51 {
		t.Errorf("bob dialog = %+v, want unread 1 preview hey there", bob)
	}
	if m.selected != peerAlice {
		t.Errorf("selection changed to %v on incoming message", m.selected)
	}
	if m.totalUnread() != 6 {
		t.Errorf("total unread = %d, want 6", m.totalUnread())
	}

	// Edit of an existing message replaces text without duplicating it.
	before := len(m.convs[peerAlice].messages)
	m.Update(MessagesMsg{Messages: []telegram.Message{{
		ID: 13, Peer: peerAlice, PeerTitle: "Alice", SenderName: "Alice", Text: "fresh (edited)", Edited: true, Date: time.Unix(1700000100, 0),
	}}})
	if got := m.convs[peerAlice].messages; len(got) != before || got[len(got)-1].Text != "fresh (edited)" || !got[len(got)-1].Edited {
		t.Errorf("edited message = %+v", got)
	}

	// A message from a brand-new peer creates a dialog entry at the top.
	m.Update(MessagesMsg{Messages: []telegram.Message{{
		ID: 77, Peer: peerNews, PeerTitle: "News", SenderName: "News", Text: "breaking", Date: time.Unix(1700000300, 0),
	}}})
	if d := m.dialogByKey(peerNews); d == nil || d.Unread != 6 || d.Peer.Title != "News" {
		t.Errorf("news dialog = %+v, want unread 6", d)
	}
}

func TestMessagesViewportScrollAndLoadOlder(t *testing.T) {
	ctrl := &fakeController{dialogs: baseDialogs()}
	makeMsgs := func(ids ...int) []telegram.Message {
		out := historyMessages(peerAlice, ids...)
		for i := range out {
			out[i].Text = fmt.Sprintf("message %d\nsecond line", out[i].ID)
		}
		return out
	}
	ctrl.historyFn = func(req telegram.HistoryRequest) (telegram.HistoryResult, error) {
		if req.OffsetID == 0 {
			ids := make([]int, 0, 25)
			for id := 100; id < 125; id++ {
				ids = append(ids, id)
			}
			return telegram.HistoryResult{Peer: req.Peer, Messages: makeMsgs(ids...), HasMore: true}, nil
		}
		if req.OffsetID == 100 {
			return telegram.HistoryResult{Peer: req.Peer, Messages: makeMsgs(95, 96, 97, 98, 99), HasMore: false}, nil
		}
		return telegram.HistoryResult{Peer: req.Peer}, nil
	}
	m := chatModel(t, ctrl)
	if len(m.convs[peerAlice].messages) != 25 {
		t.Fatalf("initial messages = %d, want 25", len(m.convs[peerAlice].messages))
	}
	if !m.vp.AtBottom() {
		t.Fatalf("viewport not at bottom after initial load (offset %d)", m.vp.YOffset())
	}

	// Tab to the message pane and scroll up with PgUp, arrows, and Home/End.
	m.Update(specialKey(tea.KeyTab, 0))
	if m.focus != focusMessages {
		t.Fatalf("focus = %v, want messages", m.focus)
	}
	_, _ = m.handleChatKey(specialKey(tea.KeyPgUp, 0))
	if m.vp.AtBottom() {
		t.Error("PgUp did not scroll the message pane")
	}
	offset := m.vp.YOffset()
	m.handleChatKey(specialKey(tea.KeyUp, 0))
	if m.vp.YOffset() >= offset {
		t.Errorf("up arrow did not scroll up: %d -> %d", offset, m.vp.YOffset())
	}
	offset = m.vp.YOffset()
	m.handleChatKey(specialKey(tea.KeyDown, 0))
	if m.vp.YOffset() <= offset {
		t.Errorf("down arrow did not scroll down: %d -> %d", offset, m.vp.YOffset())
	}
	m.handleChatKey(specialKey(tea.KeyHome, 0))
	if !m.vp.AtTop() {
		t.Errorf("Home did not jump to top (offset %d)", m.vp.YOffset())
	}
	m.handleChatKey(keyOf('G'))
	if !m.vp.AtBottom() {
		t.Errorf("G did not jump to bottom (offset %d)", m.vp.YOffset())
	}

	// PgUp at the top requests the next older page.
	m.vp.GotoTop()
	_, cmd := m.handleChatKey(specialKey(tea.KeyPgUp, 0))
	if cmd == nil {
		t.Fatal("PgUp at top should trigger loadOlder")
	}
	pump(t, m, cmd, 20)
	if len(ctrl.historyCalls) < 2 || ctrl.historyCalls[1].OffsetID != 100 || ctrl.historyCalls[1].Limit != historyPageSize {
		t.Fatalf("older history call = %+v, want OffsetID 100", ctrl.historyCalls)
	}
	msgs := m.convs[peerAlice].messages
	if len(msgs) != 30 || msgs[0].ID != 95 || msgs[29].ID != 124 {
		t.Errorf("merged older page: len=%d first=%d last=%d, want 30 msgs 95..124", len(msgs), msgs[0].ID, msgs[29].ID)
	}
	if m.convs[peerAlice].hasMore {
		t.Error("hasMore should be false after loading the final older page")
	}
	if m.vp.YOffset() == 0 {
		t.Error("scroll position after prepending older messages was not preserved (still at top)")
	}
	// PgUp again at top does not issue another request because hasMore is false.
	if _, cmd := m.handleChatKey(specialKey(tea.KeyPgUp, 0)); cmd != nil {
		t.Error("PgUp at top with hasMore=false should not request more history")
	}
}

func TestHistoryErrorShownAndRetriable(t *testing.T) {
	ctrl := &fakeController{dialogs: baseDialogs()}
	attempts := 0
	ctrl.historyFn = func(req telegram.HistoryRequest) (telegram.HistoryResult, error) {
		attempts++
		if attempts == 1 {
			return telegram.HistoryResult{}, errors.New("FLOOD_WAIT exceeded")
		}
		return telegram.HistoryResult{Peer: req.Peer, Messages: historyMessages(req.Peer, 10), HasMore: false}, nil
	}
	m := chatModel(t, ctrl)
	conv := m.convs[peerAlice]
	if conv.loaded || conv.err == "" {
		t.Fatalf("after failed history: loaded=%v err=%q", conv.loaded, conv.err)
	}
	if !strings.Contains(m.View().Content, "FLOOD_WAIT exceeded") {
		t.Errorf("view should show history error: %q", m.View().Content)
	}
	// Selecting the chat again retries because loaded is still false.
	_, cmd := m.handleChatKey(specialKey(tea.KeyEnter, 0)) // Enter also loads because !loaded and not loading
	pump(t, m, cmd, 20)
	if !conv.loaded || conv.err != "" || len(conv.messages) != 1 {
		t.Errorf("retry did not load history: %+v", conv)
	}

	// Dialogs failure is surfaced too and can be refreshed from the sidebar.
	m.focus = focusSidebar
	ctrl.dialogsErr = errors.New("network down")
	_, cmd = m.handleChatKey(keyOf('r'))
	pump(t, m, cmd, 20)
	if m.noticeIsErr == false || !strings.Contains(m.notice, "network down") {
		t.Errorf("dialogs error notice = %q isErr=%v", m.notice, m.noticeIsErr)
	}
	ctrl.dialogsErr = nil
	_, cmd = m.handleChatKey(keyOf('r'))
	pump(t, m, cmd, 30)
	if m.noticeIsErr || m.dialogsErr != "" {
		t.Errorf("dialogs error not cleared after refresh: %q / %q", m.notice, m.dialogsErr)
	}
}

func TestConnectionStateUpdatesStatus(t *testing.T) {
	ctrl := &fakeController{dialogs: baseDialogs()}
	ctrl.historyFn = func(req telegram.HistoryRequest) (telegram.HistoryResult, error) {
		return telegram.HistoryResult{Peer: req.Peer, Messages: historyMessages(req.Peer, 10), HasMore: false}, nil
	}
	m := chatModel(t, ctrl)
	m.Update(ConnectionMsg{State: telegram.ConnDisconnected})
	if !strings.Contains(m.View().Content, "disconnected") {
		t.Errorf("status bar missing disconnected state: %q", m.View().Content)
	}
	callsBefore := ctrl.dialogsCalls
	_, cmd := m.Update(ConnectionMsg{State: telegram.ConnReady})
	if cmd == nil {
		t.Fatal("reconnecting to ready should refresh dialogs")
	}
	pump(t, m, cmd, 30)
	if ctrl.dialogsCalls != callsBefore+1 {
		t.Errorf("dialogsCalls = %d, want %d after reconnect", ctrl.dialogsCalls, callsBefore+1)
	}
	if !strings.Contains(m.View().Content, "connected") {
		t.Errorf("status bar missing connected state")
	}
}

func TestLogoutConfirmationFlow(t *testing.T) {
	ctrl := &fakeController{dialogs: baseDialogs()}
	ctrl.historyFn = func(req telegram.HistoryRequest) (telegram.HistoryResult, error) {
		return telegram.HistoryResult{Peer: req.Peer, Messages: historyMessages(req.Peer, 10), HasMore: false}, nil
	}
	m := chatModel(t, ctrl)

	// Ctrl+L asks for confirmation; 'n' cancels without calling the controller.
	_, cmd := m.handleChatKey(specialKey('l', tea.ModCtrl))
	if cmd != nil || !m.confirmLogout {
		t.Fatalf("ctrl+l: cmd=%v confirm=%v, want confirmation prompt", cmd, m.confirmLogout)
	}
	m.Update(keyOf('n'))
	if m.confirmLogout || ctrl.logoutCalls != 0 {
		t.Errorf("cancel logout: confirm=%v calls=%d", m.confirmLogout, ctrl.logoutCalls)
	}

	// Ctrl+L then 'y' logs out and quits on success.
	_, _ = m.handleChatKey(specialKey('l', tea.ModCtrl))
	_, cmd = m.handleChatKey(keyOf('y'))
	if cmd == nil || !m.loggingOut {
		t.Fatalf("confirm logout: cmd=%v loggingOut=%v", cmd, m.loggingOut)
	}
	m.Update(cmd())
	if m.loggingOut {
		t.Error("loggingOut should clear after result")
	}
	if ctrl.logoutCalls != 1 {
		t.Errorf("logout calls after success = %d, want 1", ctrl.logoutCalls)
	}
	// A failed logout keeps the UI open and reports the error.
	ctrl.logoutErr = errors.New("AUTH_KEY_UNREGISTERED")
	_, _ = m.handleChatKey(specialKey('l', tea.ModCtrl))
	_, cmd = m.handleChatKey(keyOf('y'))
	if cmd == nil {
		t.Fatal("confirmed logout returned no command")
	}
	failMsg := cmd()
	m.Update(failMsg)
	if m.loggingOut || !strings.Contains(m.notice, "AUTH_KEY_UNREGISTERED") || !m.noticeIsErr {
		t.Errorf("logout failure: loggingOut=%v notice=%q isErr=%v", m.loggingOut, m.notice, m.noticeIsErr)
	}
	if ctrl.logoutCalls != 2 {
		t.Errorf("logout calls = %d, want 2", ctrl.logoutCalls)
	}
}

func TestQuitAndWindowSizeHandling(t *testing.T) {
	m := NewModel(nil, nil)
	resize(t, m, 80, 24)
	if m.width != 80 || m.height != 24 {
		t.Fatalf("size = %dx%d", m.width, m.height)
	}
	if _, cmd := m.handleKey(specialKey('c', tea.ModCtrl)); cmd == nil {
		t.Error("Ctrl+C should return a quit command")
	}
	// Tiny terminal sizes render without panicking and keep a non-empty frame.
	resize(t, m, 20, 8)
	if got := m.View().Content; got == "" {
		t.Error("view empty at 20x8")
	}
	resize(t, m, 1000, 5)
	if got := m.View().Content; got == "" {
		t.Error("view empty at 1000x5")
	}
}

func TestCredentialsViewRendersAtTinySize(t *testing.T) {
	m := NewModel(nil, nil)
	resize(t, m, 24, 10)
	if got := m.View().Content; !strings.Contains(got, "teletui") {
		t.Errorf("tiny credentials view = %q", got)
	}
}
