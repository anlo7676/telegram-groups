package groups

import (
	"context"
	"database/sql"
	"testing"
)

func TestPolicyChecks(t *testing.T) {
	r := defaults()
	r.Guard.Action = "steps"
	if r.validateActions() == nil {
		t.Fatal("no mute")
	}
	r.Mute = true
	r.Default = 5
	r.Max = 10
	if r.validateActions() == nil {
		t.Fatal("day exceeds maximum")
	}
	r.Guard.Steps = "warn,10m,kick"
	must(t, r.validateActions())
	r.Guard = Guard{FloodAction: "ban", Flood: 2}
	if r.validateActions() == nil {
		t.Fatal("disabled guard")
	}
	r.Guard.Action = "log"
	must(t, r.validateActions())
	r.Guard = Guard{AI: true}
	if r.validateActions() == nil {
		t.Fatal("silent AI")
	}
	r = defaults()
	r.SelfUnmute = true
	if !sensitiveChange(defaults(), r) {
		t.Fatal("self unmute")
	}
}
func testScanAndMonitor(t *testing.T, s *Service, db *sql.DB) {
	ctx := context.Background()
	exec := func(q string, args ...any) { t.Helper(); _, e := db.Exec(q, args...); must(t, e) }
	check := func(q string, w int) {
		t.Helper()
		var n int
		must(t, db.QueryRow(q).Scan(&n))
		if n != w {
			t.Fatalf("%s = %d expected %d", q, n, w)
		}
	}
	for i := 1; i <= 102; i++ {
		exec("INSERT INTO members(chat,uid,phase) VALUES(-7272,?,'review')", i)
	}
	scan := func() { must(t, transact(ctx, db, func(tx *sql.Tx) error { return scanMembers(tx, -7272, 0, true) })) }
	scan()
	check("SELECT COUNT(*) FROM scheduled_jobs WHERE chat=-7272", 100)
	exec("UPDATE scheduled_jobs SET status='review' WHERE chat=-7272")
	must(t, s.recoverJobs(ctx, 0))
	scan()
	check("SELECT COUNT(*) FROM scheduled_jobs WHERE chat=-7272 AND status='wait'", 2)
	check("SELECT COUNT(*) FROM member_checks WHERE chat=-7272 AND failures=1 AND next_check>UNIX_TIMESTAMP()", 100)
	exec("DELETE FROM review_monitor")
	exec("DELETE FROM alerts WHERE chat=0")
	s.last.Store(now())
	s.monitor(ctx)
	exec("UPDATE alerts SET created=created-3600 WHERE chat=0")
	s.monitor(ctx)
	check("SELECT COUNT(*) FROM alerts WHERE chat=0 AND reason LIKE '%复核%'", 1)
	exec("DELETE FROM scheduled_jobs WHERE chat=-7272")
	exec("DELETE FROM members WHERE chat=-7272")
}
