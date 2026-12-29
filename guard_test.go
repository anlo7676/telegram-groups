package groups

import (
	"encoding/json"
	"testing"
)

func TestGuard(t *testing.T) {
	g := Guard{Action: "log", Telegram: true, Words: "推广\n广告", Pattern: "(?i)boost", Tags: 1}
	for raw, want := range map[string]string{`{"caption":"广告"}`: "敏感词", `{"text":"BOOST"}`: "正则审核", `{"entities":[{"type":"text_link","url":"https://t.me/+abc"}]}`: "Telegram 链接", `{"text":"ok"}`: "", `{"entities":[{"type":"mention"},{"type":"mention"}]}`: "提及成员"} {
		var m Message
		must(t, json.Unmarshal([]byte(raw), &m))
		if got, _ := g.content(&m); got != want {
			t.Error(raw, got)
		}
	}
	g.Pattern = ".*"
	if g.valid() {
		t.Error("zero width")
	}
}
