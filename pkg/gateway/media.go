package gateway

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"time"

	"go.mau.fi/mautrix-telegram/pkg/gotd/telegram/downloader"
	"go.mau.fi/mautrix-telegram/pkg/gotd/tg"
	"go.mau.fi/mautrix-telegram/pkg/inbox"
)

const maxInboxMediaBytes = 20 << 20

// downloadMedia 按绑定和原生消息 ID 现取媒体，刷新可能已经过期的文件引用。
func (s *Service) downloadMedia(w http.ResponseWriter, r *http.Request) {
	a := s.find(w, r)
	if a == nil {
		if bindingIDPattern.MatchString(r.PathValue("id")) {
			writeError(w, http.StatusNotFound, "绑定不存在")
		}
		return
	}
	if !acquireSlot(w, s.mediaSlots) {
		return
	}
	defer func() { <-s.mediaSlots }()
	var input struct {
		ChatID            string `json:"chat_id"`
		MessageID         int    `json:"message_id"`
		ChannelAccessHash int64  `json:"channel_access_hash"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&input); err != nil || input.MessageID <= 0 {
		writeError(w, http.StatusBadRequest, "无效的 Telegram 媒体引用")
		return
	}
	kind, peerID, err := inbox.ParseChatID(input.ChatID)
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
	// 上游操作超时后释放并发名额。
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	stop := context.AfterFunc(a.ctx, cancel)
	defer stop()
	api := client.API()
	var result tg.MessagesMessagesClass
	ids := []tg.InputMessageClass{&tg.InputMessageID{ID: input.MessageID}}
	if kind == inbox.ChatTypeChannel {
		if input.ChannelAccessHash == 0 {
			writeError(w, http.StatusNotFound, "频道媒体缺少访问引用")
			return
		}
		result, err = api.ChannelsGetMessages(ctx, &tg.ChannelsGetMessagesRequest{Channel: &tg.InputChannel{ChannelID: peerID, AccessHash: input.ChannelAccessHash}, ID: ids})
	} else {
		result, err = api.MessagesGetMessages(ctx, ids)
	}
	if err != nil {
		writeError(w, http.StatusBadGateway, "读取 Telegram 媒体消息失败")
		return
	}
	batch, ok := result.(tg.ModifiedMessagesMessages)
	if !ok || len(batch.GetMessages()) != 1 {
		writeError(w, http.StatusNotFound, "Telegram 媒体消息不存在")
		return
	}
	msg := batch.GetMessages()[0]
	event, ok := inbox.FromTelegram(status.BindingID, status.Profile.UserID, tg.Entities{}, msg)
	if !ok || event.ChatID != input.ChatID || event.Media == nil || event.Media.MessageID != int64(input.MessageID) || event.SentAt.Unix() <= status.Profile.ConnectedAt.Unix() {
		writeError(w, http.StatusNotFound, "Telegram 媒体不在当前绑定的收件范围内")
		return
	}
	location, dc := inboxFileLocation(msg.(*tg.Message), event.Kind)
	if location == nil {
		writeError(w, http.StatusNotFound, "Telegram 媒体文件不存在")
		return
	}
	if event.Media.Size > maxInboxMediaBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "Telegram 媒体超过下载限制")
		return
	}
	// 媒体与主连接位于同一数据中心时，直接复用已授权的主客户端。
	if dc > 0 && dc != client.Config().ThisDC {
		pool, err := client.DC(ctx, dc, 1)
		if err != nil {
			// 保留数据中心连接的原始错误，便于区分拨号和授权迁移失败。
			slog.WarnContext(ctx, "Telegram 媒体数据中心连接失败",
				"dc_id", dc, "message_id", input.MessageID, "error", err)
			writeError(w, http.StatusBadGateway, "连接 Telegram 媒体数据中心失败")
			return
		}
		defer pool.Close()
		api = tg.NewClient(pool)
	}
	_, reader, err := downloader.NewDownloader().Download(api, location).StreamToReader(ctx)
	if err != nil {
		writeError(w, http.StatusBadGateway, "下载 Telegram 媒体失败")
		return
	}
	// 下载完成后再发送响应，避免上游中断时返回不完整的成功文件。
	data, err := io.ReadAll(io.LimitReader(reader, maxInboxMediaBytes+1))
	if err != nil {
		writeError(w, http.StatusBadGateway, "下载 Telegram 媒体失败")
		return
	}
	if len(data) > maxInboxMediaBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "Telegram 媒体超过下载限制")
		return
	}
	w.Header().Set("Content-Type", http.DetectContentType(data))
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}

// inboxFileLocation 只解析图片和音频，图片优先取最大的可下载尺寸。
func inboxFileLocation(msg *tg.Message, kind inbox.MessageKind) (tg.InputFileLocationClass, int) {
	switch kind {
	case inbox.MessageKindImage:
		photo := msg.Media.(*tg.MessageMediaPhoto).Photo.(*tg.Photo)
		var best string
		var pixels int64
		for _, variant := range photo.Sizes {
			var width, height int
			switch size := variant.(type) {
			case *tg.PhotoSize:
				width, height = size.W, size.H
			case *tg.PhotoSizeProgressive:
				width, height = size.W, size.H
			}
			if area := int64(width) * int64(height); area > pixels {
				pixels, best = area, variant.GetType()
			}
		}
		if best != "" {
			return &tg.InputPhotoFileLocation{ID: photo.ID, AccessHash: photo.AccessHash, FileReference: photo.FileReference, ThumbSize: best}, photo.DCID
		}
	case inbox.MessageKindAudio:
		doc := msg.Media.(*tg.MessageMediaDocument).Document.(*tg.Document)
		return &tg.InputDocumentFileLocation{ID: doc.ID, AccessHash: doc.AccessHash, FileReference: doc.FileReference}, doc.DCID
	}
	return nil, 0
}
