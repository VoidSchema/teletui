// typing.go maps Telegram chat activity actions and forwards incoming typing state to the UI.
package telegram

import (
	"context"
	"fmt"
	"time"

	"github.com/gotd/td/tg"
)

// typingEvent is queued by update handlers and converted on the Bridge actor.
type typingEvent struct {
	peer      PeerKey
	senderKey PeerKey
	senderID  int64
	action    string
	active    bool
	entities  tg.Entities
}

func typingActionName(action tg.SendMessageActionClass) (string, bool) {
	switch action.(type) {
	case *tg.SendMessageTypingAction:
		return "typing", true
	case *tg.SendMessageCancelAction:
		return "cancel", true
	case *tg.SendMessageRecordAudioAction:
		return "record_audio", true
	case *tg.SendMessageRecordVideoAction:
		return "record_video", true
	case *tg.SendMessageRecordRoundAction:
		return "record_round", true
	case *tg.SendMessageUploadAudioAction:
		return "upload_audio", true
	case *tg.SendMessageUploadPhotoAction:
		return "upload_photo", true
	case *tg.SendMessageUploadDocumentAction:
		return "upload_document", true
	case *tg.SendMessageUploadVideoAction:
		return "upload_video", true
	case *tg.SendMessageUploadRoundAction:
		return "upload_round", true
	case *tg.SendMessageGeoLocationAction:
		return "geo_location", true
	case *tg.SendMessageChooseContactAction:
		return "choose_contact", true
	case *tg.SendMessageChooseStickerAction:
		return "choose_sticker", true
	case *tg.SendMessageGamePlayAction:
		return "game_play", true
	case *tg.SendMessageHistoryImportAction:
		return "history_import", true
	default:
		return "", false
	}
}

func typingActionRequest(name string) (tg.SendMessageActionClass, error) {
	switch name {
	case "typing", "":
		return &tg.SendMessageTypingAction{}, nil
	case "cancel":
		return &tg.SendMessageCancelAction{}, nil
	case "record_audio":
		return &tg.SendMessageRecordAudioAction{}, nil
	case "record_video":
		return &tg.SendMessageRecordVideoAction{}, nil
	case "record_round":
		return &tg.SendMessageRecordRoundAction{}, nil
	case "upload_audio":
		return &tg.SendMessageUploadAudioAction{}, nil
	case "upload_photo":
		return &tg.SendMessageUploadPhotoAction{}, nil
	case "upload_document":
		return &tg.SendMessageUploadDocumentAction{}, nil
	case "upload_video":
		return &tg.SendMessageUploadVideoAction{}, nil
	case "upload_round":
		return &tg.SendMessageUploadRoundAction{}, nil
	case "geo_location":
		return &tg.SendMessageGeoLocationAction{}, nil
	case "choose_contact":
		return &tg.SendMessageChooseContactAction{}, nil
	case "choose_sticker":
		return &tg.SendMessageChooseStickerAction{}, nil
	default:
		return nil, fmt.Errorf("telegram: unsupported typing action %q", name)
	}
}

func (a *actor) startTyping(r reqSetTyping) {
	action, err := typingActionRequest(r.action)
	if err != nil {
		r.reply <- err
		return
	}
	ctx, cancel := context.WithTimeout(r.ctx, rpcTimeout)
	if _, ok := a.resolvePeer(ctx, r.peer); !ok {
		cancel()
		r.reply <- fmt.Errorf("%w: %s", ErrUnknownPeer, r.peer)
		return
	}
	input, err := inputPeerFor(r.peer, a.peers)
	if err != nil {
		cancel()
		r.reply <- err
		return
	}
	go func() {
		defer cancel()
		_, err := a.b.api.MessagesSetTyping(ctx, &tg.MessagesSetTypingRequest{Peer: input, Action: action})
		a.b.postComp(compSetTyping{ctx: ctx, peer: r.peer, reply: r.reply, err: err})
	}()
}

func (a *actor) finishTyping(c compSetTyping) {
	if c.err != nil {
		a.b.log.Warn("set typing failed", "peer", c.peer.String(), "error", c.err)
	}
	c.reply <- c.err
}

func (a *actor) handleTyping(ev typingEvent) {
	if ev.peer == (PeerKey{}) {
		return
	}
	if ev.senderKey.Type == PeerUser && a.selfID != 0 && ev.senderKey.ID == a.selfID {
		return
	}
	collected := make(map[PeerKey]Peer)
	collectEntities(ev.entities, collected)
	a.mergeCollected(collected)

	ctx, cancel := context.WithTimeout(a.b.baseCtx, 2*time.Second)
	_, _ = a.resolvePeer(ctx, ev.peer)
	if ev.senderKey != (PeerKey{}) {
		_, _ = a.resolvePeer(ctx, ev.senderKey)
	}
	cancel()

	name := ""
	if ev.senderKey != (PeerKey{}) {
		if p, ok := a.peers[ev.senderKey]; ok {
			name = p.Title
			if name == "" && p.Username != "" {
				name = "@" + p.Username
			}
		}
		if name == "" {
			name = peerTitle(a.peers, ev.senderKey)
		}
	}
	if name == "" {
		name = "Someone"
	}
	a.b.sink.Typing(a.b.baseCtx, TypingEvent{
		Peer:       ev.peer,
		SenderID:   ev.senderID,
		SenderName: name,
		Action:     ev.action,
		Active:     ev.active,
	})
}
