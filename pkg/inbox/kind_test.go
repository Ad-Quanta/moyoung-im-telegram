package inbox

import (
	"testing"

	"go.mau.fi/mautrix-telegram/pkg/gotd/tg"
)

func TestMessageKindOf(t *testing.T) {
	for _, test := range []struct {
		name    string
		message tg.MessageClass
		want    MessageKind
	}{
		{"文本", &tg.Message{Message: "你好"}, MessageKindText},
		{"带网页预览的文本", &tg.Message{Message: "链接", Media: &tg.MessageMediaWebPage{}}, MessageKindText},
		{"带说明的图片", &tg.Message{Message: "说明", Media: &tg.MessageMediaPhoto{Photo: &tg.Photo{}}}, MessageKindImage},
		{"语音", &tg.Message{Media: &tg.MessageMediaDocument{Voice: true, Document: &tg.Document{Attributes: []tg.DocumentAttributeClass{&tg.DocumentAttributeAudio{Voice: true}}}}}, MessageKindAudio},
		{"带说明的视频", &tg.Message{Message: "说明", Media: &tg.MessageMediaDocument{Video: true}}, MessageKindUnknown},
		{"带说明的文件", &tg.Message{Message: "说明", Media: &tg.MessageMediaDocument{Document: &tg.Document{MimeType: "image/png"}}}, MessageKindUnknown},
		{"服务消息", &tg.MessageService{}, MessageKindUnknown},
		{"投票", &tg.Message{Message: "说明", Media: &tg.MessageMediaPoll{}}, MessageKindUnknown},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := MessageKindOf(test.message); got != test.want {
				t.Fatalf("消息类型为 %q，预期 %q", got, test.want)
			}
		})
	}
}
