// convert.go translates gotd Telegram objects into the UI-facing domain types.
package telegram

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/gotd/td/tg"
)

// ErrUnknownPeer reports that a peer is missing from the cache or has no usable access hash.
var ErrUnknownPeer = errors.New("telegram: unknown peer access hash")

func mergePeer(peers map[PeerKey]Peer, p Peer) {
	if p.Key.ID == 0 || p.Key.Type == 0 {
		return
	}
	if old, ok := peers[p.Key]; ok {
		if p.AccessHash == 0 {
			p.AccessHash = old.AccessHash
		}
		if p.Title == "" {
			p.Title = old.Title
		}
		if p.Username == "" {
			p.Username = old.Username
		}
	}
	peers[p.Key] = p
}

func peerKeyFromPeer(p tg.PeerClass) (PeerKey, bool) {
	switch v := p.(type) {
	case *tg.PeerUser:
		if v == nil {
			return PeerKey{}, false
		}
		return PeerKey{Type: PeerUser, ID: v.UserID}, true
	case *tg.PeerChat:
		if v == nil {
			return PeerKey{}, false
		}
		return PeerKey{Type: PeerChat, ID: v.ChatID}, true
	case *tg.PeerChannel:
		if v == nil {
			return PeerKey{}, false
		}
		return PeerKey{Type: PeerChannel, ID: v.ChannelID}, true
	default:
		return PeerKey{}, false
	}
}

func userDisplayName(u *tg.User) string {
	if u == nil {
		return ""
	}
	name := strings.TrimSpace(strings.TrimSpace(u.FirstName) + " " + strings.TrimSpace(u.LastName))
	if name != "" {
		return name
	}
	if u.Username != "" {
		return "@" + u.Username
	}
	return fmt.Sprintf("User %d", u.ID)
}

func fallbackTitle(key PeerKey) string {
	switch key.Type {
	case PeerUser:
		return fmt.Sprintf("User %d", key.ID)
	case PeerChat:
		return fmt.Sprintf("Chat %d", key.ID)
	case PeerChannel:
		return fmt.Sprintf("Channel %d", key.ID)
	default:
		return fmt.Sprintf("Peer %d", key.ID)
	}
}

func peerTitle(peers map[PeerKey]Peer, key PeerKey) string {
	if p, ok := peers[key]; ok {
		if p.Title != "" {
			return p.Title
		}
		if p.Username != "" {
			return "@" + p.Username
		}
	}
	return fallbackTitle(key)
}

func collectUsers(users []tg.UserClass, dst map[PeerKey]Peer) {
	for _, uc := range users {
		u, ok := uc.(*tg.User)
		if !ok || u == nil {
			continue
		}
		p := Peer{
			Key:      PeerKey{Type: PeerUser, ID: u.ID},
			Title:    userDisplayName(u),
			Username: u.Username,
		}
		if !u.Min {
			p.AccessHash = u.AccessHash
		}
		mergePeer(dst, p)
	}
}

func collectChats(chats []tg.ChatClass, dst map[PeerKey]Peer) {
	for _, cc := range chats {
		switch c := cc.(type) {
		case *tg.Chat:
			if c == nil {
				continue
			}
			title := strings.TrimSpace(c.Title)
			if title == "" {
				title = fallbackTitle(PeerKey{Type: PeerChat, ID: c.ID})
			}
			mergePeer(dst, Peer{Key: PeerKey{Type: PeerChat, ID: c.ID}, Title: title})
		case *tg.ChatForbidden:
			if c == nil {
				continue
			}
			title := strings.TrimSpace(c.Title)
			if title == "" {
				title = fallbackTitle(PeerKey{Type: PeerChat, ID: c.ID})
			}
			mergePeer(dst, Peer{Key: PeerKey{Type: PeerChat, ID: c.ID}, Title: title})
		case *tg.Channel:
			if c == nil {
				continue
			}
			p := Peer{
				Key:      PeerKey{Type: PeerChannel, ID: c.ID},
				Title:    strings.TrimSpace(c.Title),
				Username: c.Username,
			}
			if p.Title == "" {
				p.Title = fallbackTitle(p.Key)
			}
			if !c.Min {
				p.AccessHash = c.AccessHash
			}
			mergePeer(dst, p)
		case *tg.ChannelForbidden:
			if c == nil {
				continue
			}
			p := Peer{
				Key:        PeerKey{Type: PeerChannel, ID: c.ID},
				Title:      strings.TrimSpace(c.Title),
				AccessHash: c.AccessHash,
			}
			if p.Title == "" {
				p.Title = fallbackTitle(p.Key)
			}
			mergePeer(dst, p)
		}
	}
}

func collectEntities(e tg.Entities, dst map[PeerKey]Peer) {
	users := make([]tg.UserClass, 0, len(e.Users))
	for _, u := range e.Users {
		users = append(users, u)
	}
	collectUsers(users, dst)
	chats := make([]tg.ChatClass, 0, len(e.Chats)+len(e.Channels))
	for _, c := range e.Chats {
		chats = append(chats, c)
	}
	for _, c := range e.Channels {
		chats = append(chats, c)
	}
	collectChats(chats, dst)
}

func collectFromRaw(users []tg.UserClass, chats []tg.ChatClass, dst map[PeerKey]Peer) {
	collectUsers(users, dst)
	collectChats(chats, dst)
}

func inputPeerFor(key PeerKey, peers map[PeerKey]Peer) (tg.InputPeerClass, error) {
	switch key.Type {
	case PeerUser:
		p, ok := peers[key]
		if !ok || p.AccessHash == 0 {
			return nil, fmt.Errorf("%w: user %d", ErrUnknownPeer, key.ID)
		}
		return &tg.InputPeerUser{UserID: key.ID, AccessHash: p.AccessHash}, nil
	case PeerChat:
		return &tg.InputPeerChat{ChatID: key.ID}, nil
	case PeerChannel:
		p, ok := peers[key]
		if !ok || p.AccessHash == 0 {
			return nil, fmt.Errorf("%w: channel %d", ErrUnknownPeer, key.ID)
		}
		return &tg.InputPeerChannel{ChannelID: key.ID, AccessHash: p.AccessHash}, nil
	default:
		return nil, fmt.Errorf("%w: %s", ErrUnknownPeer, key)
	}
}

func messageText(m *tg.Message) string {
	if m == nil {
		return ""
	}
	if strings.TrimSpace(m.Message) != "" {
		return m.Message
	}
	media, ok := m.GetMedia()
	if !ok || media == nil {
		return ""
	}
	switch media.(type) {
	case *tg.MessageMediaPhoto:
		return "[Photo]"
	case *tg.MessageMediaDocument:
		return "[Document]"
	case *tg.MessageMediaGeo:
		return "[Location]"
	case *tg.MessageMediaContact:
		return "[Contact]"
	case *tg.MessageMediaPoll:
		return "[Poll]"
	case *tg.MessageMediaWebPage:
		return "[Web page]"
	case *tg.MessageMediaDice:
		return "[Dice]"
	case *tg.MessageMediaEmpty:
		return ""
	default:
		return "[Media]"
	}
}

func senderInfo(m *tg.Message, peers map[PeerKey]Peer) (int64, string) {
	if m.Post {
		if key, ok := peerKeyFromPeer(m.PeerID); ok {
			return key.ID, peerTitle(peers, key)
		}
	}
	if from, ok := m.GetFromID(); ok && from != nil {
		if key, ok := peerKeyFromPeer(from); ok {
			return key.ID, peerTitle(peers, key)
		}
	}
	if m.Out {
		return 0, "You"
	}
	if key, ok := peerKeyFromPeer(m.PeerID); ok {
		return key.ID, peerTitle(peers, key)
	}
	return 0, ""
}

func messageToDomain(m *tg.Message, peers map[PeerKey]Peer) (Message, bool) {
	if m == nil {
		return Message{}, false
	}
	key, ok := peerKeyFromPeer(m.PeerID)
	if !ok {
		return Message{}, false
	}
	senderID, senderName := senderInfo(m, peers)
	if m.Out && senderName == "" {
		senderName = "You"
	}
	edited := false
	if editDate, ok := m.GetEditDate(); ok && editDate != 0 {
		edited = true
	}
	return Message{
		ID:         m.ID,
		Peer:       key,
		PeerTitle:  peerTitle(peers, key),
		SenderID:   senderID,
		SenderName: senderName,
		Out:        m.Out,
		Date:       time.Unix(int64(m.Date), 0),
		Text:       messageText(m),
		Edited:     edited,
	}, true
}

type dialogsRaw struct {
	dialogs  []tg.DialogClass
	messages []tg.MessageClass
	users    []tg.UserClass
	chats    []tg.ChatClass
}

func extractDialogs(res tg.MessagesDialogsClass) dialogsRaw {
	switch v := res.(type) {
	case *tg.MessagesDialogs:
		if v == nil {
			return dialogsRaw{}
		}
		return dialogsRaw{dialogs: v.Dialogs, messages: v.Messages, users: v.Users, chats: v.Chats}
	case *tg.MessagesDialogsSlice:
		if v == nil {
			return dialogsRaw{}
		}
		return dialogsRaw{dialogs: v.Dialogs, messages: v.Messages, users: v.Users, chats: v.Chats}
	case *tg.MessagesDialogsNotModified:
		return dialogsRaw{}
	default:
		return dialogsRaw{}
	}
}

func previewFor(mc tg.MessageClass, peers map[PeerKey]Peer) (text, from string, date int, ok bool) {
	switch m := mc.(type) {
	case *tg.Message:
		if m == nil {
			return "", "", 0, false
		}
		_, sender := senderInfo(m, peers)
		return messageText(m), sender, m.Date, true
	case *tg.MessageService:
		if m == nil {
			return "", "", 0, false
		}
		return "[Service message]", "", m.Date, true
	default:
		return "", "", 0, false
	}
}

func buildDialogs(raw dialogsRaw, peers map[PeerKey]Peer) []Dialog {
	type msgKey struct {
		peer PeerKey
		id   int
	}
	byKey := make(map[msgKey]tg.MessageClass, len(raw.messages))
	for _, mc := range raw.messages {
		switch m := mc.(type) {
		case *tg.Message:
			if m == nil {
				continue
			}
			if key, ok := peerKeyFromPeer(m.PeerID); ok {
				byKey[msgKey{peer: key, id: m.ID}] = m
			}
		case *tg.MessageService:
			if m == nil {
				continue
			}
			if key, ok := peerKeyFromPeer(m.PeerID); ok {
				byKey[msgKey{peer: key, id: m.ID}] = m
			}
		}
	}

	out := make([]Dialog, 0, len(raw.dialogs))
	for _, dc := range raw.dialogs {
		d, ok := dc.(*tg.Dialog)
		if !ok || d == nil {
			continue
		}
		key, ok := peerKeyFromPeer(d.Peer)
		if !ok {
			continue
		}
		peer := peers[key]
		peer.Key = key
		if peer.Title == "" {
			peer.Title = peerTitle(peers, key)
		}
		dialog := Dialog{
			Peer:          peer,
			Unread:        d.UnreadCount,
			LastMessageID: d.TopMessage,
			Pinned:        d.Pinned,
		}
		if d.UnreadMark && dialog.Unread == 0 {
			dialog.Unread = 1
		}
		if mc, ok := byKey[msgKey{peer: key, id: d.TopMessage}]; ok {
			if text, from, date, ok := previewFor(mc, peers); ok {
				dialog.LastMessage = text
				dialog.LastFrom = from
				if date > 0 {
					dialog.LastDate = time.Unix(int64(date), 0)
				}
			}
		}
		out = append(out, dialog)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Pinned != out[j].Pinned {
			return out[i].Pinned
		}
		if !out[i].LastDate.Equal(out[j].LastDate) {
			return out[i].LastDate.After(out[j].LastDate)
		}
		if out[i].Peer.Title != out[j].Peer.Title {
			return out[i].Peer.Title < out[j].Peer.Title
		}
		return out[i].Peer.Key.ID < out[j].Peer.Key.ID
	})
	return out
}

type historyRaw struct {
	messages []tg.MessageClass
	users    []tg.UserClass
	chats    []tg.ChatClass
}

func extractHistory(res tg.MessagesMessagesClass) (historyRaw, error) {
	switch v := res.(type) {
	case *tg.MessagesMessages:
		if v == nil {
			return historyRaw{}, errors.New("telegram: nil history result")
		}
		return historyRaw{messages: v.Messages, users: v.Users, chats: v.Chats}, nil
	case *tg.MessagesMessagesSlice:
		if v == nil {
			return historyRaw{}, errors.New("telegram: nil history result")
		}
		return historyRaw{messages: v.Messages, users: v.Users, chats: v.Chats}, nil
	case *tg.MessagesChannelMessages:
		if v == nil {
			return historyRaw{}, errors.New("telegram: nil history result")
		}
		return historyRaw{messages: v.Messages, users: v.Users, chats: v.Chats}, nil
	case *tg.MessagesMessagesNotModified:
		return historyRaw{}, nil
	default:
		return historyRaw{}, fmt.Errorf("telegram: unexpected history result %T", res)
	}
}

func buildHistory(key historyKey, raw historyRaw, peers map[PeerKey]Peer) HistoryResult {
	res := HistoryResult{
		Peer:    key.Peer,
		HasMore: len(raw.messages) >= key.Limit,
	}
	for _, mc := range raw.messages {
		m, ok := mc.(*tg.Message)
		if !ok || m == nil {
			continue
		}
		dm, ok := messageToDomain(m, peers)
		if !ok {
			continue
		}
		res.Messages = append(res.Messages, dm)
	}
	slices.Reverse(res.Messages)
	return res
}

func inspectSendUpdates(res tg.UpdatesClass, randomID int64) (id int, msg *tg.Message, date int, users []tg.UserClass, chats []tg.ChatClass) {
	scan := func(updates []tg.UpdateClass) {
		for _, uc := range updates {
			switch u := uc.(type) {
			case *tg.UpdateMessageID:
				if u != nil && (randomID == 0 || u.RandomID == randomID) {
					id = u.ID
				}
			case *tg.UpdateNewMessage:
				if u != nil {
					if m, ok := u.Message.(*tg.Message); ok && m != nil {
						msg = m
						if id == 0 {
							id = m.ID
						}
					}
				}
			case *tg.UpdateNewChannelMessage:
				if u != nil {
					if m, ok := u.Message.(*tg.Message); ok && m != nil {
						msg = m
						if id == 0 {
							id = m.ID
						}
					}
				}
			}
		}
	}
	switch v := res.(type) {
	case *tg.UpdateShortSentMessage:
		if v != nil {
			id = v.ID
			date = v.Date
		}
	case *tg.Updates:
		if v != nil {
			date = v.Date
			users = v.Users
			chats = v.Chats
			scan(v.Updates)
		}
	case *tg.UpdatesCombined:
		if v != nil {
			date = v.Date
			users = v.Users
			chats = v.Chats
			scan(v.Updates)
		}
	case *tg.UpdateShort:
		if v != nil {
			date = v.Date
			if v.Update != nil {
				scan([]tg.UpdateClass{v.Update})
			}
		}
	}
	return id, msg, date, users, chats
}
