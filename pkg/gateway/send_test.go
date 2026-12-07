package gateway

import (
	"testing"

	"go.mau.fi/mautrix-telegram/pkg/gotd/tg"
	"go.mau.fi/mautrix-telegram/pkg/inbox"
)

func TestSentTelegramMessage(t *testing.T) {
	peer := &tg.PeerUser{UserID: 12}
	message := sentTelegramMessage(&tg.UpdateShortSentMessage{ID: 4, Date: 100}, peer, "你好", 2)
	event, ok := inbox.FromTelegram("binding", "1", tg.Entities{}, message)
	if !ok || event.Direction != inbox.DirectionOut || event.ExternalID != "user:12:4" {
		t.Fatalf("短回执映射错误: %+v", event)
	}
	// 回执包含其他更新时只选择 random_id 对应的出站消息。
	batch := &tg.UpdatesCombined{Updates: []tg.UpdateClass{
		&tg.UpdateNewMessage{Message: &tg.Message{ID: 8, Out: true}},
		&tg.UpdateMessageID{ID: 4, RandomID: 2},
		&tg.UpdateNewMessage{Message: message},
	}}
	if got := sentTelegramMessage(batch, peer, "你好", 2); got != message {
		t.Fatalf("出站消息定位错误: %+v", got)
	}
	if sentTelegramMessage(batch, peer, "你好", 3) != nil {
		t.Fatal("不匹配的发送请求不应得到回执")
	}
}
