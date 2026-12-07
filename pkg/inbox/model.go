// Telegram 收件箱的领域模型。
package inbox

import "time"

// MessageKind 是客户端可识别的收件箱消息类型。
type MessageKind string

const (
	MessageKindText    MessageKind = "text"
	MessageKindImage   MessageKind = "image"
	MessageKindAudio   MessageKind = "audio"
	MessageKindUnknown MessageKind = "unknown"
)

// Direction 表示消息的流向。
type Direction string

const (
	DirectionIn  Direction = "in"
	DirectionOut Direction = "out"
)

// ChatType 表示 Telegram 会话类型。
type ChatType string

const (
	ChatTypeUser    ChatType = "user"
	ChatTypeChat    ChatType = "chat"
	ChatTypeChannel ChatType = "channel"
)

// Chat 是收件箱中的会话快照，名称变化不会改变 ChatID。
type Chat struct {
	AccessHash int64     `json:"access_hash,omitempty"` // Telegram 私聊和频道的绑定级发送引用。
	ChatID     string    `json:"chat_id"`
	Type       ChatType  `json:"type"`
	Name       string    `json:"name"`
	Username   string    `json:"username,omitempty"`
	Phone      string    `json:"phone,omitempty"`
	UpdatedAt  time.Time `json:"updatedAt"`
}

// Media 是消息关联的 Telegram 媒体引用，不包含文件字节。
type Media struct {
	// ChannelAccessHash 供 Gateway 重新读取频道消息，仅在内网传输。
	ChannelAccessHash int64  `json:"channel_access_hash,omitempty"`
	ID                string `json:"id"`
	ChatID            string `json:"chat_id"`
	MessageID         int64  `json:"message_id"`
	MimeType          string `json:"mime_type,omitempty"`
	Filename          string `json:"filename,omitempty"`
	Size              int64  `json:"size,omitempty"`
	Width             int    `json:"width,omitempty"`
	Height            int    `json:"height,omitempty"`
	DurationMs        int    `json:"duration_ms,omitempty"`
	FileReference     []byte `json:"file_reference,omitempty"`
}

// Event 是 Gateway 推送给 im-router 的单条消息事件。
type Event struct {
	BindingID  string      `json:"binding_id"`
	ExternalID string      `json:"external_id"`
	ChatID     string      `json:"chat_id"`
	Chat       *Chat       `json:"chat,omitempty"`
	SenderID   string      `json:"sender_id"`
	Direction  Direction   `json:"direction"`
	Kind       MessageKind `json:"msg_kind"`
	Body       string      `json:"body,omitempty"`
	SentAt     time.Time   `json:"sent_at"`
	Media      *Media      `json:"media,omitempty"`
}
