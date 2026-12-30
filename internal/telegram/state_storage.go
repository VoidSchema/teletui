// state_storage.go adapts the actor-owned Store to gotd's update state and access-hash interfaces.
package telegram

import (
	"context"
	"fmt"

	"github.com/gotd/td/telegram/updates"
)

var (
	_ updates.StateStorage        = (*Store)(nil)
	_ updates.ChannelAccessHasher = (*Store)(nil)
	_ updates.UserAccessHasher    = (*Store)(nil)
)

// GetState returns the stored update state for userID.
func (s *Store) GetState(ctx context.Context, userID int64) (updates.State, bool, error) {
	type result struct {
		state updatesState
		found bool
	}
	out := make(chan result, 1)
	if err := s.do(ctx, func(st *storeState) {
		state, ok := st.states[userID]
		out <- result{state: state, found: ok}
	}); err != nil {
		return updates.State{}, false, err
	}
	select {
	case r := <-out:
		if !r.found {
			return updates.State{}, false, nil
		}
		return updates.State{
			Pts:  r.state.Pts,
			Qts:  r.state.Qts,
			Date: r.state.Date,
			Seq:  r.state.Seq,
		}, true, nil
	case <-ctx.Done():
		return updates.State{}, false, ctx.Err()
	}
}

// SetState replaces the stored update state for userID.
func (s *Store) SetState(ctx context.Context, userID int64, state updates.State) error {
	return s.do(ctx, func(st *storeState) {
		st.states[userID] = updatesState{Pts: state.Pts, Qts: state.Qts, Date: state.Date, Seq: state.Seq}
		st.dirtyStates[userID] = struct{}{}
	})
}

func (s *Store) mutateState(ctx context.Context, userID int64, update func(*updatesState)) error {
	out := make(chan error, 1)
	if err := s.do(ctx, func(st *storeState) {
		state, ok := st.states[userID]
		if !ok {
			out <- fmt.Errorf("telegram: no update state for user %d", userID)
			return
		}
		update(&state)
		st.states[userID] = state
		st.dirtyStates[userID] = struct{}{}
		out <- nil
	}); err != nil {
		return err
	}
	select {
	case err := <-out:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// SetPts updates the pts of an existing state.
func (s *Store) SetPts(ctx context.Context, userID int64, pts int) error {
	return s.mutateState(ctx, userID, func(state *updatesState) { state.Pts = pts })
}

// SetQts updates the qts of an existing state.
func (s *Store) SetQts(ctx context.Context, userID int64, qts int) error {
	return s.mutateState(ctx, userID, func(state *updatesState) { state.Qts = qts })
}

// SetDate updates the date of an existing state.
func (s *Store) SetDate(ctx context.Context, userID int64, date int) error {
	return s.mutateState(ctx, userID, func(state *updatesState) { state.Date = date })
}

// SetSeq updates the seq of an existing state.
func (s *Store) SetSeq(ctx context.Context, userID int64, seq int) error {
	return s.mutateState(ctx, userID, func(state *updatesState) { state.Seq = seq })
}

// SetDateSeq updates the date and seq of an existing state.
func (s *Store) SetDateSeq(ctx context.Context, userID int64, date, seq int) error {
	return s.mutateState(ctx, userID, func(state *updatesState) {
		state.Date = date
		state.Seq = seq
	})
}

// GetChannelPts returns the stored pts for a channel.
func (s *Store) GetChannelPts(ctx context.Context, userID, channelID int64) (int, bool, error) {
	type result struct {
		pts   int
		found bool
	}
	out := make(chan result, 1)
	if err := s.do(ctx, func(st *storeState) {
		pts, ok := st.channelPts[channelPtsKey{UserID: userID, ChannelID: channelID}]
		out <- result{pts: pts, found: ok}
	}); err != nil {
		return 0, false, err
	}
	select {
	case r := <-out:
		return r.pts, r.found, nil
	case <-ctx.Done():
		return 0, false, ctx.Err()
	}
}

// SetChannelPts stores the pts for a channel and records the channel for tracking.
func (s *Store) SetChannelPts(ctx context.Context, userID, channelID int64, pts int) error {
	key := channelPtsKey{UserID: userID, ChannelID: channelID}
	return s.do(ctx, func(st *storeState) {
		st.channelPts[key] = pts
		st.dirtyChannelPts[key] = struct{}{}
	})
}

// ForEachChannels invokes f for every tracked channel of userID.
func (s *Store) ForEachChannels(ctx context.Context, userID int64, f func(ctx context.Context, channelID int64, pts int) error) error {
	type entry struct {
		channelID int64
		pts       int
	}
	out := make(chan []entry, 1)
	if err := s.do(ctx, func(st *storeState) {
		entries := make([]entry, 0)
		for key, pts := range st.channelPts {
			if key.UserID == userID {
				entries = append(entries, entry{channelID: key.ChannelID, pts: pts})
			}
		}
		out <- entries
	}); err != nil {
		return err
	}
	var entries []entry
	select {
	case entries = <-out:
	case <-ctx.Done():
		return ctx.Err()
	}
	for _, e := range entries {
		if err := f(ctx, e.channelID, e.pts); err != nil {
			return err
		}
	}
	return nil
}

// SetChannelAccessHash stores a channel access hash for the updates manager.
func (s *Store) SetChannelAccessHash(ctx context.Context, userID, channelID, accessHash int64) error {
	key := accessKey{UserID: userID, Target: channelID}
	return s.do(ctx, func(st *storeState) {
		if st.channelHashes[key] == accessHash {
			return
		}
		st.channelHashes[key] = accessHash
		st.dirtyChannelHashes[key] = struct{}{}
		// Keep the peer cache usable for sending without waiting for a dialog refresh.
		st.putPeer(Peer{Key: PeerKey{Type: PeerChannel, ID: channelID}, AccessHash: accessHash})
	})
}

// GetChannelAccessHash returns a stored channel access hash.
func (s *Store) GetChannelAccessHash(ctx context.Context, userID, channelID int64) (int64, bool, error) {
	type result struct {
		hash  int64
		found bool
	}
	out := make(chan result, 1)
	if err := s.do(ctx, func(st *storeState) {
		hash, ok := st.channelHashes[accessKey{UserID: userID, Target: channelID}]
		out <- result{hash: hash, found: ok}
	}); err != nil {
		return 0, false, err
	}
	select {
	case r := <-out:
		return r.hash, r.found, nil
	case <-ctx.Done():
		return 0, false, ctx.Err()
	}
}

// SetUserAccessHash stores a user access hash for the updates manager's short-update checks.
func (s *Store) SetUserAccessHash(ctx context.Context, userID, targetUserID, accessHash int64) error {
	key := accessKey{UserID: userID, Target: targetUserID}
	return s.do(ctx, func(st *storeState) {
		if st.userHashes[key] == accessHash {
			return
		}
		st.userHashes[key] = accessHash
		st.dirtyUserHashes[key] = struct{}{}
		st.putPeer(Peer{Key: PeerKey{Type: PeerUser, ID: targetUserID}, AccessHash: accessHash})
	})
}

// GetUserAccessHash returns a stored user access hash.
func (s *Store) GetUserAccessHash(ctx context.Context, userID, targetUserID int64) (int64, bool, error) {
	type result struct {
		hash  int64
		found bool
	}
	out := make(chan result, 1)
	if err := s.do(ctx, func(st *storeState) {
		hash, ok := st.userHashes[accessKey{UserID: userID, Target: targetUserID}]
		out <- result{hash: hash, found: ok}
	}); err != nil {
		return 0, false, err
	}
	select {
	case r := <-out:
		return r.hash, r.found, nil
	case <-ctx.Done():
		return 0, false, ctx.Err()
	}
}
