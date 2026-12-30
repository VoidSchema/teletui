// middleware.go provides a tg.Invoker middleware that backs off and retries on FLOOD_WAIT errors.
package telegram

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/gotd/td/bin"
	tdtelegram "github.com/gotd/td/telegram"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

// FloodWaitConfig configures FloodWaitMiddleware.
type FloodWaitConfig struct {
	// MaxRetries is the number of retries after the first FLOOD_WAIT response.
	// Non-positive values default to 5.
	MaxRetries int
	// Cushion is added to the server-provided wait duration. Non-positive
	// values default to one second.
	Cushion time.Duration
	// Sleep waits for d or until ctx is canceled. Defaults to a context-aware timer.
	Sleep func(ctx context.Context, d time.Duration) error
}

func (c FloodWaitConfig) withDefaults() FloodWaitConfig {
	if c.MaxRetries <= 0 {
		c.MaxRetries = 5
	}
	if c.Cushion <= 0 {
		c.Cushion = time.Second
	}
	if c.Sleep == nil {
		c.Sleep = sleepWithContext
	}
	return c
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// FloodWaitMiddleware retries an RPC after sleeping for the FLOOD_WAIT duration.
func FloodWaitMiddleware(cfg FloodWaitConfig) tdtelegram.Middleware {
	cfg = cfg.withDefaults()
	return tdtelegram.MiddlewareFunc(func(next tg.Invoker) tdtelegram.InvokeFunc {
		return func(ctx context.Context, input bin.Encoder, output bin.Decoder) error {
			for attempt := 0; ; attempt++ {
				err := next.Invoke(ctx, input, output)
				if err == nil {
					return nil
				}
				wait, ok := tgerr.AsFloodWait(err)
				if !ok {
					return err
				}
				if attempt >= cfg.MaxRetries {
					return fmt.Errorf("telegram: flood wait retries exhausted after %d attempts: %w", attempt, err)
				}
				if sleepErr := cfg.Sleep(ctx, wait+cfg.Cushion); sleepErr != nil {
					return errors.Join(sleepErr, err)
				}
			}
		}
	})
}
