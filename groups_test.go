package groups

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/go-sql-driver/mysql"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	process "os/exec"
	"strings"
	"sync"
	"testing"
)

func (s *Service) list(r *http.Request) ([]Params, error) {
	return s.scopedList(r, access{role: "owner"})
}

func TestCommands(t *testing.T) {
	bot := User{ID: 99, Username: "ControlBot"}
	for _, c := range []struct{ msg, want string }{
		{"/checkin", ""}, {"/start", ""}, {"/help", "help"}, {"/verify", "help"}, {"/mute@other 1h", ""}, {"/mute@controlbot 30m", "mute"}, {"/del", "del"}, {"/bind secret", ""}, {"hello", ""},
	} {
		_, _, e := normalize(Update{Message: &Message{Chat: Chat{ID: -1, Type: "supergroup"}, Text: c.msg, From: User{ID: 11}, Reply: &Message{From: User{ID: 22}}}}, bot)
		if e.Kind != c.want || strings.Contains(encode(e), "secret") {
			t.Errorf("%s: %#v", c.msg, e)
		}
	}
	for in, want := range map[string]int64{"": 600, "30m": 1800, "2h": 7200, "7d": 604800, "8d": 0, "0m": 0, "5s": 0, "999999999999d": 0} {
		if duration(in, 10, 10080) != want {
			t.Error(in)
		}
	}
	if !correct("3 + 4", "7") || correct("3 + 4", "9") || correct("", "0") {
		t.Fatal("answer")
	}
}
func TestTelegramAcknowledgement(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
		out    any
		want   int
	}{
		{200, `{"ok":true,"result":true}`, nil, 0},
		{200, `{"ok":true,"result":false}`, nil, 503},
		{200, `{"ok":true}`, nil, 503},
		{200, `{"ok":true,"result":null}`, new([]Update), 503},
		{200, `{"ok":true,"result":[]}`, new([]Update), 0},
		{502, `{"ok":false,"error_code":429}`, nil, 502},
		{429, `{"ok":false,"error_code":429}`, nil, 429},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			fmt.Fprint(w, tc.body)
		}))
		client := Client{srv.URL + "/", srv.Client()}
		method := "restrictChatMember"
		if tc.out != nil {
			method = "getUpdates"
		}
		err := client.call(context.Background(), method, nil, tc.out)
		srv.Close()
		var f Failure
		if err != nil && !errors.As(err, &f) || f.Code != tc.want {
			t.Errorf("status %d, body %s: %v", tc.status, tc.body, err)
		}
	}
}
func TestOwnership(t *testing.T) {
	r := Member{Status: "restricted", Present: true}
	if owns(State{Owned: -1}, r) || !owns(State{Owned: 0}, r) {
		t.Fatal("foreign restriction")
	}
	r.Other = true
	if owns(State{Owned: 0}, r) {
		t.Fatal("external change")
	}
	if owns(State{Owned: 0}, Member{Status: "member"}) {
		t.Fatal("external release")
	}
	if !owns(State{Owned: now() - 1}, Member{Status: "member"}) {
		t.Fatal("expiry")
	}
	if (Member{Status: "administrator"}).can(false, false) {
		t.Fatal("missing permissions")
	}
}
func TestDatabaseBoundary(t *testing.T) {
	db, err := openDB("telegram-groups@tcp(127.0.0.1:3306)/telegram-groups")
	must(t, err)
	must(t, db.Close())
	for _, dsn := range []string{"root@tcp(localhost)/tg_groups", "worker@tcp(localhost)/aooln", "user@tcp(localhost)/", "worker@tcp(localhost)/telegram-groups", "root@tcp(localhost)/telegram-groups"} {
		if _, err := openDB(dsn); err == nil {
			t.Error("accepted unintended DB")
		}
	}
}
func must(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}
func TestMySQL(t *testing.T) {
	dsn := os.Getenv("TEST_DSN")
	if dsn == "" {
		t.Skip("set TEST_DSN to enable disposable MySQL tests")
	}
	cfg, err := mysql.ParseDSN(dsn)
	must(t, err)
	if cfg.DBName != "tg_groups_test" || !strings.HasPrefix(cfg.Addr, "127.0.0.1:") {
		t.Fatal("only local tg_groups_test allowed")
	}
	db, err := openDB(dsn)
	must(t, err)
	defer db.Close()
	ctx := context.Background()
	must(t, migrate(db))
	t.Run("require_all_migrations", func(t *testing.T) {
		conn, err := db.Conn(ctx)
		must(t, err)
		defer conn.Close()
		must(t, checkSchema(ctx, conn))
		_, err = conn.ExecContext(ctx, "CREATE TEMPORARY TABLE goose_db_version (id INT, version_id BIGINT, is_applied BOOLEAN)")
		must(t, err)
		defer conn.ExecContext(ctx, "DROP TEMPORARY TABLE goose_db_version")
		_, err = conn.ExecContext(ctx, "INSERT INTO goose_db_version VALUES (1,1,1),(2,2,1),(3,4,1)")
		must(t, err)
		if checkSchema(ctx, conn) == nil {
			t.Fatal("missing session migration accepted")
		}
	})
	exec := func(q string, args ...any) { t.Helper(); _, e := db.Exec(q, args...); must(t, e) }
	count := func(q string) int { t.Helper(); var n int; must(t, db.QueryRow(q).Scan(&n)); return n }
	for _, table := range strings.Fields("chat_moves announcement_progress activity_days violation_days review_monitor purge_messages member_profiles activity invitations alerts rule_history tickets applications announcement_slots access_list warnings arrivals raids traffic reply_limits guard_hits member_checks external_mutes settings polling_state telegram_updates bot_chats managed_groups members verification_prompts verification_sessions scheduled_jobs daily_metrics moderation_actions message_deliveries admin_users admin_sessions audit_logs migration_map") {
		exec("DELETE FROM " + table)
	}
	var mu sync.Mutex
	remote := Member{Status: "member", User: User{ID: 22}}
	msg := 100
	var welcomes, deleted []int64
	var notices []string
	var keywordReplies []Params
	calls := map[string]int{}
	lost := false
	limitKick := false
	inspectStatus := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		var p Params
		_ = json.NewDecoder(r.Body).Decode(&p)
		calls[r.URL.Path]++
		var result any = true
		switch r.URL.Path {
		case "/getChatMember":
			id := int64(p["user_id"].(float64))
			result = remote
			if id == 33 || id == 704 || id == 705 {
				result = Member{Status: "member", User: User{ID: id}}
			}
			if id == 99 || id == 11 {
				result = Member{User: User{ID: id}, Status: "administrator", Delete: true, Restrict: true}
			}
		case "/getChat":
			if inspectStatus != 0 {
				w.WriteHeader(inspectStatus)
				respond(w, Params{"ok": false, "error_code": inspectStatus})
				return
			}
			result = Chat{ID: int64(p["chat_id"].(float64)), Type: "supergroup", Title: "测试群"}
		case "/deleteMessage":
			deleted = append(deleted, int64(p["message_id"].(float64)))
		case "/sendMessage":
			msg++
			body, _ := p["text"].(string)
			if body == "群规 <详情>" || body == "编号 AbC" {
				keywordReplies = append(keywordReplies, p)
			}
			if strings.HasPrefix(body, "欢迎 ") {
				welcomes = append(welcomes, int64(msg))
			}
			if strings.Contains(body, "开始验证") || strings.Contains(body, "私聊答题") {
				notices = append(notices, body)
			}
			result = Message{ID: int64(msg)}
		case "/restrictChatMember":
			if p["permissions"].(map[string]any)["can_send_messages"] == true {
				remote = Member{Status: "member", User: User{ID: 22}}
			} else {
				remote = Member{Status: "restricted", Present: true, Until: int64(p["until_date"].(float64)), User: User{ID: 22}}
			}
			if lost {
				lost = false
				w.WriteHeader(503)
				return
			}
		case "/unbanChatMember":
			if limitKick {
				limitKick = false
				w.WriteHeader(429)
				respond(w, Params{"error_code": 429, "parameters": Params{"retry_after": 180}})
				return
			}
			remote.Status = "left"
		}
		respond(w, Params{"ok": true, "result": result})
	}))
	defer srv.Close()
	s := &Service{db: db, api: Client{srv.URL + "/", srv.Client()}, bot: User{ID: 99, Username: "fixture"}, login: make(chan struct{}, 1)}
	s.last.Store(now())
	exec("INSERT INTO polling_state(bot) VALUES(99)")
	rules := defaults()
	rules.Verify = true
	rules.Mute = true
	rules.Delete = true
	chat := Chat{ID: -1, Type: "supergroup", Title: "测试群"}
	exec("INSERT INTO bot_chats(chat,title,kind) VALUES(-1,'测试群','supergroup')")
	exec("INSERT INTO managed_groups(chat,rules) VALUES(-1,?)", encode(rules))
	drain := func() {
		t.Helper()
		for range 50 {
			j, err := s.claim(ctx)
			if errors.Is(err, sql.ErrNoRows) {
				return
			}
			must(t, err)
			if err = s.run(ctx, j); err != nil {
				t.Fatalf("job %s: %v", j.Kind, err)
			}
		}
		t.Fatal("unbounded queue")
	}
	state := func() State { t.Helper(); m, err := s.state(ctx, -1, 22); must(t, err); return m }
	change := func(seq int64, in bool) Update {
		old, next := Member{Status: "left"}, Member{Status: "member"}
		if !in {
			old, next = next, old
		}
		next.User = User{ID: 22, Name: "甲"}
		return Update{ID: seq, Change: &Change{Chat: chat, From: User{ID: 22}, Date: now(), Old: old, New: next}}
	}
	msgUpdate := func(id int64, body string, reply int64) Update {
		m := Message{Text: body, Date: now(), ID: id, From: User{ID: 22}, Chat: Chat{ID: 22, Type: "private"}}
		if reply != 0 {
			m.Reply = &Message{ID: reply, From: User{ID: 99, Bot: true}}
		}
		return Update{ID: id, Message: &m}
	}
	ingest := func(updates ...Update) { t.Helper(); must(t, s.ingest(ctx, updates)); drain() }
	t.Run("ordinary messages only update directory and cursor", func(t *testing.T) {
		ordinary := msgUpdate(700, "/checkin", 0)
		ordinary.Message.Chat = Chat{ID: -700, Title: "签到群", Type: "supergroup"}
		ingest(ordinary, msgUpdate(701, "你好", 0))
		if count("SELECT COUNT(*) FROM telegram_updates") != 0 || count("SELECT COUNT(*) FROM scheduled_jobs") != 0 ||
			count("SELECT next_id FROM polling_state WHERE bot=99") != 702 ||
			count("SELECT COUNT(*) FROM bot_chats WHERE chat=-700 AND title='签到群'") != 1 {
			t.Fatal("unrelated updates must not create jobs or replay records")
		}
		exec("DELETE FROM bot_chats WHERE chat=-700")
	})
	s.observe = true
	ingest(change(1, true), change(1, true))
	if count("SELECT COUNT(*) FROM scheduled_jobs WHERE kind='seen_join'") != 1 {
		t.Fatal("duplicate observation")
	}
	if count("SELECT COUNT(*) FROM members") != 0 {
		t.Fatal("observe mutated state")
	}
	s.observe = false
	join := change(2, true)
	ingest(join, join)
	m := state()
	if m.Phase != "pending" || m.Notice == 0 || m.Owned != 0 {
		t.Fatalf("join %+v", m)
	}
	ingest(msgUpdate(3, "/verify", 0))
	m = state()
	if m.Prompt == 0 {
		t.Fatal("missing question")
	}
	mu.Lock()
	noticeSent := len(notices) == 1 && strings.Contains(notices[0], "tg://user?id=22")
	mu.Unlock()
	if !noticeSent {
		t.Fatal("missing clickable join notice")
	}
	ingest(msgUpdate(1003, "/verify", 0))
	if state().Prompt == m.Prompt {
		t.Fatal("prompt refresh failed")
	}
	ingest(msgUpdate(1004, "不知道", m.Prompt))
	if state().Attempts != 0 {
		t.Fatal("non-numeric answer consumed attempt")
	}
	answer := msgUpdate(4, "-9", m.Prompt)
	ingest(answer, answer)
	if state().Attempts != 1 {
		t.Fatal("duplicate answer")
	}
	command := func(id int64, cmd string, actor int64) Update {
		return Update{ID: id, Message: &Message{Chat: chat, Date: now(), Text: cmd, From: User{ID: actor}, Reply: &Message{ID: 44, From: User{ID: 22}}}}
	}
	ingest(command(5, "/mute 30m", 33))
	if state().Manual != 0 {
		t.Fatal("non-admin")
	}
	originalMute := command(6, "/mute 30m", 11)
	ingest(originalMute)
	if state().Manual <= now() {
		t.Fatal("missing manual")
	}
	var a, b int
	fmt.Sscanf(m.Question, "%d + %d", &a, &b)
	ingest(msgUpdate(7, fmt.Sprint(a+b), m.Prompt))
	if m = state(); m.Phase != "passed" || m.Owned != m.Manual || m.Owned <= now() {
		t.Fatalf("lost manual %+v", m)
	}
	mu.Lock()
	greeting := append([]int64(nil), welcomes...)
	mu.Unlock()
	if len(greeting) != 1 || count("SELECT COUNT(*) FROM scheduled_jobs WHERE kind='cleanup' AND due>=UNIX_TIMESTAMP()+290") != 1 {
		t.Fatal("missing welcome or delayed cleanup")
	}
	if m.Receipt <= 0 {
		t.Fatal("missing manual mute receipt")
	}
	unmute := command(8, "/unmute", 11)
	unmute.Message.Reply = &Message{ID: m.Receipt, From: User{ID: 99, Bot: true}}
	mu.Lock()
	lost = true
	mu.Unlock()
	ingest(unmute)
	if state().Owned != -1 {
		t.Fatal("manual release")
	}
	old := originalMute // Retries keep the original Telegram date even across a clock tick.
	_, _, retry := normalize(old, s.bot)
	must(t, transact(ctx, db, func(tx *sql.Tx) error { return queue(tx, retry, now()) }))
	drain()
	if state().Manual != 0 {
		t.Fatal("old mute overrode newer unmute")
	}
	ingest(change(9, false), change(10, true))
	nextNotice := state().Notice
	exec("UPDATE scheduled_jobs SET due=? WHERE kind='cleanup' AND status='wait'", now())
	drain()
	mu.Lock()
	lastDeleted := deleted[len(deleted)-1]
	mu.Unlock()
	if lastDeleted != greeting[0] || state().Notice != nextNotice {
		t.Fatal("welcome cleanup touched rejoin notice")
	}
	if state().SID == m.SID || state().Phase != "pending" {
		t.Fatal("rejoin")
	}
	ingest(msgUpdate(11, "/verify", 0))
	m = state()
	for i := int64(12); i < 15; i++ {
		ingest(msgUpdate(i, "-1", m.Prompt))
	}
	if state().Phase != "held" || state().Cooldown <= now() {
		t.Fatal("failure policy")
	}
	exec("UPDATE verification_sessions SET cooldown=? WHERE ended=0", now()-1)
	must(t, transact(ctx, db, func(tx *sql.Tx) error {
		return queue(tx, Event{Kind: "ask", Chat: -1, UID: 22, SID: m.SID, Date: now() - 5}, now())
	}))
	drain()
	if state().Phase != "held" {
		t.Fatal("request sent before cooldown expired restarted verification")
	}
	ingest(msgUpdate(15, "/verify", 0))
	if state().Prompt == m.Prompt || state().Phase != "pending" {
		t.Fatal("reverify")
	}
	mu.Lock()
	n := calls["/restrictChatMember"]
	mu.Unlock()
	if n != 4 {
		t.Fatalf("expected 4 actual changes, got %d", n)
	}
	m = state()
	// Timed release still runs after the original verification session has ended.
	exec("UPDATE members SET manual_until=? WHERE chat=-1 AND uid=22", now()+25)
	fmt.Sscanf(m.Question, "%d + %d", &a, &b)
	ingest(msgUpdate(16, fmt.Sprint(a+b), m.Prompt))
	if state().Owned != 0 || state().Phase != "passed" {
		t.Fatal("short mute was converted into another restriction")
	}
	exec("UPDATE members SET manual_until=? WHERE chat=-1 AND uid=22", now()-1)
	// A delayed release from a previous membership cannot unlock this one.
	must(t, transact(ctx, db, func(tx *sql.Tx) error {
		return queue(tx, Event{Chat: -1, UID: 22, Kind: "release", Generation: m.Seq - 1}, now())
	}))
	drain()
	if state().Owned != 0 {
		t.Fatal("old release escaped the membership boundary")
	}
	exec("UPDATE scheduled_jobs SET due=? WHERE kind='release'", now())
	drain()
	if state().Owned != -1 {
		t.Fatal("release blocked by old session")
	}
	ingest(change(17, false), change(18, true))
	ingest(msgUpdate(19, "/verify", 0))
	// Delayed timeout must never consume a queued, timely answer.
	m = state()
	deadline := now() - 65
	exec("UPDATE verification_sessions SET deadline=? WHERE sid=?", deadline, m.SID)
	timeout := Event{Chat: -1, UID: 22, Kind: "timeout", Other: deadline + 60, SID: m.SID}
	timely := Event{Chat: -1, UID: 22, Kind: "answer", Msg: m.Prompt, Date: deadline, SID: m.SID, Arg: "-1"}
	must(t, transact(ctx, db, func(tx *sql.Tx) error { return queue(tx, timely, now()) }))
	if err = s.run(ctx, Job{Event: timeout}); !errors.Is(err, errAwaitDelivery) {
		t.Fatal("premature timeout")
	}
	drain()
	s.backlog.Store(true)
	if err = s.run(ctx, Job{Event: timeout}); !errors.Is(err, errAwaitDelivery) {
		t.Fatal("expired during backlog")
	}
	s.backlog.Store(false)
	must(t, transact(ctx, db, func(tx *sql.Tx) error { return queue(tx, timeout, now()) }))
	drain()
	if state().Phase != "held" {
		t.Fatal("timeout")
	}
	exec("UPDATE scheduled_jobs SET status='done' WHERE kind LIKE 'seen_%'")
	// Freeze an exhausted challenge before calling Telegram. A 429 must not allow a second answer.
	rules.Failure = "kick"
	rules.Attempts = 1
	exec("UPDATE managed_groups SET rules=? WHERE chat=-1", encode(rules))
	mu.Lock()
	remote.Status = "member"
	limitKick = true
	mu.Unlock()
	ingest(change(20, false), change(21, true))
	ingest(msgUpdate(22, "/verify", 0))
	m = state()
	must(t, s.ingest(ctx, []Update{msgUpdate(23, "-1", m.Prompt)}))
	for range 3 {
		j, e := s.claim(ctx)
		must(t, e)
		if j.Kind == "kick" {
			jobs := make(chan Job, 1)
			jobs <- j
			close(jobs)
			s.worker(ctx, jobs)
			break
		}
		must(t, s.run(ctx, j))
	}
	if state().Phase != "kicking" || count("SELECT COUNT(*) FROM scheduled_jobs WHERE kind='kick' AND status='wait' AND due>=UNIX_TIMESTAMP()+175") != 1 {
		t.Fatal("missing rate limit")
	}
	fmt.Sscanf(m.Question, "%d + %d", &a, &b)
	ingest(msgUpdate(24, fmt.Sprint(a+b), m.Prompt))
	if state().Phase != "kicking" {
		t.Fatal("accepted late answer after exhaustion")
	}
	s.backlog.Store(true)
	if err := s.run(ctx, Job{Event: Event{Kind: "kick", Chat: -1, UID: 22, SID: m.SID}}); !errors.Is(err, errAwaitDelivery) {
		t.Errorf("kick attempted before polling backlog drained: %v", err)
	}
	s.backlog.Store(false)
	s.last.Store(0)
	if err := s.run(ctx, Job{Event: Event{Kind: "kick", Chat: -1, UID: 22, SID: m.SID}}); !errors.Is(err, errAwaitDelivery) {
		t.Errorf("kick attempted before first successful poll: %v", err)
	}
	s.last.Store(now())
	exec("UPDATE scheduled_jobs SET due=? WHERE kind='kick'", now())
	drain()
	if state().Phase != "kicked" {
		t.Fatal("kick not recovered")
	}
	exec("UPDATE scheduled_jobs SET status='sending' WHERE id=(SELECT id FROM (SELECT MIN(id) id FROM scheduled_jobs) z)")
	must(t, s.recoverJobs(ctx, 0))
	if count("SELECT COUNT(*) FROM scheduled_jobs WHERE status='review'") != 1 {
		t.Fatal("ambiguous replay")
	}
	testExport(t, db)
	testLegacyLimits(t, db)
	// Idempotent legacy import and dry-run.
	data := encode(Legacy{Kind: "group", Source: "9:group:1", Type: "supergroup", Chat: -2, Rules: rules}) + "\n" + encode(Legacy{Kind: "member", Source: "9:member:1", UID: 88, Chat: -2, Phase: "passed"})
	must(t, importLegacy(ctx, db, strings.NewReader(data), false))
	if count("SELECT COUNT(*) FROM members WHERE chat=-2") != 0 {
		t.Fatal("dry run")
	}
	for range 2 {
		must(t, importLegacy(ctx, db, strings.NewReader(data), true))
	}
	if count("SELECT COUNT(*) FROM members WHERE chat=-2") != 1 {
		t.Fatal("duplicate import")
	}
	// Multiple durable claims may run in different groups, never twice in one group.
	drain()
	must(t, transact(ctx, db, func(tx *sql.Tx) error {
		for _, chat := range []int64{-1, -1, -2} {
			if e := queue(tx, Event{Kind: "menu", Chat: chat}, now()); e != nil {
				return e
			}
		}
		return nil
	}))
	first, err := s.claim(ctx)
	must(t, err)
	second, err := s.claim(ctx)
	must(t, err)
	if first.Chat == second.Chat {
		t.Fatal("concurrent jobs in same group")
	}
	if _, err = s.claim(ctx); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("already claimed group")
	}
	must(t, s.run(ctx, first))
	must(t, s.run(ctx, second))
	drain()
	// Exercise the embedded UI and real cookie and CSRF checks.
	salt := []byte("0123456789abcdef")
	exec("INSERT INTO admin_users(username,salt,hash,access_role) VALUES('qa',?,?,'owner')", salt, password([]byte("local password"), salt))
	h := s.routes(assets)
	var cookie *http.Cookie
	request := func(method, path, body, csrf string, status int) string {
		t.Helper()
		if path == "save" {
			var payload map[string]any
			if json.Unmarshal([]byte(body), &payload) == nil && payload["chat"] != nil && payload["revision"] == nil {
				var rev int64
				must(t, db.QueryRow("SELECT COALESCE(MAX(revision),0) FROM managed_groups WHERE chat=?", payload["chat"]).Scan(&rev))
				payload["revision"] = rev
				payload["confirmSensitive"] = true
				body = encode(payload)
			}
		}
		r := httptest.NewRequest(method, "/api/"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-CSRF-Token", csrf)
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s: got %d %s", path, w.Code, w.Body.String())
		}
		if c := w.Result().Cookies(); len(c) > 0 {
			cookie = c[0]
		}
		return w.Body.String()
	}
	request("GET", "overview", "", "", 401)
	request("GET", "runtime", "", "", 401)
	var auth struct{ CSRF string }
	must(t, json.Unmarshal([]byte(request("POST", "login", `{"user":"qa","pass":"local password"}`, "", 200)), &auth))
	if !cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteStrictMode || auth.CSRF == "" {
		t.Fatal("cookie")
	}
	for path := range views {
		if _, err := s.list(httptest.NewRequest("GET", "/api/"+path, nil)); err != nil {
			t.Fatal(path, err)
		}
		request("GET", path, "", "", 200)
	}
	request("GET", "runtime", "", "", 200)
	request("POST", "save", "{}", "", 403)
	request("POST", "settings", encode(Params{"settings": Options{30, 45, 4}}), auth.CSRF, 200)
	if s.options().SessionHours != 4 {
		t.Fatal("options")
	}
	request("POST", "settings", encode(Params{"settings": Options{0, 0, 0}}), auth.CSRF, 409)
	request("POST", "inspect", `{"chat":-1}`, auth.CSRF, 200)
	request("POST", "save", encode(Params{"chat": -1, "rules": rules}), auth.CSRF, 200)
	request("POST", "save", encode(Params{"chat": -1, "revision": 1, "rules": rules}), auth.CSRF, 409)
	sensitive := rules
	sensitive.Guard.Emergency = true
	request("POST", "save", encode(Params{"chat": -1, "revision": count("SELECT revision FROM managed_groups WHERE chat=-1"), "rules": sensitive}), auth.CSRF, 409)
	drain()
	exec("UPDATE bot_chats SET kind='unknown' WHERE chat=-1")
	request("POST", "save", encode(Params{"chat": -1, "rules": rules}), auth.CSRF, 200)
	if count("SELECT COUNT(*) FROM bot_chats WHERE chat=-1 AND kind='supergroup'") != 1 {
		t.Fatal("unknown legacy group kind not refreshed")
	}
	mu.Lock()
	remote = Member{Status: "member", User: User{ID: 22}}
	mu.Unlock()
	ingest(change(200, true))
	disabled := rules
	disabled.Verify = false
	request("POST", "save", encode(Params{"chat": -1, "rules": disabled, "confirmPending": 0}), auth.CSRF, 409)
	for range 2 {
		request("POST", "save", encode(Params{"chat": -1, "rules": disabled, "confirmPending": 1}), auth.CSRF, 200)
	}
	if count("SELECT COUNT(*) FROM scheduled_jobs WHERE kind='cancel' AND status='wait' AND chat=-1 AND uid=22") != 1 {
		t.Fatal("duplicate cancellation for one session")
	}
	request("POST", "save", encode(Params{"chat": -1, "rules": rules}), auth.CSRF, 409)
	drain()
	request("POST", "save", encode(Params{"chat": -1, "rules": disabled, "confirmPending": 1}), auth.CSRF, 409)
	if state().Owned != -1 || state().Phase != "none" {
		t.Fatal("disabling verification failed to unlock")
	}
	request("POST", "save", encode(Params{"chat": -1, "rules": rules}), auth.CSRF, 200)
	drain()
	ingest(command(202, "/mute 1m", 11))
	until := state().Manual
	if until <= now() {
		t.Fatal("manual mute missing")
	}
	mu.Lock()
	remote = Member{Status: "member", User: User{ID: 22}}
	mu.Unlock()
	ingest(Update{ID: 203, Change: &Change{Chat: chat, Date: until, From: User{ID: 22}, Old: Member{Status: "restricted", Present: true}, New: Member{Status: "member", User: User{ID: 22}}}})
	if state().Phase == "review" || state().Manual != 0 || state().Owned != -1 {
		t.Fatal("natural expiry flagged as external change")
	}
	exec("UPDATE members SET phase='review', review_from='passed' WHERE chat=-1 AND uid=22")
	request("POST", "review", encode(Params{"chat": -1, "uid": 22, "version": "0"}), auth.CSRF, 409)
	req := encode(Params{"chat": -1, "uid": 22, "version": memberVersion(state())})
	var review struct{ Job int64 }
	must(t, json.Unmarshal([]byte(request("POST", "review", req, auth.CSRF, 200)), &review))
	if review.Job == 0 {
		t.Fatal("missing review ticket")
	}
	request("POST", "review", req, auth.CSRF, 409)
	drain()
	if state().Phase != "passed" {
		t.Fatal("review lost existing verification")
	}
	request("POST", "save", "{} {}", auth.CSRF, 400)
	s.observe = true
	request("POST", "save", encode(Params{"chat": -1, "rules": disabled}), auth.CSRF, 403)
	s.observe = false
	exec("INSERT INTO bot_chats(chat,title,kind) VALUES(-704,'离线群','supergroup')")
	exec("INSERT INTO managed_groups(chat,rules) VALUES(-704,?)", encode(rules))
	must(t, transact(ctx, db, func(tx *sql.Tx) error {
		pending := State{Chat: -704, UID: 704, Phase: "pending", SID: randomID(), Prompt: 55, Policy: rules}
		if err := pending.save(tx); err != nil {
			return err
		}
		passed := State{Chat: -704, UID: 705, Phase: "passed", Owned: 0, Manual: now() + 25}
		if err := passed.save(tx); err != nil {
			return err
		}
		for _, e := range []Event{{Kind: "menu", Chat: -704}, {Kind: "mute", Chat: -704, UID: 705, Actor: 11}, {Kind: "release", Chat: -704, UID: 705}, {Kind: "join", Chat: -704, UID: 706}} {
			if err := queue(tx, e, now()); err != nil {
				return err
			}
		}
		return nil
	}))
	claimed, err := s.claim(ctx)
	must(t, err)
	if claimed.Kind != "menu" || claimed.Chat != -704 {
		t.Fatal("unexpected claim", claimed)
	}
	setStatus := func(code int) { mu.Lock(); inspectStatus = code; mu.Unlock() }
	disable := Params{"chat": -704, "rules": defaults(), "confirmPending": 1}
	for _, code := range []int{429, 503} {
		setStatus(code)
		request("POST", "save", encode(disable), auth.CSRF, 503)
	}
	setStatus(403)
	request("POST", "save", encode(Params{"chat": -1, "rules": rules}), auth.CSRF, 400)
	request("POST", "save", encode(Params{"chat": -888, "rules": defaults(), "confirmOffline": true}), auth.CSRF, 409)
	request("POST", "save", encode(disable), auth.CSRF, 412)
	if count("SELECT COUNT(*) FROM verification_prompts WHERE uid=704") != 1 ||
		count("SELECT COUNT(*) FROM managed_groups WHERE chat=-704 AND rules->>'$.verify'='true'") != 1 {
		t.Fatal("temporary failure or unconfirmed disable altered the group")
	}
	disable["confirmOffline"] = true
	disable["confirmPending"] = 0
	request("POST", "save", encode(disable), auth.CSRF, 409)
	disable["confirmPending"] = 1
	body := request("POST", "save", encode(disable), auth.CSRF, 200)
	if !strings.Contains(body, `"offline":true`) ||
		count("SELECT COUNT(*) FROM members WHERE chat=-704 AND phase='review' AND sid='' AND owned=0") != 2 ||
		count("SELECT COUNT(*) FROM members WHERE chat=-704 AND uid=705 AND review_from='passed'") != 1 ||
		count("SELECT COUNT(*) FROM verification_prompts WHERE uid=704") != 0 ||
		count("SELECT COUNT(*) FROM verification_sessions WHERE chat=-704 AND ended=0") != 0 ||
		count("SELECT COUNT(*) FROM scheduled_jobs WHERE chat=-704 AND status IN('wait','running')") != 0 ||
		count("SELECT COUNT(*) FROM scheduled_jobs WHERE chat=-704 AND uid=706 AND status='review' AND kind='seen_join'") != 1 ||
		count("SELECT COUNT(*) FROM bot_chats WHERE chat=-704 AND state='unknown'") != 1 ||
		count("SELECT COUNT(*) FROM audit_logs WHERE chat=-704 AND action='disable_offline'") != 1 {
		t.Fatal("offline disable left active sessions or jobs")
	}
	mu.Lock()
	menus := calls["/setMyCommands"]
	mu.Unlock()
	must(t, s.run(ctx, claimed))
	mu.Lock()
	staleMenu := menus != calls["/setMyCommands"]
	mu.Unlock()
	if staleMenu {
		t.Fatal("menu was sent after offline cancellation")
	}
	request("POST", "save", encode(Params{"chat": -1, "rules": defaults(), "confirmOffline": true}), auth.CSRF, 200)
	if count("SELECT COUNT(*) FROM managed_groups WHERE chat=-1 AND rules->>'$.verify'='false'") != 1 ||
		count("SELECT COUNT(*) FROM scheduled_jobs WHERE chat=-1 AND kind='menu' AND status='wait'") != 0 {
		t.Fatal("offline disable failed or queued an unreachable menu")
	}
	setStatus(0)
	request("POST", "save", encode(Params{"chat": -1, "rules": defaults(), "confirmOffline": true}), auth.CSRF, 409)
	// Commands arriving through a delayed poll must not outlive offline mode.
	late := command(799, "/del", 11)
	late.Message.Chat.ID = -704
	late.Message.Date -= 60
	must(t, s.ingest(ctx, []Update{late}))
	request("POST", "save", encode(Params{"chat": -704, "rules": rules}), auth.CSRF, 200)
	late.ID++
	joinBacklog := change(801, true)
	joinBacklog.Change.Chat.ID = -704
	joinBacklog.Change.Date = late.Message.Date
	must(t, s.ingest(ctx, []Update{late, joinBacklog}))
	mu.Lock()
	beforeDeletes := len(deleted)
	mu.Unlock()
	drain()
	mu.Lock()
	replayed := len(deleted) != beforeDeletes
	mu.Unlock()
	if replayed || count("SELECT COUNT(*) FROM scheduled_jobs WHERE chat=-704 AND uid=22 AND kind='seen_join' AND status='review'") != 1 {
		t.Error("offline commands replayed or late join treated as current after reactivation")
	}
	fresh := command(802, "/del", 11)
	fresh.Message.Chat.ID = -704
	fresh.Message.Date = int64(count("SELECT active_after FROM managed_groups WHERE chat=-704")) + 1
	ingest(fresh)
	mu.Lock()
	freshDeletes := len(deleted) - beforeDeletes
	mu.Unlock()
	if freshDeletes != 1 {
		t.Error("current commands no longer work after reactivation")
	}
	if count("SELECT COUNT(*) FROM members WHERE chat=-704 AND uid=704 AND review_from='pending'") != 1 {
		t.Error("offline verification lost its original phase")
	}
	for _, uid := range []int{704, 705} {
		current, e := s.state(ctx, -704, int64(uid))
		must(t, e)
		request("POST", "review", encode(Params{"chat": -704, "uid": uid, "version": memberVersion(current)}), auth.CSRF, 200)
	}
	drain()
	if count("SELECT COUNT(*) FROM members WHERE chat=-704 AND uid=704 AND phase='held' AND sid<>''") != 1 ||
		count("SELECT COUNT(*) FROM members WHERE chat=-704 AND uid=705 AND phase='passed' AND sid=''") != 1 {
		t.Error("review after reactivation did not respect earlier verification")
	}
	t.Run("access", func(t *testing.T) { testAccess(t, s, db, request, auth.CSRF, ingest) })
	t.Run("community", func(t *testing.T) { s.last.Store(now()); testCommunity(t, s, db, ingest, drain) })
	t.Run("moderation", func(t *testing.T) {
		cfg := defaults()
		cfg.Guard = Guard{Tools: true, WarnDays: 1, AlertAt: 2}
		exec("INSERT INTO managed_groups(chat,rules) VALUES(-88662,?)", encode(cfg))
		m := Message{ID: 3, Chat: Chat{ID: -88662, Type: "supergroup"}, From: User{ID: 11}, Date: now(), Reply: &Message{From: User{ID: 33}, ID: 1, Date: now()}, Text: "/warn"}
		msg := Message{ID: 1, Chat: m.Chat, From: User{ID: 33}, Date: now(), Text: "example"}
		ingest(Update{ID: 88898, Message: &msg})
		purge := m
		purge.ID = 2
		purge.Text = "/purge"
		ingest(Update{ID: 88899, Message: &purge})
		if count("SELECT COUNT(*) FROM moderation_actions WHERE chat=-88662 AND action='deleteMessages' AND result='done'") != 1 {
			t.Fatal("purge without flood tracking")
		}
		ingest(Update{ID: 88901, Message: &m}, Update{ID: 88901, Message: &m})
		if count("SELECT COUNT(*) FROM warnings WHERE uid=33 AND revoked=0") != 1 {
			t.Fatal("warn dedup")
		}
		m.From.ID = 704
		ingest(Update{ID: 88911, Message: &m})
		m.From.ID = 11
		m.Reply.From.ID = 99
		ingest(Update{ID: 88912, Message: &m})
		if count("SELECT COUNT(*) FROM warnings WHERE chat=-88662") != 1 {
			t.Fatal("protected target or unauthorized command")
		}
		m.Reply.From.ID = 33
		m.Text = "/unwarn"
		ingest(Update{ID: 88902, Message: &m})
		if count("SELECT COUNT(*) FROM warnings WHERE uid=33 AND revoked=0") != 0 {
			t.Fatal("undo")
		}
		request("POST", "list", encode(Params{"chat": -88662, "ids": []int64{33, 704}, "policy": "white"}), auth.CSRF, 200)
		if count("SELECT COUNT(*) FROM audit_logs WHERE chat=-88662 AND batch_id IS NOT NULL AND JSON_LENGTH(targets)=2 AND details->>'$.policy'='white'") != 1 {
			t.Fatal("missing list audit")
		}
		if count("SELECT COUNT(*) FROM access_list WHERE policy='white'") != 2 {
			t.Fatal("batch")
		}
		cfg.Guard.Action = "steps"
		cfg.Guard.Steps = "warn,10m"
		cfg.Guard.Words = "spam"
		exec("UPDATE managed_groups SET rules=? WHERE chat=-88662", encode(cfg))
		m.From.ID = 705
		m.Text = "spam"
		m.ID = 905
		m.Reply = nil
		ingest(Update{ID: 88915, Message: &m}, Update{ID: 88916, Message: &m})
		if count("SELECT COUNT(*) FROM warnings WHERE uid=705") != 1 {
			t.Fatal("duplicate automatic penalty")
		}
		cfg.Guard.Action = "log"
		exec("UPDATE managed_groups SET rules=? WHERE chat=-88662", encode(cfg))
		m.ID++
		m.Text = "/help spam"
		ingest(Update{ID: 88917, Message: &m})
		if count("SELECT COUNT(*) FROM guard_hits WHERE chat=-88662") != 2 {
			t.Fatal("command bypassed guard")
		}
		bad := cfg.Guard
		bad.Steps = "0m"
		if bad.valid() {
			t.Fatal("invalid penalty")
		}
	})
	t.Run("guard checks", func(t *testing.T) {
		cfg := defaults()
		cfg.Guard = Guard{Flood: 1, Action: "log", Links: true, Cooldown: 20}
		exec("INSERT INTO managed_groups(chat,rules) VALUES(-88661,?)", encode(cfg))
		m := Message{ID: 1, Chat: Chat{ID: -88661, Type: "supergroup"}, From: User{ID: 33}, Date: now(), Text: "one"}
		ingest(Update{ID: 88661, Message: &m})
		m.ID++
		ingest(Update{ID: 88662, Message: &m})
		m.ID++
		m.EditDate = now()
		m.Caption = "https://example.com"
		ingest(Update{ID: 88663, Edited: &m}, Update{ID: 88664, Edited: &m})
		m.From.ID = 11
		m.ID++
		ingest(Update{ID: 88665, Edited: &m})
		if count("SELECT COUNT(*) FROM guard_hits WHERE chat=-88661") != 2 {
			t.Fatal("guard dedup/exemption")
		}
		exec("INSERT INTO members(chat,uid,phase,review_from) VALUES(-88661,33,'review','passed')")
		request("POST", "scan", encode(Params{"chat": -88661}), auth.CSRF, 200)
		drain()
		if !strings.Contains(request("GET", "members?q=88661", "", "", 200), "passed") {
			t.Fatal("scan or search")
		}
		must(t, transact(ctx, db, func(tx *sql.Tx) error {
			for _, want := range []bool{true, false} {
				ok, err := allowReply(tx, Event{Chat: -88661, Actor: 33, Arg: "abc"}, 20)
				if err != nil || ok != want {
					t.Fatal("cooldown", err)
				}
			}
			return nil
		}))
	})
	t.Run("keyword replies", func(t *testing.T) {
		cfg := defaults()
		cfg.KeywordEnabled = true
		cfg.Keywords = []KeywordRule{{"群规", "contains", "群规 <详情>"}}
		exec("INSERT INTO managed_groups(chat,rules) VALUES(-88882,?)", encode(cfg))
		u := Update{ID: 88001, Message: &Message{ID: 781, Date: now(), Topic: 42, Chat: Chat{ID: -88882, Type: "supergroup"}, From: User{ID: 888}, Text: "个人内容，哪里看群规"}}
		s.observe = true
		ingest(u)
		s.observe = false
		if count("SELECT COUNT(*) FROM scheduled_jobs WHERE kind='keyword'") != 0 {
			t.Fatal("observation triggered keyword")
		}
		must(t, s.ingest(ctx, []Update{u, u}))
		if count("SELECT COUNT(*) FROM scheduled_jobs WHERE kind='keyword' AND payload NOT LIKE '%个人内容%' AND payload NOT LIKE '%详情%'") != 1 {
			t.Fatal("duplicate or sensitive job")
		}
		drain()
		ingest(u)
		u.ID++
		must(t, s.ingest(ctx, []Update{u}))
		exec("UPDATE managed_groups SET rules=? WHERE chat=-88882", encode(defaults()))
		drain()
		if count("SELECT COUNT(*) FROM message_deliveries WHERE chat=-88882 AND status='sent'") != 1 ||
			count("SELECT COUNT(*) FROM members WHERE chat=-88882") != 0 {
			t.Fatal("unexpected delivery or state change")
		}
		cfg.Keywords = []KeywordRule{{"^查询(.+)$", "regex", "编号 $1"}}
		u.ID++
		u.Message.Text = "查询AbC"
		body := encode(Params{"rules": cfg, "sample": u.Message.Text})
		request("POST", "keyword-test", body, "", 403)
		if got := request("POST", "keyword-test", body, auth.CSRF, 200); !strings.Contains(got, "编号 AbC") {
			t.Fatal(got)
		}
		exec("UPDATE managed_groups SET rules=? WHERE chat=-88882", encode(cfg))
		must(t, s.ingest(ctx, []Update{u, u}))
		if count("SELECT COUNT(*) FROM scheduled_jobs WHERE kind='keyword' AND status='wait' AND payload NOT LIKE '%AbC%' AND payload->>'$.ReplyKey' IS NOT NULL") != 1 {
			t.Fatal("capture leaked or missing reply key")
		}
		drain()
		u.ID++
		must(t, s.ingest(ctx, []Update{u}))
		s.keywordReplies.Clear()
		drain()
		cfg.Keywords[0].Word = ".*"
		request("POST", "keyword-test", encode(Params{"rules": cfg, "sample": "a"}), auth.CSRF, 400)
		request("POST", "save", encode(Params{"rules": cfg, "chat": -88882}), auth.CSRF, 400)
		mu.Lock()
		defer mu.Unlock()
		if len(keywordReplies) != 2 || keywordReplies[1]["text"] != "编号 AbC" {
			t.Fatal("expected one static and one dynamic reply")
		}
		p := keywordReplies[0]
		if p["chat_id"] != float64(-88882) || p["message_thread_id"] != float64(42) ||
			p["parse_mode"] != nil || encode(p["reply_parameters"]) != `{"message_id":781}` {
			t.Fatal(p)
		}
	})
	testScanAndMonitor(t, s, db)
	testLifecycle(t, s, db)
	request("POST", "logout", "{}", auth.CSRF, 200)
	request("GET", "overview", "", "", 401)
	if os.Getenv("CHECK_UI") == "1" {
		site, e := fs.Sub(assets, "web/dist")
		must(t, e)
		exec("INSERT INTO members(chat,uid,phase,review_from) VALUES(-704,810,'review','none')")
		s.local = true
		server := httptest.NewServer(s.routes(site))
		defer server.Close()
		cmd := process.Command("node", "web/tests/browser.cjs", server.URL)
		out, e := cmd.CombinedOutput()
		t.Log(string(out))
		must(t, e)
	}
	ingest(Update{ID: 25, Message: &Message{Chat: chat, To: -100123}}, Update{ID: 26, Message: &Message{Chat: Chat{ID: -100123, Title: "新群", Type: "supergroup"}, Old: -1}})
	if count("SELECT COUNT(*) FROM members WHERE chat=-100123") != 1 {
		t.Fatal("group migration")
	}
	t.Run("poll_dispatch_restart", func(t *testing.T) { testPipeline(t, db) })
	t.Run("failed_deliveries_and_legacy", func(t *testing.T) { testEdgeCases(t, db) })
	t.Run("transition_safety", func(t *testing.T) { testTransitionSafety(t, db) })
	t.Run("legacy_backfill", func(t *testing.T) { testImportBackfill(t, db) })
	t.Run("menu_cleanup", func(t *testing.T) { testMenuCleanup(t, db) })
	t.Run("external_unmute", func(t *testing.T) {
		s.last.Store(now())
		const group = -9090
		cfg := defaults()
		cfg.Mute = true
		cfg.Attempts = 2
		cfg.Failure = "kick"
		exec("INSERT INTO bot_chats(chat,title,kind) VALUES(?,'解禁测试','supergroup')", group)
		exec("INSERT INTO managed_groups(chat,rules) VALUES(?,?)", group, encode(cfg))
		setMute := func(id, until int64) {
			mu.Lock()
			remote = Member{User: User{ID: 22}, Status: "restricted", Present: true, Until: until}
			next := remote
			mu.Unlock()
			ingest(Update{ID: id, Change: &Change{Chat: Chat{ID: group, Type: "supergroup", Title: "解禁测试"}, Date: now(), From: User{ID: 12}, Old: Member{Status: "member", User: User{ID: 22}}, New: next}})
		}
		changed := func() int { mu.Lock(); defer mu.Unlock(); return calls["/restrictChatMember"] }
		admin := func(id, actor int64) {
			u := command(id, "/unmute", actor)
			u.Message.Chat.ID = group
			ingest(u)
		}
		before := changed()
		setMute(91001, 0)
		// A task queued by an older build has no explicit direct-reply evidence.
		must(t, transact(ctx, db, func(tx *sql.Tx) error {
			return queue(tx, Event{Kind: "unmute", Chat: group, UID: 22, Actor: 11, Seq: 91002, Date: now()}, now())
		}))
		drain()
		if count("SELECT COUNT(*) FROM external_mutes WHERE chat=-9090") != 1 {
			t.Fatal("legacy unmute invalidated current mute")
		}
		admin(91002, 33)
		ingest(msgUpdate(91003, "/unmute", 0))
		if changed() != before || count("SELECT COUNT(*) FROM external_mutes WHERE chat=-9090 AND prompt>0") != 0 {
			t.Fatal("unprivileged or disabled unmute")
		}
		admin(91004, 11)
		if changed() != before+1 || count("SELECT COUNT(*) FROM external_mutes WHERE chat=-9090") != 0 {
			t.Fatal("admin unmute failed")
		}
		cfg.SelfUnmute = true
		exec("UPDATE managed_groups SET rules=? WHERE chat=?", encode(cfg), group)
		setMute(91005, now()+3600)
		ask := func(id int64) (int64, string) {
			t.Helper()
			ingest(msgUpdate(id, "/unmute", 0))
			var q string
			var msg int64
			must(t, db.QueryRow("SELECT prompt,question FROM external_mutes WHERE chat=? AND uid=22", group).Scan(&msg, &q))
			var l, r int
			if _, err := fmt.Sscanf(q, "%d + %d", &l, &r); err != nil || msg == 0 {
				t.Fatal("missing challenge", err, msg)
			}
			return msg, fmt.Sprint(l + r)
		}
		prompt, _ := ask(91006)
		ingest(msgUpdate(91007, "-1", prompt))
		ingest(msgUpdate(91008, "-1", prompt))
		if changed() != before+1 || count("SELECT COUNT(*) FROM external_mutes WHERE chat=-9090 AND prompt=0 AND cooldown>UNIX_TIMESTAMP()") != 1 {
			t.Fatal("attempt limit")
		}
		ingest(msgUpdate(91009, "/unmute", 0))
		if count("SELECT COUNT(*) FROM external_mutes WHERE chat=-9090 AND prompt>0") != 0 {
			t.Fatal("cooldown bypass")
		}
		setMute(91010, 0)
		prompt, answer := ask(91011)
		setMute(91012, 0)
		ingest(msgUpdate(91013, answer, prompt))
		if changed() != before+1 {
			t.Fatal("old answer lifted new restriction")
		}
		prompt, answer = ask(91014)
		fake := msgUpdate(91015, answer, prompt)
		fake.Message.Chat.ID = 33
		fake.Message.From.ID = 33
		ingest(fake)
		if changed() != before+1 {
			t.Fatal("another member's reply was accepted")
		}
		ingest(msgUpdate(91016, answer, prompt), msgUpdate(91017, answer, prompt))
		if changed() != before+2 || count("SELECT COUNT(*) FROM moderation_actions WHERE chat=-9090 AND actor=22 AND result='done'") != 1 {
			t.Fatal("expected exactly one self unmute")
		}
		m, e := s.state(ctx, group, 22)
		must(t, e)
		if m.Phase != "none" || m.Owned != -1 {
			t.Fatal("self unmute altered verification state")
		}
		setMute(91018, 0)
		prompt, answer = ask(91019)
		exec("UPDATE external_mutes SET deadline=? WHERE chat=?", now()-5, group)
		ingest(msgUpdate(91020, answer, prompt))
		if changed() != before+2 {
			t.Fatal("expired challenge accepted")
		}
		prompt, answer = ask(91021)
		cfg.SelfUnmute = false
		exec("UPDATE managed_groups SET rules=? WHERE chat=?", encode(cfg), group)
		ingest(msgUpdate(91022, answer, prompt))
		if changed() != before+2 {
			t.Fatal("disabled group accepted answer")
		}
	})

}
func testExport(t *testing.T, db *sql.DB) {
	ctx := context.Background()
	conn, err := db.Conn(ctx)
	must(t, err)
	defer conn.Close()
	for _, q := range []string{
		"CREATE TEMPORARY TABLE tg_groups (id BIGINT, bot VARCHAR(64),chat BIGINT,title VARCHAR(255), type VARCHAR(32),rules JSON)",
		"CREATE TEMPORARY TABLE tg_members(id BIGINT,group_id BIGINT,uid BIGINT,phase VARCHAR(24),manual_until BIGINT,owned_until BIGINT,conflict TINYINT(1),membership_date BIGINT)",
		"CREATE TEMPORARY TABLE tg_actions(id BIGINT, bot VARCHAR(64),chat BIGINT,target BIGINT,action VARCHAR(32),result VARCHAR(20),delivery VARCHAR(16),created BIGINT)",
		"CREATE TEMPORARY TABLE tg_bot_chats(id BIGINT,bot VARCHAR(64),chat BIGINT,title VARCHAR(255),state VARCHAR(12))",
		"INSERT INTO tg_groups VALUES(3,'55',-53,'迁移群','supergroup','" + encode(defaults()) + "')",
		"INSERT INTO tg_members VALUES(5,3,12,'held',0,0,1,100)",
		"INSERT INTO tg_actions VALUES(2,'55',-53,12,'join','working',NULL,100)",
		"INSERT INTO tg_bot_chats VALUES(1,'55',-53,'迁移群','member')",
		// Bot keys are strings. A different bot can have a numeric prefix.
		"INSERT INTO tg_groups VALUES(9,'55abc',-66,'其他群','supergroup','" + encode(defaults()) + "')",
		"INSERT INTO tg_members VALUES(7,9,42,'held',0,0,1,100)",
		"INSERT INTO tg_actions VALUES(4,'55abc',-66,42,'join','working',NULL,100)",
		"INSERT INTO tg_bot_chats VALUES(3,'55abc',-66,'其他群','member')",
		"SET @bot=55",
	} {
		_, err = conn.ExecContext(ctx, q)
		must(t, err)
	}
	raw, err := os.ReadFile("scripts/export.sql")
	must(t, err)
	var data strings.Builder
	for _, q := range strings.Split(string(raw), ";") {
		q = strings.TrimSpace(q)
		if q == "" {
			continue
		}
		rows, err := conn.QueryContext(ctx, q)
		must(t, err)
		for rows.Next() {
			var line string
			must(t, rows.Scan(&line))
			data.WriteString(line + "\n")
		}
		must(t, rows.Err())
		must(t, rows.Close())
	}
	if strings.Count(data.String(), "\n") != 4 || strings.Contains(data.String(), "55abc") {
		t.Error("export did not isolate the selected bot")
	}
	must(t, importLegacy(ctx, db, strings.NewReader(data.String()), false))
}

func testLegacyLimits(t *testing.T, db *sql.DB) {
	r := defaults()
	r.Verify = true
	r.Max = 525600
	r.Default = 30000
	data := encode(Legacy{Kind: "group", Source: "9:group:99", Type: "supergroup", Chat: -9, Rules: r}) + "\n" + encode(Legacy{Kind: "member", Source: "9:member:99", Chat: -9, UID: 55, Manual: now() + 3000000, Phase: "passed"})
	must(t, importLegacy(context.Background(), db, strings.NewReader(data), false))
}

func TestUpdateDecoding(t *testing.T) {
	bot := User{ID: 99, Username: "fixture"}
	for _, item := range []struct{ payload, want string }{
		{`{"update_id":5,"message":{"from":{"id":25},"chat":{"id":-1,"type":"supergroup"},"text":"/mute 5m"}}`, "usage"},
		{`{"update_id":6,"message":{"from":{"id":25},"chat":{"id":-1,"type":"group"},"text":"/del","reply_to_message":{"message_id":88,"photo":[],"from":{"id":22}}}}`, "del"},
		{`{"update_id":7,"message":{"from":{"id":25},"chat":{"id":-1,"type":"supergroup"},"text":"/checkin@other"}}`, ""},
		{`{"update_id":8,"chat_member":{"chat":{"id":-1,"type":"supergroup"},"old_chat_member":{"status":"left"},"new_chat_member":{"status":"restricted","is_member":true,"user":{"id":20}}}}`, "join"},
	} {
		var u Update
		must(t, json.Unmarshal([]byte(item.payload), &u))
		_, _, e := normalize(u, bot)
		if e.Kind != item.want {
			t.Fatalf("%s: %q", item.payload, e.Kind)
		}
	}
	if strings.Contains(mention(&State{UID: 11, Name: "<b>a</b>"}), "<b>") {
		t.Fatal("unescaped member name")
	}
}
