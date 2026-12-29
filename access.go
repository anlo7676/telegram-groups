package groups

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
)

type access struct {
	role  string
	chats []int64
}

func readAccess(ctx context.Context, q rowReader, username string) (access, error) {
	var a access
	var raw []byte
	err := q.QueryRowContext(ctx, "SELECT access_role,COALESCE(scope_ids,JSON_ARRAY()) FROM admin_users WHERE username=?", username).Scan(&a.role, &raw)
	if err != nil {
		return a, err
	}
	err = json.Unmarshal(raw, &a.chats)
	return a, err
}
func (a access) allows(chat int64) bool {
	return a.role == "owner" || chat < 0 && slices.Contains(a.chats, chat)
}
func (a access) canRead(view string) bool {
	if a.role == "owner" {
		return true
	}
	switch view {
	case "overview", "groups", "jobs", "members", "actions", "deliveries", "lists", "warnings", "raids", "tickets", "applications", "hits", "activity", "ranking", "invites", "alerts", "history", "violations":
		return true
	}
	return false
}
func (a access) canWrite(action string, chat int64) bool {
	if a.role == "owner" {
		return true
	}
	if action == "keyword-test" {
		return true
	}
	if !a.allows(chat) {
		return false
	}
	if action == "inspect" {
		return true
	}
	if a.role == "manager" {
		switch action {
		case "save", "list", "batch":
			return true
		}
	}
	if a.role == "manager" || a.role == "reviewer" {
		switch action {
		case "review", "scan", "close", "ticket", "decide":
			return true
		}
	}
	return false
}
func grantAccess(t *sql.Tx, actor, user, role string, chats []int64) error {
	switch role {
	case "owner", "manager", "reviewer", "viewer":
	default:
		return errConflict
	}
	if len(chats) > 200 {
		return errConflict
	}
	for _, chat := range chats {
		if chat >= 0 {
			return errConflict
		}
	}
	if chats == nil || role == "owner" {
		chats = []int64{}
	}
	res, err := t.Exec("UPDATE admin_users SET access_role=?,scope_ids=? WHERE username=? AND username<>?", role, encode(chats), user, actor)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return errConflict
	}
	_, err = t.Exec("DELETE FROM admin_sessions WHERE username=?", user)
	return err
}

// The IDs have already been decoded into signed integers. Only SQL constants
// are interpolated, never input strings or request field names.
func (a access) scope() string {
	ids := []string{"NULL"}
	for _, c := range a.chats {
		if c < 0 {
			ids = append(ids, strconv.FormatInt(c, 10))
		}
	}
	return " IN (" + strings.Join(ids, ",") + ")"
}
func (a access) overview() string {
	return "SELECT (SELECT COUNT(*) FROM managed_groups WHERE chat" + a.scope() + ") managed,(SELECT COUNT(*) FROM members WHERE phase='review' AND chat" + a.scope() + ") review,(SELECT COUNT(*) FROM scheduled_jobs WHERE status='review' AND chat" + a.scope() + ") failed"
}

func queueBatch(t *sql.Tx, chat int64, ids []int64, action string, versions map[int64]string, batch string) error {
	if chat >= 0 || len(ids) < 1 || len(ids) > 100 {
		return errConflict
	}
	seen := map[int64]bool{}
	for _, uid := range ids {
		if uid <= 0 || seen[uid] {
			return errConflict
		}
		seen[uid] = true
		m, err := readState(context.Background(), t, chat, uid)
		if err != nil || m.Revision < 1 || memberVersion(m) != versions[uid] {
			return errConflict
		}
		switch action {
		case "scan":
			if err = scanWithBatch(t, chat, uid, false, batch); err != nil {
				return err
			}
		case "mute", "unmute", "remind":
			if err = queue(t, Event{Kind: "batch", Chat: chat, UID: uid, Op: action, Date: now(), Generation: m.Revision}, now()); err != nil {
				return err
			}
			if _, err = t.Exec("UPDATE scheduled_jobs SET batch_id=? WHERE id=LAST_INSERT_ID()", batch); err != nil {
				return err
			}
		default:
			return errConflict
		}
	}
	return nil
}
func (x *task) batchAction() error {
	if x.m.Revision != x.Generation || x.Date < now()-120 {
		return nil
	}
	if x.Op == "remind" {
		if x.rules.Verify && x.m.verifying() {
			x.add("private", 0, "请发送 /verify 完成群组验证。", 0)
		}
		return nil
	}
	if !x.rules.Mute || x.basic || x.m.Phase == "review" || x.m.Phase == "kicking" || x.m.Phase == "unlocking" {
		return nil
	}
	if err := x.requireCurrentMember(); err != nil {
		return err
	}
	m, err := x.api.member(x.ctx, x.Chat, x.UID)
	if err != nil {
		return err
	}
	if !m.inside() || m.admin() || m.User.Bot {
		return nil
	}
	if x.Op == "mute" {
		until := x.Date + int64(x.rules.Default)*60
		if until <= x.m.Manual || unsafeDeadline(until, now()) {
			return nil
		}
		x.m.Manual = until
		x.add("expire", until, "", 0)
	} else if x.Op == "unmute" && x.m.Manual > now() {
		x.m.Manual = 0
		x.m.Receipt = 0
	} else {
		return nil
	}
	x.dirty = true
	x.m.CommandDate = x.Date
	x.m.CommandSeq = 1 << 52
	return x.apply()
}
