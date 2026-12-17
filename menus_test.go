package groups

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestMenuConfig(t *testing.T) {
	langs, targets, err := menuConfig("en,RU,zh", "123,-42,-42:7")
	must(t, err)
	if strings.Join(langs, ",") != ",zh,en,ru" || len(targets) != 3 || targets[2] != (menuTarget{-42, 7}) {
		t.Fatal(langs, targets)
	}
	for _, bad := range []string{"0", "-42:0", "123:456", "-42:-1", "@old"} {
		if _, _, e := menuConfig("", bad); e == nil {
			t.Fatal(bad)
		}
	}
	if _, _, e := menuConfig("zh-cn", ""); e == nil {
		t.Fatal("invalid language")
	}
	s := Service{menuLanguages: langs}
	if len(s.clearCommands(menuTarget{}, false)) != 15 || len(s.clearCommands(menuTarget{-42, 0}, true)) != 7 {
		t.Fatal("unexpected scope count")
	}
}

// Exercise only menu jobs. The rest of the integration suite can have
// delayed moderation jobs which should never reach this fake Telegram server.
func testMenuCleanup(t *testing.T, db *sql.DB) {
	ctx := context.Background()
	var mu sync.Mutex
	calls := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p struct {
			Scope struct {
				Type string
				Chat int64 `json:"chat_id"`
				User int64 `json:"user_id"`
			}
			Lang     string `json:"language_code"`
			Commands []struct{ Command string }
		}
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			t.Error(err)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		key := fmt.Sprintf("%s/%s/%d/%d/%s", r.URL.Path, p.Scope.Type, p.Scope.Chat, p.Scope.User, p.Lang)
		calls[key]++
		if r.URL.Path == "/setMyCommands" {
			if p.Scope.Type != "chat_administrators" || len(p.Commands) < 2 || p.Commands[0].Command != "help" {
				t.Error(key, p.Commands)
			}
		} else if r.URL.Path != "/deleteMyCommands" || p.Scope.Type == "default" && p.Lang == "" {
			t.Error(key)
		}
		respond(w, Params{"ok": true, "result": true})
	}))
	defer srv.Close()
	langs, extra, err := menuConfig("", "8877,-811:123,-811:123")
	must(t, err)
	s := Service{db: db, observe: true, menuLanguages: langs, api: Client{srv.URL + "/", srv.Client()}}
	exec := func(q string, args ...any) { t.Helper(); _, e := db.Exec(q, args...); must(t, e) }
	exec("INSERT INTO bot_chats(chat,title,kind) VALUES(-811,'new','supergroup'),(-812,'old','supergroup'),(-813,'off','supergroup')")
	exec("INSERT INTO managed_groups(chat,rules,active_after) VALUES(-811,?,0),(-813,?,-1)", encode(defaults()), encode(defaults()))
	count := func() int {
		t.Helper()
		var n int
		must(t, db.QueryRow("SELECT COUNT(*) FROM scheduled_jobs WHERE kind='clear_menu' AND status='wait'").Scan(&n))
		return n
	}
	before := count()
	tx, err := db.BeginTx(ctx, nil)
	must(t, err)
	must(t, s.queueMenu(tx, -811))
	var queued int
	must(t, tx.QueryRow("SELECT COUNT(*) FROM scheduled_jobs WHERE chat=-811 AND kind IN ('menu','clear_menu') AND status='wait'").Scan(&queued))
	must(t, tx.Rollback())
	if queued != 6 {
		t.Fatalf("save enqueued %d requests, want one registration and five independent deletions", queued)
	}
	must(t, s.syncMenus(ctx, extra))
	if count() != before {
		t.Fatal("observe changed menus")
	}
	s.observe = false
	must(t, s.syncMenus(ctx, extra))
	n := count()
	must(t, s.syncMenus(ctx, extra))
	if n == before || count() != n {
		t.Fatal("startup did not deduplicate cleanup")
	}
	// The old unconfigured chat is now managed. Its queued generic admin
	// deletion must not wipe the replacement.
	exec("INSERT INTO managed_groups(chat,rules) VALUES(-812,?)", encode(defaults()))
	for range 500 {
		var j Job
		var raw []byte
		err := db.QueryRow("SELECT id,payload FROM scheduled_jobs WHERE kind IN ('menu','clear_menu') AND status='wait' ORDER BY id LIMIT 1").Scan(&j.ID, &raw)
		if err == sql.ErrNoRows {
			break
		}
		must(t, err)
		must(t, json.Unmarshal(raw, &j.Event))
		exec("UPDATE scheduled_jobs SET status='running' WHERE id=?", j.ID)
		must(t, s.run(ctx, j))
	}
	if count() != 0 {
		t.Fatal("unfinished cleanup")
	}
	mu.Lock()
	defer mu.Unlock()
	for _, key := range []string{
		"/deleteMyCommands/default/0/0/zh",
		"/deleteMyCommands/all_private_chats/0/0/",
		"/deleteMyCommands/all_group_chats/0/0/en",
		"/deleteMyCommands/all_chat_administrators/0/0/zh",
		"/deleteMyCommands/chat/8877/0/",
		"/deleteMyCommands/chat_member/-811/123/zh",
		"/deleteMyCommands/chat/-811/0/",
		"/deleteMyCommands/chat_administrators/-811/0/zh",
		"/setMyCommands/chat_administrators/-811/0/",
	} {
		if calls[key] != 1 {
			t.Errorf("%s called %d times", key, calls[key])
		}
	}
	for key := range calls {
		if strings.Contains(key, "/-813/") || key == "/deleteMyCommands/chat_administrators/-811/0/" || key == "/deleteMyCommands/chat_administrators/-812/0/" {
			t.Error(key)
		}
	}
}
