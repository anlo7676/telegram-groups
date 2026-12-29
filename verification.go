package groups

import (
	"crypto/rand"
	"errors"
	"fmt"
	"html"
	"math/big"
	"strconv"
	"strings"
)

func (x *task) choose() error {
	rows, err := x.db.QueryContext(x.ctx, `SELECT m.chat,m.sid,b.title FROM members m JOIN bot_chats b ON b.chat=m.chat
 WHERE m.uid=? AND m.phase IN ('pending','held') AND (?='' OR m.sid=?) ORDER BY m.chat LIMIT 40`, x.UID, x.SID, x.SID)
	if err != nil {
		return err
	}
	defer rows.Close()
	var links []string
	var e Event
	for rows.Next() {
		var title string
		if err = rows.Scan(&e.Chat, &e.SID, &title); err != nil {
			return err
		}
		links = append(links, fmt.Sprintf("%.40s · https://t.me/%s?start=verify_%s", title, x.bot.Username, e.SID))
	}
	if err = rows.Err(); err != nil {
		return err
	}
	switch len(links) {
	case 0:
		x.add("plain", 0, "没有匹配的待验证群组。请检查验证入口，或发送 /verify。", 0)
	case 1:
		e.Kind = "ask"
		e.UID = x.UID
		e.Date = x.Date
		x.follow = append(x.follow, e)
	default:
		for len(links) > 0 {
			n := min(len(links), 15)
			x.add("plain", 0, "选择需要验证的群组：\n"+strings.Join(links[:n], "\n"), 0)
			links = links[n:]
		}
	}
	return nil
}
func question() string {
	a, _ := rand.Int(rand.Reader, big.NewInt(40))
	b, _ := rand.Int(rand.Reader, big.NewInt(20))
	return fmt.Sprintf("%d + %d", a.Int64()+1, b.Int64()+1)
}
func correct(q, a string) bool {
	var l, r int
	n, err := fmt.Sscanf(q, "%d + %d", &l, &r)
	return err == nil && n == 2 && strconv.Itoa(l+r) == a
}

// Both the timeout and manual job closure must match the same round.
// A private reply identifies its group through the prompt it replies to.
const timelySubmission = `j.uid=v.uid AND CAST(j.payload->>'$.Date' AS UNSIGNED) BETWEEN 1 AND v.deadline
 AND ((j.chat=v.chat AND j.kind IN ('answer','ask') AND j.payload->>'$.SID'=v.sid)
 OR (j.chat=v.uid AND (
    (j.kind='select' AND (j.payload->>'$.SID'=v.sid OR
      (j.payload->>'$.SID'='' AND CAST(j.payload->>'$.Date' AS UNSIGNED)>=v.deadline-60*CAST(v.policy->>'$.verify_minutes' AS SIGNED))))
    OR (j.kind='resolve' AND EXISTS (SELECT 1 FROM verification_prompts p
        WHERE p.uid=v.uid AND p.sid=v.sid AND p.msg=CAST(j.payload->>'$.Msg' AS UNSIGNED))))))`

func (x *task) verify() error {
	m := &x.m
	if x.Kind == "release" {
		if x.Generation == m.Seq && !m.verifying() && m.Owned == 0 && m.Manual <= now() && m.Phase != "review" {
			return x.apply()
		}
		return nil
	}
	if !m.verifying() || !x.rules.Verify {
		return nil
	}
	var needsReview bool
	switch x.Kind {
	case "unlock":
		if m.Phase != "unlocking" {
			return nil
		}
		m.Phase = "passed"
		x.cleanup()
		msg := "验证通过。"
		if m.Manual > now() {
			msg += "管理员设置的禁言仍然有效。"
		}
		x.add("private", 0, msg, 0)
		x.add("welcome", 0, "", m.Stamp)
		return x.apply()
	case "kick":
		if m.Phase != "kicking" {
			return nil
		}
		x.dirty = true
		live, err := x.api.member(x.ctx, x.Chat, x.UID)
		if err != nil {
			return err
		}
		if !owns(*m, live) || live.Status != "restricted" || m.Manual > now() {
			// Never clear another moderator's restrictions while removing a member.
			return errConflict
		}
		me, err := x.api.member(x.ctx, x.Chat, x.bot.ID)
		if err != nil {
			return err
		}
		if !me.can(false, false) {
			return errConflict
		}
		latest, e := x.api.member(x.ctx, x.Chat, x.UID)
		if e != nil {
			return e
		}
		if !owns(*m, latest) || latest.Status != "restricted" {
			return errConflict
		}
		if err := x.requireCurrentMember(); err != nil {
			return err
		}
		// unbanChatMember with only_if_banned=false removes a current member without imposing a ban.
		err = x.send("unbanChatMember", Params{"chat_id": x.Chat, "user_id": x.UID, "only_if_banned": false}, nil)
		var f Failure
		if errors.As(err, &f) && f.Code >= 500 {
			current, e := x.api.member(x.ctx, x.Chat, x.UID)
			if e == nil && current.Status == "left" && x.requireCurrentMember() == nil {
				err = nil
			}
		}
		if err != nil {
			return err
		}
		m.Phase = "kicked"
		m.Owned = -1
		if m.Prompt > 0 {
			x.add("private", 0, "本轮验证未通过，已移出群组。可通过原入口重新加入。", 0)
		}
		return nil
	case "ask":
		if m.Phase != "held" && m.Phase != "pending" {
			return nil
		}
		if m.Cooldown > now() {
			x.add("private", 0, "请等待冷却结束后再发送 /verify。", 0)
			return nil
		}
		if m.Deadline != 0 && now() > m.Deadline {
			if m.Prompt == 0 && x.Date > 0 && x.Date <= m.Deadline {
				// The first timely request was delayed in our queue.
				x.cleanup()
				m.holdForRetry(0)
				x.dirty = true
				x.add("private", 0, "题目未能及时送达，请重新发送 /verify 补验。", 0)
			} else {
				x.add("private", 0, "已超过答题时间，正在核对已提交答案，请稍后重试。", 0)
			}
			return nil
		}
		if m.Phase == "held" {
			// A delayed duplicate from the previous round must not start a new timer.
			if x.Date < m.Cooldown {
				return nil
			}
			// An imported or manually reviewed member may no longer be restricted.
			if m.Owned != 0 {
				if err := x.apply(); err != nil {
					return err
				}
			}
			// Give each round a new identity so old prompts and timeouts cannot act on it.
			m.SID = randomID()
			m.Prompt = 0
			m.Question = ""
			m.Cooldown = 0
			m.Phase = "pending"
			m.Attempts = 0
			m.Deadline = now() + int64(m.Policy.Minutes)*60
			x.add("timeout", m.Deadline+60, "", 0)
		}
		if m.Question == "" {
			m.Question = question()
		}
		x.dirty = true
		x.add("prompt", 0, "", 0)
		return nil
	case "answer":
		if m.Phase != "pending" || m.Prompt == 0 || x.Date <= 0 {
			return nil
		}
		if m.Prompt != x.Msg {
			var valid int
			if err := x.db.QueryRowContext(x.ctx, "SELECT COUNT(*) FROM verification_prompts WHERE uid=? AND msg=? AND sid=?", x.UID, x.Msg, m.SID).Scan(&valid); err != nil {
				return err
			}
			if valid == 0 {
				return nil
			}
		}
		if x.Date > m.Deadline {
			x.add("private", 0, "答题已超时，请稍后发送 /verify 查看状态。", 0)
			return nil
		}
		if x.Arg == "" {
			x.add("private", 0, "请回复题目消息并输入整数，本次不计入尝试次数。", 0)
			return nil
		}
		if correct(m.Question, x.Arg) {
			m.Phase = "unlocking"
			x.dirty = true
			x.add("unlock", 0, "", 0)
			return nil
		}
		m.Attempts++
		x.dirty = true
		if m.Attempts < m.Policy.Attempts {
			x.add("private", 0, fmt.Sprintf("答案错误，请回复原题重试。剩余 %d 次。", m.Policy.Attempts-m.Attempts), 0)
			return nil
		}
	case "timeout":
		if m.Phase != "pending" || x.Other != m.Deadline+60 || now() < m.Deadline+60 {
			return nil
		}
		if x.backlog.Load() || x.last.Load() < max(m.Deadline+30, now()-50) {
			return errAwaitDelivery
		}
	default:
		return errConflict
	}
	// One snapshot covers both sides of the private-to-group handoff and
	// the transition from failed task to manually closed task.
	var pending bool
	err := x.db.QueryRowContext(x.ctx, `SELECT
 COALESCE(MAX(j.status IN ('wait','running') AND (?='timeout' OR
 (CAST(j.payload->>'$.Date' AS SIGNED),COALESCE(CAST(j.payload->>'$.Seq' AS SIGNED),0),j.id)<(?,?,?))),0),
 v.submission_failed OR COALESCE(MAX(j.status='review'),0)
 FROM verification_sessions v LEFT JOIN scheduled_jobs j
 ON j.id<>? AND j.status IN ('wait','running','review') AND `+timelySubmission+`
 WHERE v.sid=? AND v.ended=0 GROUP BY v.sid,v.submission_failed`, x.Kind, x.Date, x.Seq, x.ID, x.ID, m.SID).Scan(&pending, &needsReview)
	if err != nil {
		return err
	}
	if pending {
		return errAwaitDelivery
	}

	// Do not penalize a member who asked for a question but never received it.
	hadNotice := m.Prompt > 0 || (m.Notice > 0 && m.Question == "")
	x.cleanup()
	x.dirty = true
	if !needsReview && m.Policy.Failure == "kick" && m.Manual <= now() && m.Owned == 0 && hadNotice {
		m.Phase = "kicking"
		x.add("kick", 0, "", 0)
		return nil
	}
	contacted := m.Prompt > 0
	var delay int
	if x.Kind == "answer" {
		delay = m.Policy.Cooldown
	}
	m.holdForRetry(delay)
	if contacted {
		x.add("private", 0, "本轮未通过，仍需验证。请稍后发送 /verify 补验。", 0)
	}
	return nil
}

// During the delivery grace period the old round is still pending. Only
// requests made after it closes may start another round.
func (m *State) holdForRetry(cooldownMinutes int) {
	m.Cooldown = now() + int64(cooldownMinutes)*60
	m.Phase = "held"
	m.Prompt = 0
	m.Question = ""
	m.Deadline = 0
}

func mention(m *State) string {
	name := strings.TrimSpace(m.Name)
	if name == "" {
		name = strconv.FormatInt(m.UID, 10)
	}
	return fmt.Sprintf("<a href=\"tg://user?id=%d\">%s</a>", m.UID, html.EscapeString(name))
}
func (x *task) deliver() error {
	return x.deliverText(x.Arg)
}

func (x *task) deliverText(text string) error {
	p := Params{"chat_id": x.Chat, "text": text}
	if x.Topic > 0 && x.Chat < 0 {
		p["message_thread_id"] = x.Topic
	}
	m := &x.m
	switch x.Kind {
	case "keyword":
		p["reply_parameters"] = Params{"message_id": x.Msg}
		p["link_preview_options"] = Params{"is_disabled": true}
	case "private":
		p["chat_id"] = x.UID
		delete(p, "message_thread_id")
	case "receipt":
		if m.Manual != x.Msg || m.Manual <= now() {
			return nil
		}
	case "notice":
		remaining := m.Deadline - now()
		if m.Phase != "pending" || m.Notice != 0 || remaining <= 0 {
			return nil
		}
		policy := "未通过将保持禁言，可私聊补验。"
		if m.Policy.Failure == "kick" {
			policy = "未通过将移出群组，可重新加入。"
		}
		p["parse_mode"] = "HTML"
		p["text"] = fmt.Sprintf("%s，请在剩余 %d 秒内点击下方按钮私聊答题，最多 %d 次。也可私聊 @%s 发送 /verify。%s", mention(m), remaining, m.Policy.Attempts, x.bot.Username, policy)
		p["reply_markup"] = Params{"inline_keyboard": [][]Params{{{"text": "开始验证", "url": "https://t.me/" + x.bot.Username + "?start=verify_" + m.SID}}}}
	case "prompt":
		if m.Phase != "pending" || m.Deadline < now() {
			return nil
		}
		var title string
		if err := x.db.QueryRowContext(x.ctx, "SELECT title FROM bot_chats WHERE chat=?", x.Chat).Scan(&title); err != nil {
			return err
		}
		p["chat_id"] = x.UID
		p["text"] = fmt.Sprintf("入群验证 · %s\n%s = ?\n请回复本条消息，剩余 %d 次，%d 秒。", title, m.Question, m.Policy.Attempts-m.Attempts, m.Deadline-now())
		p["reply_markup"] = Params{"force_reply": true, "input_field_placeholder": "回复整数答案"}
	case "welcome":
		if (m.Phase != "passed" && !(m.Phase == "none" && !x.rules.Verify && x.rules.Community.Welcome != "")) || m.Stamp != x.Msg {
			return nil
		}
		p["parse_mode"] = "HTML"
		p["text"] = "欢迎 " + mention(m) + " 加入群组！"
		if err := x.welcomeParams(p); err != nil {
			return err
		}
	}
	var result Message
	method := "sendMessage"
	if x.Kind == "welcome" && x.rules.Community.Photo != "" {
		method = "sendPhoto"
		p["photo"] = x.rules.Community.Photo
		p["caption"] = p["text"]
		delete(p, "text")
	}
	if err := x.send(method, p, &result); err != nil {
		return err
	}
	if result.ID <= 0 {
		return errConflict
	}
	x.delivery = result.ID
	switch x.Kind {
	case "receipt":
		m.Receipt = result.ID
		x.dirty = true
	case "notice":
		m.Notice = result.ID
		x.dirty = true
	case "prompt":
		m.Prompt = result.ID
		x.dirty = true
	case "welcome":
		ttl := x.rules.Community.WelcomeTTL
		if ttl == 0 {
			ttl = 300
		}
		if ttl > 0 {
			x.add("cleanup", now()+int64(ttl), "", result.ID)
		}
	}
	return nil
}
