// bridge_test.go exercises the Bridge actor with a fake Telegram API covering dialogs, history batching, sends, receipts, updates, and logout.
package telegram

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/telegram/updates"
	"github.com/gotd/td/tg"
)

func withFrom(m *tg.Message, from tg.PeerClass) *tg.Message {
	m.SetFromID(from)
	return m
}

func sampleDialogs() *tg.MessagesDialogs {
	return &tg.MessagesDialogs{
		Dialogs: []tg.DialogClass{
			&tg.Dialog{Peer: &tg.PeerUser{UserID: 1}, TopMessage: 10, UnreadCount: 2},
			&tg.Dialog{Peer: &tg.PeerChannel{ChannelID: 100}, TopMessage: 20, UnreadCount: 1},
			&tg.Dialog{Peer: &tg.PeerUser{UserID: 2}, TopMessage: 30, Pinned: true},
		},
		Messages: []tg.MessageClass{
			withFrom(&tg.Message{ID: 10, PeerID: &tg.PeerUser{UserID: 1}, Date: 1700000000, Message: "hi there"}, &tg.PeerUser{UserID: 1}),
			&tg.Message{ID: 20, PeerID: &tg.PeerChannel{ChannelID: 100}, Date: 1700000500, Message: "news", Post: true},
			withFrom(&tg.Message{ID: 30, PeerID: &tg.PeerUser{UserID: 2}, Date: 1700000100, Message: "pinned msg"}, &tg.PeerUser{UserID: 2}),
		},
		Users: []tg.UserClass{
			&tg.User{ID: 1, AccessHash: 111, FirstName: "Alice", Username: "alice"},
			&tg.User{ID: 2, AccessHash: 222, FirstName: "Bob"},
		},
		Chats: []tg.ChatClass{
			&tg.Channel{ID: 100, AccessHash: 333, Title: "News"},
		},
	}
}

func TestBridgeLoadDialogsCachesPeers(t *testing.T) {
	ctx := ctxT(t)
	store := newTestStore(t)
	api := &testAPI{dialogsFn: func(context.Context, *tg.MessagesGetDialogsRequest) (tg.MessagesDialogsClass, error) {
		return sampleDialogs(), nil
	}}
	b, err := NewBridge(BridgeConfig{API: api, Store: store, BatchWindow: 10 * time.Millisecond})
	if err != nil {
		t.Fatalf("NewBridge: %v", err)
	}
	defer b.Close()

	dialogs, err := b.LoadDialogs(ctx)
	if err != nil {
		t.Fatalf("LoadDialogs: %v", err)
	}
	if len(dialogs) != 3 {
		t.Fatalf("got %d dialogs, want 3", len(dialogs))
	}

	// Pinned dialog sorts first regardless of date.
	if dialogs[0].Peer.Key != (PeerKey{Type: PeerUser, ID: 2}) || !dialogs[0].Pinned {
		t.Errorf("dialogs[0] = %+v, want pinned Bob", dialogs[0])
	}
	if dialogs[0].Peer.Title != "Bob" || dialogs[0].LastMessage != "pinned msg" || dialogs[0].LastFrom != "Bob" {
		t.Errorf("pinned dialog content = %+v", dialogs[0])
	}
	if dialogs[1].Peer.Key != (PeerKey{Type: PeerChannel, ID: 100}) || dialogs[1].Peer.Title != "News" || dialogs[1].Unread != 1 {
		t.Errorf("dialogs[1] = %+v, want News channel with unread 1", dialogs[1])
	}
	if dialogs[1].LastMessage != "news" || dialogs[1].LastFrom != "News" {
		t.Errorf("channel preview = %q from %q", dialogs[1].LastMessage, dialogs[1].LastFrom)
	}
	if dialogs[2].Peer.Key != (PeerKey{Type: PeerUser, ID: 1}) || dialogs[2].Peer.Title != "Alice" || dialogs[2].Unread != 2 {
		t.Errorf("dialogs[2] = %+v, want Alice with unread 2", dialogs[2])
	}
	if dialogs[2].Peer.Username != "alice" || dialogs[2].LastFrom != "Alice" || dialogs[2].LastMessage != "hi there" {
		t.Errorf("alice dialog content = %+v", dialogs[2])
	}

	wantPeers := []Peer{
		{Key: PeerKey{Type: PeerUser, ID: 1}, AccessHash: 111, Title: "Alice", Username: "alice"},
		{Key: PeerKey{Type: PeerUser, ID: 2}, AccessHash: 222, Title: "Bob"},
		{Key: PeerKey{Type: PeerChannel, ID: 100}, AccessHash: 333, Title: "News"},
	}
	for _, want := range wantPeers {
		got, ok, gerr := store.GetPeer(ctx, want.Key)
		if gerr != nil || !ok {
			t.Fatalf("store.GetPeer(%v) ok=%v err=%v", want.Key, ok, gerr)
		}
		if got.AccessHash != want.AccessHash || got.Title != want.Title {
			t.Errorf("stored peer %v = %+v, want %+v", want.Key, got, want)
		}
	}
}

func TestBridgeRPCRequestsEncode(t *testing.T) {
	ctx := ctxT(t)
	store := newTestStore(t)
	user := seedUserPeer(t, store, 1, 111, "Alice")
	channel := PeerKey{Type: PeerChannel, ID: 100}
	if err := store.PutPeer(ctx, Peer{Key: channel, AccessHash: 222, Title: "News"}); err != nil {
		t.Fatalf("PutPeer channel: %v", err)
	}

	var dialogsReq *tg.MessagesGetDialogsRequest
	api := &testAPI{}
	api.dialogsFn = func(_ context.Context, req *tg.MessagesGetDialogsRequest) (tg.MessagesDialogsClass, error) {
		dialogsReq = copyReq(req)
		return &tg.MessagesDialogs{}, nil
	}
	b, err := NewBridge(BridgeConfig{API: api, Store: store, BatchWindow: 20 * time.Millisecond})
	if err != nil {
		t.Fatalf("NewBridge: %v", err)
	}
	defer b.Close()

	if _, err := b.LoadDialogs(ctx); err != nil {
		t.Fatalf("LoadDialogs: %v", err)
	}
	if _, err := b.LoadHistory(ctx, HistoryRequest{Peer: user, Limit: 30}); err != nil {
		t.Fatalf("LoadHistory: %v", err)
	}
	if _, err := b.SendMessage(ctx, user, "hello"); err != nil {
		t.Fatalf("SendMessage user: %v", err)
	}
	if _, err := b.SendMessage(ctx, channel, "channel post"); err != nil {
		t.Fatalf("SendMessage channel: %v", err)
	}
	if err := b.MarkRead(ctx, user, 10); err != nil {
		t.Fatalf("MarkRead user: %v", err)
	}
	if err := b.MarkRead(ctx, channel, 20); err != nil {
		t.Fatalf("MarkRead channel: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for {
		api.mu.Lock()
		userReads, channelReads := len(api.readCalls), len(api.channelReadCall)
		api.mu.Unlock()
		if userReads >= 1 && channelReads >= 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for read receipts: user=%d channel=%d", userReads, channelReads)
		}
		time.Sleep(5 * time.Millisecond)
	}

	api.mu.Lock()
	historyCalls := append([]*tg.MessagesGetHistoryRequest(nil), api.historyCalls...)
	sendCalls := append([]*tg.MessagesSendMessageRequest(nil), api.sendCalls...)
	readCalls := append([]*tg.MessagesReadHistoryRequest(nil), api.readCalls...)
	channelReadCalls := append([]*tg.ChannelsReadHistoryRequest(nil), api.channelReadCall...)
	api.mu.Unlock()

	if dialogsReq == nil {
		t.Fatal("dialogs request was not captured")
	}
	if dialogsReq.Limit != defaultDialogsLimit {
		t.Errorf("dialogs limit = %d, want %d", dialogsReq.Limit, defaultDialogsLimit)
	}
	// Telegram requires a non-nil offset_peer even on the first page; otherwise the TL payload fails to encode.
	if _, ok := dialogsReq.OffsetPeer.(*tg.InputPeerEmpty); !ok {
		t.Errorf("dialogs OffsetPeer = %T, want *tg.InputPeerEmpty", dialogsReq.OffsetPeer)
	}

	enc := func(name string, v bin.Encoder) {
		t.Helper()
		if err := v.Encode(new(bin.Buffer)); err != nil {
			t.Errorf("%s does not encode: %v", name, err)
		}
	}
	enc("messages.getDialogs", dialogsReq)
	for i, r := range historyCalls {
		enc(fmt.Sprintf("messages.getHistory[%d]", i), r)
	}
	for i, r := range sendCalls {
		enc(fmt.Sprintf("messages.sendMessage[%d]", i), r)
	}
	for i, r := range readCalls {
		enc(fmt.Sprintf("messages.readHistory[%d]", i), r)
	}
	for i, r := range channelReadCalls {
		enc(fmt.Sprintf("channels.readHistory[%d]", i), r)
	}
	if len(historyCalls) != 1 || len(sendCalls) != 2 || len(readCalls) != 1 || len(channelReadCalls) != 1 {
		t.Errorf("captured calls: history=%d send=%d read=%d channelRead=%d",
			len(historyCalls), len(sendCalls), len(readCalls), len(channelReadCalls))
	}
}

func TestBridgeLoadHistoryConversionAndLimits(t *testing.T) {
	ctx := ctxT(t)
	store := newTestStore(t)
	api := &testAPI{dialogsFn: func(context.Context, *tg.MessagesGetDialogsRequest) (tg.MessagesDialogsClass, error) {
		return sampleDialogs(), nil
	}}
	api.historyFn = func(_ context.Context, req *tg.MessagesGetHistoryRequest) (tg.MessagesMessagesClass, error) {
		msgs := make([]tg.MessageClass, 0, 3)
		for i := 0; i < req.Limit && i < 3; i++ {
			msgs = append(msgs, withFrom(&tg.Message{
				ID:      12 - i,
				PeerID:  &tg.PeerUser{UserID: 1},
				Date:    1700000000 + (4 - i),
				Message: fmt.Sprintf("msg-%d", 12-i),
			}, &tg.PeerUser{UserID: 1}))
		}
		return &tg.MessagesMessages{Messages: msgs}, nil
	}
	b, err := NewBridge(BridgeConfig{API: api, Store: store, BatchWindow: 20 * time.Millisecond})
	if err != nil {
		t.Fatalf("NewBridge: %v", err)
	}
	defer b.Close()
	if _, err := b.LoadDialogs(ctx); err != nil {
		t.Fatalf("LoadDialogs: %v", err)
	}

	res, err := b.LoadHistory(ctx, HistoryRequest{Peer: PeerKey{Type: PeerUser, ID: 1}, Limit: 3})
	if err != nil {
		t.Fatalf("LoadHistory: %v", err)
	}
	if len(res.Messages) != 3 {
		t.Fatalf("got %d messages, want 3", len(res.Messages))
	}
	for i, wantID := range []int{10, 11, 12} {
		if res.Messages[i].ID != wantID {
			t.Errorf("messages[%d].ID = %d, want %d (chronological)", i, res.Messages[i].ID, wantID)
		}
		if res.Messages[i].SenderName != "Alice" || res.Messages[i].PeerTitle != "Alice" {
			t.Errorf("messages[%d] attribution = %q / %q", i, res.Messages[i].SenderName, res.Messages[i].PeerTitle)
		}
	}
	if !res.HasMore {
		t.Error("HasMore = false, want true when page is full")
	}
	if res.Peer != (PeerKey{Type: PeerUser, ID: 1}) {
		t.Errorf("result Peer = %v", res.Peer)
	}

	gotReq := api.historyCalls[0]
	in, ok := gotReq.Peer.(*tg.InputPeerUser)
	if !ok || in.UserID != 1 || in.AccessHash != 111 {
		t.Errorf("history request peer = %#v, want InputPeerUser{1, 111}", gotReq.Peer)
	}
	if gotReq.Limit != 3 || gotReq.OffsetID != 0 {
		t.Errorf("history request limit/offset = %d/%d, want 3/0", gotReq.Limit, gotReq.OffsetID)
	}

	// Limit is clamped and defaulted before reaching the API.
	if _, err := b.LoadHistory(ctx, HistoryRequest{Peer: PeerKey{Type: PeerUser, ID: 1}, OffsetID: 10}); err != nil {
		t.Fatalf("LoadHistory default limit: %v", err)
	}
	if _, err := b.LoadHistory(ctx, HistoryRequest{Peer: PeerKey{Type: PeerUser, ID: 1}, OffsetID: 10, Limit: 500}); err != nil {
		t.Fatalf("LoadHistory max limit: %v", err)
	}
	if api.historyCalls[1].Limit != defaultHistoryLimit || api.historyCalls[1].OffsetID != 10 {
		t.Errorf("default limit request = limit %d offset %d", api.historyCalls[1].Limit, api.historyCalls[1].OffsetID)
	}
	if api.historyCalls[2].Limit != maxHistoryLimit || api.historyCalls[2].OffsetID != 10 {
		t.Errorf("max limit request = limit %d offset %d", api.historyCalls[2].Limit, api.historyCalls[2].OffsetID)
	}
}

func seedUserPeer(t *testing.T, store *Store, id int64, hash int64, title string) PeerKey {
	t.Helper()
	p := Peer{Key: PeerKey{Type: PeerUser, ID: id}, AccessHash: hash, Title: title}
	if err := store.PutPeer(context.Background(), p); err != nil {
		t.Fatalf("PutPeer: %v", err)
	}
	return p.Key
}

func TestHistoryInflightAndPendingCoalescing(t *testing.T) {
	ctx := ctxT(t)
	store := newTestStore(t)
	peer := seedUserPeer(t, store, 1, 111, "Alice")

	gate := make(chan struct{})
	started := make(chan struct{}, 1)
	api := &testAPI{}
	api.historyFn = func(ctx context.Context, _ *tg.MessagesGetHistoryRequest) (tg.MessagesMessagesClass, error) {
		started <- struct{}{}
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return &tg.MessagesMessages{Messages: []tg.MessageClass{
			withFrom(&tg.Message{ID: 7, PeerID: &tg.PeerUser{UserID: 1}, Date: 1700000000, Message: "batched"}, &tg.PeerUser{UserID: 1}),
		}}, nil
	}
	b, err := NewBridge(BridgeConfig{API: api, Store: store, BatchWindow: 60 * time.Millisecond})
	if err != nil {
		t.Fatalf("NewBridge: %v", err)
	}
	defer b.Close()

	type outcome struct {
		res HistoryResult
		err error
	}
	results := make(chan outcome, 3)
	call := func() {
		res, err := b.LoadHistory(ctx, HistoryRequest{Peer: peer, Limit: 30})
		results <- outcome{res, err}
	}

	go call()
	waitChan(t, started, "first history RPC to start")

	// These two arrive while the first RPC is inflight and batch together during the window.
	go call()
	go call()
	time.Sleep(160 * time.Millisecond)

	close(gate)
	for i := 0; i < 3; i++ {
		out := waitChan(t, results, "coalesced history result")
		if out.err != nil {
			t.Fatalf("caller %d error: %v", i, out.err)
		}
		if len(out.res.Messages) != 1 || out.res.Messages[0].ID != 7 {
			t.Errorf("caller %d result = %+v", i, out.res.Messages)
		}
	}
	api.mu.Lock()
	historyCalls := len(api.historyCalls)
	api.mu.Unlock()
	if historyCalls != 1 {
		t.Errorf("history RPC count = %d, want 1 shared call", historyCalls)
	}
}

func TestHistoryPendingBatchDedupesIdenticalKeys(t *testing.T) {
	ctx := ctxT(t)
	store := newTestStore(t)
	peer := seedUserPeer(t, store, 1, 111, "Alice")

	api := &testAPI{}
	api.historyFn = func(_ context.Context, req *tg.MessagesGetHistoryRequest) (tg.MessagesMessagesClass, error) {
		return &tg.MessagesMessages{Messages: []tg.MessageClass{
			withFrom(&tg.Message{ID: 100 + req.OffsetID, PeerID: &tg.PeerUser{UserID: 1}, Date: 1700000000, Message: fmt.Sprintf("offset-%d", req.OffsetID)}, &tg.PeerUser{UserID: 1}),
		}}, nil
	}
	b, err := NewBridge(BridgeConfig{API: api, Store: store, BatchWindow: 80 * time.Millisecond})
	if err != nil {
		t.Fatalf("NewBridge: %v", err)
	}
	defer b.Close()

	type outcome struct {
		res    HistoryResult
		err    error
		offset int
	}
	results := make(chan outcome, 4)
	var wg sync.WaitGroup
	for _, off := range []int{0, 0, 0, 5} {
		wg.Add(1)
		go func(offset int) {
			defer wg.Done()
			res, lerr := b.LoadHistory(ctx, HistoryRequest{Peer: peer, OffsetID: offset, Limit: 30})
			results <- outcome{res, lerr, offset}
		}(off)
	}
	wg.Wait()
	close(results)

	seen := 0
	for out := range results {
		if out.err != nil {
			t.Fatalf("LoadHistory(offset=%d): %v", out.offset, out.err)
		}
		seen++
		if len(out.res.Messages) != 1 {
			t.Fatalf("offset %d returned %d messages", out.offset, len(out.res.Messages))
		}
		wantID := 100 + out.offset
		if out.res.Messages[0].ID != wantID || out.res.Messages[0].Text != fmt.Sprintf("offset-%d", out.offset) {
			t.Errorf("offset %d result = %+v, want ID %d", out.offset, out.res.Messages[0], wantID)
		}
	}
	if seen != 4 {
		t.Fatalf("collected %d results, want 4", seen)
	}
	api.mu.Lock()
	historyCalls := append([]*tg.MessagesGetHistoryRequest(nil), api.historyCalls...)
	api.mu.Unlock()
	if len(historyCalls) != 2 {
		t.Fatalf("history RPC count = %d, want 2 (one per distinct key)", len(historyCalls))
	}
	offsets := map[int]int{}
	for _, req := range historyCalls {
		offsets[req.OffsetID]++
	}
	if offsets[0] != 1 || offsets[5] != 1 {
		t.Errorf("RPC offsets = %v, want one call each for 0 and 5", offsets)
	}
}

func TestBridgeMarkReadBatchesPerPeer(t *testing.T) {
	ctx := ctxT(t)
	store := newTestStore(t)
	p1 := seedUserPeer(t, store, 1, 111, "Alice")
	p2 := seedUserPeer(t, store, 2, 222, "Bob")
	channel := PeerKey{Type: PeerChannel, ID: 100}
	if err := store.PutPeer(ctx, Peer{Key: channel, AccessHash: 333, Title: "News"}); err != nil {
		t.Fatalf("PutPeer channel: %v", err)
	}

	readCh := make(chan *tg.MessagesReadHistoryRequest, 8)
	channelReadCh := make(chan *tg.ChannelsReadHistoryRequest, 4)
	api := &testAPI{}
	api.readHook = func(req *tg.MessagesReadHistoryRequest) {
		readCh <- copyReq(req)
	}
	api.chReadFn = func(_ context.Context, req *tg.ChannelsReadHistoryRequest) (bool, error) {
		channelReadCh <- copyReq(req)
		return true, nil
	}
	b, err := NewBridge(BridgeConfig{API: api, Store: store, BatchWindow: 50 * time.Millisecond})
	if err != nil {
		t.Fatalf("NewBridge: %v", err)
	}
	defer b.Close()

	for _, id := range []int{5, 9, 7} {
		if err := b.MarkRead(ctx, p1, id); err != nil {
			t.Fatalf("MarkRead(%d): %v", id, err)
		}
	}
	if err := b.MarkRead(ctx, p2, 3); err != nil {
		t.Fatalf("MarkRead p2: %v", err)
	}
	if err := b.MarkRead(ctx, p1, 0); err != nil {
		t.Fatalf("MarkRead zero: %v", err)
	}
	if err := b.MarkRead(ctx, channel, 2); err != nil {
		t.Fatalf("MarkRead channel 2: %v", err)
	}
	if err := b.MarkRead(ctx, channel, 8); err != nil {
		t.Fatalf("MarkRead channel 8: %v", err)
	}

	got := map[int64]int{}
	seen := map[int64]int{}
	for i := 0; i < 2; i++ {
		req := waitChan(t, readCh, "batched read receipt")
		in, ok := req.Peer.(*tg.InputPeerUser)
		if !ok {
			t.Fatalf("read request peer = %T, want *tg.InputPeerUser", req.Peer)
		}
		seen[in.UserID]++
		got[in.UserID] = req.MaxID
	}
	if seen[1] != 1 || seen[2] != 1 {
		t.Errorf("read calls per peer = %v, want one each", seen)
	}
	if got[1] != 9 {
		t.Errorf("peer 1 max read ID = %d, want 9 (highest buffered)", got[1])
	}
	if got[2] != 3 {
		t.Errorf("peer 2 max read ID = %d, want 3", got[2])
	}
	creq := waitChan(t, channelReadCh, "batched channel read receipt")
	cin, ok := creq.Channel.(*tg.InputChannel)
	if !ok || cin.ChannelID != 100 || cin.AccessHash != 333 {
		t.Errorf("channel read input = %#v, want InputChannel{100, 333}", creq.Channel)
	}
	if creq.MaxID != 8 {
		t.Errorf("channel max read ID = %d, want 8 (highest buffered)", creq.MaxID)
	}
	select {
	case extra := <-readCh:
		t.Fatalf("unexpected extra user/chat read RPC: %+v", extra)
	case extra := <-channelReadCh:
		t.Fatalf("unexpected extra channel read RPC: %+v", extra)
	case <-time.After(120 * time.Millisecond):
	}
}

func TestBridgeMarkReadUnknownChannelSkips(t *testing.T) {
	ctx := ctxT(t)
	store := newTestStore(t)
	api := &testAPI{}
	b, err := NewBridge(BridgeConfig{API: api, Store: store, BatchWindow: 20 * time.Millisecond})
	if err != nil {
		t.Fatalf("NewBridge: %v", err)
	}
	defer b.Close()

	if err := b.MarkRead(ctx, PeerKey{Type: PeerChannel, ID: 404}, 5); err != nil {
		t.Fatalf("MarkRead: %v", err)
	}
	time.Sleep(80 * time.Millisecond)
	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.readCalls) != 0 || len(api.channelReadCall) != 0 {
		t.Errorf("unexpected read RPC for unknown channel: user=%d channel=%d", len(api.readCalls), len(api.channelReadCall))
	}
}

func TestBridgeSendMessageAndFallback(t *testing.T) {
	ctx := ctxT(t)
	store := newTestStore(t)
	user := seedUserPeer(t, store, 1, 111, "Alice")
	chat := PeerKey{Type: PeerChat, ID: 5}
	if err := store.PutPeer(ctx, Peer{Key: chat, Title: "Team"}); err != nil {
		t.Fatalf("PutPeer chat: %v", err)
	}

	api := &testAPI{}
	api.sendFn = func(_ context.Context, req *tg.MessagesSendMessageRequest) (tg.UpdatesClass, error) {
		return &tg.Updates{
			Date: 1700000000,
			Updates: []tg.UpdateClass{
				&tg.UpdateMessageID{ID: 77, RandomID: req.RandomID},
				&tg.UpdateNewMessage{Message: &tg.Message{ID: 77, Out: true, PeerID: &tg.PeerUser{UserID: 1}, Date: 1700000000, Message: req.Message}},
			},
		}, nil
	}
	b, err := NewBridge(BridgeConfig{API: api, Store: store, BatchWindow: 10 * time.Millisecond})
	if err != nil {
		t.Fatalf("NewBridge: %v", err)
	}
	defer b.Close()

	msg, err := b.SendMessage(ctx, user, "hello")
	if err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	if msg.ID != 77 || msg.Text != "hello" || !msg.Out || msg.Peer != user || msg.PeerTitle != "Alice" {
		t.Errorf("sent message = %+v", msg)
	}
	if msg.SenderName != "You" {
		t.Errorf("SenderName = %q, want You", msg.SenderName)
	}
	if msg.Date.Unix() != 1700000000 {
		t.Errorf("Date = %v, want unix 1700000000", msg.Date)
	}

	call := api.sendCalls[0]
	in, ok := call.Peer.(*tg.InputPeerUser)
	if !ok || in.UserID != 1 || in.AccessHash != 111 {
		t.Errorf("send peer = %#v, want InputPeerUser{1, 111}", call.Peer)
	}
	if call.Message != "hello" || call.RandomID == 0 {
		t.Errorf("send call message=%q randomID=%d", call.Message, call.RandomID)
	}

	// Sending to a basic chat needs no access hash.
	chatMsg, err := b.SendMessage(ctx, chat, "hi team")
	if err != nil {
		t.Fatalf("SendMessage chat: %v", err)
	}
	if chatMsg.Peer != chat || chatMsg.PeerTitle != "Team" || chatMsg.Text != "hi team" || chatMsg.ID != 77 {
		t.Errorf("chat message = %+v", chatMsg)
	}
	if _, ok := api.sendCalls[1].Peer.(*tg.InputPeerChat); !ok {
		t.Errorf("chat send peer = %T, want *tg.InputPeerChat", api.sendCalls[1].Peer)
	}
	if api.sendCalls[1].RandomID == api.sendCalls[0].RandomID {
		t.Error("RandomID reused across sends")
	}

	// Without a full message update the result falls back to UpdateShortSentMessage metadata.
	api.mu.Lock()
	api.sendFn = func(context.Context, *tg.MessagesSendMessageRequest) (tg.UpdatesClass, error) {
		return &tg.UpdateShortSentMessage{ID: 55, Out: true, Date: 1700000005}, nil
	}
	api.mu.Unlock()
	fb, err := b.SendMessage(ctx, user, "fallback")
	if err != nil {
		t.Fatalf("SendMessage fallback: %v", err)
	}
	if fb.ID != 55 || fb.Text != "fallback" || !fb.Out || fb.Peer != user || fb.PeerTitle != "Alice" {
		t.Errorf("fallback message = %+v", fb)
	}
	if fb.SenderName != "You" || fb.Date.Unix() != 1700000005 {
		t.Errorf("fallback sender/date = %q / %v", fb.SenderName, fb.Date)
	}
}

func TestBridgeSendValidationAndUnknownPeer(t *testing.T) {
	ctx := ctxT(t)
	store := newTestStore(t)
	api := &testAPI{}
	b, err := NewBridge(BridgeConfig{API: api, Store: store, BatchWindow: 10 * time.Millisecond})
	if err != nil {
		t.Fatalf("NewBridge: %v", err)
	}
	defer b.Close()

	unknown := PeerKey{Type: PeerUser, ID: 404}
	if _, err := b.SendMessage(ctx, unknown, "hello"); !errors.Is(err, ErrUnknownPeer) {
		t.Errorf("SendMessage unknown peer error = %v, want ErrUnknownPeer", err)
	}
	if _, err := b.SendMessage(ctx, unknown, "   \n\t"); !errors.Is(err, ErrEmptyMessage) {
		t.Errorf("SendMessage blank error = %v, want ErrEmptyMessage", err)
	}
	if _, err := b.LoadHistory(ctx, HistoryRequest{Peer: unknown}); !errors.Is(err, ErrUnknownPeer) {
		t.Errorf("LoadHistory unknown peer error = %v, want ErrUnknownPeer", err)
	}
	_, historyCalls, sends, reads, _ := api.counts()
	if sends != 0 || reads != 0 {
		t.Errorf("API called for invalid requests: sends=%d reads=%d", sends, reads)
	}
	if historyCalls != 0 {
		t.Errorf("history API called %d times for unknown peer", historyCalls)
	}
}

func TestBridgeLogoutClearsCache(t *testing.T) {
	ctx := ctxT(t)
	store := newTestStore(t)
	peer := seedUserPeer(t, store, 1, 111, "Alice")
	if err := store.SetState(ctx, 9, updates.State{Pts: 1, Qts: 2, Date: 3, Seq: 4}); err != nil {
		t.Fatalf("SetState: %v", err)
	}
	api := &testAPI{}
	b, err := NewBridge(BridgeConfig{API: api, Store: store, BatchWindow: 10 * time.Millisecond})
	if err != nil {
		t.Fatalf("NewBridge: %v", err)
	}
	defer b.Close()

	if err := b.Logout(ctx); err != nil {
		t.Fatalf("Logout: %v", err)
	}
	if _, _, _, _, logouts := api.counts(); logouts != 1 {
		t.Errorf("logout calls = %d, want 1", logouts)
	}
	if _, ok, err := store.GetPeer(ctx, peer); err != nil || ok {
		t.Errorf("peer still cached after logout: ok=%v err=%v", ok, err)
	}
	if _, ok, err := store.GetState(ctx, 9); err != nil || ok {
		t.Errorf("update state still cached after logout: ok=%v err=%v", ok, err)
	}
	if _, err := b.SendMessage(ctx, peer, "after logout"); !errors.Is(err, ErrUnknownPeer) {
		t.Errorf("SendMessage after logout error = %v, want ErrUnknownPeer", err)
	}
}

func TestBridgeDeliversUpdatesAndCachesPeers(t *testing.T) {
	ctx := ctxT(t)
	store := newTestStore(t)
	sink := newRecordSink()
	api := &testAPI{}
	b, err := NewBridge(BridgeConfig{API: api, Store: store, Sink: sink, BatchWindow: 10 * time.Millisecond})
	if err != nil {
		t.Fatalf("NewBridge: %v", err)
	}
	defer b.Close()

	// Exercise the real dispatcher registration used by the live client.
	dispatcher := tg.NewUpdateDispatcher()
	b.registerDispatcher(dispatcher)
	rawMsg := withFrom(&tg.Message{
		ID:      5,
		PeerID:  &tg.PeerChannel{ChannelID: 100},
		Date:    1700000000,
		Message: "update text",
	}, &tg.PeerUser{UserID: 1})
	if err := dispatcher.Handle(ctx, &tg.Updates{
		Updates: []tg.UpdateClass{&tg.UpdateNewMessage{Message: rawMsg}},
		Users:   []tg.UserClass{&tg.User{ID: 1, AccessHash: 111, FirstName: "Alice"}},
		Chats:   []tg.ChatClass{&tg.Channel{ID: 100, AccessHash: 222, Title: "News"}},
		Date:    1700000000,
	}); err != nil {
		t.Fatalf("dispatcher.Handle: %v", err)
	}

	msgs := waitChan(t, sink.msgs, "update delivery")
	if len(msgs) != 1 {
		t.Fatalf("got %d messages, want 1", len(msgs))
	}
	got := msgs[0]
	if got.ID != 5 || got.Text != "update text" || got.Peer != (PeerKey{Type: PeerChannel, ID: 100}) {
		t.Errorf("delivered message = %+v", got)
	}
	if got.PeerTitle != "News" || got.SenderName != "Alice" || got.Edited || got.Out {
		t.Errorf("delivered message attribution = %+v", got)
	}

	// Cached peers from the update are persisted and usable for sends.
	if _, err := b.SendMessage(ctx, got.Peer, "reply"); err != nil {
		t.Fatalf("SendMessage to channel from update: %v", err)
	}
	in, ok := api.sendCalls[0].Peer.(*tg.InputPeerChannel)
	if !ok || in.ChannelID != 100 || in.AccessHash != 222 {
		t.Errorf("channel send peer = %#v, want InputPeerChannel{100, 222}", api.sendCalls[0].Peer)
	}
	// A fresh store reader should see the user hash after the coalesced flush or before.
	deadline := time.Now().Add(2 * time.Second)
	for {
		p, ok, gerr := store.GetPeer(ctx, PeerKey{Type: PeerUser, ID: 1})
		if gerr == nil && ok && p.AccessHash == 111 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("user peer not persisted from update: %+v ok=%v err=%v", p, ok, gerr)
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Edited events flow through the same path and set the edited flag.
	edited := withFrom(&tg.Message{ID: 5, PeerID: &tg.PeerChannel{ChannelID: 100}, Date: 1700000000, Message: "edited text"}, &tg.PeerUser{UserID: 1})
	edited.SetEditDate(1700000010)
	if err := b.postEvent(ctx, messageEvent{
		message:  edited,
		entities: tg.Entities{Users: map[int64]*tg.User{1: {ID: 1, AccessHash: 111, FirstName: "Alice"}}, Channels: map[int64]*tg.Channel{100: {ID: 100, AccessHash: 222, Title: "News"}}},
		edited:   true,
	}); err != nil {
		t.Fatalf("postEvent edited: %v", err)
	}
	msgs = waitChan(t, sink.msgs, "edited update delivery")
	if len(msgs) != 1 || !msgs[0].Edited || msgs[0].Text != "edited text" {
		t.Errorf("edited message = %+v", msgs)
	}
}

func TestBridgeCloseUnblocksPendingWork(t *testing.T) {
	ctx := ctxT(t)
	store := newTestStore(t)
	peer := seedUserPeer(t, store, 1, 111, "Alice")
	b, err := NewBridge(BridgeConfig{API: &testAPI{}, Store: store, BatchWindow: 5 * time.Second})
	if err != nil {
		t.Fatalf("NewBridge: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		_, lerr := b.LoadHistory(ctx, HistoryRequest{Peer: peer})
		done <- lerr
	}()
	time.Sleep(30 * time.Millisecond)
	if err := b.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, ErrBridgeClosed) {
			t.Errorf("pending LoadHistory error = %v, want ErrBridgeClosed", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("pending LoadHistory did not unblock after Close")
	}
	if err := b.Close(); err != nil {
		t.Errorf("second Close: %v", err)
	}
	if _, err := b.LoadDialogs(ctx); !errors.Is(err, ErrBridgeClosed) {
		// Send on a closed bridge may hit done before reqs; accept ErrBridgeClosed only.
		t.Errorf("LoadDialogs after Close error = %v, want ErrBridgeClosed", err)
	}
}
