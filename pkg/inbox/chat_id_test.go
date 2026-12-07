package inbox

import "testing"

func TestChatIDRoundTrip(t *testing.T) {
	tests := []struct {
		name string
		kind ChatType
		id   int64
	}{
		{name: "user", kind: ChatTypeUser, id: 123456789},
		{name: "chat", kind: ChatTypeChat, id: 123456789},
		{name: "channel", kind: ChatTypeChannel, id: 1001234567890},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			raw := FormatChatID(tt.kind, tt.id)
			gotType, gotID, err := ParseChatID(raw)
			if err != nil {
				t.Fatalf("ParseChatID(%q) returned error: %v", raw, err)
			}
			if gotType != tt.kind || gotID != tt.id {
				t.Fatalf("ParseChatID(%q) = (%q, %d), want (%q, %d)", raw, gotType, gotID, tt.kind, tt.id)
			}
		})
	}
}
