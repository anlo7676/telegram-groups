package groups

import (
	"context"
	"database/sql"
	"strings"
	"testing"
)

func testImportBackfill(t *testing.T, db *sql.DB) {
	const chat = -7702
	ctx := context.Background()
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := db.ExecContext(ctx, q, args...)
		must(t, err)
	}
	count := func(q string, args ...any) int {
		t.Helper()
		var n int
		must(t, db.QueryRowContext(ctx, q, args...).Scan(&n))
		return n
	}
	// Seed the pre-delivery summaries. The last two actions matched the old
	// review rules, but their jobs were already closed or pruned.
	actions := []Legacy{
		{Source: "backfill:result", Result: "uncertain"},
		{Source: "backfill:delivery", Result: "done", Delivery: "uncertain"},
		{Source: "backfill:unknown", Result: "unknown", Delivery: "sent"},
		{Source: "backfill:normal", Result: "done", Delivery: "sent"},
		{Source: "backfill:existing", Result: "uncertain"},
		{Source: "backfill:closed", Result: "working", Delivery: "uncertain"},
		{Source: "backfill:pruned", Result: "uncertain", Delivery: "unknown"},
	}
	var lines []string
	for i, v := range actions {
		v.Kind, v.Chat, v.UID = "action", chat, int64(i+1)
		line := encode(v)
		lines = append(lines, line)
		exec("INSERT INTO migration_map(source_id,imported,summary) VALUES(?,123,?)", v.Source,
			encode(Params{"type": v.Kind, "chat": chat, "uid": v.UID, "result": v.Result, "fingerprint": digest(line)}))
	}
	exec(`INSERT INTO scheduled_jobs(chat,uid,kind,payload,due,status,note,updated) VALUES
		(?,5,'legacy',JSON_OBJECT(),0,'review','backfill:existing',1),
		(?,6,'legacy',JSON_OBJECT(),0,'done','人工核对完毕',1)`, chat, chat)
	input := strings.Join(lines, "\n")
	check := func(wantSummaries, wantReviews int) {
		t.Helper()
		if got := count(`SELECT COUNT(*) FROM migration_map WHERE source_id LIKE 'backfill:%'
			AND imported=123 AND JSON_CONTAINS_PATH(summary,'one','$.delivery')`); got != wantSummaries {
			t.Fatalf("updated summaries: got %d, want %d", got, wantSummaries)
		}
		if got := count("SELECT COUNT(*) FROM scheduled_jobs WHERE chat=? AND status='review'", chat); got != wantReviews {
			t.Fatalf("open reviews: got %d, want %d", got, wantReviews)
		}
	}
	must(t, importLegacy(ctx, db, strings.NewReader(input), false))
	check(0, 1)
	changed := strings.Replace(input, "working", "done", 1)
	if err := importLegacy(ctx, db, strings.NewReader(changed), true); err == nil {
		t.Fatal("accepted a changed legacy source")
	}
	check(0, 1)
	for range 2 {
		must(t, importLegacy(ctx, db, strings.NewReader(input), true))
		check(len(actions), 4)
	}
	if count("SELECT COUNT(*) FROM migration_map WHERE source_id='backfill:delivery' AND summary->>'$.delivery'='uncertain'") != 1 ||
		count("SELECT COUNT(DISTINCT uid) FROM scheduled_jobs WHERE chat=? AND uid IN (1,2,3,5) AND kind='legacy' AND status='review'", chat) != 4 {
		t.Fatal("missing legacy outcome or duplicate review")
	}
	exec("UPDATE scheduled_jobs SET status='done',note='人工核对完毕' WHERE chat=? AND status='review'", chat)
	must(t, importLegacy(ctx, db, strings.NewReader(input), true))
	check(len(actions), 0)
}
