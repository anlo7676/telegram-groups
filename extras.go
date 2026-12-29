package groups

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var commandName = regexp.MustCompile(`^/[a-z][a-z0-9_]{0,31}$`)

func customCommands(raw string) (map[string]string, error) {
	if len(raw) > 6000 {
		return nil, errConflict
	}
	commands := map[string]string{}
	for _, line := range strings.Split(raw, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		name, text, _ := strings.Cut(line, "=")
		name = strings.TrimSpace(name)
		text = strings.TrimSpace(text)
		if !commandName.MatchString(name) || text == "" || len([]rune(text)) > 500 || commands[name] != "" || len(commands) >= 30 {
			return nil, errConflict
		}
		switch name {
		case "/start", "/help", "/verify", "/mute", "/unmute", "/report", "/del", "/ban", "/unban", "/warn", "/warns", "/unwarn", "/resetwarn", "/pin", "/unpin", "/kick", "/id", "/info", "/purge", "/delban", "/delmute", "/lock", "/unlock", "/rules", "/night":
			return nil, errConflict
		}
		commands[name] = text
	}
	return commands, nil
}

func (g Guard) night(ts int64) bool {
	if g.NightStart == g.NightEnd {
		return false
	}
	h := time.Unix(ts, 0).In(china).Hour()
	if g.NightStart < g.NightEnd {
		return h >= g.NightStart && h < g.NightEnd
	}
	return h >= g.NightStart || h < g.NightEnd
}
func (g Guard) extraCheck(t *sql.Tx, m *Message, link bool) (string, error) {
	if g.night(max(m.Date, m.EditDate)) {
		return "夜间限制", nil
	}
	media := m.media()
	if media != "" && strings.Contains(","+g.BlockMedia+",", ","+media+",") {
		return "受限媒体", nil
	}
	if g.NewHours > 0 && (link || media != "") {
		var fresh bool
		err := t.QueryRow("SELECT EXISTS(SELECT 1 FROM arrivals WHERE chat=? AND uid=? AND stamp>?)", m.Chat.ID, m.From.ID, now()-int64(g.NewHours)*3600).Scan(&fresh)
		if err != nil {
			return "", err
		}
		if fresh {
			return "新人保护期", nil
		}
	}
	return "", nil
}

// A local classifier is advisory only. Never follow a redirect or send identifiers.
var classifier = &http.Client{Transport: &http.Transport{}, Timeout: 1500 * time.Millisecond, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func classify(ctx context.Context, text string) (bool, error) {
	port, err := strconv.Atoi(os.Getenv("LOCAL_CLASSIFIER_PORT"))
	if err != nil || port < 1024 || port > 65535 {
		return false, errConflict
	}
	req, err := http.NewRequestWithContext(ctx, "POST", "http://127.0.0.1:"+strconv.Itoa(port)+"/classify", strings.NewReader(encode(Params{"text": text})))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := classifier.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	var data struct{ Flagged *bool }
	if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 2048)).Decode(&data) != nil || data.Flagged == nil {
		return false, errConflict
	}
	return *data.Flagged, nil
}
