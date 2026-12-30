// sink.go bridges asynchronous telegram.Sink callbacks into Bubble Tea messages.
package app

import (
	"context"
	"sync/atomic"

	tea "charm.land/bubbletea/v2"

	"github.com/deira/teletui/internal/telegram"
	"github.com/deira/teletui/internal/ui"
)

// programSink forwards bridge events to the running Bubble Tea program.
// The program pointer is installed once before bridge goroutines start and read atomically afterward.
type programSink struct {
	prog atomic.Pointer[tea.Program]
}

var _ telegram.Sink = (*programSink)(nil)

func newProgramSink() *programSink {
	return &programSink{}
}

func (s *programSink) setProgram(p *tea.Program) {
	s.prog.Store(p)
}

func (s *programSink) send(msg tea.Msg) {
	if msg == nil {
		return
	}
	if p := s.prog.Load(); p != nil {
		p.Send(msg)
	}
}

// AuthPrompt forwards a credential prompt so the UI can collect the reply.
func (s *programSink) AuthPrompt(_ context.Context, prompt telegram.AuthPrompt) {
	s.send(ui.AuthPromptMsg{Prompt: prompt})
}

// AuthResult forwards the final authentication outcome, nil on success.
func (s *programSink) AuthResult(_ context.Context, err error) {
	s.send(ui.AuthResultMsg{Err: err})
}

// Connection forwards transport state changes for the status bar.
func (s *programSink) Connection(_ context.Context, state telegram.ConnectionState) {
	s.send(ui.ConnectionMsg{State: state})
}

// Messages forwards new or edited messages to the UI.
func (s *programSink) Messages(_ context.Context, messages []telegram.Message) {
	if len(messages) == 0 {
		return
	}
	s.send(ui.MessagesMsg{Messages: messages})
}

// Typing forwards typing and activity updates for a peer.
func (s *programSink) Typing(_ context.Context, event telegram.TypingEvent) {
	s.send(ui.TypingMsg{Event: event})
}

// Error surfaces an asynchronous bridge failure in the UI status area.
func (s *programSink) Error(_ context.Context, message string) {
	s.send(ui.ErrorMsg{Text: message})
}
