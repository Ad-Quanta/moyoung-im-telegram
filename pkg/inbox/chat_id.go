package inbox

import (
	"fmt"
	"strconv"
	"strings"
)

const chatIDPrefix = "tg"

// FormatChatID 使用 Telegram 原生 peer ID 生成会话标识，群组和频道无需 Bot API 前缀。
func FormatChatID(chatType ChatType, peerID int64) string {
	return fmt.Sprintf("%s:%s:%d", chatIDPrefix, chatType, peerID)
}

// ParseChatID 将客户端传回的 Telegram 会话标识解析成类型和 peer ID。
func ParseChatID(raw string) (ChatType, int64, error) {
	parts := strings.Split(raw, ":")
	if len(parts) != 3 || parts[0] != chatIDPrefix {
		return "", 0, fmt.Errorf("无效的 Telegram chatId: %q", raw)
	}

	chatType := ChatType(parts[1])
	switch chatType {
	case ChatTypeUser, ChatTypeChat, ChatTypeChannel:
	default:
		return "", 0, fmt.Errorf("不支持的 Telegram chat 类型: %q", parts[1])
	}

	peerID, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil || peerID <= 0 {
		return "", 0, fmt.Errorf("无效的 Telegram peer ID: %q", parts[2])
	}
	return chatType, peerID, nil
}
