package groups

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

func (g Guard) validTools() bool {
	if g.WarnDays < 0 || g.WarnDays > 365 || g.AlertAt < 0 || g.RaidAt < 0 || g.RaidMinutes < 0 || g.RaidMinutes > 1440 || len(g.RulesText) > 3000 || len(g.Steps) > 200 {
		return false
	}
	if g.Steps != "" {
		for _, s := range strings.Split(g.Steps, ",") {
			if s != "warn" && s != "kick" && s != "ban" && duration(s, 0, 10080) == 0 {
				return false
			}
		}
	}
	return true
}
func saveList(t *sql.Tx, chat int64, ids []int64, policy, reason string, expires int64) error {
	if chat > 0 || len(ids) == 0 || len(ids) > 500 || len([]rune(reason)) > 180 || expires != 0 && expires <= now() {
		return errConflict
	}
	switch policy {
	case "black", "remove":
	case "white", "verify", "filter":
		if chat == 0 {
			return errConflict
		}
	default:
		return errConflict
	}
	for _, uid := range ids {
		if uid <= 0 {
			return errConflict
		}
		var err error
		if policy == "remove" {
			_, err = t.Exec("DELETE FROM access_list WHERE chat=? AND uid=?", chat, uid)
		} else {
			_, err = t.Exec("INSERT INTO access_list VALUES(?,?,?,?,?) ON DUPLICATE KEY UPDATE policy=VALUES(policy),reason=VALUES(reason),expires=VALUES(expires)", chat, uid, policy, reason, expires)
		}
		if err != nil {
			return err
		}
	}
	return nil
}
func (x *task) listPolicy() (string, error) {
	var p string
	err := x.db.QueryRowContext(x.ctx, "SELECT policy FROM access_list WHERE uid=? AND (chat=? OR (chat=0 AND ?)) AND (expires=0 OR expires>?) ORDER BY chat ASC LIMIT 1", x.UID, x.Chat, x.rules.Guard.GlobalBan, now()).Scan(&p)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return p, err
}
func (x *task) raidLevel() (int, error) {
	if x.rules.Guard.Emergency {
		return 2, nil
	}
	var level int
	err := x.db.QueryRowContext(x.ctx, "SELECT level_no FROM raids WHERE chat=? AND expires>?", x.Chat, now()).Scan(&level)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return level, err
}
func (x *task) joinPolicy() (bool, error) {
	g := x.rules.Guard
	p, err := x.listPolicy()
	if err != nil {
		return false, err
	}
	if p == "black" {
		x.m.Phase = "black_pending"
		x.penalty("black", "")
		return true, nil
	}
	if p == "white" || p == "verify" {
		x.m.Phase = "passed"
		return true, nil
	}
	if g.AlertAt > 0 || g.RaidAt > 0 || g.NewHours > 0 {
		if _, err = x.db.ExecContext(x.ctx, "INSERT IGNORE INTO arrivals VALUES(?,?,?,?)", x.Chat, x.Seq, x.UID, x.Date); err != nil {
			return false, err
		}
		var n int
		if err = x.db.QueryRowContext(x.ctx, "SELECT COUNT(DISTINCT uid) FROM arrivals WHERE chat=? AND stamp>?", x.Chat, now()-60).Scan(&n); err != nil {
			return false, err
		}
		level := 0
		if g.AlertAt > 0 && n >= g.AlertAt {
			level = 1
		}
		if g.RaidAt > 0 && n >= g.RaidAt {
			level = 2
		}
		if level > 0 {
			old, e := x.raidLevel()
			if e != nil {
				return false, e
			}
			if level > old {
				x.add("plain", 0, fmt.Sprintf("入群预警：一分钟内 %d 人加入，防护等级 %d。请私聊机器人 /verify 完成验证。", n, level), 0)
			}
			_, err = x.db.ExecContext(x.ctx, "INSERT INTO raids VALUES(?,?,?) ON DUPLICATE KEY UPDATE level_no=IF(expires<=UNIX_TIMESTAMP(),VALUES(level_no),GREATEST(level_no,VALUES(level_no))),expires=VALUES(expires)", x.Chat, level, now()+int64(max(1, g.RaidMinutes))*60)
			if err != nil {
				return false, err
			}
		}
	}
	level, err := x.raidLevel()
	if err != nil {
		return false, err
	}
	if level > 0 {
		x.rules.Attempts = 1
		x.rules.Failure = "hold"
	}
	if level == 2 && !x.rules.Verify && !x.basic && x.Arg == "member" {
		x.penalty("raid", "")
		return true, nil
	}
	return false, nil
}
func (x *task) penalty(op, arg string) {
	x.follow = append(x.follow, Event{Kind: "penalty", Chat: x.Chat, UID: x.UID, Date: x.Date, Seq: x.Seq, Actor: x.Actor, Msg: x.Msg, Op: op, Arg: arg, Phase: digest(encode(x.rules.Guard)), Topic: x.Topic})
}
func (x *task) warning(steps bool) error {
	var n int
	if err := x.db.QueryRowContext(x.ctx, "SELECT COUNT(*) FROM warnings WHERE chat=? AND uid=? AND revoked=0 AND expires>?", x.Chat, x.UID, now()).Scan(&n); err != nil {
		return err
	}
	if x.Op == "warns" {
		return x.deliverText(fmt.Sprintf("成员 %d 有效警告 %d 次", x.UID, n))
	}
	x.warnReason = x.Arg
	if x.warnReason == "" {
		x.warnReason = "管理员警告"
	}
	if steps {
		policy := x.rules.Guard.Steps
		if policy == "" {
			policy = defaultSteps
		}
		items := strings.Split(policy, ",")
		step := items[min(n, len(items)-1)]
		switch step {
		case "warn":
		case "ban", "kick":
			x.penalty(step, "")
		default:
			x.penalty("mute", step)
		}
	}
	x.add("plain", 0, fmt.Sprintf("成员 %d 已收到第 %d 次警告（%s）。", x.UID, n+1, x.warnReason), 0)
	return nil
}
func (x *task) finishModeration(t *sql.Tx) error {
	if x.warnReason != "" {
		days := x.rules.Guard.WarnDays
		if days == 0 {
			days = 30
		}
		actor := x.Actor
		if x.Kind == "guard" {
			actor = x.bot.ID
		}
		_, err := t.Exec("INSERT INTO warnings(job,chat,uid,actor,reason,created,expires) VALUES(?,?,?,?,?,?,?)", x.ID, x.Chat, x.UID, actor, x.warnReason, now(), now()+int64(days)*86400)
		return err
	}
	if x.undo != "" {
		q := "UPDATE warnings SET revoked=1 WHERE chat=? AND uid=? AND revoked=0 AND expires>?"
		if x.undo == "unwarn" {
			q += " ORDER BY job DESC LIMIT 1"
		}
		_, err := t.Exec(q, x.Chat, x.UID, now())
		return err
	}
	return nil
}
func (x *task) moderate() error {
	g := x.rules.Guard
	auto := x.Kind == "penalty" || x.Kind == "case_action"
	black := auto && x.Op == "black"
	if black && (x.basic || x.m.Seq != x.Seq || x.m.Stamp != x.Date) {
		return errConflict
	}
	if !black && x.Date < now()-120 || x.basic {
		return nil
	}
	if auto {
		if x.Kind == "penalty" && !black && x.Phase != digest(encode(g)) {
			return nil
		}
		policy, err := x.listPolicy()
		if err != nil {
			return err
		}
		if black && policy != "black" {
			return errConflict
		}
		if policy == "white" || policy == "filter" && x.Op != "raid" {
			return nil
		}
	} else {
		if !g.Tools || (x.Arg != "" && x.Op != "ban" && x.Op != "delban" && x.Op != "delmute" && x.Op != "mute") {
			return nil
		}
		if x.Op == "rules" && g.RulesText != "" {
			return x.deliverText(g.RulesText)
		}
		if x.Op == "id" {
			return x.deliverText(fmt.Sprintf("群 ID %d · 成员 ID %d", x.Chat, x.UID))
		}
		if x.Op == "warns" && x.UID == x.Actor {
			return x.warning(false)
		}
		a, err := x.api.member(x.ctx, x.Chat, x.Actor)
		if err != nil {
			return err
		}
		if !a.can(false, false) {
			return nil
		}
		switch x.Op {
		case "pin", "unpin":
			if !a.Pin && a.Status != "creator" || x.ReplyDate == 0 {
				return nil
			}
			return x.send(x.Op+"ChatMessage", Params{"chat_id": x.Chat, "message_id": x.Msg}, nil)
		case "lock", "unlock", "night":
			level := 2
			until := now() + 3600
			if x.Op == "unlock" {
				level = 0
				until = 0
			} else if x.Op == "night" {
				until = now() + 8*3600
			}
			_, err = x.db.ExecContext(x.ctx, "REPLACE INTO raids VALUES(?,?,?)", x.Chat, level, until)
			return err
		}
		if x.UID == x.Actor && x.Op != "warns" && x.Op != "info" {
			return nil
		}
		if x.Op == "warns" {
			return x.warning(false)
		}
		if x.Op == "info" {
			return x.deliverText(fmt.Sprintf("成员 %d · %s · 手动禁言到 %d", x.UID, x.m.Phase, x.m.Manual))
		}
		if x.Op == "unwarn" || x.Op == "resetwarn" {
			x.undo = x.Op
			return nil
		}
		if x.Op == "delban" || x.Op == "delmute" || x.Op == "purge" {
			if !a.can(true, false) || x.ReplyDate <= 0 {
				return nil
			}
			target, err := x.api.member(x.ctx, x.Chat, x.UID)
			if err != nil {
				return err
			}
			if target.admin() || target.User.Bot {
				return nil
			}
			if x.Op == "purge" {
				return x.purge()
			}
			e := x.Event
			e.Op = strings.TrimPrefix(x.Op, "del")
			x.follow = append(x.follow, e)
			return x.send("deleteMessage", Params{"chat_id": x.Chat, "message_id": x.Msg}, nil)
		}
	}
	if x.m.Stamp > x.Date || x.m.Stamp == x.Date && x.m.Seq > x.Seq || x.m.CommandDate > x.Date || x.m.CommandDate == x.Date && x.m.CommandSeq >= x.Seq {
		return nil
	}
	if err := x.requireCurrentMember(); err != nil {
		return err
	}
	live, err := x.api.member(x.ctx, x.Chat, x.UID)
	if err != nil {
		return err
	}
	if live.admin() || live.User.Bot {
		return nil
	}
	if x.Op == "warn" {
		return x.warning(g.Action == "steps")
	}
	if x.Op == "unban" {
		if live.Status != "kicked" {
			return nil
		}
		return x.send("unbanChatMember", Params{"chat_id": x.Chat, "user_id": x.UID, "only_if_banned": true}, nil)
	}
	if !live.inside() || x.m.Phase == "review" || x.m.Phase == "kicking" || x.m.Phase == "unlocking" {
		return nil
	}
	me, err := x.api.member(x.ctx, x.Chat, x.bot.ID)
	if err != nil {
		return err
	}
	if !me.can(false, false) {
		return errConflict
	}
	if err = x.requireCurrentMember(); err != nil {
		return err
	}
	x.m.CommandDate, x.m.CommandSeq = x.Date, x.Seq
	switch x.Op {
	case "mute", "raid":
		if !x.rules.Mute && x.Op != "raid" {
			return errConflict
		}
		d := duration(x.Arg, x.rules.Default, x.rules.Max)
		if x.Op == "raid" {
			level, e := x.raidLevel()
			if e != nil || level < 2 {
				return e
			}
			d = int64(max(2, g.RaidMinutes)) * 60
		}
		if d == 0 || x.Date+d <= now()+50 || x.m.Manual >= x.Date+d {
			return nil
		}
		x.m.Manual = x.Date + d
		x.add("expire", x.m.Manual, "", 0)
		return x.apply()
	case "kick", "ban", "black":
		p := Params{"chat_id": x.Chat, "user_id": x.UID}
		method := "banChatMember"
		if x.Op == "kick" {
			method = "unbanChatMember"
			p["only_if_banned"] = false
		} else if x.Arg != "" {
			d := duration(x.Arg, 0, 365*1440)
			if d == 0 || x.Date+d <= now()+50 {
				return nil
			}
			p["until_date"] = x.Date + d
		}
		if err = x.send(method, p, nil); err != nil {
			return err
		}
		x.m.Phase = "kicked"
		x.m.Manual = 0
		x.m.Owned = -1
		x.dirty = true
		x.cleanup()
	}
	return nil
}
func (x *task) purge() error {
	rows, err := x.db.QueryContext(x.ctx, "SELECT msg FROM purge_messages WHERE chat=? AND uid=? AND msg>=? AND stamp>? ORDER BY msg LIMIT 100", x.Chat, x.UID, x.Msg, now()-47*3600)
	if err != nil {
		return err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if len(ids) == 0 {
		x.add("plain", 0, "未找到最近 47 小时内可清理的消息。", 0)
		return nil
	}
	if err = x.send("deleteMessages", Params{"chat_id": x.Chat, "message_ids": ids}, nil); err != nil {
		return err
	}
	x.add("plain", 0, fmt.Sprintf("找到并提交删除 %d 条消息，Telegram 已接受批量请求。", len(ids)), 0)
	return nil
}
