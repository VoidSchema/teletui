# teletui

A Telegram client I can run in the terminal. It's written in Go, with [gotd/td](https://github.com/gotd/td) for MTProto, [Bubble Tea v2](https://github.com/charmbracelet/bubbletea) for the interface, and [bbolt](https://go.etcd.io/bbolt) for local storage. The build produces one static binary: no CGO, no TDLib, and nothing to install at runtime.

## What it does

- Takes API credentials from `APP_ID` and `APP_HASH`, from a saved config, or asks for them in a setup screen on first run.
- Signs in with your phone number, the code Telegram sends, and your two-factor password if you have one. The session is saved, so later launches go straight to the chats.
- Shows dialogs in a sidebar with unread badges, the latest message, and timestamps. Filters switch between all chats, unread only, and channels only.
- Shows each message in its own bubble: other people's messages sit on the left with their name, yours sit on the right marked `You`, and both carry the time, edited marker, wrapped text, and date separators. Arrows and PgUp/PgDn scroll the chat, and going past the oldest loaded message fetches the next older page from Telegram. Media messages show as a placeholder because the message view is built for text.
- Shows what the other side is doing while you wait: `Alice is typing…`, recording a voice message, sending a photo, and grouped forms when several people in a group are active. The line clears when the message arrives or after a few seconds without an update. Your own typing status is sent while you type and cancelled when you send, clear the box, or leave the input.
- Multiline composer: Enter sends, Shift+Enter starts a new line. A sent message appears right away marked `sending…` and is replaced by the server copy once Telegram confirms it.
- Live updates arrive while the app is open: new messages, edits, dialog order, previews, and unread counts.
- Ctrl+L logs out after confirmation, clears the cached peers and update state, and exits.
- Logs go to a file from startup, so they never draw over the TUI.

## Getting an API ID and hash

teletui talks to Telegram's API directly, so it needs your own API credentials. Create an application at <https://my.telegram.org/apps>. The form accepts reasonable values:

| Field | What to put |
| --- | --- |
| App title | At least 5 characters, without "Telegram" in it. `teletui` works. |
| Short name | 5 to 32 letters and digits, such as `teletui`. |
| URL | Leave empty, or use a link to the project page. |
| Platform | `Desktop` fits a terminal client. |
| Description | One line about the app, for example `Personal text-mode Telegram client written in Go`. |

After you click Create application, the app page shows `App api_id` and `App api_hash`. Those two values are what `APP_ID` and `APP_HASH` expect.

## Build and run

Fish:

```fish
# Credentials from the environment
set -gx APP_ID 123456
set -gx APP_HASH "your_api_hash"

make build
./teletui
```

Use `set -Ux` instead of `set -gx` to keep the variables across Fish sessions. If you leave them unset, the setup screen asks for the API ID and hash and saves them to the config file.

`make run` builds and starts the binary. `make build` runs:

```sh
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o teletui ./cmd/teletui
```

`ldd ./teletui` prints `not a dynamic executable`, which confirms the binary has no dynamic dependencies.

You need a Go toolchain that satisfies `go.mod` and, optionally, `make`. A C compiler is not required.

### Credential order

1. `APP_ID` and `APP_HASH` from the environment.
2. `config.json` saved by the setup screen.
3. The setup screen, when neither of the above exists.

The environment variables have to be set together. Setting only one of them is an error, and `APP_ID` must be a positive integer.

## Signing in

1. Run `./teletui`.
2. On a fresh setup, enter the API ID and API hash. Tab moves between fields; Enter on the hash field continues.
3. Enter your phone number in international format, like `+15551234567`.
4. Enter the login code from Telegram, then your two-factor password if you use one (the input is hidden).
5. The workspace opens, loads your dialogs, and selects the first chat.

Sign-up is not part of teletui. To use a new account, create it in an official Telegram client first and then sign in here. If a sign-in prompt fails, press Esc on the error card to quit.

Later launches reuse the session in `session.json`, so these steps only happen once.

## Keys

### Anywhere

| Key | Action |
| --- | --- |
| `Ctrl+C` | Quit immediately. |
| `Tab` | Cycle focus: sidebar to messages to composer to sidebar. |
| `Esc` | Clear an error notice, or move focus back one step (composer to messages to sidebar). On an auth error, quit. |

### Sidebar

| Key | Action |
| --- | --- |
| `↑` / `k`, `↓` / `j` | Move selection. The selected chat opens and loads history. |
| `PgUp` / `PgDn` | Move selection five rows. |
| `Enter` | Open the selected chat and move focus to the composer. |
| `f` | Cycle filter: All, Unread, Channels. |
| `1` / `2` / `3` | Jump to All / Unread / Channels. |
| `r` | Reload the dialog list. |

### Message pane

| Key | Action |
| --- | --- |
| `↑` / `k`, `↓` / `j` | Scroll one line. |
| `PgUp` | Scroll one page up. At the top, fetch the older history page if there is one. |
| `PgDn` | Scroll one page down. |
| `g` / `Home`, `G` / `End` | Jump to the top or bottom. |
| `Enter` | Move focus to the composer. |

### Composer

| Key | Action |
| --- | --- |
| `Enter` | Send the text and clear the input. |
| `Shift+Enter` | Insert a newline. |
| `Esc` | Move focus back to the message pane. |

Shift+Enter needs a terminal that reports a modified Enter. Terminals with the Kitty keyboard protocol or CSI-u work; Bubble Tea v2 turns those modes on when the terminal supports them.

### Logout

| Key | Action |
| --- | --- |
| `Ctrl+L` | Ask to confirm logout. |
| `y` / `Enter` | Confirm: log out, clear cached peers and update state, quit. |
| `n` / `Esc` | Cancel. |

The status bar keeps the connection state, current chat, and unread total on one line, with a hint for the focused pane beside them. Errors and notices replace the hint until you clear them.

## Files

Paths respect `XDG_CONFIG_HOME` and `XDG_DATA_HOME`, and fall back to `~/.config` and `~/.local/share`:

| Path | What's in it |
| --- | --- |
| `~/.config/teletui/config.json` | API ID and API hash saved by the setup screen, mode `0600`. |
| `~/.local/share/teletui/session.json` | The Telegram session. Delete it to force a fresh sign-in. |
| `~/.local/share/teletui/peers.db` | bbolt database with peer access hashes and update state. |
| `~/.local/share/teletui/teletui.log` | Application log. |

Directories are created with mode `0700`. Treat `config.json`, `session.json`, and `peers.db` as secrets and don't share them.

## How it's put together

The code is split so the Telegram side never touches the Bubble Tea model directly:

```text
cmd/teletui/main.go            entry point, signal context, app.Run
internal/app/
  app.go                       wiring: config, logging, store, bridge, Bubble Tea program
  config.go                    paths, credential precedence, config load and save
  sink.go                      programSink, forwards bridge callbacks with program.Send
internal/telegram/
  types.go                     domain types and the Sink interface
  bridge.go                    Bridge actor: dialogs, history, send, read receipts, updates, lifecycle
  convert.go                   gotd types to domain types, access-hash collection, send results
  handlers.go                  registers new-message and edit handlers
  auth.go                      auth.UserAuthenticator that forwards prompts to the UI
  middleware.go                FLOOD_WAIT retry invoker
  store.go                     bbolt actor with coalesced writes
  state_storage.go             Store adapter for gotd's updates state and access-hash interfaces
internal/ui/
  model.go                     Bubble Tea model and state machine
  view.go                      rendering for setup, sign-in, chats, status bar
  styles.go                    Lip Gloss palette
  types.go                     Bubble Tea messages and Controller interface
```

I kept mutable state in actors, one goroutine each, and left mutexes out of the application code.

The Bridge actor (`internal/telegram/bridge.go`) owns the peer map, pending and in-flight history requests, and batched read receipts. Its public methods (`LoadDialogs`, `LoadHistory`, `SendMessage`, `MarkRead`, `Logout`, `Close`) send a request over a channel and wait for the reply. Network calls run in short-lived goroutines and post their result back to the actor, so the actor itself never blocks on Telegram.

The Store actor (`internal/telegram/store.go`) owns the bbolt handle and the in-memory caches. Writes mark entries dirty and a 250 ms ticker commits them in one transaction. Closing flushes whatever is still dirty. Update handlers call `TryPutPeers`, which drops the write instead of blocking when the queue is full.

The UI talks to the bridge through the `ui.Controller` interface. Side effects run in `tea.Cmd` functions and come back as Bubble Tea messages; `programSink` forwards bridge callbacks into the program with `p.Send`.

On the Telegram side, `updates.New` gets the Bridge dispatcher, the Store as its `StateStorage` and access hasher, and `BeforeRunBuffer`. New and edited messages are converted to domain messages and pushed to the UI. Telegram updates don't carry access hashes, so the Store keeps every user and channel hash seen in dialogs, histories, updates, and access-hash callbacks. It also persists the `getDifference` state (`pts`, `qts`, `date`, `seq`, and channel `pts`), which lets gotd catch up on missed updates after a restart. When a send or history request needs a peer that isn't in memory yet, the actor reads it from the Store.

A few reliability details:

- History requests with the same `(peer, offsetID, limit)` within a 300 ms window, or while the same request is already in flight, share one RPC. The default limit is 30 and the maximum is 100.
- `MarkRead` collects the highest message ID per peer in a 300 ms window, then sends one `messages.readHistory` for users and groups or `channels.readHistory` for channels.
- The FLOOD_WAIT middleware retries `FLOOD_WAIT_n` after `n` seconds plus a 1 second cushion, 5 retries by default.
- Reconnects use exponential backoff from 1 second up to 30 seconds. When the connection returns while you're in the chat view, the dialog list refreshes.
- RPCs are bounded by a 60 second context. Closing the bridge unblocks pending callers with `ErrBridgeClosed`.

## Tests

`make test` runs `go test ./...`. Before a change, also run `go vet ./...` and `go test -race ./...`.

The suite drives the bridge through a fake Telegram API: dialog sorting and previews, history paging and limits, shared in-flight requests, read-receipt batching, send parsing, update delivery, typing updates and setTyping calls, logout, and close behavior. It also covers Store persistence and updates state, the FLOOD_WAIT middleware, the auth flow against a scripted sink, the UI model (setup, sign-in prompts, filters, focus, sending and reconciliation, typing indicators and expiry, scrolling, errors, logout), and config precedence and file permissions.

## If something goes wrong

- `APP_ID and APP_HASH must be set together`: set both variables or unset both.
- Stuck on connecting: check network access to Telegram and look at `teletui.log`. FLOOD_WAIT errors are retried automatically.
- Login code rejected or expired: quit and start again to request a new code. If the session looks corrupted, delete `session.json`.
- New account: teletui only signs in to existing accounts, so register in an official Telegram app first.
- Updates stop after a restart: make sure `peers.db` is writable and wasn't deleted between runs.

## License

MIT. See [LICENSE](LICENSE).
