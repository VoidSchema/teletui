// auth.go implements gotd's auth.UserAuthenticator by forwarding credential prompts to the UI sink.
package telegram

import (
	"context"
	"errors"
	"strings"

	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/tg"
)

var errSignUpUnsupported = errors.New("telegram: account sign-up is not supported; create the account in an official Telegram client first")

// flowAuthenticator satisfies auth.UserAuthenticator using the UI sink.
type flowAuthenticator struct {
	sink Sink
}

var _ auth.UserAuthenticator = (*flowAuthenticator)(nil)

func (a *flowAuthenticator) prompt(ctx context.Context, p AuthPrompt) (string, error) {
	if a.sink == nil {
		return "", errors.New("telegram: no UI sink available for authentication prompts")
	}
	reply := make(chan string, 1)
	p.Reply = reply
	a.sink.AuthPrompt(ctx, p)
	select {
	case value := <-reply:
		value = strings.TrimSpace(value)
		if value == "" {
			return "", context.Canceled
		}
		return value, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// Phone asks the user for the phone number to log in with.
func (a *flowAuthenticator) Phone(ctx context.Context) (string, error) {
	return a.prompt(ctx, AuthPrompt{
		Kind:        PromptPhone,
		Title:       "Phone number",
		Description: "Enter your phone number in international format.",
		Placeholder: "+15551234567",
	})
}

// Code asks the user for the login code Telegram sent.
func (a *flowAuthenticator) Code(ctx context.Context, sentCode *tg.AuthSentCode) (string, error) {
	desc := "Enter the login code Telegram sent you."
	if sentCode != nil {
		if _, ok := sentCode.Type.(*tg.AuthSentCodeTypeApp); ok {
			desc = "Enter the login code sent to your Telegram app."
		} else if _, ok := sentCode.Type.(*tg.AuthSentCodeTypeSMS); ok {
			desc = "Enter the login code sent by SMS."
		}
	}
	return a.prompt(ctx, AuthPrompt{
		Kind:        PromptCode,
		Title:       "Login code",
		Description: desc,
		Placeholder: "12345",
	})
}

// Password asks the user for their two-factor authentication password.
func (a *flowAuthenticator) Password(ctx context.Context) (string, error) {
	return a.prompt(ctx, AuthPrompt{
		Kind:        PromptPassword,
		Title:       "Two-factor password",
		Description: "Enter your Telegram cloud password.",
		Placeholder: "Password",
		Secret:      true,
	})
}

// AcceptTermsOfService declines to accept terms on the user's behalf; SignUp fails afterwards.
func (a *flowAuthenticator) AcceptTermsOfService(context.Context, tg.HelpTermsOfService) error {
	return nil
}

// SignUp is intentionally unsupported: account creation belongs in an official client.
func (a *flowAuthenticator) SignUp(context.Context) (auth.UserInfo, error) {
	return auth.UserInfo{}, errSignUpUnsupported
}
