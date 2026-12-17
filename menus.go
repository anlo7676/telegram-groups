package groups

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
)

// Telegram keeps a separate command list for every (scope, language) pair.
// The unlocalized default and managed administrator lists are replaced by
// setMyCommands. Never delete either replacement.
type menuTarget struct{ chat, user int64 }

func menuConfig(languages, targets string) ([]string, []menuTarget, error) {
	langs := []string{""}
	seen := map[string]bool{}
	for _, raw := range strings.Split("zh,en,"+languages, ",") {
		lang := strings.ToLower(strings.TrimSpace(raw))
		if lang == "" || seen[lang] {
			continue
		}
		if len(lang) != 2 || lang[0] < 'a' || lang[0] > 'z' || lang[1] < 'a' || lang[1] > 'z' {
			return nil, nil, errors.New("invalid MENU_EXTRA_LANGUAGES: expected two-letter language codes")
		}
		langs = append(langs, lang)
		seen[lang] = true
	}
	var extra []menuTarget
	for _, raw := range strings.Split(targets, ",") {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		c, u, member := strings.Cut(raw, ":")
		chat, err := strconv.ParseInt(c, 10, 64)
		if err != nil || chat == 0 {
			return nil, nil, errors.New("invalid MENU_EXTRA_TARGETS chat ID")
		}
		var user int64
		if member {
			user, err = strconv.ParseInt(u, 10, 64)
			if err != nil || chat >= 0 || user <= 0 {
				return nil, nil, errors.New("invalid MENU_EXTRA_TARGETS group:member pair")
			}
		}
		extra = append(extra, menuTarget{chat, user})
	}
	return langs, extra, nil
}

func (s *Service) clearCommands(target menuTarget, managed bool) []Event {
	scopes := []string{"chat"}
	switch {
	case target.chat == 0:
		scopes = []string{"default", "all_private_chats", "all_group_chats", "all_chat_administrators"}
	case target.user > 0:
		scopes = []string{"chat_member"}
	case target.chat < 0:
		scopes = append(scopes, "chat_administrators")
	}
	var jobs []Event
	for _, scope := range scopes {
		for _, lang := range s.menuLanguages {
			if lang == "" && (scope == "default" || managed && scope == "chat_administrators") {
				continue
			}
			jobs = append(jobs, Event{Kind: "clear_menu", Chat: target.chat, UID: target.user, Arg: scope, Name: lang})
		}
	}
	return jobs
}

// Queue one API call per job so a failure never repeats a different scope.
// Stagger startup work and keep existing pending retries across restarts.
func (s *Service) syncMenus(ctx context.Context, extra []menuTarget) error {
	if s.observe {
		return nil
	}
	return transact(ctx, s.db, func(t *sql.Tx) error {
		if err := s.fence(ctx, t); err != nil {
			return err
		}
		rows, err := t.Query("SELECT payload FROM scheduled_jobs WHERE kind IN ('menu','clear_menu') AND status='wait'")
		if err != nil {
			return err
		}
		pending := map[Event]bool{}
		for rows.Next() {
			var raw []byte
			var e Event
			if err := rows.Scan(&raw); err != nil {
				rows.Close()
				return err
			}
			if err := json.Unmarshal(raw, &e); err != nil {
				rows.Close()
				return err
			}
			e.Other, e.FirstWait = 0, 0
			pending[e] = true
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		rows, err = t.Query(`SELECT b.chat,g.chat IS NOT NULL FROM bot_chats b LEFT JOIN managed_groups g ON g.chat=b.chat
 WHERE b.chat<0 AND b.state NOT IN ('migrated','left','kicked') AND COALESCE(g.active_after,0)>=0 ORDER BY b.chat`)
		if err != nil {
			return err
		}
		jobs := s.clearCommands(menuTarget{}, false)
		managed := map[int64]bool{}
		for rows.Next() {
			var chat int64
			var configured bool
			if err := rows.Scan(&chat, &configured); err != nil {
				rows.Close()
				return err
			}
			if configured {
				managed[chat] = true
				jobs = append(jobs, Event{Kind: "menu", Chat: chat})
			}
			jobs = append(jobs, s.clearCommands(menuTarget{chat: chat}, configured)...)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, target := range extra {
			if target.user == 0 && managed[target.chat] {
				continue
			}
			jobs = append(jobs, s.clearCommands(target, false)...)
		}
		due := now()
		for _, j := range jobs {
			if pending[j] {
				continue
			}
			if err := queue(t, j, due); err != nil {
				return err
			}
			pending[j] = true
			due++
		}
		return nil
	})
}

// Rule saves and migrations need not wait for a restart. The same group
// lock protects both command publication and subsequent cleanup calls.
func (s *Service) queueMenu(t *sql.Tx, chat int64) error {
	if err := queue(t, Event{Kind: "menu", Chat: chat}, now()); err != nil {
		return err
	}
	for i, e := range s.clearCommands(menuTarget{chat: chat}, true) {
		if err := queue(t, e, now()+int64(i+1)); err != nil {
			return err
		}
	}
	return nil
}

func (x *task) clearMenu() error {
	scope := Params{"type": x.Arg}
	if x.Chat < 0 {
		var active int64
		err := x.db.QueryRowContext(x.ctx, "SELECT active_after FROM managed_groups WHERE chat=?", x.Chat).Scan(&active)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		// The group could have been configured since the job was scheduled.
		if err == nil && (active < 0 || x.Arg == "chat_administrators" && x.Name == "") {
			return nil
		}
	}
	switch x.Arg {
	case "default", "all_private_chats", "all_group_chats", "all_chat_administrators":
		if x.Chat != 0 || x.Arg == "default" && x.Name == "" {
			return errConflict
		}
	case "chat", "chat_administrators", "chat_member":
		if x.Chat == 0 {
			return errConflict
		}
		scope["chat_id"] = x.Chat
		if x.Arg == "chat_member" {
			if x.Chat >= 0 || x.UID <= 0 {
				return errConflict
			}
			scope["user_id"] = x.UID
		}
	default:
		return errConflict
	}
	return x.send("deleteMyCommands", Params{"scope": scope, "language_code": x.Name}, nil)
}
