// model.go holds the Bubble Tea model state machine for credentials, authentication, dialog browsing, and chat.
package ui

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/textinput"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"

	"github.com/deira/teletui/internal/telegram"
)

const (
	historyPageSize        = 30
	rpcTimeout             = 45 * time.Second
	inputRows              = 3
	defaultWidth           = 80
	defaultHeight          = 24
	typingTTL              = 6 * time.Second
	outgoingTypingInterval = 4 * time.Second
)

type phase int

const (
	phaseCredentials phase = iota
	phaseAuth
	phaseChat
)

type focusArea int

const (
	focusSidebar focusArea = iota
	focusMessages
	focusInput
)

func (f focusArea) String() string {
	switch f {
	case focusSidebar:
		return "sidebar"
	case focusMessages:
		return "messages"
	case focusInput:
		return "input"
	default:
		return "sidebar"
	}
}

type filterKind int

const (
	filterAll filterKind = iota
	filterUnread
	filterChannels
)

func (f filterKind) String() string {
	switch f {
	case filterUnread:
		return "Unread"
	case filterChannels:
		return "Channels"
	default:
		return "All"
	}
}

type scrollMode int

const (
	scrollKeep scrollMode = iota
	scrollBottom
	scrollShift
)

type conversation struct {
	messages       []telegram.Message
	hasMore        bool
	loadingOlder   bool
	initialLoading bool
	loaded         bool
	err            string
}

type typingEntry struct {
	senderID   int64
	senderName string
	action     string
	updated    time.Time
}

func (c *conversation) lastPositiveID() int {
	maxID := 0
	for _, msg := range c.messages {
		if msg.ID > maxID {
			maxID = msg.ID
		}
	}
	return maxID
}

func (c *conversation) oldestPositiveID() int {
	oldest := 0
	for _, msg := range c.messages {
		if msg.ID > 0 && (oldest == 0 || msg.ID < oldest) {
			oldest = msg.ID
		}
	}
	return oldest
}

// Model is the root Bubble Tea model for teletui.
type Model struct {
	ctrl  Controller
	start Starter

	width, height int
	ready         bool

	phase       phase
	conn        telegram.ConnectionState
	authError   string
	authPrompt  *telegram.AuthPrompt
	waitingAuth bool

	credAppID textinput.Model
	credHash  textinput.Model
	credFocus int
	credErr   string
	starting  bool

	authInput textinput.Model

	focus          focusArea
	filter         filterKind
	dialogs        []telegram.Dialog
	selected       telegram.PeerKey
	convs          map[telegram.PeerKey]*conversation
	loadingDialogs bool
	dialogsLoaded  bool
	dialogsErr     string

	vp          viewport.Model
	input       textarea.Model
	nextLocalID int
	notice      string
	noticeIsErr bool

	typing       map[telegram.PeerKey]map[int64]typingEntry
	typingGen    int
	lastTypingAt time.Time
	typingPeer   telegram.PeerKey
	typingSent   bool

	confirmLogout bool
	loggingOut    bool
}

// NewModel builds the root model. A nil Controller starts the first-run credentials wizard using start.
func NewModel(ctrl Controller, start Starter) *Model {
	m := &Model{
		ctrl:      ctrl,
		start:     start,
		conn:      telegram.ConnConnecting,
		convs:     make(map[telegram.PeerKey]*conversation),
		typing:    make(map[telegram.PeerKey]map[int64]typingEntry),
		credAppID: newCredentialInput("1234567", 12),
		credHash:  newCredentialInput("0123456789abcdef0123456789abcdef", 64),
		authInput: newAuthInput(),
		vp:        viewport.New(viewport.WithWidth(40), viewport.WithHeight(10)),
		input:     newMessageInput(),
	}
	if ctrl == nil {
		m.phase = phaseCredentials
		m.credAppID.Focus()
	} else {
		m.phase = phaseAuth
		m.waitingAuth = true
	}
	return m
}

func newCredentialInput(placeholder string, limit int) textinput.Model {
	ti := textinput.New()
	ti.Prompt = "> "
	ti.Placeholder = placeholder
	ti.CharLimit = limit
	ti.SetWidth(40)
	return ti
}

func newAuthInput() textinput.Model {
	ti := textinput.New()
	ti.Prompt = "> "
	ti.CharLimit = 512
	ti.SetWidth(48)
	return ti
}

func newMessageInput() textarea.Model {
	ta := textarea.New()
	ta.ShowLineNumbers = false
	ta.Prompt = ""
	ta.Placeholder = "Type a message and press Enter to send"
	ta.CharLimit = 4096
	ta.SetWidth(40)
	ta.SetHeight(inputRows)
	ta.KeyMap.InsertNewline = key.NewBinding(
		key.WithKeys("shift+enter", "ctrl+j"),
		key.WithHelp("shift+enter", "newline"),
	)
	ta.SetStyles(textarea.DefaultDarkStyles())
	ta.Blur()
	return ta
}

// Init implements tea.Model.
func (m *Model) Init() tea.Cmd {
	return nil
}

func (m *Model) sidebarWidth() int {
	w := m.width
	if w <= 0 {
		w = defaultWidth
	}
	sw := w / 3
	if sw < 24 {
		sw = 24
	}
	if sw > 38 {
		sw = 38
	}
	if sw > w/2 {
		sw = w / 2
	}
	if sw < 12 {
		sw = 12
	}
	return sw
}

func (m *Model) mainWidth() int {
	w := m.width
	if w <= 0 {
		w = defaultWidth
	}
	mw := w - m.sidebarWidth()
	if mw < 10 {
		mw = 10
	}
	return mw
}

func (m *Model) contentWidth() int {
	cw := m.mainWidth() - 2
	if cw < 10 {
		cw = 10
	}
	return cw
}

func (m *Model) bodyHeight() int {
	h := m.height
	if h <= 0 {
		h = defaultHeight
	}
	bh := h - 1
	if bh < 6 {
		bh = 6
	}
	return bh
}

func (m *Model) viewportHeight() int {
	vh := m.bodyHeight() - 6
	if vh < 1 {
		vh = 1
	}
	return vh
}

func (m *Model) resize() {
	w, h := m.width, m.height
	if w <= 0 {
		w = defaultWidth
	}
	if h <= 0 {
		h = defaultHeight
	}
	credWidth := min(60, max(20, min(72, w-8)-6))
	m.credAppID.SetWidth(credWidth)
	m.credHash.SetWidth(credWidth)
	m.authInput.SetWidth(min(60, max(20, min(72, w-8)-6)))

	cw := m.contentWidth()
	m.vp.SetWidth(cw)
	m.vp.SetHeight(m.viewportHeight())
	m.input.SetWidth(max(10, cw-2))
	m.input.SetHeight(inputRows)

	wasAtBottom := m.vp.AtBottom()
	m.refreshViewportResize(wasAtBottom)
}

func (m *Model) refreshViewportResize(wasAtBottom bool) {
	if wasAtBottom {
		m.refreshViewport(scrollBottom)
	} else {
		m.refreshViewport(scrollKeep)
	}
}

func (m *Model) refreshViewport(mode scrollMode) {
	oldOffset := m.vp.YOffset()
	oldTotal := m.vp.TotalLineCount()
	m.vp.SetContent(m.renderMessages())
	switch mode {
	case scrollBottom:
		m.vp.GotoBottom()
	case scrollShift:
		m.vp.SetYOffset(oldOffset + max(0, m.vp.TotalLineCount()-oldTotal))
	default:
		m.vp.SetYOffset(oldOffset)
	}
}

// Update implements tea.Model.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.ready = true
		m.resize()
		return m, nil
	case tea.KeyPressMsg:
		return m.handleKey(msg)
	case AuthPromptMsg:
		return m.handleAuthPrompt(msg.Prompt)
	case AuthResultMsg:
		return m.handleAuthResult(msg.Err)
	case ConnectionMsg:
		return m.handleConnection(msg.State)
	case MessagesMsg:
		return m.handleMessages(msg.Messages)
	case TypingMsg:
		return m.handleTyping(msg.Event)
	case typingTickMsg:
		return m.handleTypingTick(msg)
	case ErrorMsg:
		m.notice = msg.Text
		m.noticeIsErr = true
		return m, nil
	case startedMsg:
		return m.handleStarted(msg)
	case dialogsLoadedMsg:
		return m.handleDialogsLoaded(msg)
	case historyLoadedMsg:
		return m.handleHistoryLoaded(msg)
	case sendResultMsg:
		return m.handleSendResult(msg)
	case markReadMsg:
		if msg.err != nil {
			m.notice = "Mark read failed: " + msg.err.Error()
			m.noticeIsErr = true
		}
		return m, nil
	case loggedOutMsg:
		return m.handleLoggedOut(msg)
	default:
		return m, m.forwardNonKey(msg)
	}
}

func (m *Model) forwardNonKey(msg tea.Msg) tea.Cmd {
	var cmds []tea.Cmd
	switch m.phase {
	case phaseCredentials:
		var cmd tea.Cmd
		if m.credFocus == 0 {
			m.credAppID, cmd = m.credAppID.Update(msg)
		} else {
			m.credHash, cmd = m.credHash.Update(msg)
		}
		cmds = append(cmds, cmd)
	case phaseAuth:
		if m.authPrompt != nil {
			var cmd tea.Cmd
			m.authInput, cmd = m.authInput.Update(msg)
			cmds = append(cmds, cmd)
		}
	case phaseChat:
		if m.focus == focusInput {
			var cmd tea.Cmd
			m.input, cmd = m.input.Update(msg)
			cmds = append(cmds, cmd)
			if _, ok := msg.(tea.PasteMsg); ok {
				cmds = append(cmds, m.maybeTypingCmd())
			}
		}
	}
	return tea.Batch(cmds...)
}

func (m *Model) handleKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	keyStr := msg.String()
	if keyStr == "ctrl+c" {
		return m, tea.Quit
	}
	switch m.phase {
	case phaseCredentials:
		return m.handleCredentialKey(msg)
	case phaseAuth:
		return m.handleAuthKey(msg)
	default:
		return m.handleChatKey(msg)
	}
}

func (m *Model) handleCredentialKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if m.starting {
		return m, nil
	}
	switch msg.String() {
	case "tab", "down", "shift+tab", "up":
		if m.credFocus == 0 {
			m.credFocus = 1
			m.credAppID.Blur()
			return m, m.credHash.Focus()
		}
		m.credFocus = 0
		m.credHash.Blur()
		return m, m.credAppID.Focus()
	case "enter":
		if m.credFocus == 0 {
			m.credFocus = 1
			m.credAppID.Blur()
			return m, m.credHash.Focus()
		}
		return m.submitCredentials()
	}
	var cmd tea.Cmd
	if m.credFocus == 0 {
		m.credAppID, cmd = m.credAppID.Update(msg)
	} else {
		m.credHash, cmd = m.credHash.Update(msg)
	}
	return m, cmd
}

func (m *Model) submitCredentials() (tea.Model, tea.Cmd) {
	appID, err := strconv.Atoi(strings.TrimSpace(m.credAppID.Value()))
	if err != nil || appID <= 0 {
		m.credErr = "API ID must be a positive integer."
		return m, nil
	}
	hash := strings.TrimSpace(m.credHash.Value())
	if hash == "" {
		m.credErr = "API Hash is required."
		return m, nil
	}
	if m.start == nil {
		m.credErr = "Starting the client is not configured."
		return m, nil
	}
	m.credErr = ""
	m.starting = true
	start := m.start
	return m, func() tea.Msg {
		ctrl, launch, err := start(appID, hash)
		return startedMsg{ctrl: ctrl, launch: launch, err: err}
	}
}

func (m *Model) handleStarted(msg startedMsg) (tea.Model, tea.Cmd) {
	m.starting = false
	if msg.err != nil {
		m.credErr = msg.err.Error()
		return m, nil
	}
	m.ctrl = msg.ctrl
	m.phase = phaseAuth
	m.waitingAuth = true
	m.authError = ""
	m.credAppID.Blur()
	m.credHash.Blur()
	if msg.launch == nil {
		return m, nil
	}
	launch := msg.launch
	return m, func() tea.Msg {
		launch()
		return nil
	}
}

func (m *Model) handleAuthPrompt(prompt telegram.AuthPrompt) (tea.Model, tea.Cmd) {
	if m.phase != phaseAuth {
		m.phase = phaseAuth
		m.starting = false
	}
	m.authError = ""
	p := prompt
	m.authPrompt = &p
	m.waitingAuth = false
	m.authInput.Reset()
	m.authInput.Placeholder = prompt.Placeholder
	m.authInput.EchoMode = textinput.EchoNormal
	if prompt.Secret {
		m.authInput.EchoMode = textinput.EchoPassword
	}
	m.resize()
	return m, m.authInput.Focus()
}

func (m *Model) handleAuthKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if m.authPrompt == nil {
		if m.authError != "" && msg.String() == "esc" {
			return m, tea.Quit
		}
		return m, nil
	}
	switch msg.String() {
	case "esc":
		m.replyAuth("")
		return m, nil
	case "enter":
		value := m.authInput.Value()
		if m.authPrompt.Kind != telegram.PromptPassword {
			value = strings.TrimSpace(value)
		}
		if strings.TrimSpace(value) == "" {
			return m, nil
		}
		m.replyAuth(value)
		return m, nil
	}
	var cmd tea.Cmd
	m.authInput, cmd = m.authInput.Update(msg)
	return m, cmd
}

func (m *Model) replyAuth(value string) {
	p := m.authPrompt
	m.authPrompt = nil
	m.waitingAuth = true
	m.authInput.SetValue("")
	m.authInput.Blur()
	if p != nil && p.Reply != nil {
		select {
		case p.Reply <- value:
		default:
		}
	}
}

func (m *Model) handleAuthResult(err error) (tea.Model, tea.Cmd) {
	if err != nil {
		m.authPrompt = nil
		m.waitingAuth = false
		m.authInput.Blur()
		if errors.Is(err, context.Canceled) {
			m.authError = "Authentication cancelled."
		} else {
			m.authError = err.Error()
		}
		return m, nil
	}
	m.authError = ""
	m.authPrompt = nil
	m.waitingAuth = false
	m.authInput.Blur()
	m.phase = phaseChat
	m.focus = focusSidebar
	m.input.Blur()
	m.resize()
	if m.ctrl == nil || m.loadingDialogs || m.dialogsLoaded {
		return m, nil
	}
	m.loadingDialogs = true
	return m, loadDialogsCmd(m.ctrl)
}

func (m *Model) handleConnection(state telegram.ConnectionState) (tea.Model, tea.Cmd) {
	old := m.conn
	m.conn = state
	if state != telegram.ConnReady && len(m.typing) > 0 {
		hadSelected := len(m.activeTypers(m.selected)) > 0
		m.typing = make(map[telegram.PeerKey]map[int64]typingEntry)
		m.typingGen++
		if hadSelected && m.phase == phaseChat && m.selected != (telegram.PeerKey{}) {
			m.refreshViewportResize(m.vp.AtBottom())
		}
	}
	if state == telegram.ConnReady && old != telegram.ConnReady && m.phase == phaseChat && m.ctrl != nil && !m.loadingDialogs {
		m.loadingDialogs = true
		return m, loadDialogsCmd(m.ctrl)
	}
	return m, nil
}

func (m *Model) handleChatKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	keyStr := msg.String()
	if m.confirmLogout {
		switch keyStr {
		case "y", "Y", "enter":
			if m.loggingOut || m.ctrl == nil {
				return m, nil
			}
			m.confirmLogout = false
			m.loggingOut = true
			m.notice = "Logging out…"
			m.noticeIsErr = false
			return m, logoutCmd(m.ctrl)
		case "n", "N", "esc":
			m.confirmLogout = false
		}
		return m, nil
	}
	if m.loggingOut {
		return m, nil
	}
	if keyStr == "ctrl+l" {
		m.confirmLogout = true
		return m, nil
	}
	if keyStr == "tab" {
		return m, m.cycleFocus()
	}
	if keyStr == "esc" {
		if m.noticeIsErr {
			m.notice = ""
			m.noticeIsErr = false
		}
		switch m.focus {
		case focusInput:
			return m, m.setFocus(focusMessages)
		case focusMessages:
			return m, m.setFocus(focusSidebar)
		default:
			return m, nil
		}
	}
	switch m.focus {
	case focusSidebar:
		return m.handleSidebarKey(msg)
	case focusMessages:
		return m.handleMessagesKey(msg)
	default:
		return m.handleInputKey(msg)
	}
}

func (m *Model) setFocus(f focusArea) tea.Cmd {
	leavingInput := m.focus == focusInput && f != focusInput
	m.focus = f
	if f == focusInput {
		return m.input.Focus()
	}
	m.input.Blur()
	if leavingInput {
		return m.cancelTypingCmd()
	}
	return nil
}

func (m *Model) cycleFocus() tea.Cmd {
	next := focusSidebar
	switch m.focus {
	case focusSidebar:
		next = focusMessages
	case focusMessages:
		next = focusInput
	case focusInput:
		next = focusSidebar
	}
	return m.setFocus(next)
}

func (m *Model) handleSidebarKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "up", "k":
		return m, m.moveSelection(-1)
	case "down", "j":
		return m, m.moveSelection(1)
	case "pgup":
		return m, m.moveSelection(-5)
	case "pgdown":
		return m, m.moveSelection(5)
	case "enter":
		if m.selected == (telegram.PeerKey{}) {
			return m, nil
		}
		var cmd tea.Cmd
		if conv := m.convFor(m.selected); !conv.loaded && !conv.initialLoading {
			cmd = m.startHistoryLoad(m.selected, 0)
		}
		return m, tea.Batch(cmd, m.setFocus(focusInput))
	case "f":
		return m, m.cycleFilter()
	case "1":
		return m, m.setFilter(filterAll)
	case "2":
		return m, m.setFilter(filterUnread)
	case "3":
		return m, m.setFilter(filterChannels)
	case "r":
		if m.ctrl != nil && !m.loadingDialogs {
			m.loadingDialogs = true
			return m, loadDialogsCmd(m.ctrl)
		}
	}
	return m, nil
}

func (m *Model) moveSelection(delta int) tea.Cmd {
	vis := m.visibleDialogs()
	if len(vis) == 0 {
		return nil
	}
	idx := -1
	for i, d := range vis {
		if d.Peer.Key == m.selected {
			idx = i
			break
		}
	}
	if idx < 0 {
		if delta > 0 {
			idx = 0
		} else {
			idx = len(vis) - 1
		}
	} else {
		idx += delta
		if idx < 0 {
			idx = 0
		}
		if idx >= len(vis) {
			idx = len(vis) - 1
		}
	}
	return m.selectPeer(vis[idx].Peer.Key)
}

func (m *Model) cycleFilter() tea.Cmd {
	next := filterAll
	switch m.filter {
	case filterAll:
		next = filterUnread
	case filterUnread:
		next = filterChannels
	case filterChannels:
		next = filterAll
	}
	return m.setFilter(next)
}

func (m *Model) setFilter(f filterKind) tea.Cmd {
	m.filter = f
	return nil
}

func (m *Model) selectPeer(peer telegram.PeerKey) tea.Cmd {
	if peer == (telegram.PeerKey{}) {
		return nil
	}
	changed := peer != m.selected
	m.selected = peer
	var cmds []tea.Cmd
	if changed {
		m.notice = ""
		m.noticeIsErr = false
		if cmd := m.cancelTypingCmd(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	conv := m.convFor(peer)
	if !conv.loaded && !conv.initialLoading {
		cmds = append(cmds, m.startHistoryLoad(peer, 0))
	}
	if changed {
		m.refreshViewport(scrollBottom)
		if d := m.dialogByKey(peer); d != nil {
			d.Unread = 0
		}
		maxID := conv.lastPositiveID()
		if d := m.dialogByKey(peer); d != nil && d.LastMessageID > maxID {
			maxID = d.LastMessageID
		}
		if maxID > 0 && m.ctrl != nil {
			cmds = append(cmds, markReadCmd(m.ctrl, peer, maxID))
		}
	}
	return tea.Batch(cmds...)
}

func (m *Model) handleMessagesKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "up", "k":
		m.vp.ScrollUp(1)
	case "down", "j":
		m.vp.ScrollDown(1)
	case "pgup":
		if m.vp.AtTop() {
			return m, m.loadOlder()
		}
		m.vp.PageUp()
	case "pgdown":
		m.vp.PageDown()
	case "home", "g":
		m.vp.GotoTop()
	case "end", "G":
		m.vp.GotoBottom()
	case "enter":
		if m.selected != (telegram.PeerKey{}) {
			return m, m.setFocus(focusInput)
		}
	}
	return m, nil
}

func (m *Model) loadOlder() tea.Cmd {
	if m.selected == (telegram.PeerKey{}) || m.ctrl == nil {
		return nil
	}
	conv := m.convFor(m.selected)
	if !conv.loaded || conv.loadingOlder || !conv.hasMore {
		return nil
	}
	oldest := conv.oldestPositiveID()
	if oldest <= 0 {
		return nil
	}
	return m.startHistoryLoad(m.selected, oldest)
}

func (m *Model) handleInputKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if msg.String() == "enter" {
		if cmd := m.submitMessage(); cmd != nil {
			return m, cmd
		}
		return m, nil
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	return m, tea.Batch(cmd, m.maybeTypingCmd())
}

func (m *Model) maybeTypingCmd() tea.Cmd {
	if m.phase != phaseChat || m.focus != focusInput || m.ctrl == nil || m.selected == (telegram.PeerKey{}) {
		return nil
	}
	if strings.TrimSpace(m.input.Value()) == "" {
		return m.cancelTypingCmd()
	}
	if m.typingSent && m.typingPeer == m.selected && time.Since(m.lastTypingAt) < outgoingTypingInterval {
		return nil
	}
	var stalePeer telegram.PeerKey
	if m.typingSent && m.typingPeer != m.selected {
		stalePeer = m.typingPeer
	}
	m.typingPeer = m.selected
	m.lastTypingAt = time.Now()
	m.typingSent = true
	ctrl := m.ctrl
	peer := m.selected
	return func() tea.Msg {
		if stalePeer != (telegram.PeerKey{}) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			_ = ctrl.SendTyping(ctx, stalePeer, "cancel")
			cancel()
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = ctrl.SendTyping(ctx, peer, "typing")
		return nil
	}
}

func (m *Model) cancelTypingCmd() tea.Cmd {
	if !m.typingSent || m.ctrl == nil || m.typingPeer == (telegram.PeerKey{}) {
		m.typingSent = false
		m.lastTypingAt = time.Time{}
		return nil
	}
	ctrl := m.ctrl
	peer := m.typingPeer
	m.typingSent = false
	m.lastTypingAt = time.Time{}
	m.typingPeer = telegram.PeerKey{}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = ctrl.SendTyping(ctx, peer, "cancel")
		return nil
	}
}

func (m *Model) submitMessage() tea.Cmd {
	if m.ctrl == nil || m.selected == (telegram.PeerKey{}) {
		return nil
	}
	text := strings.TrimSpace(strings.TrimRight(m.input.Value(), "\n"))
	if text == "" {
		return nil
	}
	m.nextLocalID--
	localID := m.nextLocalID
	peer := m.selected
	now := time.Now()
	conv := m.convFor(peer)
	conv.messages = append(conv.messages, telegram.Message{
		ID:         localID,
		Peer:       peer,
		PeerTitle:  m.peerTitle(peer),
		SenderName: "You",
		Out:        true,
		Date:       now,
		Text:       text,
	})
	m.input.Reset()
	m.input.SetHeight(inputRows)
	m.typingSent = false
	m.lastTypingAt = time.Time{}
	m.typingPeer = telegram.PeerKey{}
	if d := m.dialogByKey(peer); d != nil {
		d.LastMessage = text
		d.LastFrom = "You"
		d.LastDate = now
		sortDialogs(m.dialogs)
	}
	m.notice = ""
	m.noticeIsErr = false
	m.refreshViewport(scrollBottom)
	ctrl := m.ctrl
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), rpcTimeout)
		defer cancel()
		msg, err := ctrl.SendMessage(ctx, peer, text)
		return sendResultMsg{peer: peer, localID: localID, text: text, msg: msg, err: err}
	}
}

func (m *Model) handleMessages(msgs []telegram.Message) (tea.Model, tea.Cmd) {
	if len(msgs) == 0 {
		return m, nil
	}
	wasAtBottom := m.vp.AtBottom()
	selectedTouched := false
	forceBottom := false
	needRead := false
	readMaxID := 0
	for _, msg := range msgs {
		if !msg.Edited {
			m.clearTypingForMessage(msg)
		}
		idx := m.dialogIndex(msg.Peer)
		if idx < 0 {
			m.dialogs = append(m.dialogs, telegram.Dialog{
				Peer: telegram.Peer{Key: msg.Peer, Title: msg.PeerTitle},
			})
			idx = len(m.dialogs) - 1
		}
		d := &m.dialogs[idx]
		if d.Peer.Title == "" {
			d.Peer.Title = msg.PeerTitle
		}
		if msg.ID > d.LastMessageID {
			d.LastMessageID = msg.ID
		}
		d.LastMessage = msg.Text
		d.LastDate = msg.Date
		if msg.Out {
			d.LastFrom = "You"
		} else {
			d.LastFrom = msg.SenderName
		}
		if m.phase == phaseChat && msg.Peer == m.selected {
			d.Unread = 0
			conv := m.convFor(msg.Peer)
			conv.messages = addOrUpdateMessage(conv.messages, msg)
			selectedTouched = true
			if msg.Out {
				forceBottom = true
			}
			if !msg.Out {
				needRead = true
				if msg.ID > readMaxID {
					readMaxID = msg.ID
				}
			}
		} else if !msg.Out && msg.Peer != m.selected {
			d.Unread++
		}
	}
	sortDialogs(m.dialogs)
	if selectedTouched {
		if wasAtBottom || forceBottom {
			m.refreshViewport(scrollBottom)
		} else {
			m.refreshViewport(scrollKeep)
		}
	}
	if needRead && m.ctrl != nil && m.selected != (telegram.PeerKey{}) {
		if d := m.dialogByKey(m.selected); d != nil && d.LastMessageID > readMaxID {
			readMaxID = d.LastMessageID
		}
		if readMaxID > 0 {
			return m, markReadCmd(m.ctrl, m.selected, readMaxID)
		}
	}
	return m, nil
}

func (m *Model) handleTyping(ev telegram.TypingEvent) (tea.Model, tea.Cmd) {
	if m.phase != phaseChat || ev.Peer == (telegram.PeerKey{}) {
		return m, nil
	}
	if m.typing == nil {
		m.typing = make(map[telegram.PeerKey]map[int64]typingEntry)
	}
	if ev.Active {
		if ev.Action == "" {
			ev.Action = "typing"
		}
		if ev.SenderName == "" {
			ev.SenderName = "Someone"
		}
		if m.typing[ev.Peer] == nil {
			m.typing[ev.Peer] = make(map[int64]typingEntry)
		}
		m.typing[ev.Peer][ev.SenderID] = typingEntry{
			senderID:   ev.SenderID,
			senderName: ev.SenderName,
			action:     ev.Action,
			updated:    time.Now(),
		}
	} else if entries := m.typing[ev.Peer]; entries != nil {
		delete(entries, ev.SenderID)
		if len(entries) == 0 {
			delete(m.typing, ev.Peer)
		}
	}
	m.pruneTyping(time.Now())
	if ev.Peer == m.selected {
		m.refreshViewportResize(m.vp.AtBottom())
	}
	return m, m.scheduleTypingTick()
}

func (m *Model) handleTypingTick(msg typingTickMsg) (tea.Model, tea.Cmd) {
	if msg.gen != m.typingGen {
		return m, nil
	}
	removed := m.pruneTyping(time.Now())
	if removed && m.phase == phaseChat && m.selected != (telegram.PeerKey{}) {
		m.refreshViewportResize(m.vp.AtBottom())
	}
	return m, m.scheduleTypingTick()
}

func (m *Model) pruneTyping(now time.Time) bool {
	removed := false
	for peer, entries := range m.typing {
		for id, entry := range entries {
			if now.Sub(entry.updated) >= typingTTL {
				delete(entries, id)
				removed = true
			}
		}
		if len(entries) == 0 {
			delete(m.typing, peer)
		}
	}
	return removed
}

func (m *Model) activeTypers(peer telegram.PeerKey) []typingEntry {
	entries := m.typing[peer]
	if len(entries) == 0 {
		return nil
	}
	now := time.Now()
	out := make([]typingEntry, 0, len(entries))
	for _, entry := range entries {
		if now.Sub(entry.updated) < typingTTL {
			out = append(out, entry)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].senderName != out[j].senderName {
			return out[i].senderName < out[j].senderName
		}
		return out[i].senderID < out[j].senderID
	})
	return out
}

func (m *Model) scheduleTypingTick() tea.Cmd {
	var earliest time.Time
	for _, entries := range m.typing {
		for _, entry := range entries {
			expiry := entry.updated.Add(typingTTL)
			if earliest.IsZero() || expiry.Before(earliest) {
				earliest = expiry
			}
		}
	}
	if earliest.IsZero() {
		return nil
	}
	delay := time.Until(earliest)
	if delay < 10*time.Millisecond {
		delay = 10 * time.Millisecond
	}
	m.typingGen++
	gen := m.typingGen
	return tea.Tick(delay, func(time.Time) tea.Msg { return typingTickMsg{gen: gen} })
}

func (m *Model) clearTypingForMessage(msg telegram.Message) {
	if msg.Out || len(m.typing) == 0 {
		return
	}
	entries := m.typing[msg.Peer]
	if len(entries) == 0 {
		return
	}
	if msg.Peer.Type == telegram.PeerUser {
		delete(m.typing, msg.Peer)
		return
	}
	delete(entries, msg.SenderID)
	if len(entries) == 0 {
		delete(m.typing, msg.Peer)
	}
}

func addOrUpdateMessage(msgs []telegram.Message, msg telegram.Message) []telegram.Message {
	if msg.ID > 0 {
		for i := range msgs {
			if msgs[i].ID == msg.ID {
				msgs[i] = msg
				return msgs
			}
		}
	}
	if msg.Out {
		for i := range msgs {
			if msgs[i].ID < 0 && msgs[i].Text == msg.Text && msgs[i].Peer == msg.Peer {
				msgs[i] = msg
				return msgs
			}
		}
	}
	return append(msgs, msg)
}

func (m *Model) handleDialogsLoaded(msg dialogsLoadedMsg) (tea.Model, tea.Cmd) {
	m.loadingDialogs = false
	if msg.err != nil {
		m.dialogsErr = msg.err.Error()
		m.notice = "Load dialogs failed: " + msg.err.Error()
		m.noticeIsErr = true
		return m, nil
	}
	if m.dialogsErr != "" && m.noticeIsErr && strings.HasPrefix(m.notice, "Load dialogs failed") {
		m.notice = ""
		m.noticeIsErr = false
	}
	m.dialogsErr = ""
	m.dialogsLoaded = true
	sortDialogs(msg.dialogs)
	m.dialogs = msg.dialogs
	if m.selected != (telegram.PeerKey{}) {
		if d := m.dialogByKey(m.selected); d != nil {
			d.Unread = 0
		}
		return m, nil
	}
	vis := m.visibleDialogs()
	if len(vis) > 0 {
		return m, m.selectPeer(vis[0].Peer.Key)
	}
	return m, nil
}

func (m *Model) handleHistoryLoaded(msg historyLoadedMsg) (tea.Model, tea.Cmd) {
	conv := m.convFor(msg.peer)
	if msg.req.OffsetID == 0 {
		conv.initialLoading = false
		if msg.err != nil {
			conv.err = msg.err.Error()
			if m.selected == msg.peer {
				m.refreshViewport(scrollKeep)
			}
			return m, nil
		}
		conv.loaded = true
		conv.err = ""
		conv.messages = mergeInitialMessages(msg.result.Messages, conv.messages)
		conv.hasMore = msg.result.HasMore
		if m.selected == msg.peer {
			m.refreshViewport(scrollBottom)
		}
	} else {
		conv.loadingOlder = false
		if msg.err != nil {
			m.notice = "Load older failed: " + msg.err.Error()
			m.noticeIsErr = true
			if m.selected == msg.peer {
				m.refreshViewport(scrollKeep)
			}
			return m, nil
		}
		seen := make(map[int]bool, len(conv.messages))
		for _, x := range conv.messages {
			if x.ID > 0 {
				seen[x.ID] = true
			}
		}
		older := make([]telegram.Message, 0, len(msg.result.Messages))
		for _, x := range msg.result.Messages {
			if x.ID > 0 && seen[x.ID] {
				continue
			}
			older = append(older, x)
		}
		conv.messages = append(older, conv.messages...)
		conv.hasMore = msg.result.HasMore
		if m.selected == msg.peer {
			m.refreshViewport(scrollShift)
		}
	}
	if m.selected != msg.peer {
		return m, nil
	}
	if d := m.dialogByKey(msg.peer); d != nil {
		d.Unread = 0
	}
	maxID := conv.lastPositiveID()
	if d := m.dialogByKey(msg.peer); d != nil && d.LastMessageID > maxID {
		maxID = d.LastMessageID
	}
	if maxID > 0 && m.ctrl != nil {
		return m, markReadCmd(m.ctrl, msg.peer, maxID)
	}
	return m, nil
}

func mergeInitialMessages(server, existing []telegram.Message) []telegram.Message {
	out := make([]telegram.Message, 0, len(server)+len(existing))
	seen := make(map[int]bool, len(server)+len(existing))
	maxServer := 0
	for _, x := range server {
		out = append(out, x)
		if x.ID > 0 {
			seen[x.ID] = true
			if x.ID > maxServer {
				maxServer = x.ID
			}
		}
	}
	for _, x := range existing {
		if x.ID < 0 {
			out = append(out, x)
			continue
		}
		if seen[x.ID] || x.ID <= maxServer {
			continue
		}
		seen[x.ID] = true
		out = append(out, x)
	}
	return out
}

func (m *Model) handleSendResult(msg sendResultMsg) (tea.Model, tea.Cmd) {
	conv := m.convFor(msg.peer)
	pendingIdx := -1
	for i := range conv.messages {
		if conv.messages[i].ID == msg.localID {
			pendingIdx = i
			break
		}
	}
	if msg.err != nil {
		if pendingIdx >= 0 {
			conv.messages = append(conv.messages[:pendingIdx], conv.messages[pendingIdx+1:]...)
		}
		m.notice = "Send failed: " + msg.err.Error()
		m.noticeIsErr = true
		if m.selected == msg.peer && strings.TrimSpace(m.input.Value()) == "" {
			m.input.SetValue(msg.text)
		}
		if m.selected == msg.peer {
			m.refreshViewport(scrollKeep)
		}
		return m, nil
	}
	replaced := false
	for i := range conv.messages {
		if conv.messages[i].ID == msg.msg.ID && msg.msg.ID > 0 {
			conv.messages[i] = msg.msg
			replaced = true
		}
	}
	if pendingIdx >= 0 {
		if replaced {
			conv.messages = append(conv.messages[:pendingIdx], conv.messages[pendingIdx+1:]...)
		} else {
			conv.messages[pendingIdx] = msg.msg
		}
	} else if !replaced {
		conv.messages = append(conv.messages, msg.msg)
	}
	if m.selected == msg.peer {
		m.refreshViewport(scrollBottom)
	}
	return m, nil
}

func (m *Model) handleLoggedOut(msg loggedOutMsg) (tea.Model, tea.Cmd) {
	m.loggingOut = false
	if msg.err != nil {
		m.notice = "Logout failed: " + msg.err.Error()
		m.noticeIsErr = true
		return m, nil
	}
	return m, tea.Quit
}

func (m *Model) convFor(peer telegram.PeerKey) *conversation {
	conv, ok := m.convs[peer]
	if !ok {
		conv = &conversation{}
		m.convs[peer] = conv
	}
	return conv
}

func (m *Model) startHistoryLoad(peer telegram.PeerKey, offsetID int) tea.Cmd {
	if m.ctrl == nil {
		return nil
	}
	conv := m.convFor(peer)
	if offsetID == 0 {
		if conv.initialLoading || conv.loaded {
			return nil
		}
		conv.initialLoading = true
		conv.err = ""
	} else {
		if !conv.loaded || conv.loadingOlder || !conv.hasMore {
			return nil
		}
		conv.loadingOlder = true
	}
	ctrl := m.ctrl
	req := telegram.HistoryRequest{Peer: peer, OffsetID: offsetID, Limit: historyPageSize}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), rpcTimeout)
		defer cancel()
		res, err := ctrl.LoadHistory(ctx, req)
		return historyLoadedMsg{peer: peer, req: req, result: res, err: err}
	}
}

func sortDialogs(ds []telegram.Dialog) {
	sort.SliceStable(ds, func(i, j int) bool {
		if ds[i].Pinned != ds[j].Pinned {
			return ds[i].Pinned
		}
		if !ds[i].LastDate.Equal(ds[j].LastDate) {
			return ds[i].LastDate.After(ds[j].LastDate)
		}
		if ds[i].Peer.Title != ds[j].Peer.Title {
			return ds[i].Peer.Title < ds[j].Peer.Title
		}
		return ds[i].Peer.Key.ID < ds[j].Peer.Key.ID
	})
}

func (m *Model) dialogIndex(peer telegram.PeerKey) int {
	for i, d := range m.dialogs {
		if d.Peer.Key == peer {
			return i
		}
	}
	return -1
}

func (m *Model) dialogByKey(peer telegram.PeerKey) *telegram.Dialog {
	idx := m.dialogIndex(peer)
	if idx < 0 {
		return nil
	}
	return &m.dialogs[idx]
}

func (m *Model) peerTitle(peer telegram.PeerKey) string {
	if d := m.dialogByKey(peer); d != nil && d.Peer.Title != "" {
		return d.Peer.Title
	}
	switch peer.Type {
	case telegram.PeerUser:
		return "User " + strconv.FormatInt(peer.ID, 10)
	case telegram.PeerChat:
		return "Chat " + strconv.FormatInt(peer.ID, 10)
	case telegram.PeerChannel:
		return "Channel " + strconv.FormatInt(peer.ID, 10)
	default:
		return "Chat"
	}
}

func dialogMatches(d telegram.Dialog, f filterKind) bool {
	switch f {
	case filterUnread:
		return d.Unread > 0
	case filterChannels:
		return d.Peer.Key.Type == telegram.PeerChannel
	default:
		return true
	}
}

func (m *Model) visibleDialogs() []telegram.Dialog {
	out := make([]telegram.Dialog, 0, len(m.dialogs))
	for _, d := range m.dialogs {
		if dialogMatches(d, m.filter) {
			out = append(out, d)
		}
	}
	return out
}

func (m *Model) totalUnread() int {
	total := 0
	for _, d := range m.dialogs {
		total += d.Unread
	}
	return total
}

func loadDialogsCmd(ctrl Controller) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), rpcTimeout)
		defer cancel()
		dialogs, err := ctrl.LoadDialogs(ctx)
		return dialogsLoadedMsg{dialogs: dialogs, err: err}
	}
}

func markReadCmd(ctrl Controller, peer telegram.PeerKey, maxID int) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), rpcTimeout)
		defer cancel()
		err := ctrl.MarkRead(ctx, peer, maxID)
		if errors.Is(err, telegram.ErrBridgeClosed) {
			err = nil
		}
		return markReadMsg{err: err}
	}
}

func logoutCmd(ctrl Controller) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), rpcTimeout*2)
		defer cancel()
		return loggedOutMsg{err: ctrl.Logout(ctx)}
	}
}
