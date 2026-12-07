package inbox

import (
	"strconv"
	"strings"
	"time"

	"go.mau.fi/mautrix-telegram/pkg/gotd/tg"
)

// FromTelegram 把新消息映射为 Router 事件，忽略没有实际内容的协议占位消息。
func FromTelegram(bindingID, selfID string, entities tg.Entities, message tg.MessageClass) (Event, bool) {
	msg, ok := message.(interface {
		GetID() int
		GetPeerID() tg.PeerClass
		GetFromID() (tg.PeerClass, bool)
		GetDate() int
		GetOut() bool
	})
	if !ok || msg.GetID() <= 0 || msg.GetDate() <= 0 {
		return Event{}, false
	}
	kind, peerID := telegramPeer(msg.GetPeerID())
	if peerID <= 0 {
		return Event{}, false
	}
	chatID := FormatChatID(kind, peerID)
	direction := DirectionIn
	if msg.GetOut() {
		direction = DirectionOut
	}
	sender, _ := msg.GetFromID()
	senderKind, senderPeer := telegramPeer(sender)
	senderID := chatID
	if direction == DirectionOut {
		senderID = "tg:user:" + selfID
	}
	if senderPeer > 0 {
		senderID = FormatChatID(senderKind, senderPeer)
	}
	event := Event{
		BindingID: bindingID, ChatID: chatID,
		ExternalID: string(kind) + ":" + strconv.FormatInt(peerID, 10) + ":" + strconv.Itoa(msg.GetID()),
		Direction:  direction, SenderID: senderID, Kind: MessageKindOf(message), SentAt: time.Unix(int64(msg.GetDate()), 0).UTC(),
		Chat: chatSnapshot(chatID, kind, peerID, entities),
	}
	if msg, ok := message.(*tg.Message); ok {
		event.Body = msg.Message
		event.Media = mediaReference(chatID, msg, event.Kind)
		if event.Media != nil && kind == ChatTypeChannel {
			event.Media.ChannelAccessHash = event.Chat.AccessHash
		}
	}
	return event, true
}

func telegramPeer(peer tg.PeerClass) (ChatType, int64) {
	switch value := peer.(type) {
	case *tg.PeerUser:
		return ChatTypeUser, value.GetUserID()
	case *tg.PeerChat:
		return ChatTypeChat, value.GetChatID()
	case *tg.PeerChannel:
		return ChatTypeChannel, value.GetChannelID()
	default:
		return "", 0
	}
}

func chatSnapshot(chatID string, kind ChatType, peerID int64, entities tg.Entities) *Chat {
	chat := &Chat{ChatID: chatID, Type: kind}
	switch kind {
	case ChatTypeUser:
		user := entities.Users[peerID]
		if user != nil && !user.Min {
			chat.AccessHash, _ = user.GetAccessHash()
			chat.Name = strings.TrimSpace(user.FirstName + " " + user.LastName)
			chat.Username = user.Username
			if chat.Name == "" {
				chat.Name = chat.Username
			}
		}
	case ChatTypeChat:
		if group := entities.Chats[peerID]; group != nil {
			chat.Name = group.Title
		}
	case ChatTypeChannel:
		if channel := entities.Channels[peerID]; channel != nil {
			chat.Name = channel.Title
			if !channel.Min {
				chat.AccessHash, _ = channel.GetAccessHash()
			}
		}
	}
	// 缺少名称时留空，避免简略更新覆盖 Router 里已有的名称。
	return chat
}

func mediaReference(chatID string, msg *tg.Message, kind MessageKind) *Media {
	media := &Media{ChatID: chatID, MessageID: int64(msg.ID)}
	switch kind {
	case MessageKindImage:
		photoMedia, ok := msg.Media.(*tg.MessageMediaPhoto)
		if !ok || photoMedia == nil {
			return nil
		}
		photo, ok := photoMedia.Photo.(*tg.Photo)
		if !ok || photo == nil {
			return nil
		}
		media.MimeType = "image/jpeg"
		media.FileReference = photo.FileReference
		for _, size := range photo.Sizes {
			switch size := size.(type) {
			case *tg.PhotoSize:
				if int64(size.Size) > media.Size {
					media.Size, media.Width, media.Height = int64(size.Size), size.W, size.H
				}
			case *tg.PhotoSizeProgressive:
				for _, prefix := range size.Sizes {
					if int64(prefix) > media.Size {
						media.Size, media.Width, media.Height = int64(prefix), size.W, size.H
					}
				}
			}
		}
	case MessageKindAudio:
		docMedia, ok := msg.Media.(*tg.MessageMediaDocument)
		if !ok || docMedia == nil {
			return nil
		}
		doc, ok := docMedia.Document.(*tg.Document)
		if !ok || doc == nil {
			return nil
		}
		media.MimeType, media.Size, media.FileReference = doc.MimeType, doc.Size, doc.FileReference
		for _, attr := range doc.Attributes {
			switch attr := attr.(type) {
			case *tg.DocumentAttributeAudio:
				media.DurationMs = attr.Duration * 1000
			case *tg.DocumentAttributeFilename:
				media.Filename = attr.FileName
			}
		}
	default:
		return nil
	}
	return media
}
