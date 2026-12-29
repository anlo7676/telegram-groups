package groups

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestFloodAction(t *testing.T) {
	g := Guard{Action: "log", FloodAction: "delete"}
	if g.decision("媒体刷屏") != "delete" || g.decision("广告") != "log" {
		t.Fatal("策略混用")
	}
	g.FloodAction = ""
	if g.decision("重复消息") != "log" {
		t.Fatal("历史策略不兼容")
	}
}

func TestExtras(t *testing.T) {
	g := Guard{NightStart: 22, NightEnd: 7}
	for hour, expected := range map[int]bool{22: true, 6: true, 7: false, 21: false} {
		if g.night(time.Date(2026, 12, 13, hour, 0, 0, 0, china).Unix()) != expected {
			t.Fatal(hour)
		}
	}
	for _, raw := range []string{"/ban=wrong", "/a=b\n/a=c", "/test=", "word=hi"} {
		if _, err := customCommands(raw); err == nil {
			t.Fatal(raw)
		}
	}
	cmds, err := customCommands("/price=50\n/site=https://example.org?a=b")
	must(t, err)
	if cmds["/site"] != "https://example.org?a=b" {
		t.Fatal(cmds)
	}
}
func TestLocalClassifier(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if string(body) != `{"text":"test"}` || r.URL.Path != "/classify" {
			t.Error(string(body))
		}
		respond(w, Params{"flagged": true})
	}))
	defer srv.Close()
	t.Setenv("LOCAL_CLASSIFIER_PORT", strings.TrimPrefix(srv.URL, "http://127.0.0.1:"))
	ok, err := classify(context.Background(), "test")
	must(t, err)
	if !ok {
		t.Error("miss")
	}
	t.Setenv("LOCAL_CLASSIFIER_PORT", "example.org")
	if _, err = classify(context.Background(), "test"); err == nil {
		t.Fatal("nonlocal")
	}
}
