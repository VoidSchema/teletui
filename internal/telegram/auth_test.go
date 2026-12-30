// auth_test.go drives gotd's auth.Flow against a fake FlowClient and a scripted UI sink.
package telegram

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/tg"
)

type fakeFlowClient struct {
	mu sync.Mutex

	sendCodeFn func(ctx context.Context, phone string, options auth.SendCodeOptions) (tg.AuthSentCodeClass, error)
	signInFn   func(ctx context.Context, phone, code, codeHash string) (*tg.AuthAuthorization, error)
	passwordFn func(ctx context.Context, password string) (*tg.AuthAuthorization, error)
	signUpFn   func(ctx context.Context, s auth.SignUp) (*tg.AuthAuthorization, error)

	calls []string
}

var _ auth.FlowClient = (*fakeFlowClient)(nil)

func (c *fakeFlowClient) record(call string) {
	c.mu.Lock()
	c.calls = append(c.calls, call)
	c.mu.Unlock()
}

func (c *fakeFlowClient) SendCode(ctx context.Context, phone string, options auth.SendCodeOptions) (tg.AuthSentCodeClass, error) {
	c.record("sendCode:" + phone)
	if c.sendCodeFn != nil {
		return c.sendCodeFn(ctx, phone, options)
	}
	return &tg.AuthSentCode{Type: &tg.AuthSentCodeTypeApp{Length: 5}, PhoneCodeHash: "hash123"}, nil
}

func (c *fakeFlowClient) SignIn(ctx context.Context, phone, code, codeHash string) (*tg.AuthAuthorization, error) {
	c.record("signIn:" + phone + ":" + code + ":" + codeHash)
	if c.signInFn != nil {
		return c.signInFn(ctx, phone, code, codeHash)
	}
	return &tg.AuthAuthorization{}, nil
}

func (c *fakeFlowClient) Password(ctx context.Context, password string) (*tg.AuthAuthorization, error) {
	c.record("password:" + password)
	if c.passwordFn != nil {
		return c.passwordFn(ctx, password)
	}
	return &tg.AuthAuthorization{}, nil
}

func (c *fakeFlowClient) SignUp(ctx context.Context, s auth.SignUp) (*tg.AuthAuthorization, error) {
	c.record("signUp")
	if c.signUpFn != nil {
		return c.signUpFn(ctx, s)
	}
	return &tg.AuthAuthorization{}, nil
}

func (c *fakeFlowClient) recorded() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.calls...)
}

func drainPrompts(t *testing.T, sink *recordSink) []AuthPrompt {
	t.Helper()
	var prompts []AuthPrompt
	for {
		select {
		case p := <-sink.prompts:
			prompts = append(prompts, p)
		default:
			return prompts
		}
	}
}

func TestFlowAuthenticatorPhoneAndCode(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sink := newScriptedSink(" +15551234567 ", " 12345 ")
	client := &fakeFlowClient{}
	flow := auth.NewFlow(&flowAuthenticator{sink: sink}, auth.SendCodeOptions{})
	if err := flow.Run(ctx, client); err != nil {
		t.Fatalf("flow.Run: %v", err)
	}

	prompts := drainPrompts(t, sink.recordSink)
	if len(prompts) != 2 {
		t.Fatalf("prompts = %d, want 2, got %+v", len(prompts), prompts)
	}
	if prompts[0].Kind != PromptPhone || prompts[0].Placeholder != "+15551234567" || prompts[1].Kind != PromptCode {
		t.Errorf("prompts = %+v, want phone then code", prompts)
	}
	if prompts[1].Description == "" || prompts[1].Secret {
		t.Errorf("code prompt description=%q secret=%v", prompts[1].Description, prompts[1].Secret)
	}

	calls := client.recorded()
	if len(calls) != 2 || calls[0] != "sendCode:+15551234567" || calls[1] != "signIn:+15551234567:12345:hash123" {
		t.Errorf("client calls = %v", calls)
	}
}

func TestFlowAuthenticatorTwoFactorPassword(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sink := newScriptedSink("+15551234567", "12345", "hunter2")
	client := &fakeFlowClient{
		signInFn: func(context.Context, string, string, string) (*tg.AuthAuthorization, error) {
			return nil, auth.ErrPasswordAuthNeeded
		},
	}
	flow := auth.NewFlow(&flowAuthenticator{sink: sink}, auth.SendCodeOptions{})
	if err := flow.Run(ctx, client); err != nil {
		t.Fatalf("flow.Run: %v", err)
	}

	prompts := drainPrompts(t, sink.recordSink)
	if len(prompts) != 3 {
		t.Fatalf("prompts = %d, want 3", len(prompts))
	}
	pw := prompts[2]
	if pw.Kind != PromptPassword || !pw.Secret || pw.Title == "" {
		t.Errorf("password prompt = %+v, want secret password prompt", pw)
	}
	calls := client.recorded()
	if len(calls) != 3 || calls[2] != "password:hunter2" {
		t.Errorf("client calls = %v", calls)
	}
}

func TestFlowAuthenticatorEmptyReplyCancels(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sink := newScriptedSink("")
	client := &fakeFlowClient{}
	flow := auth.NewFlow(&flowAuthenticator{sink: sink}, auth.SendCodeOptions{})
	err := flow.Run(ctx, client)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("flow.Run error = %v, want context.Canceled", err)
	}
	if calls := client.recorded(); len(calls) != 0 {
		t.Errorf("client should not be called after cancel, got %v", calls)
	}
	if prompts := drainPrompts(t, sink.recordSink); len(prompts) != 1 || prompts[0].Kind != PromptPhone {
		t.Errorf("prompts = %+v, want single phone prompt", prompts)
	}
}

func TestFlowAuthenticatorSignUpUnsupported(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sink := newScriptedSink("+15551234567", "99999")
	client := &fakeFlowClient{
		signInFn: func(context.Context, string, string, string) (*tg.AuthAuthorization, error) {
			return nil, &auth.SignUpRequired{TermsOfService: tg.HelpTermsOfService{Text: "terms"}}
		},
	}
	flow := auth.NewFlow(&flowAuthenticator{sink: sink}, auth.SendCodeOptions{})
	err := flow.Run(ctx, client)
	if err == nil {
		t.Fatal("expected sign-up error")
	}
	if !errors.Is(err, errSignUpUnsupported) {
		t.Errorf("error = %v, want wrapping errSignUpUnsupported", err)
	}
	for _, call := range client.recorded() {
		if call == "signUp" {
			t.Error("client.SignUp must not be called when SignUp returns unsupported")
		}
	}
}

func TestFlowAuthenticatorContextCancelWhileWaiting(t *testing.T) {
	sink := &blockingSink{prompts: make(chan AuthPrompt, 1)}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	client := &fakeFlowClient{}
	flow := auth.NewFlow(&flowAuthenticator{sink: sink}, auth.SendCodeOptions{})
	err := flow.Run(ctx, client)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("flow.Run error = %v, want deadline exceeded", err)
	}
	if calls := client.recorded(); len(calls) != 0 {
		t.Errorf("client should not be called while waiting for phone, got %v", calls)
	}
}

// blockingSink records prompts but never replies, forcing the authenticator to wait on context cancellation.
type blockingSink struct {
	*recordSink
	prompts chan AuthPrompt
}

func (s *blockingSink) AuthPrompt(_ context.Context, prompt AuthPrompt) {
	s.prompts <- prompt
}

func (s *blockingSink) AuthResult(context.Context, error)           {}
func (s *blockingSink) Connection(context.Context, ConnectionState) {}
func (s *blockingSink) Messages(context.Context, []Message)         {}
func (s *blockingSink) Error(context.Context, string)               {}
