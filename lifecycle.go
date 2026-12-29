package groups

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Change live authorizations atomically with group state. Audit rows retain their original IDs.
func moveScopes(t *sql.Tx, old, next int64) error {
	rows, err := t.Query("SELECT username,scope_ids FROM admin_users WHERE JSON_CONTAINS(scope_ids,JSON_ARRAY(?)) FOR UPDATE", old)
	if err != nil {
		return err
	}
	defer rows.Close()
	updates := map[string][]int64{}
	for rows.Next() {
		var name string
		var raw []byte
		if err = rows.Scan(&name, &raw); err != nil {
			return err
		}
		var ids []int64
		if err = json.Unmarshal(raw, &ids); err != nil {
			return err
		}
		ids = slices.DeleteFunc(ids, func(id int64) bool { return id == old })
		if !slices.Contains(ids, next) {
			ids = append(ids, next)
		}
		updates[name] = ids
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for name, ids := range updates {
		if _, err = t.Exec("UPDATE admin_users SET scope_ids=? WHERE username=?", encode(ids), name); err != nil {
			return err
		}
		if _, err = t.Exec("DELETE FROM admin_sessions WHERE username=?", name); err != nil {
			return err
		}
	}
	return nil
}
func retentionDays(key string, fallback int64) int64 {
	d, err := strconv.ParseInt(os.Getenv(key), 10, 64)
	if err != nil || d < 7 || d > 3650 {
		return fallback
	}
	return d
}
func (s *Service) retire(ctx context.Context) error {
	stamp := now()
	stats := dayID(stamp) - retentionDays("STATS_DAYS", 180)
	policy := stamp - retentionDays("POLICY_DAYS", 90)*86400
	for _, table := range []string{"activity", "activity_days", "invitations", "violation_days"} {
		if _, err := s.db.ExecContext(ctx, "DELETE FROM "+table+" WHERE day_id<? LIMIT 1000", stats); err != nil {
			return err
		}
	}
	for _, rule := range []struct {
		q   string
		cut int64
	}{
		{"DELETE FROM access_list WHERE expires>0 AND expires<? LIMIT 1000", stamp},
		{"DELETE FROM raids WHERE expires<? LIMIT 1000", stamp},
		{"DELETE FROM warnings WHERE expires<? LIMIT 1000", policy},
		{"DELETE FROM member_profiles WHERE EXISTS(SELECT 1 FROM members m WHERE m.chat=member_profiles.chat AND m.uid=member_profiles.uid AND m.phase IN ('left','kicked') AND m.stamp<?) LIMIT 1000", policy},
		{"UPDATE scheduled_jobs SET archived_at=UNIX_TIMESTAMP() WHERE status='review' AND archived_at=0 AND updated<? LIMIT 1000", policy},
	} {
		if _, err := s.db.ExecContext(ctx, rule.q, rule.cut); err != nil {
			return err
		}
	}
	return nil
}

const catchup = 10 * time.Minute

func (s *Service) schedule(ctx context.Context, chat int64, c Community, at time.Time) error {
	if s.observe || c.Announcement == "" {
		return nil
	}
	at = at.In(china).Truncate(time.Minute)
	sig := digest(encode(c))
	return transact(ctx, s.db, func(t *sql.Tx) error {
		if err := s.fence(ctx, t); err != nil {
			return err
		}
		var prev int64
		var signature string
		err := t.QueryRow("SELECT signature,last_slot FROM announcement_progress WHERE chat=? FOR UPDATE", chat).Scan(&signature, &prev)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		if sig != signature {
			prev = at.Unix() - 60
			if signature == "" {
				prev = at.Add(-catchup).Unix() - 60
			}
		}
		if prev >= at.Unix() {
			return nil
		}
		if _, err = t.Exec("INSERT INTO announcement_progress VALUES(?,?,?) ON DUPLICATE KEY UPDATE signature=VALUES(signature),last_slot=VALUES(last_slot)", chat, sig, at.Unix()); err != nil {
			return err
		}
		if c.Once != "" {
			once, e := time.ParseInLocation("2006-01-02 15:04", c.Once+" "+c.Clock, china)
			if e != nil {
				return e
			}
			if once.Before(at.Add(-catchup)) && (sig != signature || prev < once.Unix()) {
				var sent bool
				if e = t.QueryRow("SELECT EXISTS(SELECT 1 FROM announcement_slots WHERE chat=? AND slot=?)", chat, once.Unix()).Scan(&sent); e != nil || sent {
					return e
				}
				return alert(t, chat, "一次性公告已错过补发窗口 "+c.Once+" "+c.Clock)
			}
		}
		for slot := at; slot.Unix() > prev && !slot.Before(at.Add(-catchup)); slot = slot.Add(-time.Minute) {
			if !c.due(slot) {
				continue
			}
			res, e := t.Exec("INSERT IGNORE INTO announcement_slots VALUES(?,?)", chat, slot.Unix())
			if e != nil {
				return e
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return nil
			}
			return queue(t, Event{Kind: "bulletin", Chat: chat, Date: slot.Unix(), Phase: sig}, now())
		}
		return nil
	})
}
func numericSearch(view, term string) (string, []any) {
	n, err := strconv.ParseInt(term, 10, 64)
	if err != nil || n == 0 {
		return "", nil
	}
	if n < 0 {
		if view == "groups" {
			return "b.chat=?", []any{n}
		}
		return "chat=?", []any{n}
	}
	if view == "groups" {
		return "b.chat=?", []any{-n}
	}
	if view == "members" {
		return "(uid=? OR chat=?)", []any{n, -n}
	}
	fields := map[string]string{"jobs": "uid id", "hits": "uid", "actions": "uid actor job", "audit": "uid", "deliveries": "job msg"}
	var cond []string
	var args []any
	for _, f := range strings.Fields(fields[view]) {
		cond = append(cond, f+"=?")
		args = append(args, n)
	}
	if len(cond) == 0 {
		return "", nil
	}
	return "(" + strings.Join(cond, " OR ") + ")", args
}
