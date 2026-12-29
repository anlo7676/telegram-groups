package groups

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"
)

func testLifecycle(t *testing.T, s *Service, db *sql.DB) {
	ctx := context.Background()
	exec := func(q string, args ...any) { t.Helper(); _, e := db.Exec(q, args...); must(t, e) }
	check := func(q string, w int) {
		t.Helper()
		var n int
		must(t, db.QueryRow(q).Scan(&n))
		if n != w {
			t.Fatalf("%s=%d want %d", q, n, w)
		}
	}
	r := defaults()
	r.Guard.Pattern = "hello"
	r.Guard.Action = "log"
	a, b := s.filterFor(-7031, []byte(encode(r)), 0), s.filterFor(-7031, []byte(encode(r)), 1)
	if a.guard.compiled == nil || a.guard.compiled != b.guard.compiled {
		t.Fatal("pattern cache")
	}
	exec("INSERT INTO bot_chats(chat,title,kind) VALUES(-7031,'fixture','group')")
	exec("INSERT INTO managed_groups(chat,rules) VALUES(-7031,?)", encode(r))
	exec("INSERT INTO activity(chat,uid,day_id,messages) VALUES(-7031,1,2,1),(-7032,1,2,1)")
	exec("INSERT INTO admin_users(username,salt,hash,scope_ids) VALUES('migration-test','x','y',JSON_ARRAY(-7031))")
	x := task{Service: s, ctx: ctx, Job: Job{Event: Event{Chat: -7031, Other: -7032}}}
	if transact(ctx, db, x.move) == nil {
		t.Fatal("conflict")
	}
	check("SELECT COUNT(*) FROM managed_groups WHERE chat=-7031", 1)
	exec("DELETE FROM activity WHERE chat=-7032")
	exec("INSERT INTO scheduled_jobs(chat,uid,kind,status,payload,due,updated) VALUES(-7031,1,'del','wait',JSON_OBJECT('Kind','del','Chat',-7031),1,1)")
	for range 2 {
		must(t, transact(ctx, db, x.move))
	}
	check("SELECT COUNT(*) FROM activity WHERE chat=-7032", 1)
	check("SELECT COUNT(*) FROM scheduled_jobs WHERE kind='del' AND chat=-7032 AND status='review'", 1)
	acl, e := readAccess(ctx, db, "migration-test")
	must(t, e)
	if !acl.allows(-7032) || acl.allows(-7031) {
		t.Fatal("permissions")
	}
	exec("DELETE FROM admin_users WHERE username='migration-test'")
	at := time.Now().In(china).Truncate(time.Minute)
	c := Community{Clock: at.Add(-3 * time.Minute).Format("15:04"), Announcement: "test"}
	must(t, s.schedule(ctx, -7032, c, at.Add(-4*time.Minute)))
	for range 2 {
		must(t, s.schedule(ctx, -7032, c, at))
	}
	check("SELECT COUNT(*) FROM scheduled_jobs WHERE chat=-7032 AND kind='bulletin'", 1)
	c.Once = at.AddDate(0, 0, -1).Format("2006-01-02")
	must(t, s.schedule(ctx, -7032, c, at))
	check("SELECT COUNT(*) FROM alerts WHERE chat=-7032", 1)
	exec("DELETE FROM scheduled_jobs WHERE chat=-7032")
	exec("INSERT INTO access_list VALUES(-7032,2,'black','',1),(-7032,3,'white','',0)")
	exec("INSERT INTO scheduled_jobs(chat,uid,kind,status,payload,due,updated) VALUES(-7032,2,'legacy','review',JSON_OBJECT(),1,1)")
	must(t, s.retire(ctx))
	check("SELECT COUNT(*) FROM access_list WHERE chat=-7032 AND uid=3", 1)
	check("SELECT COUNT(*) FROM access_list WHERE chat=-7032 AND uid=2", 0)
	check("SELECT COUNT(*) FROM scheduled_jobs WHERE chat=-7032 AND status='review' AND archived_at>0", 1)
	check("SELECT COUNT(*) FROM activity WHERE chat=-7032", 0)
	exec("INSERT INTO activity_days WITH RECURSIVE seq(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM seq WHERE n<500) SELECT -7032,n,1,1,1,0,1 FROM seq")
	defer exec("DELETE FROM activity_days WHERE chat=-7032")
	var plan string
	must(t, db.QueryRow("EXPLAIN ANALYZE SELECT * FROM activity_days WHERE chat=-7032 ORDER BY day_id DESC LIMIT 50").Scan(&plan))
	if !strings.Contains(plan, "actual time") {
		t.Fatal(plan)
	}
	t.Log(plan)
}
