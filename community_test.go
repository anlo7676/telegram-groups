package groups

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestCommunityClock(t *testing.T) {
	at := time.Date(2026, 12, 27, 16, 1, 30, 0, time.UTC)
	c := Community{Announcement: "公告", Weekday: 1, Clock: "00:01"}
	if !c.valid() || !c.due(at) || c.due(at.Add(time.Minute)) || c.due(at.AddDate(0, 0, 1)) {
		t.Fatal("timezone or weekday")
	}
	c.Once = "2026-12-29"
	if c.due(at) || !c.due(at.AddDate(0, 0, 1)) {
		t.Fatal("single date")
	}
	c.Link = "javascript:hello"
	if c.valid() {
		t.Fatal("unsafe link")
	}
}
func testCommunity(t *testing.T, s *Service, db *sql.DB, ingest func(...Update), drain func()) {
	ctx := context.Background()
	exec := func(q string, args ...any) { t.Helper(); _, err := db.Exec(q, args...); must(t, err) }
	n := func(q string) int { t.Helper(); var count int; must(t, db.QueryRow(q).Scan(&count)); return count }
	cfg := defaults()
	cfg.Community = Community{Reports: true, Admission: "quiz", Welcome: "{mention} {name} {group}", Announcement: "公告", Clock: time.Now().In(china).Format("15:04")}
	chat := Chat{ID: -99231, Type: "supergroup", Title: "<测试>"}
	exec("INSERT INTO managed_groups(chat,rules) VALUES(?,?)", chat.ID, encode(cfg))
	req := JoinRequest{Chat: chat, From: User{ID: 33}, Contact: 33, Date: now()}
	ingest(Update{ID: 99231, Request: &req})
	old := n("SELECT prompt FROM applications WHERE uid=33 AND current_round=1")
	if old <= 0 {
		t.Fatal("prompt")
	}
	ingest(Update{ID: 99232, Request: &req})
	if transact(ctx, db, func(tx *sql.Tx) error { return decide(tx, chat.ID, 33, 99231, "approve") }) == nil {
		t.Fatal("stale decision")
	}
	prompt := n("SELECT prompt FROM applications WHERE uid=33 AND current_round=1")
	if old == prompt {
		t.Fatal("stale prompt")
	}
	exec("UPDATE applications SET question='1 + 2' WHERE uid=33")
	reply := Message{Date: now(), ID: 50, Chat: Chat{ID: 33, Type: "private"}, From: User{ID: 33}, Reply: &Message{ID: int64(prompt), From: s.bot}, Text: "3"}
	ingest(Update{ID: 99233, Message: &reply}, Update{ID: 99234, Message: &reply})
	if n("SELECT COUNT(*) FROM applications WHERE status='approved'") != 1 || n("SELECT COUNT(*) FROM moderation_actions WHERE action='approveChatJoinRequest'") != 1 {
		t.Fatal("approval replay")
	}
	req.From.ID = 704
	req.Contact = 704
	ingest(Update{ID: 99235, Request: &req})
	must(t, transact(ctx, db, func(tx *sql.Tx) error { return decide(tx, chat.ID, 704, 99235, "decline") }))
	drain()
	if n("SELECT COUNT(*) FROM applications WHERE status='declined'") != 1 {
		t.Fatal("decline")
	}
	req.From.ID = 705
	req.Contact = 705
	ingest(Update{ID: 99241, Request: &req})
	exec("UPDATE applications SET processing=123 WHERE uid=705")
	if transact(ctx, db, func(tx *sql.Tx) error { return decide(tx, chat.ID, 705, 99241, "approve") }) == nil {
		t.Fatal("ambiguous approval replayed")
	}
	cfg.Community.LogChat = -99239
	exec("INSERT INTO managed_groups(chat,rules) VALUES(-99239,?)", encode(defaults()))
	exec("UPDATE managed_groups SET rules=? WHERE chat=?", encode(cfg), chat.ID)
	report := Message{Chat: chat, ID: 20, From: User{ID: 704}, Text: "/report", Date: now(), Reply: &Message{ID: 18, From: User{ID: 33}}}
	ingest(Update{ID: 99236, Message: &report}, Update{ID: 99237, Message: &report})
	if n("SELECT COUNT(*) FROM tickets WHERE kind='report'") != 1 {
		t.Fatal("duplicate report")
	}
	id := n("SELECT id FROM tickets WHERE kind='report'")
	err := transact(ctx, db, func(tx *sql.Tx) error { return ticketAction(tx, chat.ID+1, int64(id), "delete") })
	if err == nil {
		t.Error("cross-group ticket")
	}
	notice := n("SELECT notice FROM tickets WHERE kind='report'")
	if notice <= 0 {
		t.Fatal("no moderation buttons")
	}
	cb := Callback{ID: "cb", Data: fmt.Sprintf("ticket:%d:%d:ignore", chat.ID, id), From: User{ID: 704}, Message: &Message{Chat: Chat{ID: cfg.Community.LogChat}, ID: int64(notice)}}
	ingest(Update{ID: 99851, Callback: &cb})
	cb.From.ID = 11
	cb.Message.ID++
	ingest(Update{ID: 99852, Callback: &cb})
	if n("SELECT COUNT(*) FROM tickets WHERE status='open'") != 1 {
		t.Fatal("unauthorized or unrelated callback")
	}
	cb.Message.ID--
	ingest(Update{ID: 99853, Callback: &cb}, Update{ID: 99854, Callback: &cb})
	if n("SELECT COUNT(*) FROM tickets WHERE status='ignore'") != 1 || n("SELECT COUNT(*) FROM audit_logs WHERE username='tg:11' AND action='ticket ignore'") != 1 {
		t.Fatal("callback not single use")
	}
	exec("INSERT INTO members(chat,uid,phase) VALUES(?,33,'passed')", chat.ID)
	reply.Text = "/appeal -99231 test"
	reply.Reply = nil
	ingest(Update{ID: 99238, Message: &reply})
	if n("SELECT COUNT(*) FROM tickets WHERE kind='appeal' AND detail='test'") != 1 {
		t.Fatal("appeal")
	}
	at := time.Now()
	cfg.Community.Clock = at.In(china).Format("15:04")
	exec("UPDATE managed_groups SET rules=? WHERE chat=?", encode(cfg), chat.ID)
	for range 2 {
		must(t, s.schedule(ctx, chat.ID, cfg.Community, at))
	}
	if n("SELECT COUNT(*) FROM scheduled_jobs WHERE kind='bulletin'") != 1 {
		t.Fatal("duplicate bulletin")
	}
	drain()
	x := task{Service: s, ctx: ctx, Job: Job{Event: Event{Chat: chat.ID, UID: 33}}, m: State{Name: "<admin>", UID: 33}, rules: cfg}
	p := Params{}
	must(t, x.welcomeParams(p))
	if !strings.Contains(p["text"].(string), "&lt;admin&gt;") {
		t.Fatal(p)
	}
	var u Update
	must(t, json.Unmarshal([]byte(`{"chat_join_request":{"user_chat_id":7,"from":{"id":7},"chat":{"id":-123}}}`), &u))
	if u.Request.Contact != 7 {
		t.Fatal("decode")
	}
}
