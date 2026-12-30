// middleware_test.go verifies the FLOOD_WAIT retry middleware sleeps with a cushion, respects retry limits, and cancels cleanly.
package telegram

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/tgerr"
)

type invokerFunc func(ctx context.Context, input bin.Encoder, output bin.Decoder) error

func (f invokerFunc) Invoke(ctx context.Context, input bin.Encoder, output bin.Decoder) error {
	return f(ctx, input, output)
}

func TestFloodWaitRetriesWithCushion(t *testing.T) {
	var calls int
	var sleeps []time.Duration
	invoker := invokerFunc(func(context.Context, bin.Encoder, bin.Decoder) error {
		calls++
		switch calls {
		case 1:
			return tgerr.New(420, "FLOOD_WAIT_3")
		case 2:
			return tgerr.New(420, "FLOOD_WAIT_5")
		default:
			return nil
		}
	})
	mw := FloodWaitMiddleware(FloodWaitConfig{
		MaxRetries: 5,
		Cushion:    250 * time.Millisecond,
		Sleep: func(_ context.Context, d time.Duration) error {
			sleeps = append(sleeps, d)
			return nil
		},
	})
	if err := mw.Handle(invoker).Invoke(context.Background(), nil, nil); err != nil {
		t.Fatalf("invoke: %v", err)
	}
	if calls != 3 {
		t.Errorf("calls = %d, want 3", calls)
	}
	want := []time.Duration{3250 * time.Millisecond, 5250 * time.Millisecond}
	if len(sleeps) != len(want) {
		t.Fatalf("sleeps = %v, want %v", sleeps, want)
	}
	for i := range want {
		if sleeps[i] != want[i] {
			t.Errorf("sleeps[%d] = %v, want %v", i, sleeps[i], want[i])
		}
	}
}

func TestFloodWaitDefaults(t *testing.T) {
	var calls int
	var sleeps []time.Duration
	invoker := invokerFunc(func(context.Context, bin.Encoder, bin.Decoder) error {
		calls++
		if calls <= 5 {
			return tgerr.New(420, "FLOOD_WAIT_1")
		}
		return nil
	})
	mw := FloodWaitMiddleware(FloodWaitConfig{
		Sleep: func(_ context.Context, d time.Duration) error {
			sleeps = append(sleeps, d)
			return nil
		},
	})
	if err := mw.Handle(invoker).Invoke(context.Background(), nil, nil); err != nil {
		t.Fatalf("invoke: %v", err)
	}
	if calls != 6 {
		t.Errorf("calls = %d, want 6 (initial + default 5 retries)", calls)
	}
	for i, d := range sleeps {
		if d != 2*time.Second {
			t.Errorf("sleeps[%d] = %v, want default cushion 2s", i, d)
		}
	}
}

func TestFloodWaitExhaustsRetries(t *testing.T) {
	var calls int
	invoker := invokerFunc(func(context.Context, bin.Encoder, bin.Decoder) error {
		calls++
		return tgerr.New(420, "FLOOD_WAIT_2")
	})
	mw := FloodWaitMiddleware(FloodWaitConfig{
		MaxRetries: 2,
		Cushion:    time.Second,
		Sleep:      func(context.Context, time.Duration) error { return nil },
	})
	err := mw.Handle(invoker).Invoke(context.Background(), nil, nil)
	if err == nil {
		t.Fatal("expected exhaustion error")
	}
	if calls != 3 {
		t.Errorf("calls = %d, want 3 (initial + 2 retries)", calls)
	}
	if !strings.Contains(err.Error(), "retries exhausted") {
		t.Errorf("error = %v, want retries exhausted message", err)
	}
	if !tgerr.Is(err, "FLOOD_WAIT") {
		t.Errorf("error %v should still match FLOOD_WAIT", err)
	}
}

func TestFloodWaitIgnoresOtherErrors(t *testing.T) {
	var calls int
	slept := false
	invoker := invokerFunc(func(context.Context, bin.Encoder, bin.Decoder) error {
		calls++
		return tgerr.New(400, "CHAT_WRITE_FORBIDDEN")
	})
	mw := FloodWaitMiddleware(FloodWaitConfig{
		Sleep: func(context.Context, time.Duration) error {
			slept = true
			return nil
		},
	})
	err := mw.Handle(invoker).Invoke(context.Background(), nil, nil)
	if err == nil || !tgerr.Is(err, "CHAT_WRITE_FORBIDDEN") {
		t.Fatalf("error = %v, want CHAT_WRITE_FORBIDDEN passthrough", err)
	}
	if calls != 1 || slept {
		t.Errorf("calls=%d slept=%v, want single attempt with no sleep", calls, slept)
	}
}

func TestFloodWaitSleepErrorCancels(t *testing.T) {
	cancelErr := context.Canceled
	invoker := invokerFunc(func(context.Context, bin.Encoder, bin.Decoder) error {
		return tgerr.New(420, "FLOOD_WAIT_30")
	})
	mw := FloodWaitMiddleware(FloodWaitConfig{
		Sleep: func(context.Context, time.Duration) error { return cancelErr },
	})
	err := mw.Handle(invoker).Invoke(context.Background(), nil, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want joined context.Canceled", err)
	}
	if !tgerr.Is(err, "FLOOD_WAIT") {
		t.Errorf("error = %v, want original FLOOD_WAIT preserved", err)
	}
}

func TestFloodWaitRealSleepHonorsContext(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	invoker := invokerFunc(func(context.Context, bin.Encoder, bin.Decoder) error {
		return tgerr.New(420, "FLOOD_WAIT_60")
	})
	mw := FloodWaitMiddleware(FloodWaitConfig{Cushion: time.Second})
	start := time.Now()
	err := mw.Handle(invoker).Invoke(ctx, nil, nil)
	if err == nil {
		t.Fatal("expected error from canceled sleep")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("error = %v, want context.DeadlineExceeded", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("sleep ignored context cancellation, elapsed %v", elapsed)
	}
}
