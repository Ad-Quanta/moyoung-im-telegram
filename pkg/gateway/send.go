package gateway

import (
	"context"
	"encoding/json"
	"math/rand/v2"
	"mime"
	"net/http"
	"strings"
	"time"

	"go.mau.fi/mautrix-telegram/pkg/gotd/telegram/uploader"
	"go.mau.fi/mautrix-telegram/pkg/gotd/tg"
	"go.mau.fi/mautrix-telegram/pkg/inbox"
)

// sendMessage 发送绑定当前会话中的文字、图片或录音，返回 Telegram 确认的消息。
func (s *Service) sendMessage(w http.ResponseWriter, r *http.Request) {
	a := s.find(w, r)
	if a == nil {
		if bindingIDPattern.MatchString(r.PathValue("id")) {
			writeError(w, http.StatusNotFound, "绑定不存在")
		}
		return
	}
	if !acquireSlot(w, s.sendSlots) {
		return
	}
	defer func() { <-s.sendSlots }()
	var input struct {
		ChatID     string            `json:"chat_id"`
		AccessHash int64             `json:"access_hash"`
		Kind       inbox.MessageKind `json:"msg_kind"`
		Body       string            `json:"body"`
		Data       []byte            `json:"data"`
		MimeType   string            `json:"mime_type"`
		DurationMs int               `json:"duration_ms"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 28<<20)).Decode(&input); err != nil || len(input.Data) > maxInboxMediaBytes {
		writeError(w, http.StatusBadRequest, "发送载荷无效或过大")
		return
	}
	kind, id, err := inbox.ParseChatID(input.ChatID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的 Telegram 会话")
		return
	}
	a.mu.Lock()
	client, status := a.client, a.status
	a.mu.Unlock()
	if client == nil || status.State != connected || status.Profile == nil {
		writeError(w, http.StatusConflict, "Telegram 连接未就绪")
		return
	}
	// Telegram 时间戳只有秒级精度，在安全的可见边界后才允许发送。
	if time.Now().Unix() <= status.Profile.ConnectedAt.Unix() {
		writeError(w, http.StatusConflict, "Telegram 绑定刚建立，请稍后发送")
		return
	}
	var peer tg.InputPeerClass
	var outputPeer tg.PeerClass
	switch kind {
	case inbox.ChatTypeUser:
		outputPeer = &tg.PeerUser{UserID: id}
		if input.ChatID == "tg:user:"+status.Profile.UserID {
			peer = &tg.InputPeerSelf{}
		} else if input.AccessHash != 0 {
			peer = &tg.InputPeerUser{UserID: id, AccessHash: input.AccessHash}
		}
	case inbox.ChatTypeChat:
		outputPeer = &tg.PeerChat{ChatID: id}
		peer = &tg.InputPeerChat{ChatID: id}
	case inbox.ChatTypeChannel:
		outputPeer = &tg.PeerChannel{ChannelID: id}
		if input.AccessHash != 0 {
			peer = &tg.InputPeerChannel{ChannelID: id, AccessHash: input.AccessHash}
		}
	}
	if peer == nil {
		writeError(w, http.StatusConflict, "Telegram 会话缺少访问引用")
		return
	}
	// 上游操作超时后释放并发名额。
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	stop := context.AfterFunc(a.ctx, cancel)
	defer stop()
	api := client.API()
	randomID := rand.Int64()
	var updates tg.UpdatesClass
	switch input.Kind {
	case inbox.MessageKindText:
		if strings.TrimSpace(input.Body) == "" || len(input.Data) != 0 {
			writeError(w, http.StatusBadRequest, "文字消息载荷无效")
			return
		}
		updates, err = api.MessagesSendMessage(ctx, &tg.MessagesSendMessageRequest{Peer: peer, Message: input.Body, RandomID: randomID})
	case inbox.MessageKindImage, inbox.MessageKindAudio:
		if len(input.Data) == 0 {
			writeError(w, http.StatusBadRequest, "媒体为空")
			return
		}
		name := "photo.jpg"
		if input.Kind == inbox.MessageKindAudio {
			mediaType, _, parseErr := mime.ParseMediaType(input.MimeType)
			if parseErr != nil || mediaType != "audio/ogg" || input.DurationMs <= 0 || input.DurationMs > 24*60*60*1000 {
				writeError(w, http.StatusBadRequest, "语音需要 OGG 音频和有效时长")
				return
			}
			name = "voice.ogg"
		}
		upload, uploadErr := uploader.NewUploader(api).FromBytes(ctx, name, input.Data)
		if uploadErr != nil {
			writeError(w, http.StatusBadGateway, "上传 Telegram 媒体失败")
			return
		}
		var media tg.InputMediaClass = &tg.InputMediaUploadedPhoto{File: upload}
		if input.Kind == inbox.MessageKindAudio {
			media = &tg.InputMediaUploadedDocument{File: upload, MimeType: "audio/ogg", Attributes: []tg.DocumentAttributeClass{&tg.DocumentAttributeAudio{Voice: true, Duration: (input.DurationMs + 999) / 1000}}}
		}
		updates, err = api.MessagesSendMedia(ctx, &tg.MessagesSendMediaRequest{Peer: peer, Media: media, Message: input.Body, RandomID: randomID})
	default:
		writeError(w, http.StatusBadRequest, "不支持的发送类型")
		return
	}
	if err != nil {
		writeError(w, http.StatusBadGateway, "Telegram 发送失败")
		return
	}
	message := sentTelegramMessage(updates, outputPeer, input.Body, randomID)
	if message == nil {
		writeError(w, http.StatusBadGateway, "Telegram 已响应，但无法确认消息详情")
		return
	}
	event, ok := inbox.FromTelegram(status.BindingID, status.Profile.UserID, tg.Entities{}, message)
	if !ok || event.ChatID != input.ChatID || event.Direction != inbox.DirectionOut || event.Kind != input.Kind {
		writeError(w, http.StatusBadGateway, "Telegram 已响应，但无法确认消息详情")
		return
	}
	if event.Media != nil && kind == inbox.ChatTypeChannel {
		event.Media.ChannelAccessHash = input.AccessHash
	}
	// Router 立即使用回执落库。异步投递也使用同一 external_id，可在请求中断时重试。
	if event.SentAt.Unix() > status.Profile.ConnectedAt.Unix() {
		a.enqueueEvent(event)
	}
	writeJSON(w, http.StatusOK, event)
}

// sentTelegramMessage 用返回的 random_id 映射识别本次发送，避免误用同批的其他消息。
func sentTelegramMessage(updates tg.UpdatesClass, peer tg.PeerClass, body string, randomID int64) *tg.Message {
	var batch []tg.UpdateClass
	switch value := updates.(type) {
	case *tg.UpdateShortSentMessage:
		message := &tg.Message{ID: value.ID, PeerID: peer, Message: body, Date: value.Date, Media: value.Media}
		message.SetOut(true)
		return message
	case *tg.Updates:
		batch = value.Updates
	case *tg.UpdatesCombined:
		batch = value.Updates
	default:
		return nil
	}
	var id int
	for _, update := range batch {
		if value, ok := update.(*tg.UpdateMessageID); ok && value.RandomID == randomID {
			id = value.ID
			break
		}
	}
	if id == 0 {
		return nil
	}
	for _, update := range batch {
		var message tg.MessageClass
		switch value := update.(type) {
		case *tg.UpdateNewMessage:
			message = value.Message
		case *tg.UpdateNewChannelMessage:
			message = value.Message
		}
		if value, ok := message.(*tg.Message); ok && value.ID == id && value.Out {
			return value
		}
	}
	return nil
}
