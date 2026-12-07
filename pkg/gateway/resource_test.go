package gateway

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAcquireSlotRejectsFullGateway(t *testing.T) {
	slots := make(chan struct{}, 1)
	first := httptest.NewRecorder()
	if !acquireSlot(first, slots) {
		t.Fatal("有剩余名额时应接受请求")
	}

	// 名额已满时直接拒绝，释放后可接受下一次请求。
	second := httptest.NewRecorder()
	if acquireSlot(second, slots) || second.Code != http.StatusTooManyRequests || second.Header().Get("Retry-After") == "" {
		t.Fatalf("满载时应返回带重试时间的 429，响应为 %d", second.Code)
	}
	<-slots
	if !acquireSlot(httptest.NewRecorder(), slots) {
		t.Fatal("释放后应恢复接收请求")
	}
}
