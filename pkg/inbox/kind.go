package inbox

import "go.mau.fi/mautrix-telegram/pkg/gotd/tg"

// MessageKindOf 按 Telegram 消息结构分类，媒体说明文字不会改变附件类型。
func MessageKindOf(message tg.MessageClass) MessageKind {
	msg, ok := message.(*tg.Message)
	if !ok || msg == nil {
		return MessageKindUnknown
	}
	switch media := msg.Media.(type) {
	case nil, *tg.MessageMediaEmpty, *tg.MessageMediaWebPage:
		// 网页预览从属于原始文本消息。
		if msg.Message != "" {
			return MessageKindText
		}
	case *tg.MessageMediaPhoto:
		if _, ok := media.Photo.(*tg.Photo); ok && !media.LivePhoto {
			return MessageKindImage
		}
	case *tg.MessageMediaDocument:
		if media.Video || media.Round {
			return MessageKindUnknown
		}
		if document, ok := media.Document.(*tg.Document); ok {
			for _, attribute := range document.Attributes {
				if _, ok := attribute.(*tg.DocumentAttributeAudio); ok {
					return MessageKindAudio
				}
			}
		}
	}
	return MessageKindUnknown
}
