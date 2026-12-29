package groups

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAccessMatrix(t *testing.T) {
	for _, tc := range []struct {
		role                string
		save, review, grant bool
	}{
		{"owner", true, true, true}, {"manager", true, true, false}, {"reviewer", false, true, false}, {"viewer", false, false, false},
	} {
		a := access{tc.role, []int64{-44}}
		if a.canWrite("save", -44) != tc.save || a.canWrite("review", -44) != tc.review || a.canWrite("grant", 0) != tc.grant {
			t.Fatal(tc.role)
		}
		if !tc.grant && (a.canWrite("save", -45) || a.canWrite("list", 0) || a.canRead("admins")) {
			t.Fatal("scope escaped")
		}
	}
}
func TestRateAndCache(t *testing.T) {
	var l limiter
	at := time.Now()
	if l.reserve(at, -1, 1, true) != 0 || l.reserve(at, -1, 2, true) < 3*time.Second {
		t.Fatal("chat pacing")
	}
	var s Service
	r := defaults()
	r.KeywordEnabled = true
	r.Keywords = []KeywordRule{{"a", "regex", "one"}}
	first := s.filterFor(-1, []byte(encode(r)), 0)
	second := s.filterFor(-1, []byte(encode(r)), 100)
	if first.patterns[0] != second.patterns[0] || second.after != 100 {
		t.Fatal("cache not reused or stale cutoff")
	}
	r.Keywords[0].Reply = "two"
	if _, v := s.filterFor(-1, []byte(encode(r)), 0).match("a"); v != "two" {
		t.Fatal("cache not invalidated")
	}
}
func testAccess(t *testing.T, s *Service, db *sql.DB, req func(string, string, string, string, int) string, csrf string, ingest func(...Update)) {
	ctx := context.Background()
	exec := func(q string, args ...any) { t.Helper(); _, err := db.Exec(q, args...); must(t, err) }
	exec("INSERT INTO admin_users(username,salt,hash) SELECT 'staff',salt,hash FROM admin_users WHERE username='qa'")
	exec("INSERT INTO admin_sessions VALUES('expired-soon','staff','test',?)", now()+60)
	req("POST", "grant", encode(Params{"user": "qa", "policy": "viewer"}), csrf, 409)
	req("POST", "grant", encode(Params{"user": "staff", "policy": "reviewer", "ids": []int{-1}}), csrf, 200)
	var n int
	must(t, db.QueryRow("SELECT COUNT(*) FROM admin_sessions WHERE username='staff'").Scan(&n))
	if n != 0 {
		t.Fatal("session not revoked")
	}
	a, err := readAccess(ctx, db, "staff")
	must(t, err)
	for name := range views {
		if !a.canRead(name) {
			continue
		}
		rows, err := s.scopedList(httptest.NewRequest("GET", "/api/"+name, nil), a)
		if err != nil {
			t.Fatal(name, err)
		}
		for _, row := range rows {
			if name != "overview" && row["chat"] != int64(-1) {
				t.Fatal("cross-chat read", name, row["chat"])
			}
		}
	}
	exec("UPDATE admin_users SET access_role='viewer',scope_ids=JSON_ARRAY(-1) WHERE username='qa'")
	req("GET", "admins", "", "", 403)
	req("POST", "list", `{"chat":-1,"ids":[22],"policy":"black"}`, csrf, 403)
	req("POST", "inspect", `{"chat":-704}`, csrf, 403)
	req("GET", "members?q=22&before=[1,9999999999,-1,100]", "", "", 200)
	req("GET", "groups?q=1", "", "", 200)
	req("GET", "jobs?since=1&until=9999999999&before=[1,1000]", "", "", 200)
	req("GET", "members?since=1&before=[1,9999999999,-1,100]", "", "", 200)
	exec("UPDATE admin_users SET access_role='owner' WHERE username='qa'")
	cfg := defaults()
	cfg.Guard.Stats = true
	exec("INSERT INTO managed_groups(chat,rules) VALUES(-5521,?)", encode(cfg))
	u := Update{ID: 53500, Message: &Message{Chat: Chat{ID: -5521, Type: "group"}, From: User{ID: 33}, Date: now(), ID: 1, Text: "no archive"}}
	ingest(u, u)
	must(t, db.QueryRow("SELECT messages FROM activity WHERE chat=-5521").Scan(&n))
	if n != 1 {
		t.Fatal("double counted")
	}
	must(t, db.QueryRow("SELECT active_users FROM activity_days WHERE chat=-5521").Scan(&n))
	if n != 1 {
		t.Fatal("daily aggregate")
	}
	req("GET", "tickets?before=[1000]", "", "", 200)
	req("GET", "violations?since=1&until=9999999999", "", "", 200)
	cfg.Community.Commands = "/price=50"
	cfg.Guard.Action = "log"
	cfg.Guard.BlockMedia = "photo"
	exec("UPDATE managed_groups SET rules=? WHERE chat=-5521", encode(cfg))
	u.ID++
	u.Message.Text = "/price"
	u.Message.ID++
	ingest(u, u)
	must(t, db.QueryRow("SELECT COUNT(*) FROM scheduled_jobs WHERE chat=-5521 AND kind='custom' AND status='done'").Scan(&n))
	if n != 1 {
		t.Fatal("custom command")
	}
	u.ID++
	u.Message.Text = ""
	u.Message.Photo = json.RawMessage("[]")
	u.Message.ID++
	ingest(u)
	must(t, db.QueryRow("SELECT COUNT(*) FROM guard_hits WHERE chat=-5521 AND reason='受限媒体'").Scan(&n))
	if n != 1 {
		t.Fatal("media policy")
	}
	exec("INSERT INTO members(chat,uid,phase) VALUES(-5521,33,'passed')")
	req("POST", "batch", `{"chat":-5521,"ids":[33],"policy":"mute","versions":{"33":"0"}}`, csrf, 409)
	req("POST", "batch", `{"chat":-5521,"ids":[33],"policy":"remind","versions":{"33":"1"}}`, csrf, 200)
	must(t, db.QueryRow("SELECT COUNT(*) FROM scheduled_jobs j JOIN audit_logs a ON a.batch_id=j.batch_id WHERE j.chat=-5521 AND a.targets->>'$[0]'='33' AND a.details->>'$.policy'='remind'").Scan(&n))
	if n != 1 {
		t.Fatal("batch audit")
	}
	var key string
	must(t, db.QueryRow("SELECT batch_id FROM audit_logs WHERE chat=-5521 AND batch_id IS NOT NULL LIMIT 1").Scan(&key))
	for _, path := range []string{"audit", "jobs"} {
		if !strings.Contains(req("GET", path+"?q="+key, "", "", 200), key) {
			t.Fatal("batch search", path)
		}
	}
	ingest()
	if err = transact(ctx, db, func(tx *sql.Tx) error {
		if e := alert(tx, -5521, "test"); e != nil {
			return e
		}
		return alert(tx, -5521, "test")
	}); err != nil {
		t.Fatal(err)
	}
	must(t, db.QueryRow("SELECT COUNT(*) FROM alerts WHERE chat=-5521").Scan(&n))
	if n != 1 {
		t.Fatal("alert flood")
	}
	t.Setenv("METRICS_TOKEN", strings.Repeat("x", 32))
	for _, auth := range []bool{false, true} {
		r := httptest.NewRequest("GET", "/metrics", nil)
		if auth {
			r.Header.Set("Authorization", "Bearer "+strings.Repeat("x", 32))
		}
		w := httptest.NewRecorder()
		s.routes(assets).ServeHTTP(w, r)
		if auth != (w.Code == 200) {
			t.Fatal(w.Code)
		}
	}
	var data struct{ Items []Params }
	must(t, json.Unmarshal([]byte(req("GET", "history", "", "", 200)), &data))
	if len(data.Items) == 0 {
		t.Fatal("missing version history")
	}
}
