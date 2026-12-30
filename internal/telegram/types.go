// types.go defines the domain types and event sink contract exchanged between the Telegram bridge and the UI.
package telegram

import (
	"context"
	"fmt"
	"time"
)

// PeerType identifies the kind of Telegram peer.
type PeerType uint8

// Peer types mirrored from Telegram's peer constructors.
const (
	PeerUser PeerType = iota + 1
	PeerChat
	PeerChannel
)

// String returns a human-readable peer type name.
func (t PeerType) String() string {
	switch t {
	case PeerUser:
		return "user"
	case PeerChat:
		return "chat"
	case PeerChannel:
		return "channel"
	default:
		return "unknown"
	}
}

// PeerKey uniquely identifies a peer by type and ID.
type PeerKey struct {
	Type PeerType `json:"type"`
	ID   int64    `json:"id"`
}

// String returns a compact peer identifier for logs and diagnostics.
func (k PeerKey) String() string {
	return fmt.Sprintf("%s:%d", k.Type, k.ID)
}

// Peer is a cached Telegram peer with the access hash required to address it.
type Peer struct {
	Key        PeerKey `json:"key"`
	AccessHash int64   `json:"access_hash,omitempty"`
	Title      string  `json:"title,omitempty"`
	Username   string  `json:"username,omitempty"`
}

// Dialog is a sidebar entry with its unread count and last-message preview.
type Dialog struct {
	Peer          Peer
	Unread        int
	LastMessage   string
	LastFrom      string
	LastDate      time.Time
	LastMessageID int
	Pinned        bool
}

// Message is a single message rendered by the message pane.
type Message struct {
	ID         int
	Peer       PeerKey
	PeerTitle  string
	SenderID   int64
	SenderName string
	Out        bool
	Date       time.Time
	Text       string
	Edited     bool
}

// HistoryRequest asks for a page of messages older than OffsetID.
type HistoryRequest struct {
	Peer     PeerKey
	OffsetID int
	Limit    int
}

// HistoryResult is one page of history returned to the UI in chronological order (oldest first).
type HistoryResult struct {
	Peer     PeerKey
	Messages []Message
	HasMore  bool
}

// TypingEvent reports that a peer is typing, recording, uploading, or idle.
type TypingEvent struct {
	Peer       PeerKey
	SenderID   int64
	SenderName string
	Action     string
	Active     bool
}

// ConnectionState is the transport state shown in the status bar.
type ConnectionState int

// Connection states mirrored from gotd for the UI.
const (
	ConnDisconnected ConnectionState = iota
	ConnConnecting
	ConnReady
)

// String returns a human-readable connection state.
func (s ConnectionState) String() string {
	switch s {
	case ConnReady:
		return "connected"
	case ConnConnecting:
		return "connecting"
	case ConnDisconnected:
		return "disconnected"
	default:
		return "unknown"
	}
}

// PromptKind identifies which credential the authentication flow is requesting.
type PromptKind string

// Authentication prompt kinds.
const (
	PromptPhone    PromptKind = "phone"
	PromptCode     PromptKind = "code"
	PromptPassword PromptKind = "password"
)

// AuthPrompt asks the UI for one piece of authentication input.
type AuthPrompt struct {
	Kind        PromptKind
	Title       string
	Description string
	Placeholder string
	Secret      bool
	Reply       chan<- string
}

// Sink receives asynchronous bridge events and must be safe for concurrent use.
type Sink interface {
	AuthPrompt(ctx context.Context, prompt AuthPrompt)
	AuthResult(ctx context.Context, err error)
	Connection(ctx context.Context, state ConnectionState)
	Messages(ctx context.Context, messages []Message)
	Typing(ctx context.Context, event TypingEvent)
	Error(ctx context.Context, message string)
}

// NopSink discards every event and is useful in tests that do not inspect UI events.
type NopSink struct{}

// AuthPrompt discards the prompt.
func (NopSink) AuthPrompt(context.Context, AuthPrompt) {}

// AuthResult discards the result.
func (NopSink) AuthResult(context.Context, error) {}

// Connection discards the connection state.
func (NopSink) Connection(context.Context, ConnectionState) {}

// Messages discards the messages.
func (NopSink) Messages(context.Context, []Message) {}

// Typing discards the typing event.
func (NopSink) Typing(context.Context, TypingEvent) {}

// Error discards the error text.
func (NopSink) Error(context.Context, string) {}
