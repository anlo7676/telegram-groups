package groups

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type Community struct {
	Commands                               string
	Admission                              string
	Reports                                bool
	LogChat                                int64
	Welcome, Farewell, Button, Link, Photo string
	WelcomeTTL                             int
	Announcement, Clock, Once              string
	Weekday                                int
}

func (c Community) valid() bool {
	if _, err := customCommands(c.Commands); err != nil {
		return false
	}
	switch c.Admission {
	case "", "manual", "quiz":
	default:
		return false
	}
	if c.LogChat > 0 || c.WelcomeTTL < -1 || c.WelcomeTTL > 86400 || len([]rune(c.Welcome)) > 900 || len([]rune(c.Farewell)) > 500 || len(c.Button) > 100 || len(c.Photo) > 500 || len(c.Link) > 500 {
		return false
	}
	for _, v := range []string{c.Link, c.Photo} {
		if v != "" {
			u, err := url.Parse(v)
			if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
				return false
			}
		}
	}
	if c.Announcement != "" {
		if len([]rune(c.Announcement)) > 3000 || c.Weekday < 0 || c.Weekday > 7 {
			return false
		}
		if _, err := time.Parse("15:04", c.Clock); err != nil {
			return false
		}
		if c.Once != "" {
			if _, err := time.Parse("2006-01-02", c.Once); err != nil {
				return false
			}
		}
	}
	return true
}
func acceptCommunity(t *sql.Tx, e *Event) (bool, error) {
	var raw []byte
	err := t.QueryRow("SELECT rules FROM managed_groups WHERE chat=? AND active_after>=0 AND active_after<?", e.Chat, e.Date).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var r Rules
	if json.Unmarshal(raw, &r) != nil {
		return false, nil
	}
	c := r.Community
	if e.Kind == "application" {
		if c.Admission == "" || e.Date < now()-240 {
			return false, nil
		}
		var prev, processing int64
		var status string
		err = t.QueryRow("SELECT seq,processing,status FROM applications WHERE chat=? AND uid=? AND current_round=1 FOR UPDATE", e.Chat, e.UID).Scan(&prev, &processing, &status)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return false, err
		}
		if prev >= e.Seq {
			return false, nil
		}
		if err == nil {
			if _, err = t.Exec("UPDATE applications SET current_round=NULL,question='',prompt=0 WHERE chat=? AND uid=? AND current_round=1", e.Chat, e.UID); err != nil {
				return false, err
			}
		}
		next := "open"
		if processing != 0 || status == "check" {
			next = "check"
		}
		e.SID = "j_" + randomID()
		_, err = t.Exec("INSERT INTO applications(chat,uid,seq,contact,sid,question,created,deadline,status) VALUES(?,?,?,?,?,?,?,?,?)", e.Chat, e.UID, e.Seq, e.Actor, e.SID, question(), e.Date, e.Date+280, next)
		return c.Admission == "quiz" && next == "open", err
	}
	if !c.Reports || len([]rune(e.Arg)) > 500 || e.Date < now()-300 {
		return false, nil
	}
	var recent bool
	if err = t.QueryRow("SELECT EXISTS(SELECT 1 FROM tickets WHERE chat=? AND actor=? AND created>?)", e.Chat, e.Actor, now()-60).Scan(&recent); err != nil || recent {
		return false, err
	}
	if e.Kind == "appeal" {
		var known bool
		if err = t.QueryRow("SELECT EXISTS(SELECT 1 FROM members WHERE chat=? AND uid=? UNION ALL SELECT 1 FROM warnings WHERE chat=? AND uid=? UNION ALL SELECT 1 FROM external_mutes WHERE chat=? AND uid=?)", e.Chat, e.UID, e.Chat, e.UID, e.Chat, e.UID).Scan(&known); err != nil || !known {
			return false, err
		}
	}
	res, err := t.Exec("INSERT INTO tickets(chat,uid,actor,kind,msg,detail,created) VALUES(?,?,?,?,?,?,?)", e.Chat, e.UID, e.Actor, e.Kind, e.Msg, e.Arg, now())
	if err != nil {
		return false, err
	}
	e.Generation, err = res.LastInsertId()
	e.Arg = ""
	e.Op = e.Kind
	e.Kind = "ticket"
	return true, err
}
func (x *task) communityTask() error {
	c := x.rules.Community
	switch x.Kind {
	case "bulletin":
		if c.Announcement == "" || x.Phase != digest(encode(c)) || x.Date < now()-120 {
			return nil
		}
		return x.deliverText(c.Announcement)
	case "farewell":
		if c.Farewell == "" || x.Date < now()-120 {
			return nil
		}
		return x.deliverText(strings.NewReplacer("{name}", x.Name, "{id}", fmt.Sprint(x.UID)).Replace(c.Farewell))
	case "ticket":
		if !c.Reports {
			return nil
		}
		if c.LogChat < 0 && c.LogChat != x.Chat {
			var exists bool
			if err := x.db.QueryRowContext(x.ctx, "SELECT EXISTS(SELECT 1 FROM managed_groups WHERE chat=? AND active_after>=0)", c.LogChat).Scan(&exists); err != nil {
				return err
			}
			if exists {
				x.follow = append(x.follow, Event{Kind: "ticket_notice", Chat: x.Chat, UID: x.UID, Op: x.Op, Msg: x.Msg, Generation: x.Generation, Date: now(), Other: c.LogChat})
			}
		}
		if x.Op == "appeal" {
			x.add("private", 0, fmt.Sprintf("已提交申诉 #%d", x.Generation), 0)
			return nil
		}
		return x.deliverText(fmt.Sprintf("举报 #%d 已提交管理员。", x.Generation))
	}
	if c.Admission == "" {
		return nil
	}
	var q, status string
	var contact, deadline, prompt, seq, processing int64
	err := x.db.QueryRowContext(x.ctx, "SELECT question,status,contact,deadline,prompt,seq,processing FROM applications WHERE chat=? AND uid=? AND sid=? AND current_round=1", x.Chat, x.UID, x.SID).Scan(&q, &status, &contact, &deadline, &prompt, &seq, &processing)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if processing != 0 && processing != x.ID {
		return nil
	}
	if x.Kind == "application" {
		if status != "open" || c.Admission != "quiz" || deadline <= now() || prompt != 0 {
			return nil
		}
		var sent Message
		if err = x.send("sendMessage", Params{"chat_id": contact, "text": fmt.Sprintf("入群申请 %d，请回复答案：%s = ?", x.Chat, q), "reply_markup": Params{"force_reply": true}}, &sent); err != nil {
			return err
		}
		if sent.ID <= 0 {
			return errConflict
		}
		x.delivery = sent.ID
		return nil
	}
	method := "approveChatJoinRequest"
	if x.Kind == "answer" {
		if c.Admission != "quiz" || status != "open" || prompt <= 0 || x.Msg != prompt || x.Seq <= seq || x.Date > deadline || now() > deadline {
			return nil
		}
		if !correct(q, x.Arg) {
			x.applicationResult = "manual"
			x.add("private", 0, "答案有误，申请已转人工审核。", 0)
			return nil
		}
	} else {
		if status != x.Op || x.Date < now()-120 {
			return nil
		}
		if x.Op == "decline" {
			method = "declineChatJoinRequest"
		} else if x.Op != "approve" {
			return errConflict
		}
	}
	policy, err := x.listPolicy()
	if err != nil {
		return err
	}
	if policy == "black" && method == "approveChatJoinRequest" {
		x.applicationResult = "manual"
		return nil
	}
	if x.backlog.Load() || x.last.Load() < now()-50 {
		return errAwaitDelivery
	}
	x.applicationResult = "approved"
	if method == "declineChatJoinRequest" {
		x.applicationResult = "declined"
	}
	return x.send(method, Params{"chat_id": x.Chat, "user_id": x.UID}, nil)
}
func (x *task) finishCommunity(t *sql.Tx) error {
	if x.Kind == "case_action" {
		result, reason := x.Op, ""
		if !x.moderated && x.warnReason == "" && !x.dirty {
			result, reason = "skipped", "任务过期、成员状态或策略已经变化"
		}
		_, err := t.Exec("UPDATE tickets SET status=?,failure_reason=?,completed_at=? WHERE job_id=? AND status='queued'", result, reason, now(), x.ID)
		return err
	}
	if (x.Kind == "decision" || x.Kind == "answer" && strings.HasPrefix(x.SID, "j_") && x.FirstWait > 0) && x.applicationResult == "" {
		x.applicationResult = "manual"
	}
	if x.Kind == "ticket_notice" && x.delivery > 0 {
		_, err := t.Exec("UPDATE tickets SET notice=?,notified_chat=? WHERE id=? AND chat=?", x.delivery, x.Other, x.Generation, x.Chat)
		return err
	}
	if x.Kind == "application" && x.delivery > 0 {
		_, err := t.Exec("UPDATE applications SET prompt=? WHERE sid=? AND status='open'", x.delivery, x.SID)
		return err
	}
	if x.applicationResult != "" {
		_, err := t.Exec("UPDATE applications SET status=?,processing=0,question='',prompt=0 WHERE sid=? AND (processing=? OR (processing=0 AND status=IF(?='','open',?)))", x.applicationResult, x.SID, x.ID, x.Op, x.Op)
		return err
	}
	return nil
}
func decide(t *sql.Tx, chat, uid, number int64, op string) error {
	var sid string
	if op == "reconcile" {
		res, err := t.Exec("UPDATE applications SET status='manual',processing=0,prompt=0,question='' WHERE chat=? AND uid=? AND seq=? AND current_round=1 AND status='check' AND processing=0", chat, uid, number)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return errConflict
		}
		return nil
	}
	if op != "approve" && op != "decline" {
		return errConflict
	}
	if err := t.QueryRow("SELECT sid FROM applications WHERE chat=? AND uid=? AND seq=? AND current_round=1 AND processing=0 AND status IN('open','manual') AND created>? FOR UPDATE", chat, uid, number, now()-86400).Scan(&sid); err != nil {
		return err
	}
	if _, err := t.Exec("UPDATE applications SET status=? WHERE sid=?", op, sid); err != nil {
		return err
	}
	return queue(t, Event{Kind: "decision", Chat: chat, UID: uid, Op: op, SID: sid, Date: now()}, now())
}
func ticketAction(t *sql.Tx, chat, id int64, op string) error {
	var uid, msg, created int64
	var kind string
	if err := t.QueryRow("SELECT uid,msg,kind,created FROM tickets WHERE chat=? AND id=? AND status='open' FOR UPDATE", chat, id).Scan(&uid, &msg, &kind, &created); err != nil {
		return err
	}
	switch op {
	case "close", "ignore":
	case "delete", "warn", "mute", "ban":
		if kind != "report" || created < now()-3600 {
			return errConflict
		}
		if err := queue(t, Event{Kind: "case_action", Chat: chat, UID: uid, Msg: msg, Op: op, Date: now(), Generation: created}, now()); err != nil {
			return err
		}
		_, err := t.Exec("UPDATE tickets SET requested_action=?,status='queued',job_id=LAST_INSERT_ID() WHERE id=?", op, id)
		return err
	default:
		return errConflict
	}
	_, err := t.Exec("UPDATE tickets SET status=?,completed_at=? WHERE id=?", op, now(), id)
	return err
}

var china = time.FixedZone("UTC+8", 8*3600)

func (c Community) due(at time.Time) bool {
	at = at.In(china)
	if c.Announcement == "" || at.Format("15:04") != c.Clock {
		return false
	}
	if c.Once != "" {
		return at.Format("2006-01-02") == c.Once
	}
	return c.Weekday == 0 || c.Weekday == (int(at.Weekday())+6)%7+1
}
func (s *Service) schedule(ctx context.Context, chat int64, c Community, at time.Time) error {
	if s.observe || !c.due(at) {
		return nil
	}
	slot := at.Truncate(time.Minute).Unix()
	return transact(ctx, s.db, func(t *sql.Tx) error {
		if err := s.fence(ctx, t); err != nil {
			return err
		}
		res, err := t.Exec("INSERT IGNORE INTO announcement_slots VALUES(?,?)", chat, slot)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil
		}
		return queue(t, Event{Kind: "bulletin", Chat: chat, Date: slot, Phase: digest(encode(c))}, now())
	})
}
func (x *task) welcomeParams(p Params) error {
	c := x.rules.Community
	if c.Welcome == "" {
		return nil
	}
	var title, user string
	var count int64
	if err := x.db.QueryRowContext(x.ctx, "SELECT title FROM bot_chats WHERE chat=?", x.Chat).Scan(&title); err != nil {
		return err
	}
	if strings.Contains(c.Welcome, "{username}") {
		m, err := x.api.member(x.ctx, x.Chat, x.UID)
		if err != nil {
			return err
		}
		user = m.User.Username
	}
	if strings.Contains(c.Welcome, "{count}") {
		if err := x.api.call(x.ctx, "getChatMemberCount", Params{"chat_id": x.Chat}, &count); err != nil {
			return err
		}
	}
	esc := html.EscapeString
	p["text"] = strings.NewReplacer("{name}", esc(x.m.Name), "{username}", esc(user), "{id}", strconv.FormatInt(x.UID, 10), "{mention}", mention(&x.m), "{group}", esc(title), "{count}", fmt.Sprint(count), "{time}", time.Unix(x.m.Stamp, 0).In(china).Format("2006-01-02 15:04"), "{rules}", esc(x.rules.Guard.RulesText)).Replace(esc(c.Welcome))
	if c.Link != "" && c.Button != "" {
		p["reply_markup"] = Params{"inline_keyboard": [][]Params{{{"text": c.Button, "url": c.Link}}}}
	}
	return nil
}
