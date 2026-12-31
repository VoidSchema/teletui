// typing_test.go verifies incoming typing updates and outgoing setTyping RPCs through the Bridge actor.
package telegram

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/gotd/td/tg"
)

func TestBridgeDeliversTypingUpdates(t *testing.T) {
	ctx := ctxT(t)
	store := newTestStore(t)
	sink := newRecordSink()
	b, err := NewBridge(BridgeConfig{API: &testAPI{}, Store: store, Sink: sink, BatchWindow: 10 * time.Millisecond})
	if err != nil {
		t.Fatalf("NewBridge: %v", err)
	}
	defer b.Close()

	dispatcher := tg.NewUpdateDispatcher()
	b.registerDispatcher(dispatcher)

	// Record self before typing updates so self-echo can be filtered.
	if err := b.postEvent(ctx, selfEvent{user: &tg.User{ID: 7, FirstName: "Me"}}); err != nil {
		t.Fatalf("postEvent self: %v", err)
	}

	alice := &tg.User{ID: 1, AccessHash: 111, FirstName: "Alice"}
	if err := dispatcher.Handle(ctx, &tg.Updates{
		Updates: []tg.UpdateClass{&tg.UpdateUserTyping{UserID: 1, Action: &tg.SendMessageTypingAction{}}},
		Users:   []tg.UserClass{alice},
		Date:    1700000000,
	}); err != nil {
		t.Fatalf("dispatcher user typing: %v", err)
	}
	got := waitChan(t, sink.typings, "user typing event")
	if got.Peer != (PeerKey{Type: PeerUser, ID: 1}) || got.SenderID != 1 || got.SenderName != "Alice" || got.Action != "typing" || !got.Active {
		t.Errorf("user typing event = %+v", got)
	}

	if err := dispatcher.Handle(ctx, &tg.Updates{
		Updates: []tg.UpdateClass{&tg.UpdateChatUserTyping{
			ChatID: 500,
			FromID: &tg.PeerUser{UserID: 1},
			Action: &tg.SendMessageRecordAudioAction{},
		}},
		Users: []tg.UserClass{alice},
		Chats: []tg.ChatClass{&tg.Chat{ID: 500, Title: "Team"}},
		Date:  1700000000,
	}); err != nil {
		t.Fatalf("dispatcher chat typing: %v", err)
	}
	got = waitChan(t, sink.typings, "chat typing event")
	if got.Peer != (PeerKey{Type: PeerChat, ID: 500}) || got.SenderID != 1 || got.SenderName != "Alice" || got.Action != "record_audio" || !got.Active {
		t.Errorf("chat typing event = %+v", got)
	}

	if err := dispatcher.Handle(ctx, &tg.Updates{
		Updates: []tg.UpdateClass{&tg.UpdateChannelUserTyping{
			ChannelID: 100,
			FromID:    &tg.PeerUser{UserID: 1},
			Action:    &tg.SendMessageUploadPhotoAction{},
		}},
		Users: []tg.UserClass{alice},
		Chats: []tg.ChatClass{&tg.Channel{ID: 100, AccessHash: 222, Title: "News"}},
		Date:  1700000000,
	}); err != nil {
		t.Fatalf("dispatcher channel typing: %v", err)
	}
	got = waitChan(t, sink.typings, "channel typing event")
	if got.Peer != (PeerKey{Type: PeerChannel, ID: 100}) || got.SenderID != 1 || got.SenderName != "Alice" || got.Action != "upload_photo" || !got.Active {
		t.Errorf("channel typing event = %+v", got)
	}

	if err := dispatcher.Handle(ctx, &tg.Updates{
		Updates: []tg.UpdateClass{&tg.UpdateChatUserTyping{
			ChatID: 500,
			FromID: &tg.PeerUser{UserID: 1},
			Action: &tg.SendMessageCancelAction{},
		}},
		Users: []tg.UserClass{alice},
		Chats: []tg.ChatClass{&tg.Chat{ID: 500, Title: "Team"}},
		Date:  1700000000,
	}); err != nil {
		t.Fatalf("dispatcher cancel typing: %v", err)
	}
	got = waitChan(t, sink.typings, "cancel typing event")
	if got.Peer != (PeerKey{Type: PeerChat, ID: 500}) || got.SenderID != 1 || got.Action != "cancel" || got.Active {
		t.Errorf("cancel typing event = %+v", got)
	}

	// Self typing is dropped; the next event must be the user-1 cancel, not self.
	if err := dispatcher.Handle(ctx, &tg.Updates{
		Updates: []tg.UpdateClass{&tg.UpdateUserTyping{UserID: 7, Action: &tg.SendMessageTypingAction{}}},
		Users:   []tg.UserClass{&tg.User{ID: 7, AccessHash: 777, FirstName: "Me"}},
		Date:    1700000000,
	}); err != nil {
		t.Fatalf("dispatcher self typing: %v", err)
	}
	if err := dispatcher.Handle(ctx, &tg.Updates{
		Updates: []tg.UpdateClass{&tg.UpdateUserTyping{UserID: 1, Action: &tg.SendMessageCancelAction{}}},
		Users:   []tg.UserClass{alice},
		Date:    1700000000,
	}); err != nil {
		t.Fatalf("dispatcher user cancel: %v", err)
	}
	got = waitChan(t, sink.typings, "user cancel after self typing")
	if got.Peer != (PeerKey{Type: PeerUser, ID: 1}) || got.SenderID != 1 || got.SenderName != "Alice" || got.Action != "cancel" || got.Active {
		t.Errorf("event after self typing = %+v, want user-1 cancel", got)
	}
}

func TestBridgeSendTyping(t *testing.T) {
	ctx := ctxT(t)
	store := newTestStore(t)
	peer := seedUserPeer(t, store, 1, 111, "Alice")
	api := &testAPI{}
	b, err := NewBridge(BridgeConfig{API: api, Store: store, BatchWindow: 10 * time.Millisecond})
	if err != nil {
		t.Fatalf("NewBridge: %v", err)
	}
	defer b.Close()

	if err := b.SendTyping(ctx, peer, "typing"); err != nil {
		t.Fatalf("SendTyping typing: %v", err)
	}
	if err := b.SendTyping(ctx, peer, "cancel"); err != nil {
		t.Fatalf("SendTyping cancel: %v", err)
	}
	api.mu.Lock()
	calls := append([]*tg.MessagesSetTypingRequest(nil), api.typingCalls...)
	api.mu.Unlock()
	if len(calls) != 2 {
		t.Fatalf("typing calls = %d, want 2", len(calls))
	}
	in, ok := calls[0].Peer.(*tg.InputPeerUser)
	if !ok || in.UserID != 1 || in.AccessHash != 111 {
		t.Errorf("typing peer = %#v, want InputPeerUser{1, 111}", calls[0].Peer)
	}
	if _, ok := calls[0].Action.(*tg.SendMessageTypingAction); !ok {
		t.Errorf("first typing action = %T, want *tg.SendMessageTypingAction", calls[0].Action)
	}
	if _, ok := calls[1].Action.(*tg.SendMessageCancelAction); !ok {
		t.Errorf("second typing action = %T, want *tg.SendMessageCancelAction", calls[1].Action)
	}

	unknown := PeerKey{Type: PeerUser, ID: 999}
	if err := b.SendTyping(ctx, unknown, "typing"); !errors.Is(err, ErrUnknownPeer) {
		t.Errorf("SendTyping unknown peer error = %v, want ErrUnknownPeer", err)
	}
	if err := b.SendTyping(ctx, peer, "bogus"); err == nil {
		t.Error("SendTyping unsupported action returned nil error")
	}

	api.typingFn = func(context.Context, *tg.MessagesSetTypingRequest) (bool, error) {
		return false, errors.New("FLOOD_WAIT_5")
	}
	if err := b.SendTyping(ctx, peer, "typing"); err == nil || !strings.Contains(err.Error(), "FLOOD_WAIT_5") {
		t.Errorf("SendTyping RPC error = %v, want FLOOD_WAIT_5", err)
	}
}
