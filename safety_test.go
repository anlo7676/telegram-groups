package groups

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestShortMuteNetworkDelay(t *testing.T) {
	if unsafeDeadline(160, 100) || !unsafeDeadline(160, 111) || !unsafeDeadline(160, 135) || unsafeDeadline(0, 200) {
		t.Fatal("deadline guard")
	}
	for i := 0; i < 20; i++ {
		if d := retryDelay(i); d < min(900, 2<<min(i, 9)) || d > 900 {
			t.Fatal(d)
		}
	}
}
func TestConcurrentAdminLogin(t *testing.T) {
	var l loginLimiter
	for range 10 {
		if !l.allow("operator", "127.0.0.1:10", 10) {
			t.Fatal("early throttle")
		}
	}
	if l.allow("Operator", "127.0.0.2:10", 20) || !l.allow("other", "127.0.0.1:10", 20) || !l.allow("operator", "127.0.0.1:10", 60) {
		t.Fatal("wrong throttle scope")
	}
}
func TestSessionDatabaseFailure(t *testing.T) {
	db, err := sql.Open("mysql", "test@tcp(127.0.0.1:1)/tg_groups_test")
	must(t, err)
	must(t, db.Close())
	s := Service{db: db}
	req := httptest.NewRequest("GET", "/api/members", nil)
	req.AddCookie(&http.Cookie{Name: "tg_admin", Value: "opaque"})
	w := httptest.NewRecorder()
	s.routes(assets).ServeHTTP(w, req)
	if w.Code != 503 {
		t.Fatal(w.Code)
	}
}
func TestBackfillAllOutcomeCombinations(t *testing.T) {
	for _, r := range []string{"queued", "working", "needs_admin", "done", "unknown", "uncertain"} {
		for _, d := range []string{"pending", "sending", "unknown", "sent", "uncertain", ""} {
			v := Legacy{Result: r, Delivery: d}
			old := map[string]bool{"working": true, "queued": true, "needs_admin": true}[r] || map[string]bool{"unknown": true, "pending": true, "sending": true}[d]
			uncertain := r == "unknown" || r == "uncertain" || d == "uncertain"
			if v.needsReview(false) != (old || uncertain) || v.needsReview(true) != (!old && uncertain) {
				t.Fatal(r, d)
			}
		}
	}
}
func TestMigrationConcurrentSave(t *testing.T) {
	s := Service{}
	for _, other := range []int64{-9, -135} {
		unlock := s.lockJob(Job{Event: Event{Kind: "migrate", Chat: -8, Other: other}})
		if s.lock(-8).TryLock() || s.lock(other).TryLock() {
			t.Fatal("unlocked migration endpoint")
		}
		unlock()
		if !s.lock(other).TryLock() {
			t.Fatal("lock leaked")
		}
		s.lock(other).Unlock()
	}
}

func testTransitionSafety(t *testing.T, db *sql.DB) {
	ctx := context.Background()
	exec := func(q string, args ...any) sql.Result {
		t.Helper()
		r, err := db.Exec(q, args...)
		must(t, err)
		return r
	}
	const chat = -882
	rules := defaults()
	rules.Verify, rules.Mute, rules.Failure, rules.Attempts = true, true, "kick", 1
	exec("INSERT INTO bot_chats(chat,title,kind) VALUES(?,'regression','supergroup')", chat)
	exec("INSERT INTO managed_groups(chat,rules) VALUES(?,?)", chat, encode(rules))
	var sent atomic.Int32
	var until atomic.Int64
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p Params
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			t.Error(err)
			return
		}
		switch r.URL.Path {
		case "/getChatMember":
			uid := int64(p["user_id"].(float64))
			m := Member{User: User{ID: uid}, Status: "member"}
			if uid == 99 || uid == 11 {
				m.Status = "administrator"
				m.Restrict = true
			} else if until.Load() >= 0 {
				m.Status = "restricted"
				m.Present = true
				m.Until = until.Load()
			}
			respond(w, Params{"ok": true, "result": m})
		case "/restrictChatMember":
			sent.Add(1)
			if p["permissions"].(map[string]any)["can_send_messages"] != true {
				until.Store(int64(p["until_date"].(float64)))
			}
			w.WriteHeader(503)
		default:
			t.Errorf("unexpected mutation %s", r.URL.Path)
			w.WriteHeader(400)
		}
	}))
	defer api.Close()
	s := Service{db: db, bot: User{ID: 99}, api: Client{api.URL + "/", api.Client()}}
	s.last.Store(now())
	job := func(e Event, status string) Job {
		id, err := exec("INSERT INTO scheduled_jobs(chat,uid,kind,payload,due,status,updated) VALUES(?,?,?,?,?,?,?)", e.Chat, e.UID, e.Kind, encode(e), now(), status, now()).LastInsertId()
		must(t, err)
		return Job{ID: id, Event: e}
	}
	save := func(m State) { t.Helper(); must(t, transact(ctx, db, m.save)) }
	state := func(uid int64) State { t.Helper(); m, err := s.state(ctx, chat, uid); must(t, err); return m }
	check := func(j Job, want string) {
		t.Helper()
		var got string
		must(t, db.QueryRow("SELECT status FROM scheduled_jobs WHERE id=?", j.ID).Scan(&got))
		if got != want {
			t.Fatalf("job %d: %s, want %s", j.ID, got, want)
		}
	}

	t.Run("AmbiguousManualMuteAndReceiptUnmute", func(t *testing.T) {
		for _, kind := range []string{"mute", "unmute"} {
			until.Store(-1)
			uid := int64(31)
			e := Event{Kind: kind, UID: uid, Chat: chat, Seq: 8, Date: now(), Actor: 11}
			if kind == "unmute" {
				uid = 32
				until.Store(now() + 300)
				save(State{Chat: chat, UID: uid, Phase: "none", Owned: until.Load(), Manual: until.Load(), Receipt: 832, Seq: 4})
				e.UID, e.Msg = 99, 832
			}
			j := job(e, "running")
			err := s.run(ctx, j)
			if err == nil {
				t.Fatal("accepted ambiguous restriction")
			}
			must(t, s.fail(ctx, j, err))
			check(j, "review")
			if m := state(uid); m.Phase != "review" || m.Manual <= now() {
				t.Fatalf("lost %s %+v", kind, m)
			}
			var actual int64
			must(t, db.QueryRow("SELECT uid FROM scheduled_jobs WHERE id=?", j.ID).Scan(&actual))
			if actual != uid {
				t.Fatal("receipt target lost")
			}
			before := sent.Load()
			must(t, s.recoverJobs(ctx, 0))
			must(t, s.run(ctx, j))
			if sent.Load() != before {
				t.Fatal("review replayed")
			}
		}
		if sent.Load() != 2 {
			t.Fatal(sent.Load())
		}
	})
	t.Run("CrashBetweenReviewAndFlag", func(t *testing.T) {
		j := job(Event{Chat: chat, UID: 33, Kind: "join", Date: now(), Seq: 11}, "sending")
		// Inject an error after reconciliation. Both changes must roll back.
		rollback := errors.New("injected")
		err := transact(ctx, db, func(tx *sql.Tx) error {
			if _, e := tx.Exec("UPDATE scheduled_jobs SET status='review' WHERE id=?", j.ID); e != nil {
				return e
			}
			if e := flagReviewTx(ctx, tx, j); e != nil {
				return e
			}
			return rollback
		})
		if err != rollback || state(33).Phase != "none" {
			t.Fatal(err)
		}
		check(j, "sending")
		exec("UPDATE scheduled_jobs SET status='review' WHERE id=?", j.ID)
		must(t, s.recoverJobs(ctx, now()-300))
		if state(33).Phase != "review" {
			t.Fatal("orphan review")
		}
	})
	t.Run("FailedSubmissionBeforeLastWrongAnswer", func(t *testing.T) {
		for i, closeFirst := range []bool{false, true} {
			uid := int64(40 + i)
			m := State{Chat: chat, UID: uid, Phase: "pending", SID: randomID(), Deadline: now() + 60, Owned: 0, Prompt: 99, Question: "1 + 1", Policy: rules}
			save(m)
			e := Event{Chat: chat, UID: uid, Kind: "answer", SID: m.SID, Date: now(), Msg: 99, Arg: "2"}
			failed := job(e, "review")
			if closeFirst {
				must(t, transact(ctx, db, func(tx *sql.Tx) error { return closeReview(tx, failed.ID, chat) }))
			}
			e.Arg = "3"
			must(t, s.run(ctx, job(e, "running")))
			if state(uid).Phase != "held" {
				t.Fatal("submission protection lost")
			}
		}
	})
	t.Run("ExternalRestrictionSameUntil", func(t *testing.T) {
		until.Store(0)
		m := State{Chat: chat, UID: 56, Phase: "kicking", SID: randomID(), Owned: 0, Policy: rules, Stamp: now(), Seq: 1}
		save(m)
		job(Event{Chat: chat, UID: 56, Kind: "external", Arg: "restricted", Date: m.Stamp, Seq: 2}, "wait")
		j := job(Event{Chat: chat, UID: 56, Kind: "kick", SID: m.SID}, "running")
		if !errors.Is(s.run(ctx, j), errAwaitDelivery) {
			t.Fatal("external restriction ignored")
		}
		must(t, s.fail(ctx, j, errAwaitDelivery))
	})
	t.Run("ObserveMembershipGeneration", func(t *testing.T) {
		s.observe = true
		must(t, s.ingest(ctx, []Update{{ID: 80001, Change: &Change{Chat: Chat{ID: chat, Type: "supergroup"}, Date: now(), Old: Member{Status: "member"}, New: Member{Status: "left", User: User{ID: 56}}}}}))
		s.observe = false
		must(t, s.reconcileObservations(ctx))
		if state(56).Phase != "review" {
			t.Fatal("stale verification active")
		}
		var n int
		must(t, db.QueryRow("SELECT COUNT(*) FROM scheduled_jobs WHERE chat=? AND uid=56 AND status='wait'", chat).Scan(&n))
		if n != 0 {
			t.Fatal("old tasks survived")
		}
	})
	t.Run("ObserveWithoutMemberEvents", func(t *testing.T) {
		m := State{Chat: chat, UID: 78, Phase: "kicking", SID: randomID(), Policy: rules, Owned: 0}
		save(m)
		j := job(Event{Kind: "kick", Chat: chat, UID: 78, SID: m.SID}, "wait")
		must(t, s.recordObservationBoundary(ctx))
		must(t, s.recordObservationBoundary(ctx))
		must(t, s.quarantinePreviousMode(ctx))
		must(t, s.recoverJobs(ctx, 0))
		check(j, "review")
		if state(78).Phase != "review" {
			t.Fatal("old punishment survived mode change")
		}
		must(t, s.run(ctx, j))
	})
	t.Run("StaleManualReview", func(t *testing.T) {
		m := state(56)
		j := job(Event{Chat: chat, UID: 56, Phase: m.Phase, Generation: m.Revision, Kind: "review"}, "running")
		save(m)
		if s.run(ctx, j) != errConflict {
			t.Fatal("stale review accepted")
		}
		must(t, s.fail(ctx, j, errConflict))
	})
	t.Run("InterruptedMenu", func(t *testing.T) {
		j := job(Event{Kind: "menu", Chat: chat}, "sending")
		must(t, s.recoverJobs(ctx, 0))
		check(j, "review")
		must(t, s.run(ctx, j))
	})
	t.Run("ExpiryCannotForgetPermanentRestriction", func(t *testing.T) {
		until.Store(0)
		save(State{Chat: chat, UID: 69, Phase: "passed", Owned: now() - 1, Manual: now() - 1})
		j := job(Event{Kind: "expire", Chat: chat, UID: 69}, "running")
		err := s.run(ctx, j)
		if err != errConflict {
			t.Fatal(err)
		}
		must(t, s.fail(ctx, j, err))
		if state(69).Phase != "review" {
			t.Fatal("permanent restriction lost")
		}
	})
	t.Run("RetryExhaustion", func(t *testing.T) {
		for _, failure := range []error{Failure{Code: 429, Retry: 90}, Failure{Code: 503}, errors.New("db"), errAwaitDelivery} {
			j := job(Event{Kind: "plain", Chat: chat, FirstWait: now() - 1801}, "running")
			j.Attempts = 5
			must(t, s.fail(ctx, j, failure))
			check(j, "review")
		}
	})
	t.Run("ImportHeldWithVerifyDisabled", func(t *testing.T) {
		data := encode(Legacy{Kind: "group", Chat: -883, Source: "off:group", Type: "supergroup", Rules: defaults()}) + "\n" + encode(Legacy{Kind: "member", Chat: -883, UID: 61, Source: "off:member", Phase: "held"})
		must(t, importLegacy(ctx, db, strings.NewReader(data), true))
		m, err := s.state(ctx, -883, 61)
		must(t, err)
		if m.SID != "" || m.Phase != "none" {
			t.Fatal(m)
		}
	})
	t.Run("WriterFence", func(t *testing.T) {
		conn, err := db.Conn(ctx)
		must(t, err)
		defer conn.Close()
		var ok int
		must(t, conn.QueryRowContext(ctx, "SELECT GET_LOCK(CONCAT(DATABASE(),'.writer'),0),CONNECTION_ID()").Scan(&ok, &s.writer))
		defer func() { s.writer = 0 }()
		if ok != 1 {
			t.Fatal("test lock unavailable")
		}
		must(t, s.fence(ctx, db))
		must(t, conn.QueryRowContext(ctx, "SELECT RELEASE_LOCK(CONCAT(DATABASE(),'.writer'))").Scan(&ok))
		if _, err := s.claim(ctx); err != errConflict {
			t.Fatal("lost writer lock accepted", err)
		}
	})
	t.Run("ReviewCursor", func(t *testing.T) {
		for _, path := range []string{"jobs?before=[1,9999999]", "members?before=[1,9999999999,0,0]"} {
			rows, err := s.list(httptest.NewRequest("GET", "/api/"+path, nil))
			must(t, err)
			if len(rows) == 0 {
				t.Fatal("empty page", path)
			}
		}
	})
}
