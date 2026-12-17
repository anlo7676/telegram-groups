package groups

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Exercise the actual polling, commit, worker and acknowledgement path.
func testPipeline(t *testing.T, db *sql.DB) {
	bot := User{ID: 99, Username: "fixture"}
	var sent atomic.Int32
	confirmed := make(chan struct{})
	var once sync.Once
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p Params
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			t.Error(err)
			return
		}
		switch r.URL.Path {
		case "/getUpdates":
			if p["offset"] == float64(10001) {
				once.Do(func() { close(confirmed) })
				<-r.Context().Done()
				return
			}
			e := Update{ID: 10000, Message: &Message{ID: 901, Date: now(), Text: "/help", Chat: Chat{ID: 55, Type: "private"}, From: User{ID: 55}}}
			respond(w, Params{"ok": true, "result": []Update{e, e}})
		case "/sendMessage":
			if p["chat_id"] != float64(55) {
				t.Error("cross-chat delivery")
			}
			sent.Add(1)
			respond(w, Params{"ok": true, "result": Message{ID: 902}})
		default:
			t.Errorf("unexpected method %s", r.URL.Path)
			w.WriteHeader(400)
		}
	}))
	defer api.Close()
	s := &Service{db: db, bot: bot, api: Client{api.URL + "/", api.Client()}}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	var wg sync.WaitGroup
	wg.Go(func() { s.poll(ctx) })
	wg.Go(func() { s.dispatch(ctx) })
	defer func() { cancel(); wg.Wait() }()
	select {
	case <-confirmed:
	case <-ctx.Done():
		t.Fatal("poll offset was not advanced")
	}
	for {
		var count int
		must(t, db.QueryRow("SELECT COUNT(*) FROM message_deliveries WHERE chat=55 AND msg=902 AND status='sent'").Scan(&count))
		if count == 1 {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("no committed response")
		case <-time.After(25 * time.Millisecond):
		}
	}
	cancel()
	wg.Wait()
	if sent.Load() != 1 {
		t.Fatal("duplicate delivery")
	}
	// Interrupted joins must be reviewable and must not replay on startup.
	event := Event{Chat: -100123, UID: 301, Kind: "join", Date: now(), Seq: 12345}
	must(t, transact(context.Background(), db, func(tx *sql.Tx) error { return queue(tx, event, now()) }))
	j, err := s.claim(context.Background())
	must(t, err)
	if j.UID != event.UID {
		t.Fatal("unexpected job")
	}
	_, err = db.Exec("UPDATE scheduled_jobs SET status='sending' WHERE id=?", j.ID)
	must(t, err)
	_, err = db.Exec("INSERT INTO moderation_actions VALUES(?,?,?,?,?,'sending',?)", j.ID, event.Chat, event.UID, 0, "restrictChatMember", now())
	must(t, err)
	must(t, s.recoverJobs(context.Background(), 0))
	m, err := s.state(context.Background(), event.Chat, event.UID)
	must(t, err)
	if m.Phase != "review" || m.Owned != -1 {
		t.Fatal("uncertain restriction was not quarantined")
	}
	var outcome string
	must(t, db.QueryRow("SELECT result FROM moderation_actions WHERE job=?", j.ID).Scan(&outcome))
	if outcome != "unknown" {
		t.Fatal(outcome)
	}
	// An interrupted send while the service stays up must also reach member review.
	event.UID++
	bg := context.Background()
	must(t, transact(bg, db, func(tx *sql.Tx) error { return queue(tx, event, now()) }))
	stalled, err := s.claim(bg)
	must(t, err)
	_, err = db.Exec("UPDATE scheduled_jobs SET status='sending',updated=? WHERE id=?", now()-301, stalled.ID)
	must(t, err)
	_, err = db.Exec("INSERT INTO moderation_actions VALUES(?,?,?,?,?,'sending',?)", stalled.ID, event.Chat, event.UID, 0, "restrictChatMember", now())
	must(t, err)
	must(t, s.recoverJobs(bg, now()-300))
	m, err = s.state(bg, event.Chat, event.UID)
	must(t, err)
	if m.Phase != "review" {
		t.Fatal("stalled restriction not visible to moderators")
	}
	late := task{Service: s, Job: stalled, ctx: bg}
	if late.finish() != errConflict {
		t.Fatal("late completion overwrote review")
	}
	must(t, db.QueryRow("SELECT result FROM moderation_actions WHERE job=?", stalled.ID).Scan(&outcome))
	if outcome != "unknown" {
		t.Fatal(outcome)
	}
}

func testEdgeCases(t *testing.T, db *sql.DB) {
	ctx := context.Background()
	exec := func(q string, args ...any) sql.Result {
		t.Helper()
		r, err := db.Exec(q, args...)
		must(t, err)
		return r
	}
	count := func(q string, args ...any) int {
		t.Helper()
		var n int
		must(t, db.QueryRow(q, args...).Scan(&n))
		return n
	}
	rules := defaults()
	rules.Verify, rules.Failure = true, "kick"
	var lines []string
	for _, v := range []Legacy{
		{Kind: "group", Source: "test:group", Chat: -702, Type: "supergroup", Rules: rules},
		{Kind: "member", Source: "test:held", Chat: -702, UID: 702, Phase: "held"},
		{Kind: "member", Source: "test:cancelled", Chat: -702, UID: 703, Phase: "cancelled"},
		{Kind: "member", Source: "test:cancelling", Chat: -702, UID: 706, Phase: "cancelling"},
		{Kind: "member", Source: "test:releasing", Chat: -702, UID: 707, Phase: "releasing"},
		{Kind: "action", Source: "test:uncertain", Chat: -702, Result: "uncertain"},
		{Kind: "action", Source: "test:delivery", Chat: -702, Result: "done", Delivery: "uncertain"},
	} {
		lines = append(lines, encode(v))
	}
	for range 2 {
		must(t, importLegacy(ctx, db, strings.NewReader(strings.Join(lines, "\n")), true))
	}
	if count("SELECT COUNT(*) FROM scheduled_jobs WHERE chat=-702 AND status='review' AND kind='legacy'") != 2 ||
		count("SELECT COUNT(*) FROM migration_map WHERE source_id='test:delivery' AND summary->>'$.delivery'='uncertain'") != 1 {
		t.Error("uncertain legacy outcome missing or duplicated")
	}
	if count("SELECT COUNT(*) FROM members WHERE chat=-702 AND uid=703 AND phase='none'") != 1 {
		t.Error("cancelled session still requires verification")
	}
	var restricted atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p Params
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			t.Error(err)
			return
		}
		var result any = true
		switch r.URL.Path {
		case "/getChatMember":
			id := int64(p["user_id"].(float64))
			result = Member{Status: "member", User: User{ID: id}}
			if id == 99 {
				result = Member{Status: "administrator", Restrict: true, User: User{ID: id}}
			}
		case "/restrictChatMember":
			restricted.Add(1)
		case "/sendMessage":
			result = Params{} // Missing Telegram message ID.
		default:
			t.Errorf("unexpected API action %s", r.URL.Path)
		}
		respond(w, Params{"ok": true, "result": result})
	}))
	defer srv.Close()
	s := &Service{db: db, bot: User{ID: 99}, api: Client{srv.URL + "/", srv.Client()}}
	s.last.Store(now())
	job := func(e Event) Job {
		t.Helper()
		id, err := exec("INSERT INTO scheduled_jobs(chat,uid,kind,payload,due,status,updated) VALUES(?,?,?,?,?,'running',?)", e.Chat, e.UID, e.Kind, encode(e), now(), now()).LastInsertId()
		must(t, err)
		return Job{ID: id, Event: e}
	}
	for uid, phase := range map[int64]string{706: "none", 707: "passed"} {
		must(t, s.run(ctx, job(Event{Kind: "review", Chat: -702, UID: uid, Phase: "review", Generation: 1})))
		member, err := s.state(ctx, -702, uid)
		must(t, err)
		if member.Phase != phase || member.SID != "" {
			t.Errorf("review of legacy member %d returned %s, want %s", uid, member.Phase, phase)
		}
	}
	noop := job(Event{Kind: "kick", Chat: -702, UID: 702, SID: "obsolete"})
	exec("INSERT INTO moderation_actions VALUES(?,?,?,?,?,'denied',?)", noop.ID, noop.Chat, noop.UID, 0, "unbanChatMember", now())
	must(t, s.run(ctx, noop))
	if count("SELECT COUNT(*) FROM moderation_actions WHERE job=? AND result='denied'", noop.ID) != 1 {
		t.Error("skipped retry recorded as a successful moderation")
	}
	send := job(Event{Kind: "plain", Chat: 702, Arg: "test"})
	jobs := make(chan Job, 1)
	jobs <- send
	close(jobs)
	s.worker(ctx, jobs)
	if count("SELECT COUNT(*) FROM message_deliveries d JOIN scheduled_jobs j ON j.id=d.job WHERE j.id=? AND j.status='review' AND d.status='unknown'", send.ID) != 1 {
		t.Error("ambiguous delivery stuck in sending")
	}
	m, err := s.state(ctx, -702, 702)
	must(t, err)
	must(t, s.run(ctx, job(Event{Kind: "ask", Chat: m.Chat, UID: m.UID, SID: m.SID})))
	m, err = s.state(ctx, -702, 702)
	must(t, err)
	if restricted.Load() != 1 || m.Owned != 0 || m.Question == "" {
		t.Error("restarted verification did not acquire restriction")
	}
	// The member tried to verify but the first question never reached them.
	deadline := now() - 65
	exec("UPDATE verification_sessions SET deadline=?,notice=88,prompt=0 WHERE sid=?", deadline, m.SID)
	exec("UPDATE members SET owned=0 WHERE chat=-702 AND uid=702")
	must(t, s.run(ctx, job(Event{Kind: "timeout", Chat: m.Chat, UID: m.UID, SID: m.SID, Other: deadline + 60})))
	m, err = s.state(ctx, -702, 702)
	must(t, err)
	if m.Phase != "held" || count("SELECT COUNT(*) FROM scheduled_jobs WHERE chat=-702 AND kind='kick' AND status='wait'") != 0 {
		t.Error("undelivered question caused removal")
	}
	// A timely request can be waiting in either the private or the group queue.
	deadline = now() - 70
	exec("UPDATE members SET phase='pending' WHERE chat=-702 AND uid=702")
	exec("UPDATE verification_sessions SET deadline=?,notice=90,question='',cooldown=0 WHERE sid=?", deadline, m.SID)
	expired := Event{Kind: "timeout", Chat: m.Chat, UID: m.UID, SID: m.SID, Other: deadline + 60}
	selection := job(Event{Kind: "select", Chat: m.UID, UID: m.UID, SID: m.SID, Date: deadline})
	if err = s.run(ctx, Job{Event: expired}); err != errAwaitDelivery {
		t.Fatal("timeout ignored in-flight private request")
	}
	must(t, s.run(ctx, selection))
	if err = s.run(ctx, Job{Event: expired}); err != errAwaitDelivery {
		t.Fatal("timeout ignored queued question request")
	}
	var ask Job
	var payload []byte
	must(t, db.QueryRow("SELECT id,payload FROM scheduled_jobs WHERE chat=-702 AND kind='ask' AND status='wait'").Scan(&ask.ID, &payload))
	must(t, json.Unmarshal(payload, &ask.Event))
	exec("UPDATE scheduled_jobs SET status='running' WHERE id=?", ask.ID)
	must(t, s.run(ctx, ask))
	if count("SELECT COUNT(*) FROM members WHERE chat=-702 AND uid=702 AND phase='held'") != 1 {
		t.Error("late processing of a timely request must offer another round")
	}
	// A duplicate request from the closed round is not a request to start over.
	must(t, s.run(ctx, job(ask.Event)))
	duplicate := ask.Event
	duplicate.Date = deadline + 5 // Still queued when the first request closed the round.
	must(t, s.run(ctx, job(duplicate)))
	after, err := s.state(ctx, m.Chat, m.UID)
	must(t, err)
	if after.Phase != "held" || after.Deadline != 0 {
		t.Fatal("stale request silently opened a verification round")
	}
	exec("UPDATE members SET phase='pending' WHERE chat=-702 AND uid=702")
	exec("UPDATE verification_sessions SET deadline=?,notice=91 WHERE sid=?", deadline, m.SID)
	// A timely private submission that reached review must not turn into a kick.
	for _, failed := range []Event{
		{Kind: "select", Chat: m.UID, UID: m.UID, SID: m.SID, Date: deadline},
		{Kind: "select", Chat: m.UID, UID: m.UID, Date: deadline},
		{Kind: "ask", Chat: m.Chat, UID: m.UID, SID: m.SID, Date: deadline},
		{Kind: "resolve", Chat: m.UID, UID: m.UID, Msg: 77, Date: deadline},
		{Kind: "answer", Chat: m.Chat, UID: m.UID, SID: m.SID, Msg: 77, Date: deadline},
	} {
		if failed.Msg != 0 {
			exec("UPDATE verification_sessions SET prompt=77 WHERE sid=?", m.SID)
			exec("INSERT IGNORE INTO verification_prompts(uid,msg,sid) VALUES(?,?,?)", m.UID, 77, m.SID)
		}
		for _, closeFirst := range []bool{false, true} {
			j := job(failed)
			exec("UPDATE scheduled_jobs SET status='review' WHERE id=?", j.ID)
			if failed.Kind == "ask" {
				must(t, s.flagReview(ctx, j))
			}
			closeJob := func(tx *sql.Tx) error { return closeReview(tx, j.ID, j.Chat) }
			if closeFirst {
				must(t, transact(ctx, db, closeJob))
			}
			must(t, s.run(ctx, job(expired)))
			if count("SELECT COUNT(*) FROM members WHERE chat=-702 AND uid=702 AND phase='held'") != 1 {
				t.Fatalf("failed %s (closed=%t) must allow another verification attempt", failed.Kind, closeFirst)
			}
			if !closeFirst {
				must(t, transact(ctx, db, closeJob))
			}
			exec("UPDATE members SET phase='pending' WHERE chat=-702 AND uid=702")
			exec("UPDATE verification_sessions SET deadline=?,notice=91,prompt=?,submission_failed=FALSE WHERE sid=?", deadline, failed.Msg, m.SID)
		}
		exec("UPDATE verification_sessions SET prompt=0 WHERE sid=?", m.SID)
	}
	unrelated := job(Event{Kind: "select", Chat: m.UID, UID: m.UID, SID: "other-session", Date: deadline})
	job(Event{Kind: "resolve", Chat: m.UID, UID: m.UID, Msg: 999999, Date: deadline})
	review := job(unrelated.Event)
	exec("UPDATE scheduled_jobs SET status='review' WHERE id=?", review.ID)
	must(t, transact(ctx, db, func(tx *sql.Tx) error { return closeReview(tx, review.ID, review.Chat) }))
	if count("SELECT COUNT(*) FROM verification_sessions WHERE sid=? AND submission_failed", m.SID) != 0 {
		t.Fatal("closing an unrelated review protected this session")
	}
	job(Event{Kind: "select", Chat: m.UID, UID: m.UID, SID: m.SID, Date: deadline + 1})
	must(t, s.run(ctx, job(expired)))
	if count("SELECT COUNT(*) FROM members WHERE chat=-702 AND phase='kicking'") != 1 {
		t.Error("late request postponed the configured timeout policy")
	}
	// A protected round must not disable the failure policy on the following one.
	exec("UPDATE members SET phase='held' WHERE chat=-702 AND uid=702")
	exec("UPDATE verification_sessions SET deadline=0,submission_failed=TRUE WHERE sid=?", m.SID)
	must(t, s.run(ctx, job(Event{Kind: "ask", Chat: m.Chat, UID: m.UID, SID: m.SID, Date: now()})))
	next, err := s.state(ctx, m.Chat, m.UID)
	must(t, err)
	if next.SID == m.SID || next.Phase != "pending" ||
		count("SELECT COUNT(*) FROM verification_sessions WHERE sid=? AND submission_failed=FALSE AND ended=0", next.SID) != 1 {
		t.Fatal("new round inherited a failed submission")
	}
}
