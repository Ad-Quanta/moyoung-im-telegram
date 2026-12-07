// Package gateway 管理独立于 Matrix 的 Telegram 用户授权和连接。
package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.mau.fi/mautrix-telegram/pkg/gotd/exchange"
	"go.mau.fi/mautrix-telegram/pkg/gotd/telegram"
	"go.mau.fi/mautrix-telegram/pkg/gotd/telegram/auth"
	"go.mau.fi/mautrix-telegram/pkg/gotd/telegram/auth/qrlogin"
	"go.mau.fi/mautrix-telegram/pkg/gotd/telegram/updates"
	"go.mau.fi/mautrix-telegram/pkg/gotd/tg"
	"go.mau.fi/mautrix-telegram/pkg/gotd/tgerr"
	"go.mau.fi/mautrix-telegram/pkg/inbox"
	"go.uber.org/zap"
)

const (
	pairing               = "PAIRING"
	waitingInput          = "WAITING_INPUT"
	connected             = "CONNECTED"
	reconnecting          = "RECONNECTING"
	disconnected          = "DISCONNECTED"
	failed                = "ERROR"
	loginTimeout          = 10 * time.Minute
	initialReconnectDelay = 5 * time.Second
	maxReconnectDelay     = 2 * time.Minute
	mediaConcurrency      = 4
	sendConcurrency       = 8
)

var bindingIDPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// Config 定义独立 Telegram 服务所需的协议参数及本地授权卷。
type Config struct {
	APIID       int
	APIHash     string
	DataDir     string
	Token       string
	RouterURL   string
	RouterToken string
}

// Profile 记录 Telegram 登录身份和首次进入 CONNECTED 的时间。重连沿用同一时间。
type Profile struct {
	UserID      string    `json:"user_id"`
	DisplayName string    `json:"display_name"`
	Phone       string    `json:"phone,omitempty"`
	ConnectedAt time.Time `json:"connected_at"`
}

// Status 是 Router 轮询扫码流程时读取的绑定快照。
type Status struct {
	BindingID   string    `json:"binding_id"`
	State       string    `json:"state"`
	QR          string    `json:"qr,omitempty"`
	QRExpiresAt time.Time `json:"qr_expires_at,omitzero"`
	Profile     *Profile  `json:"profile,omitempty"`
}

type passwordAttempt struct {
	value  string
	result chan error
}

type account struct {
	dir              string
	ctx              context.Context
	cancel           context.CancelFunc
	done             chan struct{}
	passwords        chan passwordAttempt
	logoutMu         sync.Mutex
	mu               sync.Mutex
	status           Status
	client           *telegram.Client
	events           chan inbox.Event
	lastQueueWarning time.Time
	droppedEvents    int
}

func (a *account) snapshot() Status {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.status
}

func (a *account) setState(state string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.status.State == disconnected {
		return
	}
	a.status.State = state
	if state != pairing {
		a.status.QR = ""
		a.status.QRExpiresAt = time.Time{}
	}
}

// Service 按绑定管理各自的协议连接。数据卷由单个 Gateway 实例使用。
type Service struct {
	ctx        context.Context
	cfg        Config
	mu         sync.Mutex
	accounts   map[string]*account
	workers    sync.WaitGroup
	stopping   bool
	publisher  *eventPublisher
	mediaSlots chan struct{}
	sendSlots  chan struct{}
}

// New 恢复此前授权成功的账号，扫码中断的目录留待相同绑定重新发起扫码。
func New(ctx context.Context, cfg Config) (*Service, error) {
	if cfg.APIID <= 0 || cfg.APIHash == "" || cfg.Token == "" || cfg.DataDir == "" {
		return nil, errors.New("必须配置 Telegram API ID、API Hash、内网令牌和授权卷目录")
	}
	publisher, err := newEventPublisher(cfg.RouterURL, cfg.RouterToken)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(cfg.DataDir, 0700); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(cfg.DataDir)
	if err != nil {
		return nil, err
	}
	saved := make(map[string]*Profile)
	for _, entry := range entries {
		if !entry.IsDir() || !bindingIDPattern.MatchString(entry.Name()) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(cfg.DataDir, entry.Name(), "profile.json"))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		var profile Profile
		if err := json.Unmarshal(data, &profile); err != nil {
			return nil, fmt.Errorf("读取绑定 %s 的资料: %w", entry.Name(), err)
		}
		if profile.UserID == "" || profile.ConnectedAt.IsZero() {
			return nil, fmt.Errorf("绑定 %s 的资料不完整", entry.Name())
		}
		saved[entry.Name()] = &profile
	}
	service := &Service{ctx: ctx, cfg: cfg, accounts: make(map[string]*account), publisher: publisher, mediaSlots: make(chan struct{}, mediaConcurrency), sendSlots: make(chan struct{}, sendConcurrency)}
	for id, profile := range saved {
		service.launch(id, profile)
	}
	return service, nil
}

func (s *Service) launch(id string, profile *Profile) *account {
	ctx, cancel := context.WithCancel(s.ctx)
	a := &account{
		dir: filepath.Join(s.cfg.DataDir, id), ctx: ctx, cancel: cancel,
		done: make(chan struct{}), passwords: make(chan passwordAttempt), events: make(chan inbox.Event, eventQueueSize),
		status: Status{BindingID: id, State: pairing, Profile: profile},
	}
	if profile != nil {
		a.status.State = reconnecting
	}
	s.accounts[id] = a
	s.workers.Go(func() {
		defer close(a.done)
		defer cancel()
		publisherDone := make(chan struct{})
		go func() { defer close(publisherDone); s.publisher.drain(a.ctx, a.events) }()
		s.run(a)
		cancel()
		<-publisherDone
		// 绑定结束后释放积压事件和队列缓冲区。状态快照仍可供 Router 查询。
		a.mu.Lock()
		a.events = nil
		a.mu.Unlock()
	})
	return a
}

func (s *Service) run(a *account) {
	// 进程重启时分散已保存账号的首次拨号。新扫码绑定立即发起。
	if a.snapshot().Profile != nil && !waitDelay(a.ctx, rand.N(15*time.Second)) {
		return
	}
	reconnectDelay := initialReconnectDelay
	dispatcher := tg.NewUpdateDispatcher()
	scanned := make(chan struct{}, 1)
	dispatcher.OnLoginToken(func(context.Context, tg.Entities, *tg.UpdateLoginToken) error {
		select {
		case scanned <- struct{}{}:
		default:
		}
		return nil
	})
	dispatcher.OnNewMessage(func(_ context.Context, entities tg.Entities, update *tg.UpdateNewMessage) error {
		a.acceptMessage(entities, update.Message)
		return nil
	})
	dispatcher.OnNewChannelMessage(func(_ context.Context, entities tg.Entities, update *tg.UpdateNewChannelMessage) error {
		a.acceptMessage(entities, update.Message)
		return nil
	})
	// 同一绑定重连复用内存游标，首次启动从 Telegram 当前游标开始。
	updateManager := updates.New(updates.Config{
		Handler: dispatcher,
		OnDiffTooLong: func(context.Context, int) error {
			slog.Warn("Telegram 更新差量超限", "binding_id", a.snapshot().BindingID)
			return nil
		},
		OnChannelTooLong: func(channelID int64) error {
			slog.Warn("Telegram 频道更新差量超限", "binding_id", a.snapshot().BindingID, "channel_id", channelID)
			return nil
		},
	})
	for {
		if a.ctx.Err() != nil {
			return
		}

		client := telegram.NewClient(s.cfg.APIID, s.cfg.APIHash, telegram.Options{
			SessionStorage: sessionFile(filepath.Join(a.dir, "session.json")),
			UpdateHandler:  updateManager,
			Device:         telegram.DeviceConfig{DeviceModel: "MoYoung Telegram Gateway"},
			Logger:         zap.NewNop(),
		})
		loginCtx, stopLogin := context.WithTimeout(a.ctx, loginTimeout)
		timeout := context.AfterFunc(loginCtx, func() {
			if a.snapshot().Profile == nil {
				a.cancel()
			}
		})
		var readyAt time.Time
		err := client.Run(a.ctx, func(ctx context.Context) error {
			if a.snapshot().Profile == nil {
				// 授权前收到的扫码更新只用于推进登录流程。
				auth, err := client.Auth().Status(loginCtx)
				if err != nil {
					return err
				}
				if !auth.Authorized {
					if err := a.authorize(loginCtx, client, scanned); err != nil {
						return err
					}
				}
			}
			checkCtx, cancelCheck := context.WithTimeout(ctx, 20*time.Second)
			user, err := client.Self(checkCtx)
			cancelCheck()
			if err != nil {
				return err
			}
			profile := a.snapshot().Profile
			userID := strconv.FormatInt(user.ID, 10)
			if profile == nil {
				profile = &Profile{UserID: userID, DisplayName: strings.TrimSpace(user.FirstName + " " + user.LastName), Phone: user.Phone}
				if profile.DisplayName == "" {
					profile.DisplayName = user.Username
				}
			} else if profile.UserID != userID {
				return errors.New("恢复的 Telegram 账号与绑定身份不一致")
			}
			timeout()
			stopLogin()
			updateCtx, cancelUpdates := context.WithCancel(ctx)
			defer cancelUpdates()
			var profileErr error
			err = updateManager.Run(updateCtx, client.API(), user.ID, updates.AuthOptions{
				OnStart: func(context.Context) {
					a.mu.Lock()
					defer a.mu.Unlock()
					if a.status.State == disconnected || updateCtx.Err() != nil {
						return
					}
					if profile.ConnectedAt.IsZero() {
						// 更新管理器就绪后才记录首次收件边界，重连继续沿用。
						profile.ConnectedAt = time.Now().UTC()
						if profileErr = a.saveProfile(*profile); profileErr != nil {
							cancelUpdates()
							return
						}
					}
					a.client = client
					a.status = Status{BindingID: a.status.BindingID, State: connected, Profile: profile}
					readyAt = time.Now()
				},
			})
			if profileErr != nil {
				return profileErr
			}
			return err
		})
		timeout()
		stopLogin()
		updateManager.Reset()
		a.mu.Lock()
		a.client = nil
		a.mu.Unlock()
		if a.ctx.Err() != nil || a.snapshot().Profile == nil || auth.IsUnauthorized(err) || errors.Is(err, exchange.ErrKeyFingerprintNotFound) || tgerr.Is(err, "SESSION_REVOKED", "SESSION_EXPIRED", "AUTH_KEY_DUPLICATED", "USER_DEACTIVATED", "USER_DEACTIVATED_BAN") {
			if s.ctx.Err() == nil {
				a.setState(failed)
			}
			if err != nil && s.ctx.Err() == nil {
				slog.Warn("Telegram 连接结束", "binding_id", a.snapshot().BindingID)
			}
			return
		}
		a.setState(reconnecting)
		// 只有稳定运行过一段时间才重置退避，避免连接刚恢复就再次断开时反复快速重建。
		if !readyAt.IsZero() && time.Since(readyAt) >= maxReconnectDelay {
			reconnectDelay = initialReconnectDelay
		}
		delay := min(maxReconnectDelay-reconnectDelay/2, reconnectDelay) + rand.N(reconnectDelay/2+1)
		if floodWait, ok := telegram.AsFloodWait(err); ok {
			delay = max(delay, floodWait)
		}
		if !waitDelay(a.ctx, delay) {
			return
		}
		reconnectDelay = min(maxReconnectDelay, reconnectDelay*2)
	}
}

func (a *account) authorize(ctx context.Context, client *telegram.Client, scanned qrlogin.LoggedIn) error {
	_, err := client.QR().Auth(ctx, scanned, func(_ context.Context, token qrlogin.Token) error {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.status.QR = token.URL()
		a.status.QRExpiresAt = token.Expires()
		return nil
	})
	if !tgerr.Is(err, "SESSION_PASSWORD_NEEDED") {
		return err
	}
	a.setState(waitingInput)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case attempt := <-a.passwords:
			_, err := client.Auth().Password(ctx, attempt.value)
			attempt.result <- err
			if err == nil || !tgerr.Is(err, "PASSWORD_HASH_INVALID") {
				return err
			}
		}
	}
}

// Close 停止协议连接，并等待授权写入完成后退出。
func (s *Service) Close() {
	s.mu.Lock()
	s.stopping = true
	for _, a := range s.accounts {
		a.cancel()
	}
	s.mu.Unlock()
	s.workers.Wait()
}

// acceptMessage 只接收首次 CONNECTED 后的消息。原始时间戳只有秒级精度，
// 绑定所在秒无法区分边界前后的消息，统一从下一秒开始接收。
func (a *account) acceptMessage(entities tg.Entities, msg tg.MessageClass) {
	status := a.snapshot()
	if status.State != connected || status.Profile == nil {
		return
	}
	event, ok := inbox.FromTelegram(status.BindingID, status.Profile.UserID, entities, msg)
	if !ok || !event.SentAt.After(status.Profile.ConnectedAt.Truncate(time.Second)) || a.ctx.Err() != nil {
		return
	}
	a.enqueueEvent(event)
}

// enqueueEvent 为协议更新和已确认的出站消息复用投递队列。
// 队列满时按绑定汇总丢弃数量，每分钟最多记录一次。
func (a *account) enqueueEvent(event inbox.Event) {
	a.mu.Lock()
	if a.ctx.Err() != nil || a.events == nil {
		a.mu.Unlock()
		return
	}
	select {
	case a.events <- event:
		a.mu.Unlock()
	default:
		a.droppedEvents++
		now := time.Now()
		if now.Sub(a.lastQueueWarning) < time.Minute {
			a.mu.Unlock()
			return
		}
		dropped := a.droppedEvents
		a.lastQueueWarning, a.droppedEvents = now, 0
		a.mu.Unlock()
		slog.Warn("Telegram 收件箱投递队列已满", "binding_id", event.BindingID, "dropped_since_last_warning", dropped)
	}
}
