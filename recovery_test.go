package groups

import (
	"context"
	"database/sql"
	"encoding/json"
	"github.com/go-sql-driver/mysql"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
)

func TestRecoveryFlows(t *testing.T) {
	dsn := os.Getenv("TEST_DSN")
	if dsn == "" {
		t.Skip("requires disposable mysql")
	}
	cfg, e := mysql.ParseDSN(dsn)
	must(t, e)
	if cfg.DBName != "tg_groups_test" || !strings.HasPrefix(cfg.Addr, "127.0.0.1:") {
		t.Fatal("only local db")
	}
	db, err := openDB(dsn)
	must(t, err)
	defer db.Close()
	must(t, migrate(db))
	ctx := context.Background()
	exec := func(q string, a ...any) { t.Helper(); _, e := db.Exec(q, a...); must(t, e) }
	var code atomic.Int32
	var until atomic.Int64
	sv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/getChatMember" {
			var p struct {
				ID   int64 `json:"user_id"`
				Chat int64 `json:"chat_id"`
			}
			if !parse(r, &p) {
				t.Error("body")
				return
			}
			m := Member{Status: "member", User: User{ID: p.ID}}
			if p.ID == 200 && until.Load() > 0 {
				m.Status = "restricted"
				m.Present = true
				m.Until = until.Load()
			}
			if p.ID == 99 || p.ID == 201 {
				m.Status = "creator"
			}
			respond(w, Params{"ok": true, "result": m})
			return
		}
		if n := int(code.Load()); n != 0 {
			w.WriteHeader(n)
			respond(w, Params{"error_code": n})
			return
		}
		if r.URL.Path == "/restrictChatMember" {
			var data struct {
				Until int64 `json:"until_date"`
			}
			if err := json.NewDecoder(r.Body).Decode(&data); err != nil {
				t.Error(err)
			}
			until.Store(data.Until)
		}
		respond(w, Params{"ok": true, "result": true})
	}))
	defer sv.Close()
	s := &Service{db: db, api: Client{sv.URL + "/", sv.Client()}, bot: User{ID: 99}}
	s.last.Store(now())
	r := defaults()
	r.Verify = true
	r.Community.Admission = "manual"
	r.Community.Reports = true
	for _, table := range strings.Fields("scheduled_jobs members applications tickets bot_chats managed_groups access_list moderation_actions") {
		exec("delete from " + table)
	}
	exec("insert into bot_chats(chat,title,kind) values(-11,'a','supergroup')")
	exec("insert into managed_groups(chat,rules) values(-11,?)", encode(r))
	exec("insert into access_list values(-11,123,'black','',0)")
	txn := func(f func(t *sql.Tx) error) { t.Helper(); must(t, transact(ctx, db, f)) }
	do := func() Job {
		t.Helper()
		j, e := s.claim(ctx)
		must(t, e)
		if e = s.run(ctx, j); e != nil {
			must(t, s.fail(ctx, j, e))
		}
		return j
	}
	check := func(q, want string) {
		t.Helper()
		var v string
		must(t, db.QueryRow(q).Scan(&v))
		if v != want {
			t.Errorf("%s got %s want %s", q, v, want)
		}
	}
	txn(func(tx *sql.Tx) error {
		return queue(tx, Event{Kind: "join", Chat: -11, UID: 123, Arg: "member", Date: now() - 121, Seq: 11}, now())
	})
	do()
	do()
	check("select phase from members where uid=123", "kicked")
	check("select count(*) from moderation_actions where action='banChatMember' and result='done'", "1")
	exec("insert into applications(chat,uid,seq,contact,sid,question,created,deadline) values(-11,124,1,124,'j_abc','1 + 1',?,?)", now(), now()+280)
	code.Store(400)
	txn(func(tx *sql.Tx) error { return decide(tx, -11, 124, 1, "approve") })
	j := do()
	txn(func(tx *sql.Tx) error { return closeReview(tx, j.ID, -11) })
	check("select concat(status,processing) from applications", "manual0")
	code.Store(503)
	txn(func(tx *sql.Tx) error { return decide(tx, -11, 124, 1, "decline") })
	do()
	check("select concat(status,processing) from applications", "check0")
	if transact(ctx, db, func(tx *sql.Tx) error { return decide(tx, -11, 124, 1, "approve") }) == nil {
		t.Fatal("ambiguous request replay")
	}
	exec("update applications set processing=999")
	txn(func(tx *sql.Tx) error {
		_, e := acceptCommunity(tx, &Event{Kind: "application", Chat: -11, UID: 124, Seq: 2, Date: now()})
		return e
	})
	check("select count(*) from applications", "2")
	check("select status from applications where seq=2", "check")
	ticket := func(uid int64) {
		res, e := db.Exec("insert into tickets(chat,uid,actor,kind,msg,detail,created) values(-11,?,100,'report',10,'',?)", uid, now()-20)
		must(t, e)
		id, e := res.LastInsertId()
		must(t, e)
		txn(func(tx *sql.Tx) error { return ticketAction(tx, -11, id, "ban") })
		if transact(ctx, db, func(tx *sql.Tx) error { return ticketAction(tx, -11, id, "ban") }) == nil {
			t.Fatal("duplicate ticket")
		}
	}
	ticket(125)
	exec("update scheduled_jobs set payload=json_set(payload,'$.Date',?) where kind='case_action'", now()-121)
	do()
	check("select status from tickets where uid=125", "skipped")
	ticket(126)
	do()
	check("select status from tickets where uid=126", "check")
	check("select phase from members where uid=126", "review")
	code.Store(0)
	ticket(127)
	do()
	check("select status from tickets where uid=127", "ban")
	check("select phase from members where uid=127", "kicked")
	for _, status := range []int32{403, 429, 500} {
		code.Store(status)
		exec("UPDATE applications SET status='manual',processing=0 WHERE seq=2")
		txn(func(tx *sql.Tx) error { return decide(tx, -11, 124, 2, "approve") })
		j := do()
		want := "manual"
		if status == 429 {
			exec("UPDATE scheduled_jobs SET due=0,payload=JSON_SET(payload,'$.Date',?) WHERE id=?", now()-130, j.ID)
			do()
		}
		if status == 500 {
			want = "check"
		}
		check("SELECT concat(status,processing) FROM applications WHERE seq=2", want+"0")
	}
	exec("update applications set status='manual' where seq=2")
	txn(func(tx *sql.Tx) error { return decide(tx, -11, 124, 2, "approve") })
	crash, e := s.claim(ctx)
	must(t, e)
	exec("UPDATE applications SET processing=? WHERE seq=2", crash.ID)
	exec("UPDATE scheduled_jobs SET status='sending' WHERE id=?", crash.ID)
	exec("INSERT INTO moderation_actions VALUES(?,-11,124,0,'approveChatJoinRequest','sending',?)", crash.ID, now())
	must(t, s.recoverJobs(ctx, 0))
	check("SELECT concat(status,processing) FROM applications WHERE seq=2", "check0")
	txn(func(tx *sql.Tx) error { return decide(tx, -11, 124, 2, "reconcile") })
	check("SELECT status FROM applications WHERE seq=2", "manual")
	code.Store(0)
	var reviewID int64
	must(t, db.QueryRow("SELECT id FROM tickets WHERE uid=126").Scan(&reviewID))
	txn(func(tx *sql.Tx) error { return ticketAction(tx, -11, reviewID, "reconcile") })
	check("SELECT COUNT(*) FROM scheduled_jobs WHERE kind='case_action' AND status='wait'", "0")
	r.Mute = true
	exec("UPDATE managed_groups SET rules=? WHERE chat=-11", encode(r))
	exec("INSERT INTO members(chat,uid,phase) VALUES(-11,200,'passed'),(-11,201,'passed')")
	txn(func(tx *sql.Tx) error {
		return queueBatch(tx, -11, []int64{200, 201}, "mute", map[int64]string{200: "1", 201: "1"}, "batch-test")
	})
	do()
	do()
	check("SELECT COUNT(*) FROM members WHERE uid=200 AND manual_until>UNIX_TIMESTAMP()", "1")
	check("SELECT COUNT(*) FROM members WHERE uid=201 AND manual_until=0", "1")
	txn(func(tx *sql.Tx) error {
		return queueBatch(tx, -11, []int64{200}, "unmute", map[int64]string{200: "2"}, "unmute-test")
	})
	do()
	check("SELECT COUNT(*) FROM members WHERE uid=200 AND manual_until=0 AND owned=-1", "1")
	exec("INSERT INTO access_list VALUES(-11,202,'black','',0)")
	txn(func(tx *sql.Tx) error {
		return queue(tx, Event{Kind: "join", Chat: -11, UID: 202, Arg: "member", Date: now() - 600, Seq: 250}, now())
	})
	do()
	exec("UPDATE members SET seq=251,phase='passed',stamp=UNIX_TIMESTAMP() WHERE uid=202")
	do()
	check("SELECT COUNT(*) FROM moderation_actions WHERE uid=202", "0")
	check("SELECT phase FROM members WHERE uid=202", "passed")
	ticket(201)
	do()
	check("SELECT status FROM tickets WHERE uid=201", "skipped")
}
