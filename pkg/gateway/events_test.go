package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"go.mau.fi/mautrix-telegram/pkg/gotd/tg"
	"go.mau.fi/mautrix-telegram/pkg/inbox"
)

func TestEventPublisher(t *testing.T) {
	for _, test := range []struct {
		name     string
		statuses []int
		wantErr  bool
	}{
		{"重试仍发送同一事件", []int{409, 503, 204}, false},
		{"鉴权失败停止重试", []int{401}, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var bodies [][]byte
			// 模拟 Router 在绑定就绪前拒绝接收，以及服务短暂不可用。
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/internal/telegram/events" || r.Header.Get("Authorization") != "Bearer test-token" || r.Header.Get("Content-Type") != "application/json" {
					t.Error("事件请求的路径、方法或请求头不符合协议")
				}
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
				}
				if len(bodies) >= len(test.statuses) {
					t.Error("产生了额外的投递请求")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				bodies = append(bodies, body)
				w.WriteHeader(test.statuses[len(bodies)-1])
			}))
			defer server.Close()
			publisher, err := newEventPublisher(server.URL, "test-token")
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			err = publisher.deliver(ctx, inbox.Event{
				BindingID: "binding", ExternalID: "user:123:8", ChatID: "tg:user:123",
				Kind: inbox.MessageKindUnknown, Direction: inbox.DirectionIn, Body: "说明",
				SenderID: "tg:user:123", SentAt: time.Unix(1796464800, 0).UTC(),
			})
			server.Close() // 等待处理器退出后检查请求记录。
			if (err != nil) != test.wantErr || len(bodies) != len(test.statuses) {
				t.Fatalf("投递结果为 %v，收到 %d 个请求", err, len(bodies))
			}
			var payload map[string]string
			if err := json.Unmarshal(bodies[0], &payload); err != nil {
				t.Fatal(err)
			}
			want := map[string]string{
				"binding_id": "binding", "external_id": "user:123:8", "chat_id": "tg:user:123",
				"msg_kind": "unknown", "direction": string(inbox.DirectionIn), "body": "说明",
				"sender_id": "tg:user:123", "sent_at": time.Unix(1796464800, 0).UTC().Format(time.RFC3339),
			}
			if !reflect.DeepEqual(payload, want) {
				t.Fatalf("事件 JSON 不符合协议: %s", bodies[0])
			}
			for _, body := range bodies[1:] {
				if !bytes.Equal(body, bodies[0]) {
					t.Fatal("重试时修改了事件内容")
				}
			}
		})
	}
}

func TestAcceptMessageUsesFirstConnectedTime(t *testing.T) {
	boundary := time.Unix(1796464800, 500_000_000).UTC()
	binding := &account{
		ctx:    context.Background(),
		events: make(chan inbox.Event, 1),
		status: Status{BindingID: "binding", Profile: &Profile{UserID: "999", ConnectedAt: boundary}},
	}
	for _, test := range []struct {
		name   string
		state  string
		offset int
		queued bool
	}{
		{"未绑定", pairing, 1, false},
		{"绑定前", connected, -1, false},
		{"绑定所在秒", connected, 0, false},
		{"绑定下一秒", connected, 1, true},
		{"重连中", reconnecting, 2, false},
		{"重连后继续使用首次绑定时间", connected, 2, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			binding.status.State = test.state
			binding.acceptMessage(tg.Entities{}, &tg.Message{
				ID: 8, PeerID: &tg.PeerUser{UserID: 123}, Date: int(boundary.Unix()) + test.offset, Message: "你好",
			})
			select {
			case event := <-binding.events:
				if !test.queued || event.ExternalID != "user:123:8" {
					t.Fatalf("收到意外的事件: %+v", event)
				}
			default:
				if test.queued {
					t.Fatal("应有消息进入投递队列")
				}
			}
		})
	}
}
