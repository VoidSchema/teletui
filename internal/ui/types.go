// types.go defines the Bubble Tea messages and controller contracts exchanged between the app, bridge, and UI.
package ui

import (
	"context"

	"github.com/deira/teletui/internal/telegram"
)

// AuthPromptMsg asks the UI to collect one authentication credential.
type AuthPromptMsg struct {
	Prompt telegram.AuthPrompt
}

// AuthResultMsg reports that authentication finished, either successfully or with an error.
type AuthResultMsg struct {
	Err error
}

// ConnectionMsg reports a transport connection state change.
type ConnectionMsg struct {
	State telegram.ConnectionState
}

// MessagesMsg delivers new or edited messages pushed by Telegram.
type MessagesMsg struct {
	Messages []telegram.Message
}

// TypingMsg delivers a chat activity update from Telegram.
type TypingMsg struct {
	Event telegram.TypingEvent
}

// typingTickMsg expires stale typing indicators.
type typingTickMsg struct {
	gen int
}

// ErrorMsg reports an asynchronous bridge error to the status area.
type ErrorMsg struct {
	Text string
}

// Controller is the subset of the Telegram Bridge the UI invokes through tea.Cmd functions.
type Controller interface {
	LoadDialogs(ctx context.Context) ([]telegram.Dialog, error)
	LoadHistory(ctx context.Context, req telegram.HistoryRequest) (telegram.HistoryResult, error)
	SendMessage(ctx context.Context, peer telegram.PeerKey, text string) (telegram.Message, error)
	SendTyping(ctx context.Context, peer telegram.PeerKey, action string) error
	MarkRead(ctx context.Context, peer telegram.PeerKey, maxID int) error
	Logout(ctx context.Context) error
}

// Starter creates the bridge from first-run credentials and returns it with a launch callback for the client.
type Starter func(appID int, apiHash string) (ctrl Controller, launch func(), err error)

type startedMsg struct {
	ctrl   Controller
	launch func()
	err    error
}

type dialogsLoadedMsg struct {
	dialogs []telegram.Dialog
	err     error
}

type historyLoadedMsg struct {
	peer   telegram.PeerKey
	req    telegram.HistoryRequest
	result telegram.HistoryResult
	err    error
}

type sendResultMsg struct {
	peer    telegram.PeerKey
	localID int
	text    string
	msg     telegram.Message
	err     error
}

type markReadMsg struct {
	err error
}

type loggedOutMsg struct {
	err error
}
