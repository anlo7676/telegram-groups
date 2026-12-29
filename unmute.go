package groups

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"telegram-groups/internal/repository"
)

type appeal = repository.ExternalMute

func (m Member) muted() bool {
	return m.Status == "restricted" && m.Present && !m.User.Bot && !m.CanSend
}

func (m State) canLiftExternal() bool {
	return (m.Phase == "none" || m.Phase == "passed") && m.Manual <= now() && m.Owned < 0
}

func permissions(allow bool) Params {
	p := Params{}
	for _, key := range strings.Fields("messages audios documents photos videos video_notes voice_notes polls other_messages") {
		p["can_send_"+key] = allow
	}
	for _, key := range strings.Fields("can_add_web_page_previews can_react_to_messages can_edit_tag can_change_info can_invite_users can_pin_messages can_manage_topics") {
		p[key] = allow
	}
	return p
}

// Persist the restriction boundary, question and transition with the job.
// An external mute never becomes a restriction owned by this bot.
func (x *task) saveAppeal(t *sql.Tx) error {
	if x.dirty && (x.Kind != "unmute" || x.moderated) {
		switch x.Kind {
		case "external", "join", "leave", "mute", "unmute", "self_unmute", "review":
			if _, err := t.Exec("DELETE FROM external_mutes WHERE chat=? AND uid=?", x.Chat, x.UID); err != nil {
				return err
			}
			if x.Kind == "external" && x.ExternalMute && x.m.canLiftExternal() && !x.basic {
				_, err := t.Exec("INSERT INTO external_mutes(chat,uid,seq,until_ts,sid) VALUES(?,?,?,?,?)", x.Chat, x.UID, x.Seq, x.IntendedUntil, "u_"+randomID())
				return err
			}
		}
	}
	if a := x.appeal; a != nil {
		_, err := t.Exec("UPDATE external_mutes SET prompt=?,question=?,deadline=?,attempts=?,cooldown=?,approved=? WHERE chat=? AND uid=? AND sid=?", a.Prompt, a.Question, a.Deadline, a.Attempts, a.Cooldown, a.Approved, x.Chat, x.UID, a.Sid)
		return err
	}
	return nil
}

func (x *task) chooseUnmute() error {
	rows, err := x.db.QueryContext(x.ctx, `SELECT a.chat,a.sid,b.title FROM external_mutes a
 JOIN members m ON m.chat=a.chat AND m.uid=a.uid AND m.seq=a.seq
 JOIN managed_groups g ON g.chat=a.chat JOIN bot_chats b ON b.chat=a.chat
 WHERE a.uid=? AND (a.until_ts=0 OR a.until_ts>UNIX_TIMESTAMP()) AND (?='' OR a.sid=?)
 AND m.phase IN ('none','passed') AND m.owned<0 AND g.active_after>=0 AND b.kind='supergroup'
 AND g.rules->>'$.mute'='true' AND g.rules->>'$.self_unmute'='true' ORDER BY a.chat LIMIT 40`, x.UID, x.SID, x.SID)
	if err != nil {
		return err
	}
	defer rows.Close()
	var links []string
	e := Event{Kind: "ask_unmute", UID: x.UID, Actor: x.UID, Date: x.Date, Seq: x.Seq}
	for rows.Next() {
		var title string
		if err := rows.Scan(&e.Chat, &e.SID, &title); err != nil {
			return err
		}
		links = append(links, fmt.Sprintf("%.40s · https://t.me/%s?start=%s", title, x.bot.Username, e.SID))
	}
	if err := rows.Err(); err != nil {
		return err
	}
	switch len(links) {
	case 0:
		x.add("plain", 0, "没有可自助解除的禁言。请联系群管理员，入群验证请发送 /verify。", 0)
	case 1:
		x.follow = append(x.follow, e)
	default:
		for len(links) > 0 {
			n := min(15, len(links))
			x.add("plain", 0, "选择需要解除禁言的群组：\n"+strings.Join(links[:n], "\n"), 0)
			links = links[n:]
		}
	}
	return nil
}

func (x *task) handleAppeal() error {
	if x.Actor != x.UID || x.UID <= 0 || x.basic || !x.rules.Mute || !x.rules.SelfUnmute || !x.m.canLiftExternal() {
		x.add("private", 0, "当前无法自助解禁，请联系群管理员。", 0)
		return nil
	}
	var a appeal
	var title string
	err := x.db.QueryRowContext(x.ctx, `SELECT a.sid,a.seq,a.until_ts,a.prompt,a.question,a.deadline,a.attempts,a.cooldown,a.approved,b.title
 FROM external_mutes a JOIN bot_chats b ON b.chat=a.chat WHERE a.chat=? AND a.uid=? AND a.sid=?`, x.Chat, x.UID, x.SID).Scan(&a.Sid, &a.Seq, &a.UntilTs, &a.Prompt, &a.Question, &a.Deadline, &a.Attempts, &a.Cooldown, &a.Approved, &title)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if a.Seq != x.m.Seq || x.Date < x.m.Stamp || x.Date == x.m.Stamp && x.Seq <= a.Seq || a.UntilTs > 0 && a.UntilTs <= now() {
		return nil
	}
	if x.Kind == "self_unmute" {
		if !a.Approved || a.Prompt != x.Msg || x.Generation != x.m.Seq || x.Date > a.Deadline || now() > a.Deadline+60 {
			return nil
		}
		return x.liftExternal(&a)
	}
	if a.Approved && now() <= a.Deadline+60 {
		x.add("private", 0, "已提交解禁申请，请稍后查看群内权限。", 0)
		return nil
	}
	if x.Kind == "ask_unmute" {
		if a.Cooldown > now() || x.Date < a.Cooldown {
			x.add("private", 0, "请等待冷却结束后再发送 /unmute。", 0)
			return nil
		}
		live, err := x.api.member(x.ctx, x.Chat, x.UID)
		if err != nil {
			return err
		}
		if !live.muted() || live.Until != a.UntilTs {
			x.add("private", 0, "群内权限已变化，请联系管理员核对。", 0)
			return nil
		}
		if a.Deadline <= now() || a.Question == "" {
			a.Question = question()
			a.Deadline = now() + int64(x.rules.Minutes)*60
			a.Attempts = 0
			a.Approved = false
		}
		if int(a.Attempts) >= x.rules.Attempts {
			x.add("private", 0, "本轮次数已用完，请稍后重试。", 0)
			return nil
		}
		var sent Message
		body := fmt.Sprintf("自助解禁 · %s\n%s = ?\n请回复本条消息，剩余 %d 次，%d 秒。仅最新题目有效。", title, a.Question, x.rules.Attempts-int(a.Attempts), a.Deadline-now())
		if err := x.send("sendMessage", Params{"chat_id": x.UID, "text": body, "reply_markup": Params{"force_reply": true}}, &sent); err != nil {
			return err
		}
		if sent.ID <= 0 {
			return errConflict
		}
		a.Prompt = sent.ID
		x.delivery = sent.ID
		x.appeal = &a
		return nil
	}
	if a.Prompt == 0 || a.Prompt != x.Msg || a.Question == "" || a.Approved {
		return nil
	}
	if x.Date <= 0 || x.Date > a.Deadline || now() > a.Deadline+60 || int(a.Attempts) >= x.rules.Attempts {
		x.add("private", 0, "题目已过期，请重新发送 /unmute。", 0)
		return nil
	}
	if x.Arg == "" {
		x.add("private", 0, "请回复整数答案。", 0)
		return nil
	}
	x.appeal = &a
	if correct(a.Question, x.Arg) {
		a.Approved = true
		x.follow = append(x.follow, Event{Kind: "self_unmute", Chat: x.Chat, UID: x.UID, Actor: x.UID, SID: x.SID, Generation: a.Seq, Msg: x.Msg, Date: x.Date, Seq: x.Seq})
		return nil
	}
	a.Attempts++
	if int(a.Attempts) >= x.rules.Attempts {
		a.Prompt = 0
		a.Question = ""
		a.Cooldown = now() + int64(x.rules.Cooldown)*60
		x.add("private", 0, "答题次数已用完，禁言仍然有效。冷却结束后可重新发送 /unmute。", 0)
	} else {
		x.add("private", 0, fmt.Sprintf("答案错误，剩余 %d 次。", x.rules.Attempts-int(a.Attempts)), 0)
	}
	return nil
}

// Only a fresh privileged command or an approved, user-bound challenge may
// reach this exception. Automatic verification and expiry still require owns.
func (x *task) liftExternal(a *appeal) error {
	response := "plain"
	if a != nil {
		response = "private"
		me, err := x.api.member(x.ctx, x.Chat, x.bot.ID)
		if err != nil {
			return err
		}
		if !me.can(false, false) {
			x.add(response, 0, "机器人缺少限制成员权限，请联系管理员。", 0)
			return nil
		}
	}
	live, err := x.api.member(x.ctx, x.Chat, x.UID)
	if err != nil {
		return err
	}
	if a != nil && x.rules.Guard.StrictLift && live.Other {
		x.add("private", 0, "存在自定义权限，需由管理员核对后解除。", 0)
		return nil
	}
	if !live.muted() || (a != nil && live.Until != a.UntilTs) || (x.IntendedUntil == -1 && x.PreviousOwned != live.Until) {
		if a == nil && live.Status == "member" {
			x.dirty = true
		}
		x.add(response, 0, "未找到可解除的禁言，或成员权限已变化。", 0)
		return nil
	}
	if err = x.requireCurrentMember(); err != nil {
		return err
	}
	x.Generation, x.PreviousOwned, x.IntendedUntil = x.m.Seq, live.Until, -1
	err = x.send("restrictChatMember", Params{"chat_id": x.Chat, "user_id": x.UID, "until_date": int64(0), "permissions": permissions(true), "use_independent_chat_permissions": true}, nil)
	var f Failure
	if err != nil && (!errors.As(err, &f) || f.Code < 500) {
		return err
	}
	after, e := x.api.member(x.ctx, x.Chat, x.UID)
	if e != nil || after.Status != "member" || x.requireCurrentMember() != nil {
		return errConflict
	}
	x.m.Manual, x.m.Receipt, x.m.Owned = 0, 0, -1
	x.dirty = true
	x.add(response, 0, "已解除禁言，恢复群组默认权限。", 0)
	return nil
}
