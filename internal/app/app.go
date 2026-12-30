// app.go wires configuration, logging, persistent storage, the Telegram bridge, and the Bubble Tea program.
package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"

	tea "charm.land/bubbletea/v2"

	"github.com/deira/teletui/internal/telegram"
	"github.com/deira/teletui/internal/ui"
)

// Run starts teletui: it opens the log file and peer store, launches either the first-run
// credentials wizard or the authenticated UI, and shuts everything down when the UI exits.
func Run(ctx context.Context) error {
	paths, err := ResolvePaths()
	if err != nil {
		return err
	}
	if err := paths.EnsureDirs(); err != nil {
		return err
	}
	logFile, err := os.OpenFile(paths.LogFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open log file %s: %w", paths.LogFile, err)
	}
	defer logFile.Close()

	logger := slog.New(slog.NewTextHandler(logFile, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)
	logger.Info("teletui starting", "config_dir", paths.ConfigDir, "data_dir", paths.DataDir)

	store, err := telegram.OpenStore(paths.PeersDB)
	if err != nil {
		return fmt.Errorf("open peer store %s: %w", paths.PeersDB, err)
	}
	defer func() {
		if cerr := store.Close(); cerr != nil {
			logger.Warn("close peer store failed", "error", cerr)
		}
	}()

	creds, haveCreds, err := ResolveCredentials(paths.ConfigFile, os.Getenv)
	if err != nil {
		return err
	}

	sink := newProgramSink()
	cleanupCh := make(chan func(), 1)

	newBridge := func(appID int, apiHash string) (*telegram.Bridge, error) {
		return telegram.NewBridge(telegram.BridgeConfig{
			Sink:  sink,
			Store: store,
			Log:   logger,
			Client: &telegram.ClientConfig{
				APIID:       appID,
				APIHash:     apiHash,
				SessionPath: paths.SessionFile,
			},
		})
	}

	// startRunner returns a launch function that runs the gotd client until cancel is called,
	// and a cleanup function that stops the client and the Bridge actor.
	startRunner := func(b *telegram.Bridge) (launch func(), cleanup func()) {
		runCtx, cancel := context.WithCancel(ctx)
		launch = func() {
			go func() {
				runErr := b.Run(runCtx)
				if runErr != nil && runCtx.Err() == nil {
					logger.Error("bridge stopped", "error", runErr)
					sink.Error(runCtx, "Telegram client stopped: "+runErr.Error())
				}
			}()
		}
		cleanup = func() {
			cancel()
			if cerr := b.Close(); cerr != nil {
				logger.Warn("bridge close failed", "error", cerr)
			}
		}
		return launch, cleanup
	}

	var model *ui.Model
	var initialLaunch func()
	var initialCleanup func()
	if haveCreds {
		b, berr := newBridge(creds.AppID, creds.APIHash)
		if berr != nil {
			return fmt.Errorf("create telegram bridge: %w", berr)
		}
		initialLaunch, initialCleanup = startRunner(b)
		model = ui.NewModel(b, nil)
	} else {
		starter := func(appID int, apiHash string) (ui.Controller, func(), error) {
			b, berr := newBridge(appID, apiHash)
			if berr != nil {
				return nil, nil, berr
			}
			if serr := SaveConfig(paths.ConfigFile, Config{AppID: appID, APIHash: apiHash}); serr != nil {
				logger.Warn("could not save credentials", "error", serr)
			}
			launch, cleanup := startRunner(b)
			select {
			case cleanupCh <- cleanup:
			default:
				cleanup()
				return nil, nil, errors.New("teletui: bridge lifecycle slot is busy")
			}
			return b, launch, nil
		}
		model = ui.NewModel(nil, starter)
	}

	p := tea.NewProgram(model, tea.WithContext(ctx))
	sink.setProgram(p)
	if initialLaunch != nil {
		initialLaunch()
	}

	_, runErr := p.Run()

	if initialCleanup != nil {
		initialCleanup()
	}
	select {
	case cleanup := <-cleanupCh:
		cleanup()
	default:
	}

	logger.Info("teletui stopped", "error", runErr)
	if runErr != nil {
		return fmt.Errorf("run UI: %w", runErr)
	}
	return nil
}
