// handlers.go registers gotd update handlers that hand new and edited messages to the Bridge actor.
package telegram

import (
	"context"

	"github.com/gotd/td/tg"
)

// messageEvent is queued by update handlers and converted on the Bridge actor.
type messageEvent struct {
	message  *tg.Message
	entities tg.Entities
	edited   bool
}

// selfEvent records the logged-in user for sender attribution and outbound messages.
type selfEvent struct {
	user *tg.User
}

func (b *Bridge) registerDispatcher(d tg.UpdateDispatcher) {
	enqueue := func(ctx context.Context, e tg.Entities, mc tg.MessageClass, edited bool) error {
		m, ok := mc.(*tg.Message)
		if !ok || m == nil {
			return nil
		}
		return b.postEvent(ctx, messageEvent{message: m, entities: e, edited: edited})
	}
	d.OnNewMessage(func(ctx context.Context, e tg.Entities, u *tg.UpdateNewMessage) error {
		if u == nil {
			return nil
		}
		return enqueue(ctx, e, u.Message, false)
	})
	d.OnNewChannelMessage(func(ctx context.Context, e tg.Entities, u *tg.UpdateNewChannelMessage) error {
		if u == nil {
			return nil
		}
		return enqueue(ctx, e, u.Message, false)
	})
	d.OnEditMessage(func(ctx context.Context, e tg.Entities, u *tg.UpdateEditMessage) error {
		if u == nil {
			return nil
		}
		return enqueue(ctx, e, u.Message, true)
	})
	d.OnEditChannelMessage(func(ctx context.Context, e tg.Entities, u *tg.UpdateEditChannelMessage) error {
		if u == nil {
			return nil
		}
		return enqueue(ctx, e, u.Message, true)
	})

	enqueueTyping := func(ctx context.Context, e tg.Entities, peer PeerKey, from tg.PeerClass, action tg.SendMessageActionClass) error {
		name, ok := typingActionName(action)
		if !ok {
			return nil
		}
		senderKey, ok := peerKeyFromPeer(from)
		if !ok {
			senderKey = peer
		}
		return b.postEvent(ctx, typingEvent{
			peer:      peer,
			senderKey: senderKey,
			senderID:  senderKey.ID,
			action:    name,
			active:    name != "cancel",
			entities:  e,
		})
	}
	d.OnUserTyping(func(ctx context.Context, e tg.Entities, u *tg.UpdateUserTyping) error {
		if u == nil || u.UserID == 0 {
			return nil
		}
		peer := PeerKey{Type: PeerUser, ID: u.UserID}
		from := tg.PeerClass(&tg.PeerUser{UserID: u.UserID})
		return enqueueTyping(ctx, e, peer, from, u.Action)
	})
	d.OnChatUserTyping(func(ctx context.Context, e tg.Entities, u *tg.UpdateChatUserTyping) error {
		if u == nil || u.ChatID == 0 {
			return nil
		}
		peer := PeerKey{Type: PeerChat, ID: u.ChatID}
		return enqueueTyping(ctx, e, peer, u.FromID, u.Action)
	})
	d.OnChannelUserTyping(func(ctx context.Context, e tg.Entities, u *tg.UpdateChannelUserTyping) error {
		if u == nil || u.ChannelID == 0 {
			return nil
		}
		peer := PeerKey{Type: PeerChannel, ID: u.ChannelID}
		return enqueueTyping(ctx, e, peer, u.FromID, u.Action)
	})
}
