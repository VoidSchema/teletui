// store_test.go verifies coalesced peer persistence, survival across restarts, clearing, and update-state storage.
package telegram

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/gotd/td/telegram/updates"
)

func TestStorePersistsPeersAcrossReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "peers.db")
	ctx := ctxT(t)

	s, err := openStore(path, 25*time.Millisecond)
	if err != nil {
		t.Fatalf("openStore: %v", err)
	}
	// Many rapid writes should be coalesced into a single flush; the last state must win.
	for i := 1; i <= 40; i++ {
		key := PeerKey{Type: PeerUser, ID: int64(i)}
		if err := s.PutPeer(ctx, Peer{Key: key, AccessHash: int64(i * 10), Title: "initial"}); err != nil {
			t.Fatalf("PutPeer %d: %v", i, err)
		}
		if err := s.PutPeer(ctx, Peer{Key: key, AccessHash: int64(i * 10), Title: "renamed", Username: "user"}); err != nil {
			t.Fatalf("PutPeer rename %d: %v", i, err)
		}
	}
	// TryPutPeers merges missing fields from the cached peer instead of erasing them.
	s.TryPutPeers([]Peer{{Key: PeerKey{Type: PeerUser, ID: 40}, Title: "latest"}})
	// Give the periodic flusher time to run; closing must also flush.
	time.Sleep(80 * time.Millisecond)
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if err := s.PutPeer(ctx, Peer{Key: PeerKey{Type: PeerUser, ID: 99}}); err == nil {
		t.Error("PutPeer after Close succeeded, want ErrStoreClosed")
	}

	reopened, err := OpenStore(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()

	for _, id := range []int64{1, 20, 40} {
		key := PeerKey{Type: PeerUser, ID: id}
		got, ok, gerr := reopened.GetPeer(ctx, key)
		if gerr != nil || !ok {
			t.Fatalf("GetPeer(%v) ok=%v err=%v", key, ok, gerr)
		}
		if got.AccessHash != id*10 || got.Username != "user" {
			t.Errorf("peer %d = %+v, want merged hash %d and username", id, got, id*10)
		}
		if id != 40 && got.Title != "renamed" {
			t.Errorf("peer %d title = %q, want renamed", id, got.Title)
		}
	}
	got40, _, _ := reopened.GetPeer(ctx, PeerKey{Type: PeerUser, ID: 40})
	if got40.Title != "latest" || got40.AccessHash != 400 {
		t.Errorf("peer 40 = %+v, want title latest with preserved hash 400", got40)
	}
	if _, ok, err := reopened.GetPeer(ctx, PeerKey{Type: PeerUser, ID: 99}); err != nil || ok {
		t.Errorf("unexpected peer 99: ok=%v err=%v", ok, err)
	}
}

func TestStoreTryPutPeersDoesNotBlockWhenFull(t *testing.T) {
	s, err := openStore(filepath.Join(t.TempDir(), "peers.db"), time.Hour)
	if err != nil {
		t.Fatalf("openStore: %v", err)
	}
	defer s.Close()
	// Fill the op queue beyond capacity; TryPutPeers must drop rather than block update handlers.
	done := make(chan struct{})
	go func() {
		for i := 0; i < 600; i++ {
			s.TryPutPeers([]Peer{{Key: PeerKey{Type: PeerUser, ID: int64(i + 1)}, AccessHash: int64(i + 1)}})
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("TryPutPeers blocked when the op queue was full")
	}
}

func TestStoreClearRemovesPeersAndState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "peers.db")
	ctx := ctxT(t)
	s, err := OpenStore(path)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	key := PeerKey{Type: PeerChannel, ID: 100}
	if err := s.PutPeer(ctx, Peer{Key: key, AccessHash: 333, Title: "News"}); err != nil {
		t.Fatalf("PutPeer: %v", err)
	}
	if err := s.SetState(ctx, 9, updates.State{Pts: 11, Qts: 12, Date: 13, Seq: 14}); err != nil {
		t.Fatalf("SetState: %v", err)
	}
	if err := s.SetChannelPts(ctx, 9, 100, 55); err != nil {
		t.Fatalf("SetChannelPts: %v", err)
	}
	if err := s.Clear(ctx); err != nil {
		t.Fatalf("Clear: %v", err)
	}
	if _, ok, err := s.GetPeer(ctx, key); err != nil || ok {
		t.Errorf("peer survived Clear: ok=%v err=%v", ok, err)
	}
	if _, ok, err := s.GetState(ctx, 9); err != nil || ok {
		t.Errorf("state survived Clear: ok=%v err=%v", ok, err)
	}
	if _, ok, err := s.GetChannelPts(ctx, 9, 100); err != nil || ok {
		t.Errorf("channel pts survived Clear: ok=%v err=%v", ok, err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened, err := OpenStore(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()
	if _, ok, _ := reopened.GetPeer(ctx, key); ok {
		t.Error("peer reappeared after reopening a cleared store")
	}
	if _, ok, _ := reopened.GetState(ctx, 9); ok {
		t.Error("state reappeared after reopening a cleared store")
	}
}

func TestStoreUpdateStateAndAccessHashesPersist(t *testing.T) {
	path := filepath.Join(t.TempDir(), "peers.db")
	ctx := ctxT(t)
	s, err := OpenStore(path)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}

	const userID int64 = 9
	if _, ok, err := s.GetState(ctx, userID); err != nil || ok {
		t.Fatalf("initial GetState ok=%v err=%v", ok, err)
	}
	if err := s.SetState(ctx, userID, updates.State{Pts: 1, Qts: 2, Date: 3, Seq: 4}); err != nil {
		t.Fatalf("SetState: %v", err)
	}
	if err := s.SetPts(ctx, userID, 100); err != nil {
		t.Fatalf("SetPts: %v", err)
	}
	if err := s.SetQts(ctx, userID, 200); err != nil {
		t.Fatalf("SetQts: %v", err)
	}
	if err := s.SetDateSeq(ctx, userID, 300, 400); err != nil {
		t.Fatalf("SetDateSeq: %v", err)
	}
	if err := s.SetPts(ctx, userID+1, 1); err == nil {
		t.Error("SetPts for missing state succeeded")
	}

	if err := s.SetChannelPts(ctx, userID, 100, 77); err != nil {
		t.Fatalf("SetChannelPts: %v", err)
	}
	if err := s.SetChannelPts(ctx, userID, 101, 88); err != nil {
		t.Fatalf("SetChannelPts: %v", err)
	}
	if err := s.SetChannelPts(ctx, userID+1, 100, 99); err != nil {
		t.Fatalf("SetChannelPts other user: %v", err)
	}
	if err := s.SetChannelAccessHash(ctx, userID, 100, 1111); err != nil {
		t.Fatalf("SetChannelAccessHash: %v", err)
	}
	if err := s.SetUserAccessHash(ctx, userID, 5, 2222); err != nil {
		t.Fatalf("SetUserAccessHash: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened, err := OpenStore(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()

	state, ok, err := reopened.GetState(ctx, userID)
	if err != nil || !ok {
		t.Fatalf("GetState ok=%v err=%v", ok, err)
	}
	if state.Pts != 100 || state.Qts != 200 || state.Date != 300 || state.Seq != 400 {
		t.Errorf("state = %+v, want pts 100 qts 200 date 300 seq 400", state)
	}

	pts, ok, err := reopened.GetChannelPts(ctx, userID, 100)
	if err != nil || !ok || pts != 77 {
		t.Errorf("GetChannelPts = %d ok=%v err=%v, want 77", pts, ok, err)
	}
	seen := map[int64]int{}
	if err := reopened.ForEachChannels(ctx, userID, func(_ context.Context, channelID int64, pts int) error {
		seen[channelID] = pts
		return nil
	}); err != nil {
		t.Fatalf("ForEachChannels: %v", err)
	}
	if len(seen) != 2 || seen[100] != 77 || seen[101] != 88 {
		t.Errorf("ForEachChannels = %v, want {100:77, 101:88}", seen)
	}

	hash, ok, err := reopened.GetChannelAccessHash(ctx, userID, 100)
	if err != nil || !ok || hash != 1111 {
		t.Errorf("GetChannelAccessHash = %d ok=%v err=%v, want 1111", hash, ok, err)
	}
	uhash, ok, err := reopened.GetUserAccessHash(ctx, userID, 5)
	if err != nil || !ok || uhash != 2222 {
		t.Errorf("GetUserAccessHash = %d ok=%v err=%v, want 2222", uhash, ok, err)
	}
	if _, ok, _ := reopened.GetChannelAccessHash(ctx, userID, 999); ok {
		t.Error("unexpected channel access hash for unknown channel")
	}

	// Access hash setters also seed the peer cache so sends work without waiting for dialogs.
	cp, ok, err := reopened.GetPeer(ctx, PeerKey{Type: PeerChannel, ID: 100})
	if err != nil || !ok || cp.AccessHash != 1111 {
		t.Errorf("channel peer = %+v ok=%v err=%v, want access hash 1111", cp, ok, err)
	}
	up, ok, err := reopened.GetPeer(ctx, PeerKey{Type: PeerUser, ID: 5})
	if err != nil || !ok || up.AccessHash != 2222 {
		t.Errorf("user peer = %+v ok=%v err=%v, want access hash 2222", up, ok, err)
	}
}
