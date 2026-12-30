// bridge.go implements the actor-owned Telegram bridge that batches history reads, read receipts, and outbound sends.
package telegram

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/cenkalti/backoff/v4"
	"github.com/gotd/td/session"
	tdtelegram "github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/telegram/updates"
	"github.com/gotd/td/tg"
	"golang.org/x/sync/errgroup"
)

const (
	defaultBatchWindow  = 300 * time.Millisecond
	defaultHistoryLimit = 30
	maxHistoryLimit     = 100
	defaultDialogsLimit = 100
	rpcTimeout          = 60 * time.Second
)

// ErrBridgeClosed is returned when the Bridge actor has stopped.
var ErrBridgeClosed = errors.New("telegram: bridge is closed")

// ErrEmptyMessage is returned when SendMessage is called with blank text.
var ErrEmptyMessage = errors.New("telegram: message text is empty")

// API is the subset of Telegram RPC methods the Bridge calls.
type API interface {
	MessagesGetDialogs(ctx context.Context, request *tg.MessagesGetDialogsRequest) (tg.MessagesDialogsClass, error)
	MessagesGetHistory(ctx context.Context, request *tg.MessagesGetHistoryRequest) (tg.MessagesMessagesClass, error)
	MessagesSendMessage(ctx context.Context, request *tg.MessagesSendMessageRequest) (tg.UpdatesClass, error)
	MessagesSetTyping(ctx context.Context, request *tg.MessagesSetTypingRequest) (bool, error)
	MessagesReadHistory(ctx context.Context, request *tg.MessagesReadHistoryRequest) (*tg.MessagesAffectedMessages, error)
	ChannelsReadHistory(ctx context.Context, request *tg.ChannelsReadHistoryRequest) (bool, error)
	AuthLogOut(ctx context.Context) (*tg.AuthLoggedOut, error)
}

var _ API = (*tg.Client)(nil)

// ClientConfig configures the live gotd client owned by the Bridge.
type ClientConfig struct {
	APIID               int
	APIHash             string
	SessionPath         string
	ReconnectionBackoff func() backoff.BackOff
}

// BridgeConfig configures a Bridge. Supply API for tests, or Client for a live gotd client.
type BridgeConfig struct {
	API         API
	Client      *ClientConfig
	Sink        Sink
	Store       *Store
	BatchWindow time.Duration
	Rand        io.Reader
	Log         *slog.Logger
}

// Bridge owns the Telegram client and serializes peer state, batching, and outbound RPCs through one actor goroutine.
type Bridge struct {
	api    API
	sink   Sink
	store  *Store
	window time.Duration
	rand   io.Reader
	log    *slog.Logger

	baseCtx context.Context
	cancel  context.CancelFunc

	client  *tdtelegram.Client
	manager *updates.Manager

	reqs   chan any
	comps  chan any
	events chan any
	ticks  chan tickKind
	done   chan struct{}
}

type tickKind uint8

const (
	tickHistory tickKind = iota + 1
	tickReads
)

type reqClose struct{ reply chan error }

type dialogsReply struct {
	dialogs []Dialog
	err     error
}

type reqLoadDialogs struct {
	ctx   context.Context
	reply chan dialogsReply
}

type historyKey struct {
	Peer     PeerKey
	OffsetID int
	Limit    int
}

type historyReply struct {
	result HistoryResult
	err    error
}

type reqLoadHistory struct {
	ctx   context.Context
	req   HistoryRequest
	reply chan historyReply
}

type sendReply struct {
	msg Message
	err error
}

type reqSendMessage struct {
	ctx   context.Context
	peer  PeerKey
	text  string
	reply chan sendReply
}

type reqMarkRead struct {
	ctx   context.Context
	peer  PeerKey
	maxID int
	reply chan error
}

type reqSetTyping struct {
	ctx    context.Context
	peer   PeerKey
	action string
	reply  chan error
}

type compSetTyping struct {
	ctx   context.Context
	peer  PeerKey
	reply chan error
	err   error
}

type reqLogout struct {
	ctx   context.Context
	reply chan error
}

type compDialogs struct {
	res   tg.MessagesDialogsClass
	err   error
	reply chan dialogsReply
}

type compHistory struct {
	key historyKey
	res tg.MessagesMessagesClass
	err error
}

type compSend struct {
	ctx      context.Context
	peer     PeerKey
	text     string
	randomID int64
	res      tg.UpdatesClass
	err      error
	reply    chan sendReply
}

type compRead struct {
	peer  PeerKey
	maxID int
	err   error
}

type compLogout struct {
	ctx   context.Context
	err   error
	reply chan error
}

// NewBridge creates the Bridge, starts its actor goroutine, and builds the live client when no test API is supplied.
func NewBridge(cfg BridgeConfig) (*Bridge, error) {
	if cfg.Store == nil {
		return nil, errors.New("telegram: bridge requires a store")
	}
	if cfg.Sink == nil {
		cfg.Sink = NopSink{}
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.BatchWindow <= 0 {
		cfg.BatchWindow = defaultBatchWindow
	}
	if cfg.Rand == nil {
		cfg.Rand = rand.Reader
	}
	baseCtx, cancel := context.WithCancel(context.Background())
	b := &Bridge{
		sink:    cfg.Sink,
		store:   cfg.Store,
		window:  cfg.BatchWindow,
		rand:    cfg.Rand,
		log:     cfg.Log,
		baseCtx: baseCtx,
		cancel:  cancel,
		reqs:    make(chan any, 64),
		comps:   make(chan any, 64),
		events:  make(chan any, 256),
		ticks:   make(chan tickKind, 16),
		done:    make(chan struct{}),
	}
	switch {
	case cfg.API != nil:
		b.api = cfg.API
	case cfg.Client != nil:
		if err := b.initClient(cfg.Client); err != nil {
			cancel()
			return nil, err
		}
	default:
		cancel()
		return nil, errors.New("telegram: bridge config needs either API or Client")
	}
	go b.serve()
	return b, nil
}

func defaultReconnectionBackoff() backoff.BackOff {
	b := backoff.NewExponentialBackOff()
	b.InitialInterval = time.Second
	b.Multiplier = 2
	b.MaxInterval = 30 * time.Second
	b.MaxElapsedTime = 0
	b.Reset()
	return b
}

func (b *Bridge) initClient(cc *ClientConfig) error {
	if cc == nil {
		return errors.New("telegram: missing client config")
	}
	if cc.APIID == 0 || cc.APIHash == "" {
		return errors.New("telegram: missing API ID or API hash")
	}
	if cc.SessionPath == "" {
		return errors.New("telegram: missing session path")
	}
	dispatcher := tg.NewUpdateDispatcher()
	b.registerDispatcher(dispatcher)
	b.manager = updates.New(updates.Config{
		Handler:          dispatcher,
		Storage:          b.store,
		AccessHasher:     b.store,
		UserAccessHasher: b.store,
		BeforeRun:        updates.BeforeRunBuffer,
	})
	reconnect := cc.ReconnectionBackoff
	if reconnect == nil {
		reconnect = defaultReconnectionBackoff
	}
	b.client = tdtelegram.NewClient(cc.APIID, cc.APIHash, tdtelegram.Options{
		SessionStorage:      &session.FileStorage{Path: cc.SessionPath},
		UpdateHandler:       b.manager,
		OnConnectionState:   b.OnConnectionState,
		Middlewares:         []tdtelegram.Middleware{FloodWaitMiddleware(FloodWaitConfig{})},
		ReconnectionBackoff: reconnect,
	})
	b.api = b.client.API()
	return nil
}

// OnConnectionState maps gotd connection states into the domain state sent to the UI sink.
func (b *Bridge) OnConnectionState(state tdtelegram.ConnectionState) {
	if b == nil || b.sink == nil {
		return
	}
	var mapped ConnectionState
	switch state {
	case tdtelegram.ConnectionStateReady:
		mapped = ConnReady
	case tdtelegram.ConnectionStateConnecting:
		mapped = ConnConnecting
	default:
		mapped = ConnDisconnected
	}
	b.sink.Connection(b.baseCtx, mapped)
}

// Run executes the live client lifecycle: authenticate, resolve self, then run the updates manager until ctx ends.
func (b *Bridge) Run(ctx context.Context) error {
	if b.client == nil {
		return errors.New("telegram: bridge was created without a live client")
	}
	return b.client.Run(ctx, func(ctx context.Context) error {
		authClient := b.client.Auth()
		status, err := authClient.Status(ctx)
		if err != nil {
			b.sink.AuthResult(ctx, err)
			return fmt.Errorf("telegram: check auth status: %w", err)
		}
		if !status.Authorized {
			flow := auth.NewFlow(&flowAuthenticator{sink: b.sink}, auth.SendCodeOptions{})
			if err := flow.Run(ctx, authClient); err != nil {
				b.sink.AuthResult(ctx, err)
				return fmt.Errorf("telegram: authenticate: %w", err)
			}
		}
		self, err := b.client.Self(ctx)
		if err != nil {
			b.sink.AuthResult(ctx, err)
			return fmt.Errorf("telegram: get self: %w", err)
		}
		if err := b.postEvent(ctx, selfEvent{user: self}); err != nil {
			return err
		}
		b.sink.AuthResult(ctx, nil)
		g, gctx := errgroup.WithContext(ctx)
		g.Go(func() error {
			return b.manager.Run(gctx, b.client.API(), self.ID, updates.AuthOptions{IsBot: self.Bot})
		})
		return g.Wait()
	})
}

// Close stops the actor goroutine, cancels in-flight batch work, and waits for it to exit. It is safe to call twice.
func (b *Bridge) Close() error {
	select {
	case <-b.done:
		return nil
	default:
	}
	reply := make(chan error, 1)
	select {
	case b.reqs <- reqClose{reply: reply}:
	case <-b.done:
		return nil
	}
	select {
	case err := <-reply:
		return err
	case <-b.done:
		return nil
	}
}

// LoadDialogs fetches the dialog list, refreshes the peer cache, and returns sorted domain dialogs.
func (b *Bridge) LoadDialogs(ctx context.Context) ([]Dialog, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	reply := make(chan dialogsReply, 1)
	if err := b.sendReq(ctx, reqLoadDialogs{ctx: ctx, reply: reply}); err != nil {
		return nil, err
	}
	select {
	case r := <-reply:
		return r.dialogs, r.err
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-b.done:
		return nil, ErrBridgeClosed
	}
}

// LoadHistory queues a history page request; identical requests within the batch window share one RPC call.
func (b *Bridge) LoadHistory(ctx context.Context, req HistoryRequest) (HistoryResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if req.Limit <= 0 {
		req.Limit = defaultHistoryLimit
	}
	if req.Limit > maxHistoryLimit {
		req.Limit = maxHistoryLimit
	}
	reply := make(chan historyReply, 1)
	if err := b.sendReq(ctx, reqLoadHistory{ctx: ctx, req: req, reply: reply}); err != nil {
		return HistoryResult{}, err
	}
	select {
	case r := <-reply:
		return r.result, r.err
	case <-ctx.Done():
		return HistoryResult{}, ctx.Err()
	case <-b.done:
		return HistoryResult{}, ErrBridgeClosed
	}
}

// SendMessage sends a text message to peer and returns the reconciled domain message.
func (b *Bridge) SendMessage(ctx context.Context, peer PeerKey, text string) (Message, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(text) == "" {
		return Message{}, ErrEmptyMessage
	}
	reply := make(chan sendReply, 1)
	if err := b.sendReq(ctx, reqSendMessage{ctx: ctx, peer: peer, text: text, reply: reply}); err != nil {
		return Message{}, err
	}
	select {
	case r := <-reply:
		return r.msg, r.err
	case <-ctx.Done():
		return Message{}, ctx.Err()
	case <-b.done:
		return Message{}, ErrBridgeClosed
	}
}

// MarkRead records that messages up to maxID in peer were read; receipts are coalesced and sent in batches.
func (b *Bridge) MarkRead(ctx context.Context, peer PeerKey, maxID int) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if maxID <= 0 {
		return nil
	}
	reply := make(chan error, 1)
	if err := b.sendReq(ctx, reqMarkRead{ctx: ctx, peer: peer, maxID: maxID, reply: reply}); err != nil {
		return err
	}
	select {
	case err := <-reply:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-b.done:
		return ErrBridgeClosed
	}
}

// SendTyping publishes a chat activity action ("typing", "cancel", "record_audio", and similar) to peer.
func (b *Bridge) SendTyping(ctx context.Context, peer PeerKey, action string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	reply := make(chan error, 1)
	if err := b.sendReq(ctx, reqSetTyping{ctx: ctx, peer: peer, action: action, reply: reply}); err != nil {
		return err
	}
	select {
	case err := <-reply:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-b.done:
		return ErrBridgeClosed
	}
}

// Logout logs out the session, wipes cached peers and update state, and resets the updates manager.
func (b *Bridge) Logout(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	reply := make(chan error, 1)
	if err := b.sendReq(ctx, reqLogout{ctx: ctx, reply: reply}); err != nil {
		return err
	}
	select {
	case err := <-reply:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-b.done:
		return ErrBridgeClosed
	}
}

func (b *Bridge) sendReq(ctx context.Context, req any) error {
	select {
	case b.reqs <- req:
		return nil
	case <-b.done:
		return ErrBridgeClosed
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (b *Bridge) postEvent(ctx context.Context, ev any) error {
	select {
	case b.events <- ev:
		return nil
	case <-b.done:
		return ErrBridgeClosed
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (b *Bridge) postComp(c any) {
	select {
	case b.comps <- c:
	case <-b.done:
	}
}

func (b *Bridge) postTick(t tickKind) {
	select {
	case b.ticks <- t:
	default:
	}
}

func (b *Bridge) serve() {
	a := newActor(b)
	for {
		select {
		case raw := <-b.reqs:
			switch r := raw.(type) {
			case reqClose:
				a.close(r)
				return
			case reqLoadDialogs:
				ctx, cancel := context.WithTimeout(r.ctx, rpcTimeout)
				go func() {
					defer cancel()
					res, err := b.api.MessagesGetDialogs(ctx, &tg.MessagesGetDialogsRequest{
						Limit:      defaultDialogsLimit,
						OffsetPeer: &tg.InputPeerEmpty{},
					})
					b.postComp(compDialogs{res: res, err: err, reply: r.reply})
				}()
			case reqLoadHistory:
				a.enqueueHistory(r)
			case reqSendMessage:
				a.startSend(r)
			case reqMarkRead:
				a.enqueueRead(r)
			case reqSetTyping:
				a.startTyping(r)
			case reqLogout:
				go func() {
					var err error
					if b.client != nil {
						_, err = b.client.LogOut(r.ctx)
					} else {
						_, err = b.api.AuthLogOut(r.ctx)
					}
					b.postComp(compLogout{ctx: r.ctx, err: err, reply: r.reply})
				}()
			}
		case raw := <-b.comps:
			switch c := raw.(type) {
			case compDialogs:
				a.finishDialogs(c)
			case compHistory:
				a.finishHistory(c)
			case compSend:
				a.finishSend(c)
			case compRead:
				a.finishRead(c)
			case compSetTyping:
				a.finishTyping(c)
			case compLogout:
				a.finishLogout(c)
			}
		case raw := <-b.events:
			switch ev := raw.(type) {
			case selfEvent:
				a.handleSelf(ev)
			case messageEvent:
				a.handleMessage(ev)
			case typingEvent:
				a.handleTyping(ev)
			}
		case t := <-b.ticks:
			a.handleTick(t)
		}
	}
}

// actor owns all mutable bridge state and only runs inside Bridge.serve.
type actor struct {
	b      *Bridge
	peers  map[PeerKey]Peer
	selfID int64
	self   string

	pendingHistory  map[historyKey]*historyCall
	inflightHistory map[historyKey]*historyCall
	historyTimer    *time.Timer

	pendingReads map[PeerKey]int
	readTimer    *time.Timer
}

type historyCall struct {
	key     historyKey
	waiters []chan historyReply
}

func newActor(b *Bridge) *actor {
	return &actor{
		b:               b,
		peers:           make(map[PeerKey]Peer),
		pendingHistory:  make(map[historyKey]*historyCall),
		inflightHistory: make(map[historyKey]*historyCall),
		pendingReads:    make(map[PeerKey]int),
	}
}

func (a *actor) close(r reqClose) {
	if a.historyTimer != nil {
		a.historyTimer.Stop()
		a.historyTimer = nil
	}
	if a.readTimer != nil {
		a.readTimer.Stop()
		a.readTimer = nil
	}
	for _, call := range a.pendingHistory {
		a.deliverHistory(call, HistoryResult{}, ErrBridgeClosed)
	}
	for _, call := range a.inflightHistory {
		a.deliverHistory(call, HistoryResult{}, ErrBridgeClosed)
	}
	a.pendingHistory = make(map[historyKey]*historyCall)
	a.inflightHistory = make(map[historyKey]*historyCall)
	a.pendingReads = make(map[PeerKey]int)
	a.b.cancel()
	close(a.b.done)
	r.reply <- nil
}

func (a *actor) deliverHistory(call *historyCall, res HistoryResult, err error) {
	for _, w := range call.waiters {
		select {
		case w <- historyReply{result: res, err: err}:
		default:
		}
	}
	call.waiters = nil
}

func (a *actor) persistPeers(peers map[PeerKey]Peer) {
	if a.b.store == nil || len(peers) == 0 {
		return
	}
	list := make([]Peer, 0, len(peers))
	for _, p := range peers {
		list = append(list, p)
	}
	a.b.store.TryPutPeers(list)
}

func (a *actor) mergeCollected(collected map[PeerKey]Peer) {
	for key, p := range collected {
		mergePeer(a.peers, p)
		_ = key
	}
	a.persistPeers(collected)
}

func (a *actor) resolvePeer(ctx context.Context, key PeerKey) (Peer, bool) {
	if p, ok := a.peers[key]; ok {
		if key.Type == PeerChat || p.AccessHash != 0 {
			return p, true
		}
	}
	if a.b.store != nil {
		if p, ok, err := a.b.store.GetPeer(ctx, key); err == nil && ok {
			mergePeer(a.peers, p)
			p = a.peers[key]
			if key.Type == PeerChat || p.AccessHash != 0 {
				return p, true
			}
		}
	}
	return Peer{}, false
}

func (a *actor) enqueueHistory(r reqLoadHistory) {
	key := historyKey{Peer: r.req.Peer, OffsetID: r.req.OffsetID, Limit: r.req.Limit}
	if call, ok := a.inflightHistory[key]; ok {
		call.waiters = append(call.waiters, r.reply)
		return
	}
	call, ok := a.pendingHistory[key]
	if !ok {
		call = &historyCall{key: key}
		a.pendingHistory[key] = call
	}
	call.waiters = append(call.waiters, r.reply)
	if a.historyTimer == nil {
		a.historyTimer = time.AfterFunc(a.b.window, func() { a.b.postTick(tickHistory) })
	}
}

func (a *actor) enqueueRead(r reqMarkRead) {
	if r.maxID > a.pendingReads[r.peer] {
		a.pendingReads[r.peer] = r.maxID
	}
	if a.readTimer == nil {
		a.readTimer = time.AfterFunc(a.b.window, func() { a.b.postTick(tickReads) })
	}
	r.reply <- nil
}

func (a *actor) startSend(r reqSendMessage) {
	if strings.TrimSpace(r.text) == "" {
		r.reply <- sendReply{err: ErrEmptyMessage}
		return
	}
	if _, ok := a.resolvePeer(r.ctx, r.peer); !ok {
		r.reply <- sendReply{err: fmt.Errorf("%w: %s", ErrUnknownPeer, r.peer)}
		return
	}
	input, err := inputPeerFor(r.peer, a.peers)
	if err != nil {
		r.reply <- sendReply{err: err}
		return
	}
	randomID := generateRandomID(a.b.rand)
	ctx, cancel := context.WithTimeout(r.ctx, rpcTimeout)
	go func() {
		defer cancel()
		res, err := a.b.api.MessagesSendMessage(ctx, &tg.MessagesSendMessageRequest{
			Peer:     input,
			Message:  r.text,
			RandomID: randomID,
		})
		a.b.postComp(compSend{
			ctx:      ctx,
			peer:     r.peer,
			text:     r.text,
			randomID: randomID,
			res:      res,
			err:      err,
			reply:    r.reply,
		})
	}()
}

func generateRandomID(r io.Reader) int64 {
	var buf [8]byte
	if _, err := io.ReadFull(r, buf[:]); err != nil {
		id := time.Now().UnixNano()
		if id == 0 {
			id = 1
		}
		return id
	}
	id := int64(binary.LittleEndian.Uint64(buf[:]))
	if id == 0 {
		id = 1
	}
	return id
}

func (a *actor) handleTick(t tickKind) {
	switch t {
	case tickHistory:
		a.historyTimer = nil
		if len(a.pendingHistory) == 0 {
			return
		}
		calls := make([]*historyCall, 0, len(a.pendingHistory))
		for key, call := range a.pendingHistory {
			delete(a.pendingHistory, key)
			if existing, ok := a.inflightHistory[key]; ok {
				existing.waiters = append(existing.waiters, call.waiters...)
				continue
			}
			a.inflightHistory[key] = call
			calls = append(calls, call)
		}
		for _, call := range calls {
			a.startHistory(call)
		}
	case tickReads:
		a.readTimer = nil
		if len(a.pendingReads) == 0 {
			return
		}
		pending := a.pendingReads
		a.pendingReads = make(map[PeerKey]int)
		for peer, maxID := range pending {
			a.startRead(peer, maxID)
		}
	}
}

func (a *actor) startHistory(call *historyCall) {
	ctx, cancel := context.WithTimeout(a.b.baseCtx, rpcTimeout)
	if _, ok := a.resolvePeer(ctx, call.key.Peer); !ok {
		cancel()
		delete(a.inflightHistory, call.key)
		a.deliverHistory(call, HistoryResult{}, fmt.Errorf("%w: %s", ErrUnknownPeer, call.key.Peer))
		return
	}
	input, err := inputPeerFor(call.key.Peer, a.peers)
	if err != nil {
		cancel()
		delete(a.inflightHistory, call.key)
		a.deliverHistory(call, HistoryResult{}, err)
		return
	}
	key := call.key
	go func() {
		defer cancel()
		res, err := a.b.api.MessagesGetHistory(ctx, &tg.MessagesGetHistoryRequest{
			Peer:     input,
			OffsetID: key.OffsetID,
			Limit:    key.Limit,
		})
		a.b.postComp(compHistory{key: key, res: res, err: err})
	}()
}

func (a *actor) startRead(peer PeerKey, maxID int) {
	ctx, cancel := context.WithTimeout(a.b.baseCtx, rpcTimeout)
	if _, ok := a.resolvePeer(ctx, peer); !ok {
		cancel()
		a.b.log.Warn("skipping read receipt for unknown peer", "peer", peer.String(), "max_id", maxID)
		return
	}
	if peer.Type == PeerChannel {
		// Channels use a separate readHistory method that takes InputChannel.
		p, ok := a.peers[peer]
		if !ok || p.AccessHash == 0 {
			cancel()
			a.b.log.Warn("skipping channel read receipt for unknown channel", "peer", peer.String(), "max_id", maxID)
			return
		}
		channel := &tg.InputChannel{ChannelID: peer.ID, AccessHash: p.AccessHash}
		go func() {
			defer cancel()
			_, err := a.b.api.ChannelsReadHistory(ctx, &tg.ChannelsReadHistoryRequest{Channel: channel, MaxID: maxID})
			a.b.postComp(compRead{peer: peer, maxID: maxID, err: err})
		}()
		return
	}
	input, err := inputPeerFor(peer, a.peers)
	if err != nil {
		cancel()
		a.b.log.Warn("skipping read receipt", "peer", peer.String(), "error", err)
		return
	}
	go func() {
		defer cancel()
		_, err := a.b.api.MessagesReadHistory(ctx, &tg.MessagesReadHistoryRequest{Peer: input, MaxID: maxID})
		a.b.postComp(compRead{peer: peer, maxID: maxID, err: err})
	}()
}

func (a *actor) finishDialogs(c compDialogs) {
	if c.err != nil {
		c.reply <- dialogsReply{err: c.err}
		return
	}
	raw := extractDialogs(c.res)
	collected := make(map[PeerKey]Peer)
	collectFromRaw(raw.users, raw.chats, collected)
	a.mergeCollected(collected)
	c.reply <- dialogsReply{dialogs: buildDialogs(raw, a.peers)}
}

func (a *actor) finishHistory(c compHistory) {
	call := a.inflightHistory[c.key]
	delete(a.inflightHistory, c.key)
	if call == nil {
		return
	}
	if c.err != nil {
		a.deliverHistory(call, HistoryResult{}, c.err)
		return
	}
	raw, err := extractHistory(c.res)
	if err != nil {
		a.deliverHistory(call, HistoryResult{}, err)
		return
	}
	collected := make(map[PeerKey]Peer)
	collectFromRaw(raw.users, raw.chats, collected)
	a.mergeCollected(collected)
	a.deliverHistory(call, buildHistory(c.key, raw, a.peers), nil)
}

func (a *actor) finishSend(c compSend) {
	if c.err != nil {
		c.reply <- sendReply{err: c.err}
		return
	}
	msg, err := a.parseSendResult(c)
	c.reply <- sendReply{msg: msg, err: err}
}

func (a *actor) parseSendResult(c compSend) (Message, error) {
	id, rawMsg, date, users, chats := inspectSendUpdates(c.res, c.randomID)
	collected := make(map[PeerKey]Peer)
	collectFromRaw(users, chats, collected)
	a.mergeCollected(collected)

	fallback := Message{
		ID:         id,
		Peer:       c.peer,
		PeerTitle:  peerTitle(a.peers, c.peer),
		SenderID:   a.selfID,
		SenderName: a.self,
		Out:        true,
		Text:       c.text,
		Date:       time.Now(),
	}
	if fallback.SenderName == "" {
		fallback.SenderName = "You"
	}
	if date != 0 {
		fallback.Date = time.Unix(int64(date), 0)
	}
	if rawMsg == nil {
		return fallback, nil
	}
	dm, ok := messageToDomain(rawMsg, a.peers)
	if !ok {
		return fallback, nil
	}
	dm.Peer = c.peer
	dm.PeerTitle = peerTitle(a.peers, c.peer)
	dm.Out = true
	if dm.Text == "" {
		dm.Text = c.text
	}
	if dm.ID == 0 {
		dm.ID = id
	}
	if dm.Date.IsZero() || dm.Date.Unix() <= 0 {
		dm.Date = fallback.Date
	}
	if dm.SenderID == 0 {
		dm.SenderID = fallback.SenderID
	}
	if dm.SenderName == "" {
		dm.SenderName = fallback.SenderName
	}
	return dm, nil
}

func (a *actor) finishRead(c compRead) {
	if c.err != nil {
		a.b.log.Warn("read receipt failed", "peer", c.peer.String(), "max_id", c.maxID, "error", c.err)
	}
}

func (a *actor) finishLogout(c compLogout) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	var clearErr error
	if a.b.store != nil {
		clearErr = a.b.store.Clear(ctx)
	}
	cancel()
	a.peers = make(map[PeerKey]Peer)
	a.selfID = 0
	a.self = ""
	if a.b.manager != nil {
		a.b.manager.Reset()
	}
	err := c.err
	if err == nil {
		err = clearErr
	} else if clearErr != nil {
		err = errors.Join(err, clearErr)
	}
	c.reply <- err
}

func (a *actor) handleSelf(ev selfEvent) {
	if ev.user == nil {
		return
	}
	collected := make(map[PeerKey]Peer)
	collectUsers([]tg.UserClass{ev.user}, collected)
	a.mergeCollected(collected)
	a.selfID = ev.user.ID
	a.self = userDisplayName(ev.user)
}

func (a *actor) handleMessage(ev messageEvent) {
	if ev.message == nil {
		return
	}
	collected := make(map[PeerKey]Peer)
	collectEntities(ev.entities, collected)
	a.mergeCollected(collected)

	// Fill missing sender/peer titles from the persistent store before conversion.
	ctx, cancel := context.WithTimeout(a.b.baseCtx, 2*time.Second)
	if key, ok := peerKeyFromPeer(ev.message.PeerID); ok {
		_, _ = a.resolvePeer(ctx, key)
	}
	if from, ok := ev.message.GetFromID(); ok && from != nil {
		if key, ok := peerKeyFromPeer(from); ok {
			_, _ = a.resolvePeer(ctx, key)
		}
	}
	cancel()

	dm, ok := messageToDomain(ev.message, a.peers)
	if !ok {
		return
	}
	if ev.edited {
		dm.Edited = true
	}
	a.b.sink.Messages(a.b.baseCtx, []Message{dm})
}
