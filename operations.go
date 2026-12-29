package groups

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

func dayID(ts int64) int64 { return (ts + 28800) / 86400 }

func (x *task) activity(t *sql.Tx) error {
	if x.dirty && x.Kind == "join" {
		if _, err := t.Exec("INSERT INTO member_profiles(chat,uid,joined_at,handle) VALUES(?,?,?,?) ON DUPLICATE KEY UPDATE joined_at=VALUES(joined_at),handle=VALUES(handle),verified_at=0", x.Chat, x.UID, x.Date, x.Handle); err != nil {
			return err
		}
	}
	if x.dirty && x.Kind == "unlock" && x.m.Phase == "passed" {
		if _, err := t.Exec("INSERT INTO member_profiles(chat,uid,verified_at) VALUES(?,?,?) ON DUPLICATE KEY UPDATE verified_at=VALUES(verified_at)", x.Chat, x.UID, now()); err != nil {
			return err
		}
	}
	if !x.dirty || !x.rules.Guard.Stats {
		return nil
	}
	var join, leave, pass int
	switch x.Kind {
	case "join":
		join = 1
	case "leave":
		leave = 1
	case "unlock":
		if x.m.Phase != "passed" {
			return nil
		}
		pass = 1
	default:
		return nil
	}
	day := dayID(now())
	if x.Date > 0 {
		day = dayID(x.Date)
	}
	if join == 1 && x.Source != "" {
		if _, err := t.Exec("INSERT INTO invitations VALUES(?,?,?,1) ON DUPLICATE KEY UPDATE joins=joins+1", x.Chat, day, x.Source); err != nil {
			return err
		}
	}
	if _, e := t.Exec("INSERT INTO activity_days VALUES(?,?,0,0,?,?,?) ON DUPLICATE KEY UPDATE joins=joins+VALUES(joins),departures=departures+VALUES(departures),passes=passes+VALUES(passes)", x.Chat, day, join, leave, pass); e != nil {
		return e
	}
	_, err := t.Exec("INSERT INTO activity(chat,day_id,uid,joins,departures,passes) VALUES(?,?,?,?,?,?) ON DUPLICATE KEY UPDATE joins=joins+VALUES(joins),departures=departures+VALUES(departures),passes=passes+VALUES(passes)", x.Chat, day, x.UID, join, leave, pass)
	return err
}

type cachedGroup struct {
	key    string
	filter groupFilter
}

func (s *Service) filterFor(chat int64, raw []byte, after int64) groupFilter {
	key := digest(string(raw))
	if v, ok := s.filters.Load(chat); ok && v.(cachedGroup).key == key {
		f := v.(cachedGroup).filter
		f.after = after
		return f
	}
	f := groupFilter{after: after}
	var r Rules
	if json.Unmarshal(raw, &r) != nil {
		return f
	}
	f.guard = r.Guard
	if r.Guard.Pattern != "" {
		f.guard.compiled, _ = compilePattern(KeywordRule{Word: r.Guard.Pattern})
	}
	f.commands, _ = customCommands(r.Community.Commands)
	m, err := r.compileKeywords()
	if err != nil {
		slog.Warn("invalid keyword rules", "chat", chat)
	} else {
		f.keywordMatcher = m
	}
	s.filters.Store(chat, cachedGroup{key, f})
	return f
}

type limiter struct {
	mu    sync.Mutex
	next  time.Time
	users map[int64]time.Time
	chats map[int64]time.Time
}

func (l *limiter) reserve(at time.Time, chat, uid int64, message bool) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.chats == nil {
		l.users = map[int64]time.Time{}
		l.chats = map[int64]time.Time{}
	}
	start := at
	for _, v := range []time.Time{l.next, l.chats[chat], l.users[uid]} {
		if v.After(start) {
			start = v
		}
	}
	interval := 100 * time.Millisecond
	if message {
		interval = time.Second
		if chat < 0 {
			interval = 3 * time.Second
		}
	}
	l.next = start.Add(45 * time.Millisecond)
	l.chats[chat] = start.Add(interval)
	if uid > 0 {
		l.users[uid] = start.Add(300 * time.Millisecond)
	}
	for _, m := range []map[int64]time.Time{l.users, l.chats} {
		if len(m) > 1024 {
			for id, until := range m {
				if until.Before(at) {
					delete(m, id)
				}
			}
		}
	}
	return start.Sub(at)
}
func (x *task) pace(method string, p Params) error {
	if x.writer == 0 {
		return nil
	}
	target, _ := p["chat_id"].(int64)
	if target == 0 {
		target = x.Chat
	}
	wait := x.limits.reserve(time.Now(), target, x.UID, method == "sendMessage" || method == "sendPhoto")
	if wait <= 0 {
		return nil
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-x.ctx.Done():
		return x.ctx.Err()
	}
}

type healthSnapshot struct{ age, waiting, lag, reviews, failures int64 }

func (s *Service) snapshot(ctx context.Context) (healthSnapshot, error) {
	h := healthSnapshot{age: max(0, now()-s.last.Load())}
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(UNIX_TIMESTAMP()-MIN(due),0),
 (SELECT COUNT(*) FROM scheduled_jobs WHERE status='review'),
 (SELECT COALESCE(SUM(amount),0) FROM daily_metrics WHERE event_type='api_errors' AND day_id=FLOOR((UNIX_TIMESTAMP()+28800)/86400)) FROM scheduled_jobs WHERE status='wait' AND due<=UNIX_TIMESTAMP()`).Scan(&h.waiting, &h.lag, &h.reviews, &h.failures)
	return h, err
}
func (s *Service) metrics(w http.ResponseWriter, r *http.Request) {
	token := os.Getenv("METRICS_TOKEN")
	if len(token) < 24 || subtle.ConstantTimeCompare([]byte("Bearer "+token), []byte(r.Header.Get("Authorization"))) != 1 {
		http.NotFound(w, r)
		return
	}
	h, err := s.snapshot(r.Context())
	if err != nil {
		http.Error(w, "unavailable", 503)
		return
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4")
	fmt.Fprintf(w, "tg_poll_age_seconds %d\ntg_queue_waiting %d\ntg_queue_lag_seconds %d\ntg_jobs_review %d\ntg_api_errors_today %d\ntg_db_connections_used %d\n", h.age, h.waiting, h.lag, h.reviews, h.failures, s.db.Stats().InUse)
}

func alert(t *sql.Tx, chat int64, reason string) error {
	var recent bool
	if err := t.QueryRow("SELECT EXISTS(SELECT 1 FROM alerts WHERE chat=? AND reason=? AND created>?)", chat, reason, now()-900).Scan(&recent); err != nil || recent {
		return err
	}
	return notifyAlert(t, chat, reason)
}
func notifyAlert(t *sql.Tx, chat int64, reason string) error {
	if _, err := t.Exec("INSERT INTO alerts(chat,reason,created) VALUES(?,?,?)", chat, reason, now()); err != nil {
		return err
	}
	dest, err := strconv.ParseInt(os.Getenv("ALERT_CHAT_ID"), 10, 64)
	if err == nil && dest < 0 {
		return queue(t, Event{Kind: "plain", Chat: dest, Arg: fmt.Sprintf("群管告警 · %d · %s", chat, reason)}, now())
	}
	return nil
}
func (s *Service) monitor(ctx context.Context) {
	h, err := s.snapshot(ctx)
	if err != nil {
		slog.Warn("monitor database unavailable")
		return
	}
	var reasons []string
	if h.age > 90 {
		reasons = append(reasons, "轮询超过 90 秒未成功")
	}
	if h.lag > 60 || h.waiting > 100 {
		reasons = append(reasons, "任务队列积压")
	}

	if err = transact(ctx, s.db, func(t *sql.Tx) error {
		if e := s.fence(ctx, t); e != nil {
			return e
		}
		if e := reviewAlert(t); e != nil {
			return e
		}
		if len(reasons) == 0 {
			return nil
		}
		return alert(t, 0, strings.Join(reasons, "，"))
	}); err != nil {
		slog.Warn("monitor could not save alert")
	}
}
