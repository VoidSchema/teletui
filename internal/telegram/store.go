// store.go implements an actor-owned bbolt peer cache with coalesced writes every 250ms.
package telegram

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	bolt "go.etcd.io/bbolt"
)

const (
	bucketPeers          = "peers"
	bucketStates         = "updates_states"
	bucketChannelPts     = "updates_channel_pts"
	bucketChannelHashes  = "updates_channel_hashes"
	bucketUserHashes     = "updates_user_hashes"
	defaultFlushInterval = 250 * time.Millisecond
)

// ErrStoreClosed is returned when the store actor has already stopped.
var ErrStoreClosed = errors.New("telegram: store is closed")

type storeOp func(*storeState)

// Store is the actor-owned persistent cache for peers and update state.
type Store struct {
	ops      chan storeOp
	stop     chan chan error
	done     chan struct{}
	interval time.Duration
}

type accessKey struct {
	UserID int64
	Target int64
}

type channelPtsKey struct {
	UserID    int64
	ChannelID int64
}

type storeState struct {
	db *bolt.DB

	peers         map[PeerKey]Peer
	states        map[int64]updatesState
	channelPts    map[channelPtsKey]int
	channelHashes map[accessKey]int64
	userHashes    map[accessKey]int64

	dirtyPeers         map[PeerKey]struct{}
	dirtyStates        map[int64]struct{}
	dirtyChannelPts    map[channelPtsKey]struct{}
	dirtyChannelHashes map[accessKey]struct{}
	dirtyUserHashes    map[accessKey]struct{}
}

// updatesState mirrors updates.State without importing the concrete type in storage code.
type updatesState struct {
	Pts  int `json:"pts"`
	Qts  int `json:"qts"`
	Date int `json:"date"`
	Seq  int `json:"seq"`
}

// OpenStore opens or creates the bbolt database and loads the cache into the actor state.
func OpenStore(path string) (*Store, error) {
	return openStore(path, defaultFlushInterval)
}

func openStore(path string, interval time.Duration) (*Store, error) {
	if path == "" {
		return nil, errors.New("telegram: empty store path")
	}
	if dir := filepath.Dir(path); dir != "." && dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("create store dir: %w", err)
		}
	}
	db, err := bolt.Open(path, 0o600, &bolt.Options{Timeout: 2 * time.Second})
	if err != nil {
		return nil, fmt.Errorf("open store: %w", err)
	}
	st := &storeState{
		db:                 db,
		peers:              make(map[PeerKey]Peer),
		states:             make(map[int64]updatesState),
		channelPts:         make(map[channelPtsKey]int),
		channelHashes:      make(map[accessKey]int64),
		userHashes:         make(map[accessKey]int64),
		dirtyPeers:         make(map[PeerKey]struct{}),
		dirtyStates:        make(map[int64]struct{}),
		dirtyChannelPts:    make(map[channelPtsKey]struct{}),
		dirtyChannelHashes: make(map[accessKey]struct{}),
		dirtyUserHashes:    make(map[accessKey]struct{}),
	}
	if err := st.init(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := st.load(); err != nil {
		_ = db.Close()
		return nil, err
	}
	s := &Store{
		ops:      make(chan storeOp, 256),
		stop:     make(chan chan error),
		done:     make(chan struct{}),
		interval: interval,
	}
	if s.interval <= 0 {
		s.interval = defaultFlushInterval
	}
	go s.run(st)
	return s, nil
}

func (st *storeState) init() error {
	return st.db.Update(func(tx *bolt.Tx) error {
		for _, name := range []string{
			bucketPeers, bucketStates, bucketChannelPts, bucketChannelHashes, bucketUserHashes,
		} {
			if _, err := tx.CreateBucketIfNotExists([]byte(name)); err != nil {
				return fmt.Errorf("create bucket %s: %w", name, err)
			}
		}
		return nil
	})
}

func (s *Store) run(st *storeState) {
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	for {
		select {
		case op := <-s.ops:
			op(st)
		case reply := <-s.stop:
			for {
				select {
				case op := <-s.ops:
					op(st)
				default:
					if err := st.flush(); err != nil {
						slog.Error("peer store flush on close failed", "error", err)
					}
					closeErr := st.db.Close()
					reply <- closeErr
					close(s.done)
					return
				}
			}
		case <-ticker.C:
			if err := st.flush(); err != nil {
				slog.Error("peer store flush failed", "error", err)
			}
		}
	}
}

// Close flushes pending writes and closes the bbolt database.
func (s *Store) Close() error {
	if s == nil {
		return nil
	}
	select {
	case <-s.done:
		return nil
	default:
	}
	reply := make(chan error, 1)
	select {
	case s.stop <- reply:
		select {
		case err := <-reply:
			return err
		case <-s.done:
			return nil
		}
	case <-s.done:
		return nil
	}
}

func (s *Store) do(ctx context.Context, op storeOp) error {
	if s == nil {
		return ErrStoreClosed
	}
	select {
	case <-s.done:
		return ErrStoreClosed
	default:
	}
	ack := make(chan struct{}, 1)
	wrapped := func(st *storeState) {
		op(st)
		ack <- struct{}{}
	}
	select {
	case <-s.done:
		return ErrStoreClosed
	case <-ctx.Done():
		return ctx.Err()
	case s.ops <- wrapped:
	}
	select {
	case <-ack:
		return nil
	case <-s.done:
		// The actor may have executed the op just before closing; ack is buffered so prefer it.
		select {
		case <-ack:
			return nil
		default:
			return ErrStoreClosed
		}
	case <-ctx.Done():
		return ctx.Err()
	}
}

// PutPeer stores or merges a peer into the cache.
func (s *Store) PutPeer(ctx context.Context, p Peer) error {
	return s.do(ctx, func(st *storeState) { st.putPeer(p) })
}

// GetPeer returns a cached peer by key.
func (s *Store) GetPeer(ctx context.Context, key PeerKey) (Peer, bool, error) {
	type result struct {
		peer  Peer
		found bool
	}
	out := make(chan result, 1)
	if err := s.do(ctx, func(st *storeState) {
		p, ok := st.peers[key]
		out <- result{peer: p, found: ok}
	}); err != nil {
		return Peer{}, false, err
	}
	select {
	case r := <-out:
		return r.peer, r.found, nil
	case <-ctx.Done():
		return Peer{}, false, ctx.Err()
	}
}

// TryPutPeer enqueues a peer update without blocking, for use on update paths.
func (s *Store) TryPutPeer(p Peer) {
	s.TryPutPeers([]Peer{p})
}

// TryPutPeers enqueues peer updates without blocking, for use on update paths.
func (s *Store) TryPutPeers(peers []Peer) {
	if len(peers) == 0 {
		return
	}
	select {
	case <-s.done:
		return
	default:
	}
	copied := append([]Peer(nil), peers...)
	select {
	case <-s.done:
	case s.ops <- func(st *storeState) {
		for _, p := range copied {
			st.putPeer(p)
		}
	}:
	default:
	}
}

// Clear removes every cached peer, access hash, and update state from memory and disk.
func (s *Store) Clear(ctx context.Context) error {
	done := make(chan error, 1)
	if err := s.do(ctx, func(st *storeState) {
		done <- st.clearAll()
	}); err != nil {
		return err
	}
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (st *storeState) putPeer(p Peer) {
	if p.Key.ID == 0 || p.Key.Type == 0 {
		return
	}
	if old, ok := st.peers[p.Key]; ok {
		if p.AccessHash == 0 {
			p.AccessHash = old.AccessHash
		}
		if p.Title == "" {
			p.Title = old.Title
		}
		if p.Username == "" {
			p.Username = old.Username
		}
		if old == p {
			return
		}
	}
	st.peers[p.Key] = p
	st.dirtyPeers[p.Key] = struct{}{}
}

func (st *storeState) clearAll() error {
	err := st.db.Update(func(tx *bolt.Tx) error {
		for _, name := range []string{
			bucketPeers, bucketStates, bucketChannelPts, bucketChannelHashes, bucketUserHashes,
		} {
			if err := tx.DeleteBucket([]byte(name)); err != nil && !errors.Is(err, bolt.ErrBucketNotFound) {
				return err
			}
			if _, err := tx.CreateBucket([]byte(name)); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	st.peers = make(map[PeerKey]Peer)
	st.states = make(map[int64]updatesState)
	st.channelPts = make(map[channelPtsKey]int)
	st.channelHashes = make(map[accessKey]int64)
	st.userHashes = make(map[accessKey]int64)
	st.dirtyPeers = make(map[PeerKey]struct{})
	st.dirtyStates = make(map[int64]struct{})
	st.dirtyChannelPts = make(map[channelPtsKey]struct{})
	st.dirtyChannelHashes = make(map[accessKey]struct{})
	st.dirtyUserHashes = make(map[accessKey]struct{})
	return nil
}

func (st *storeState) hasDirty() bool {
	return len(st.dirtyPeers)+len(st.dirtyStates)+len(st.dirtyChannelPts)+
		len(st.dirtyChannelHashes)+len(st.dirtyUserHashes) > 0
}

func (st *storeState) flush() error {
	if !st.hasDirty() {
		return nil
	}
	err := st.db.Update(func(tx *bolt.Tx) error {
		if len(st.dirtyPeers) > 0 {
			b := tx.Bucket([]byte(bucketPeers))
			for key := range st.dirtyPeers {
				data, err := json.Marshal(st.peers[key])
				if err != nil {
					return err
				}
				if err := b.Put(encodePeerKey(key), data); err != nil {
					return err
				}
			}
		}
		if len(st.dirtyStates) > 0 {
			b := tx.Bucket([]byte(bucketStates))
			for userID := range st.dirtyStates {
				data, err := json.Marshal(st.states[userID])
				if err != nil {
					return err
				}
				if err := b.Put(u64Key(uint64(userID)), data); err != nil {
					return err
				}
			}
		}
		if len(st.dirtyChannelPts) > 0 {
			b := tx.Bucket([]byte(bucketChannelPts))
			for key := range st.dirtyChannelPts {
				if err := b.Put(pairKey(key.UserID, key.ChannelID), u64Value(uint64(st.channelPts[key]))); err != nil {
					return err
				}
			}
		}
		if len(st.dirtyChannelHashes) > 0 {
			b := tx.Bucket([]byte(bucketChannelHashes))
			for key := range st.dirtyChannelHashes {
				if err := b.Put(pairKey(key.UserID, key.Target), u64Value(uint64(st.channelHashes[key]))); err != nil {
					return err
				}
			}
		}
		if len(st.dirtyUserHashes) > 0 {
			b := tx.Bucket([]byte(bucketUserHashes))
			for key := range st.dirtyUserHashes {
				if err := b.Put(pairKey(key.UserID, key.Target), u64Value(uint64(st.userHashes[key]))); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	clear(st.dirtyPeers)
	clear(st.dirtyStates)
	clear(st.dirtyChannelPts)
	clear(st.dirtyChannelHashes)
	clear(st.dirtyUserHashes)
	return nil
}

func encodePeerKey(key PeerKey) []byte {
	buf := make([]byte, 9)
	buf[0] = byte(key.Type)
	binary.BigEndian.PutUint64(buf[1:], uint64(key.ID))
	return buf
}

func decodePeerKey(buf []byte) (PeerKey, bool) {
	if len(buf) != 9 {
		return PeerKey{}, false
	}
	return PeerKey{Type: PeerType(buf[0]), ID: int64(binary.BigEndian.Uint64(buf[1:]))}, true
}

func u64Key(v uint64) []byte {
	buf := make([]byte, 8)
	binary.BigEndian.PutUint64(buf, v)
	return buf
}

func pairKey(a, b int64) []byte {
	buf := make([]byte, 16)
	binary.BigEndian.PutUint64(buf[:8], uint64(a))
	binary.BigEndian.PutUint64(buf[8:], uint64(b))
	return buf
}

func decodePairKey(buf []byte) (int64, int64, bool) {
	if len(buf) != 16 {
		return 0, 0, false
	}
	return int64(binary.BigEndian.Uint64(buf[:8])), int64(binary.BigEndian.Uint64(buf[8:])), true
}

func u64Value(v uint64) []byte {
	buf := make([]byte, 8)
	binary.BigEndian.PutUint64(buf, v)
	return buf
}

func decodeU64Value(buf []byte) (uint64, bool) {
	if len(buf) != 8 {
		return 0, false
	}
	return binary.BigEndian.Uint64(buf), true
}

func (st *storeState) load() error {
	return st.db.View(func(tx *bolt.Tx) error {
		if b := tx.Bucket([]byte(bucketPeers)); b != nil {
			if err := b.ForEach(func(k, v []byte) error {
				key, ok := decodePeerKey(k)
				if !ok {
					return nil
				}
				var p Peer
				if err := json.Unmarshal(v, &p); err != nil {
					return fmt.Errorf("decode peer %x: %w", k, err)
				}
				p.Key = key
				st.peers[key] = p
				return nil
			}); err != nil {
				return err
			}
		}
		if b := tx.Bucket([]byte(bucketStates)); b != nil {
			if err := b.ForEach(func(k, v []byte) error {
				raw, ok := decodeU64Value(k)
				if !ok {
					return nil
				}
				var state updatesState
				if err := json.Unmarshal(v, &state); err != nil {
					return fmt.Errorf("decode update state: %w", err)
				}
				st.states[int64(raw)] = state
				return nil
			}); err != nil {
				return err
			}
		}
		if b := tx.Bucket([]byte(bucketChannelPts)); b != nil {
			if err := b.ForEach(func(k, v []byte) error {
				userID, channelID, ok := decodePairKey(k)
				raw, ok2 := decodeU64Value(v)
				if !ok || !ok2 {
					return nil
				}
				st.channelPts[channelPtsKey{UserID: userID, ChannelID: channelID}] = int(int64(raw))
				return nil
			}); err != nil {
				return err
			}
		}
		if b := tx.Bucket([]byte(bucketChannelHashes)); b != nil {
			if err := b.ForEach(func(k, v []byte) error {
				userID, target, ok := decodePairKey(k)
				raw, ok2 := decodeU64Value(v)
				if !ok || !ok2 {
					return nil
				}
				st.channelHashes[accessKey{UserID: userID, Target: target}] = int64(raw)
				return nil
			}); err != nil {
				return err
			}
		}
		if b := tx.Bucket([]byte(bucketUserHashes)); b != nil {
			if err := b.ForEach(func(k, v []byte) error {
				userID, target, ok := decodePairKey(k)
				raw, ok2 := decodeU64Value(v)
				if !ok || !ok2 {
					return nil
				}
				st.userHashes[accessKey{UserID: userID, Target: target}] = int64(raw)
				return nil
			}); err != nil {
				return err
			}
		}
		return nil
	})
}
