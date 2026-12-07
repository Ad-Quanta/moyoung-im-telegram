package inbox

import (
	"testing"
	"time"

	"go.mau.fi/mautrix-telegram/pkg/gotd/tg"
)

func TestFromTelegramUserMessage(t *testing.T) {
	entities := tg.Entities{Users: map[int64]*tg.User{123: {ID: 123, FirstName: "张", LastName: "三", Username: "zhangsan"}}}
	message := &tg.Message{ID: 8, PeerID: &tg.PeerUser{UserID: 123}, FromID: &tg.PeerUser{UserID: 123}, Date: 1796464800, Message: "你好"}
	event, ok := FromTelegram("binding", "999", entities, message)
	if !ok {
		t.Fatal("应生成消息事件")
	}
	if event.ChatID != "tg:user:123" || event.ExternalID != "user:123:8" {
		t.Fatalf("chat/external id 错误: %+v", event)
	}
	if event.Direction != DirectionIn || event.SenderID != "tg:user:123" || event.Kind != MessageKindText {
		t.Fatalf("消息方向或类型错误: %+v", event)
	}
	if event.Chat == nil || event.Chat.Name != "张 三" || event.Chat.Username != "zhangsan" {
		t.Fatalf("联系人快照错误: %+v", event.Chat)
	}
	if !event.SentAt.Equal(time.Unix(1796464800, 0).UTC()) {
		t.Fatalf("消息时间错误: %s", event.SentAt)
	}
}

func TestFromTelegramChannelAndUnknown(t *testing.T) {
	entities := tg.Entities{Channels: map[int64]*tg.Channel{123: {ID: 123, Title: "公告"}}}
	message := &tg.Message{ID: 9, PeerID: &tg.PeerChannel{ChannelID: 123}, Date: 1796464800, Message: "说明", Media: &tg.MessageMediaDocument{Video: true}}
	event, ok := FromTelegram("binding", "999", entities, message)
	if !ok {
		t.Fatal("应生成频道事件")
	}
	if event.ChatID != "tg:channel:123" || event.Kind != MessageKindUnknown || event.Media != nil {
		t.Fatalf("频道视频事件错误: %+v", event)
	}
	if event.Chat == nil || event.Chat.Name != "公告" {
		t.Fatalf("频道名称错误: %+v", event.Chat)
	}
}

func TestFromTelegramSkipsPlaceholder(t *testing.T) {
	for _, message := range []tg.MessageClass{&tg.MessageEmpty{ID: 7}, &tg.Message{ID: 8, PeerID: &tg.PeerUser{UserID: 0}, Date: 1796464800}} {
		if _, ok := FromTelegram("binding", "999", tg.Entities{}, message); ok {
			t.Fatalf("占位消息不应推送: %T", message)
		}
	}
}
