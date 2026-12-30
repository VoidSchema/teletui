// testsupport_test.go provides fake Telegram RPCs, recording sinks, and temporary stores shared by the telegram tests.
package telegram

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/gotd/td/tg"
)

// recordSink captures every Sink callback on buffered channels for assertions.
type recordSink struct {
	prompts chan AuthPrompt
	results chan error
	conns   chan ConnectionState
	msgs    chan []Message
	typings chan TypingEvent
	errors  chan string
}

func newRecordSink() *recordSink {
	return &recordSink{
		prompts: make(chan AuthPrompt, 16),
		results: make(chan error, 16),
		conns:   make(chan ConnectionState, 16),
		msgs:    make(chan []Message, 32),
		typings: make(chan TypingEvent, 32),
		errors:  make(chan string, 16),
	}
}

var _ Sink = (*recordSink)(nil)

func (s *recordSink) AuthPrompt(_ context.Context, prompt AuthPrompt) { s.prompts <- prompt }
func (s *recordSink) AuthResult(_ context.Context, err error)         { s.results <- err }
func (s *recordSink) Connection(_ context.Context, state ConnectionState) {
	s.conns <- state
}
func (s *recordSink) Messages(_ context.Context, messages []Message) { s.msgs <- messages }
func (s *recordSink) Typing(_ context.Context, event TypingEvent)    { s.typings <- event }
func (s *recordSink) Error(_ context.Context, message string)        { s.errors <- message }

// scriptedSink answers AuthPrompt callbacks from a fixed list of replies.
type scriptedSink struct {
	*recordSink
	mu      sync.Mutex
	replies []string
}

func newScriptedSink(replies ...string) *scriptedSink {
	return &scriptedSink{recordSink: newRecordSink(), replies: replies}
}

func (s *scriptedSink) AuthPrompt(_ context.Context, prompt AuthPrompt) {
	s.prompts <- prompt
	s.mu.Lock()
	reply := ""
	if len(s.replies) > 0 {
		reply = s.replies[0]
		s.replies = s.replies[1:]
	}
	s.mu.Unlock()
	if prompt.Reply != nil {
		prompt.Reply <- reply
	}
}

// testAPI is a programmable in-memory implementation of the API interface used by Bridge.
type testAPI struct {
	dialogsFn func(context.Context, *tg.MessagesGetDialogsRequest) (tg.MessagesDialogsClass, error)
	historyFn func(context.Context, *tg.MessagesGetHistoryRequest) (tg.MessagesMessagesClass, error)
	sendFn    func(context.Context, *tg.MessagesSendMessageRequest) (tg.UpdatesClass, error)
	typingFn  func(context.Context, *tg.MessagesSetTypingRequest) (bool, error)
	readFn    func(context.Context, *tg.MessagesReadHistoryRequest) (*tg.MessagesAffectedMessages, error)
	chReadFn  func(context.Context, *tg.ChannelsReadHistoryRequest) (bool, error)
	logoutFn  func(context.Context) (*tg.AuthLoggedOut, error)

	readHook    func(*tg.MessagesReadHistoryRequest)
	historyHook func(*tg.MessagesGetHistoryRequest)

	mu              sync.Mutex
	dialogsCalls    int
	historyCalls    []*tg.MessagesGetHistoryRequest
	sendCalls       []*tg.MessagesSendMessageRequest
	typingCalls     []*tg.MessagesSetTypingRequest
	readCalls       []*tg.MessagesReadHistoryRequest
	channelReadCall []*tg.ChannelsReadHistoryRequest
	logoutCalls     int
}

var _ API = (*testAPI)(nil)

func copyReq[T any](r *T) *T {
	c := *r
	return &c
}

func (a *testAPI) MessagesGetDialogs(ctx context.Context, req *tg.MessagesGetDialogsRequest) (tg.MessagesDialogsClass, error) {
	a.mu.Lock()
	a.dialogsCalls++
	a.mu.Unlock()
	if a.dialogsFn != nil {
		return a.dialogsFn(ctx, req)
	}
	return &tg.MessagesDialogs{}, nil
}

func (a *testAPI) MessagesGetHistory(ctx context.Context, req *tg.MessagesGetHistoryRequest) (tg.MessagesMessagesClass, error) {
	a.mu.Lock()
	a.historyCalls = append(a.historyCalls, copyReq(req))
	a.mu.Unlock()
	if a.historyHook != nil {
		a.historyHook(req)
	}
	if a.historyFn != nil {
		return a.historyFn(ctx, req)
	}
	return &tg.MessagesMessages{}, nil
}

func (a *testAPI) MessagesSendMessage(ctx context.Context, req *tg.MessagesSendMessageRequest) (tg.UpdatesClass, error) {
	a.mu.Lock()
	a.sendCalls = append(a.sendCalls, copyReq(req))
	a.mu.Unlock()
	if a.sendFn != nil {
		return a.sendFn(ctx, req)
	}
	return &tg.UpdateShortSentMessage{ID: 42, Date: 1700000000, Out: true}, nil
}

func (a *testAPI) MessagesSetTyping(ctx context.Context, req *tg.MessagesSetTypingRequest) (bool, error) {
	a.mu.Lock()
	a.typingCalls = append(a.typingCalls, copyReq(req))
	a.mu.Unlock()
	if a.typingFn != nil {
		return a.typingFn(ctx, req)
	}
	return true, nil
}

func (a *testAPI) MessagesReadHistory(ctx context.Context, req *tg.MessagesReadHistoryRequest) (*tg.MessagesAffectedMessages, error) {
	a.mu.Lock()
	a.readCalls = append(a.readCalls, copyReq(req))
	hook := a.readHook
	a.mu.Unlock()
	if hook != nil {
		hook(req)
	}
	if a.readFn != nil {
		return a.readFn(ctx, req)
	}
	return &tg.MessagesAffectedMessages{}, nil
}

func (a *testAPI) ChannelsReadHistory(ctx context.Context, req *tg.ChannelsReadHistoryRequest) (bool, error) {
	a.mu.Lock()
	a.channelReadCall = append(a.channelReadCall, copyReq(req))
	a.mu.Unlock()
	if a.chReadFn != nil {
		return a.chReadFn(ctx, req)
	}
	return true, nil
}

func (a *testAPI) AuthLogOut(ctx context.Context) (*tg.AuthLoggedOut, error) {
	a.mu.Lock()
	a.logoutCalls++
	a.mu.Unlock()
	if a.logoutFn != nil {
		return a.logoutFn(ctx)
	}
	return &tg.AuthLoggedOut{}, nil
}

func (a *testAPI) counts() (dialogs, history, send, read, logout int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.dialogsCalls, len(a.historyCalls), len(a.sendCalls), len(a.readCalls), a.logoutCalls
}

func newTestStore(t *testing.T) *Store {
	t.Helper()
	s, err := OpenStore(t.TempDir() + "/peers.db")
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	t.Cleanup(func() {
		_ = s.Close()
	})
	return s
}

func waitChan[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
		var zero T
		return zero
	}
}

func waitClosed(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

func ctxT(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return ctx
}
