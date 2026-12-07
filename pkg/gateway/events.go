package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strings"
	"time"

	"go.mau.fi/mautrix-telegram/pkg/inbox"
)

const (
	eventQueueSize = 1000
	eventAttempts  = 8
)

type eventPublisher struct {
	endpoint string
	token    string
	client   *http.Client
	requests chan struct{}
}

func newEventPublisher(baseURL, token string) (*eventPublisher, error) {
	endpoint, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || endpoint == nil || (endpoint.Scheme != "http" && endpoint.Scheme != "https") || endpoint.Hostname() == "" || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.Fragment != "" || strings.TrimSpace(token) == "" {
		return nil, errors.New("必须配置有效的 Telegram Router HTTP 地址和事件令牌")
	}
	return &eventPublisher{endpoint: endpoint.JoinPath("internal", "telegram", "events").String(), token: token, requests: make(chan struct{}, 16), client: &http.Client{
		Timeout:       5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

// drain 串行投递同一绑定的事件。Router 用绑定和 external_id 幂等处理重试。
func (p *eventPublisher) drain(ctx context.Context, queue <-chan inbox.Event) {
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case event := <-queue:
			if err := p.deliver(ctx, event); err != nil && ctx.Err() == nil {
				slog.Error("Telegram 收件箱事件投递失败", "binding_id", event.BindingID, "external_id", event.ExternalID, "error", err)
			}
		}
	}
}

func (p *eventPublisher) deliver(ctx context.Context, event inbox.Event) error {
	body, err := json.Marshal(event)
	if err != nil {
		return err
	}
	for attempt := range eventAttempts {
		if attempt > 0 {
			// Router 可能尚未轮询到 CONNECTED，保留原事件退避重试。
			delay := min(30*time.Second, time.Second<<(attempt-1))
			if !waitDelay(ctx, delay+rand.N(delay/2)) {
				return ctx.Err()
			}
		}
		var retry bool
		retry, err = p.post(ctx, body)
		if !retry {
			return err
		}
	}
	return err
}

func (p *eventPublisher) post(ctx context.Context, body []byte) (bool, error) {
	// 跨绑定限制投递并发，防止 Router 恢复时同时涌入所有绑定的重试请求。
	select {
	case p.requests <- struct{}{}:
		defer func() { <-p.requests }()
	case <-ctx.Done():
		return false, ctx.Err()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.endpoint, bytes.NewReader(body))
	if err != nil {
		return false, err
	}
	req.Header.Set("Authorization", "Bearer "+p.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.client.Do(req)
	if err != nil {
		return ctx.Err() == nil, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return false, nil
	}
	retry := resp.StatusCode == http.StatusConflict || resp.StatusCode == http.StatusTooEarly || resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500
	return retry, fmt.Errorf("Router 返回 HTTP %d", resp.StatusCode)
}

// waitDelay 在绑定或进程退出时取消退避等待。
func waitDelay(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
