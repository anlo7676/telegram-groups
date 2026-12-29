package groups

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"telegram-groups/internal/repository"
)

var errConflict = errors.New("权限或执行结果不确定，需人工复核")

type Rules struct {
	Community      Community     `json:"community"`
	Guard          Guard         `json:"guard"`
	KeywordEnabled bool          `json:"keyword_enabled,omitempty"`
	Keywords       []KeywordRule `json:"keywords,omitempty"`
	Delete         bool          `json:"delete"`
	Mute           bool          `json:"mute"`
	SelfUnmute     bool          `json:"self_unmute"`
	Verify         bool          `json:"verify"`
	Default        int           `json:"default_minutes"`
	Max            int           `json:"max_minutes"`
	Minutes        int           `json:"verify_minutes"`
	Attempts       int           `json:"attempts"`
	Failure        string        `json:"failure"`
	Cooldown       int           `json:"cooldown_minutes"`
}

func defaults() Rules {
	return Rules{Default: 10, Max: 10080, Minutes: 5, Attempts: 3, Failure: "hold", Cooldown: 1}
}
func (r Rules) valid() bool {
	return r.Community.valid() && r.Guard.valid() && r.Default > 0 && r.Default <= r.Max && r.Max <= 10080 && r.Minutes > 0 && r.Minutes <= 1440 && r.Attempts > 0 && r.Attempts <= 20 && (r.Failure == "hold" || r.Failure == "kick") && r.Cooldown >= 0 && r.Cooldown <= 1440
}

type State struct {
	Chat, UID, Manual, Owned, Receipt, Stamp, Seq int64
	Phase, SID, Name, ReviewFrom                  string
	Revision, CommandDate, CommandSeq             int64
	Policy                                        Rules
	Deadline, Cooldown, Prompt, Notice            int64
	Attempts                                      int
	Question                                      string
}

func (m State) verifying() bool {
	return m.Phase == "pending" || m.Phase == "held" || m.Phase == "unlocking" || m.Phase == "kicking"
}
func (s *Service) state(ctx context.Context, chat, uid int64) (State, error) {
	return readState(ctx, s.db, chat, uid)
}

type rowReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func readState(ctx context.Context, q rowReader, chat, uid int64) (State, error) {
	m := State{Chat: chat, UID: uid, Owned: -1, Phase: "none"}
	err := q.QueryRowContext(ctx, "SELECT phase,sid,manual_until,owned,receipt,stamp,seq,name,review_from,command_date,command_seq,revision FROM members WHERE chat=? AND uid=?", chat, uid).Scan(&m.Phase, &m.SID, &m.Manual, &m.Owned, &m.Receipt, &m.Stamp, &m.Seq, &m.Name, &m.ReviewFrom, &m.CommandDate, &m.CommandSeq, &m.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return m, nil
	}
	if err != nil || m.SID == "" {
		return m, err
	}
	var raw []byte
	err = q.QueryRowContext(ctx, "SELECT policy,deadline,cooldown,attempts,question,prompt,notice FROM verification_sessions WHERE sid=?", m.SID).Scan(&raw, &m.Deadline, &m.Cooldown, &m.Attempts, &m.Question, &m.Prompt, &m.Notice)
	if err == nil {
		err = json.Unmarshal(raw, &m.Policy)
	}
	return m, err
}
func (m State) save(t *sql.Tx) error {
	sid := ""
	if m.verifying() {
		sid = m.SID
	}
	_, err := t.Exec(`INSERT INTO members (chat,uid,phase,sid,manual_until,owned,receipt,stamp,seq,name,review_from,command_date,command_seq)
 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?) ON DUPLICATE KEY UPDATE revision=revision+1,phase=?,sid=?,manual_until=?,owned=?,receipt=?,stamp=?,seq=?,name=?,review_from=?,command_date=?,command_seq=?`, m.Chat, m.UID, m.Phase, sid, m.Manual, m.Owned, m.Receipt, m.Stamp, m.Seq, m.Name, m.ReviewFrom, m.CommandDate, m.CommandSeq, m.Phase, sid, m.Manual, m.Owned, m.Receipt, m.Stamp, m.Seq, m.Name, m.ReviewFrom, m.CommandDate, m.CommandSeq)
	if err != nil {
		return err
	}
	_, err = t.Exec("UPDATE verification_sessions SET ended=? WHERE chat=? AND uid=? AND ended=0 AND sid<>?", now(), m.Chat, m.UID, sid)
	if err != nil {
		return err
	}
	if _, err = t.Exec("DELETE FROM verification_prompts WHERE uid=? AND sid IN (SELECT sid FROM verification_sessions WHERE chat=? AND uid=? AND ended>0)", m.UID, m.Chat, m.UID); err != nil {
		return err
	}
	if sid == "" {
		return err
	}
	// A verification snapshot does not need the group's auto-replies.
	m.Policy.Community = Community{}
	m.Policy.Guard = Guard{}
	m.Policy.Keywords = nil
	m.Policy.KeywordEnabled = false
	_, err = t.Exec(`INSERT INTO verification_sessions (sid,chat,uid,policy,deadline,cooldown,attempts,question,prompt,notice)
 VALUES(?,?,?,?,?,?,?,?,?,?) ON DUPLICATE KEY UPDATE deadline=?,cooldown=?,attempts=?,question=?,prompt=?,notice=?`, sid, m.Chat, m.UID, encode(m.Policy), m.Deadline, m.Cooldown, m.Attempts, m.Question, m.Prompt, m.Notice, m.Deadline, m.Cooldown, m.Attempts, m.Question, m.Prompt, m.Notice)
	if err != nil || m.Prompt == 0 {
		return err
	}
	_, err = t.Exec("INSERT INTO verification_prompts(uid,msg,sid) VALUES(?,?,?) ON DUPLICATE KEY UPDATE sid=?", m.UID, m.Prompt, sid, sid)
	return err
}

type task struct {
	*Service
	Job
	ctx               context.Context
	rules             Rules
	basic             bool
	m                 State
	dirty             bool
	follow            []Event
	delivery          int64
	appeal            *appeal
	applicationResult string
	warnReason, undo  string
	moderated         bool
}

func (x *task) add(kind string, due int64, arg string, msg int64) {
	sid := x.m.SID
	if kind == "release" || kind == "expire" || kind == "receipt" || kind == "welcome" || kind == "private" && !x.m.verifying() {
		sid = ""
	}
	x.follow = append(x.follow, Event{Kind: kind, Chat: x.Chat, UID: x.UID, SID: sid, Phase: x.m.Phase, Generation: x.m.Seq, Other: due, Arg: arg, Msg: msg, Topic: x.Topic})
}
func (x *task) finish() error {
	return transact(x.ctx, x.db, func(t *sql.Tx) error {
		if err := x.fence(x.ctx, t); err != nil {
			return err
		}
		if x.Kind == "migrate" {
			if err := x.move(t); err != nil {
				return err
			}
		}
		if x.Kind == "seen_join" {
			_, err := t.Exec("UPDATE scheduled_jobs SET kind='seen_join',status='review',note='停用期间入群，仅供核对',updated=?,payload=JSON_OBJECT() WHERE id=? AND status='running'", now(), x.ID)
			return err
		}
		res, err := t.Exec("UPDATE scheduled_jobs SET status='done',note='', updated=?,payload=JSON_OBJECT() WHERE id=? AND status IN('running','sending')", now(), x.ID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return errConflict
		}
		if err := x.activity(t); err != nil {
			return err
		}
		if err := x.finishCommunity(t); err != nil {
			return err
		}
		if err := x.finishModeration(t); err != nil {
			return err
		}
		if err := x.saveAppeal(t); err != nil {
			return err
		}
		if x.dirty {
			if err := x.m.save(t); err != nil {
				return err
			}
			metric := ""
			switch {
			case x.Kind == "join":
				metric = "today_join"
			case x.Kind == "unlock" && x.m.Phase == "passed":
				metric = "today_pass"
			case (x.Kind == "answer" || x.Kind == "timeout") && (x.m.Phase == "held" || x.m.Phase == "kicking"):
				metric = "today_fail"
			}
			if metric != "" {
				if _, err := t.Exec(metricSQL, metric); err != nil {
					return err
				}
			}
		}
		for _, e := range x.follow {
			if err := queue(t, e, max(e.Other, now())); err != nil {
				return err
			}
		}
		if x.delivery != 0 {
			if _, err := t.Exec("UPDATE message_deliveries SET msg=?,status='sent' WHERE job=?", x.delivery, x.ID); err != nil {
				return err
			}
		}
		if x.moderated {
			_, err = t.Exec("UPDATE moderation_actions SET result='done' WHERE job=?", x.ID)
		}
		return err
	})
}
func (x *task) send(method string, p Params, out any) error {
	if err := x.pace(method, p); err != nil {
		return err
	}
	// Keep the local application generation stable through the outbound request.
	if method == "approveChatJoinRequest" || method == "declineChatJoinRequest" {
		x.admissionGate.Lock()
		defer x.admissionGate.Unlock()
	}
	isMenu := method == "setMyCommands" || method == "deleteMyCommands"
	err := transact(x.ctx, x.db, func(t *sql.Tx) error {
		if err := x.fence(x.ctx, t); err != nil {
			return err
		}
		res, err := t.Exec("UPDATE scheduled_jobs SET status='sending',updated=?,uid=?,payload=? WHERE id=? AND status='running'", now(), x.UID, encode(x.Event), x.ID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return errConflict
		}
		if method == "approveChatJoinRequest" || method == "declineChatJoinRequest" {
			var active bool
			if err = t.QueryRow("SELECT (processing=0 OR processing=?) AND current_round=1 AND status=IF(?='','open',?) FROM applications WHERE sid=? FOR UPDATE", x.ID, x.Op, x.Op, x.SID).Scan(&active); err != nil || !active {
				return errConflict
			}
			if _, err = t.Exec("UPDATE applications SET processing=? WHERE sid=?", x.ID, x.SID); err != nil {
				return err
			}
		}
		if method == "sendMessage" || method == "sendPhoto" {
			_, err = t.Exec("INSERT INTO message_deliveries(job,chat,status,created) VALUES(?,?,'sending',?) ON DUPLICATE KEY UPDATE status='sending'", x.ID, p["chat_id"], now())
		} else if !isMenu {
			_, err = t.Exec("INSERT INTO moderation_actions VALUES(?,?,?,?,?,'sending',?) ON DUPLICATE KEY UPDATE result='sending'", x.ID, x.Chat, x.UID, x.Actor, method, now())
		}
		return err
	})
	if err != nil {
		return err
	}
	x.moderated = method != "sendMessage" && method != "sendPhoto" && !isMenu
	if method == "restrictChatMember" || method == "unbanChatMember" || method == "banChatMember" {
		if err := x.requireCurrentMember(); err != nil {
			return errConflict
		}
	}
	if err := x.fence(x.ctx, x.db); err != nil {
		return err
	}
	if until, ok := p["until_date"].(int64); ok && unsafeDeadline(until, now()) {
		return errConflict
	}
	return x.api.call(x.ctx, method, p, out)
}
func (s *Service) run(ctx context.Context, j Job) error {
	x := &task{Service: s, Job: j, ctx: ctx}
	if s.observe {
		return errConflict
	}
	// The job may have been claimed before the admin acquired the group lock.
	if j.ID > 0 {
		var running bool
		if err := s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM scheduled_jobs WHERE id=? AND status='running')", j.ID).Scan(&running); err != nil || !running {
			return err
		}
	}
	if err := x.process(); err != nil {
		return err
	}
	if j.Kind == "penalty" && j.Op == "black" && !x.moderated {
		return errConflict
	}
	if err := x.finish(); err != nil {
		return err
	}
	if j.ReplyKey != "" {
		s.keywordReplies.Delete(j.ReplyKey)
	}
	return nil
}
func (x *task) process() error {
	switch x.Kind {
	case "clear_menu":
		return x.clearMenu()
	case "resolve":
		e := x.Event
		err := resolvePrompt(x.db.QueryRowContext(x.ctx, promptSQL, e.UID, e.Msg, e.UID, e.Msg, e.UID, e.Msg), &e)
		if errors.Is(err, sql.ErrNoRows) {
			if e.Arg != "" {
				x.add("plain", 0, "题目已过期，请重新发送 /verify 或 /unmute。", 0)
			}
			return nil
		}
		if err != nil {
			return err
		}
		e.Kind = "answer"
		x.follow = append(x.follow, e)
		return nil
	case "choose_unmute":
		return x.chooseUnmute()
	case "select":
		return x.choose()
	case "migrate":
		return nil // Move in the same transaction as task completion.
	case "cleanup":
		return x.send("deleteMessage", Params{"chat_id": x.Chat, "message_id": x.Msg}, nil)
	case "plain":
		return x.deliver()
	case "help":
		if x.Chat > 0 {
			x.add("plain", 0, "群管理助手 · 发送 /verify 进行入群验证或补验。发送 /unmute 申请自助解禁。", 0)
			return nil
		}
	}
	group, err := repository.New(x.db).GroupRules(x.ctx, x.Chat)
	if errors.Is(err, sql.ErrNoRows) {
		if x.Kind == "review" {
			return errConflict
		}
		return nil
	}
	if err != nil {
		return err
	}
	if err = json.Unmarshal(group.Rules, &x.rules); err != nil || !x.rules.valid() {
		return errConflict
	}
	x.basic = group.Kind != "supergroup"
	// The poller can commit earlier updates after offline cancellation, even
	// after the group is active again. Apply the cutoff to source events only.
	if group.ActiveAfter < 0 || group.ActiveAfter > 0 && x.Date <= group.ActiveAfter {
		switch x.Kind {
		case "join":
			x.Kind = "seen_join"
			return nil
		case "mute", "unmute", "del", "help", "usage", "ask_unmute", "self_unmute", "keyword", "guard", "mod", "penalty", "ticket_notice", "ticket_click", "custom", "clean_event", "case_action", "application", "ticket", "decision", "bulletin", "farewell":
			return nil
		case "menu":
			if group.ActiveAfter < 0 {
				return nil
			}
		}
	}
	switch x.Kind {
	case "ticket_notice":
		return x.ticketNotice()
	case "ticket_click":
		return x.ticketClick()
	case "custom":
		cmds, err := customCommands(x.rules.Community.Commands)
		if err != nil || cmds[x.Arg] == "" || x.Date < now()-120 || digest(cmds[x.Arg]) != x.Phase {
			return nil
		}
		return x.deliverText(cmds[x.Arg])
	case "clean_event":
		if x.rules.Guard.CleanService && x.Date >= now()-120 {
			return x.send("deleteMessage", Params{"chat_id": x.Chat, "message_id": x.Msg}, nil)
		}
		return nil
	case "application", "decision", "ticket", "bulletin", "farewell":
		return x.communityTask()
	case "answer":
		if strings.HasPrefix(x.SID, "j_") {
			if group.ActiveAfter < 0 {
				return nil
			}
			return x.communityTask()
		}
	case "guard":
		return x.guardAction()
	case "keyword":
		if !x.rules.KeywordEnabled || x.Date < now()-keywordMaxAge {
			return nil
		}
		for _, k := range x.rules.Keywords {
			if digest(encode(k)) == x.Arg {
				if x.ReplyKey != "" {
					reply, ok := x.keywordReplies.Load(x.ReplyKey)
					if !ok {
						return nil
					}
					return x.deliverText(reply.(string))
				}
				return x.deliverText(k.Reply)
			}
		}
		return nil
	case "menu":
		return x.menu()
	case "help":
		text := "请私聊 @" + x.bot.Username + " 发送 /verify 完成验证。"
		if x.rules.Mute && x.rules.SelfUnmute {
			text += "\n被其他管理员禁言后，可私聊发送 /unmute 答题解禁。"
		}
		a, err := x.api.member(x.ctx, x.Chat, x.Actor)
		if err != nil {
			return err
		}
		if x.rules.Delete && a.can(true, x.basic) {
			text += "\n/del 删除所回复的消息"
		}
		if x.rules.Mute && a.can(false, x.basic) {
			text += "\n/mute 2h 限时禁言 · /unmute 解禁"
		}
		x.add("plain", 0, text, 0)
		return nil
	case "usage":
		if (x.Arg == "/del" && x.rules.Delete) || (x.Arg != "/del" && x.rules.Mute) {
			x.add("plain", 0, "请回复普通成员的消息使用 "+x.Arg+"。解除手动禁言也可以回复本机器人的禁言回执。", 0)
		}
		return nil
	case "unmute":
		if x.UID == x.bot.ID {
			err = x.db.QueryRowContext(x.ctx, "SELECT uid FROM members WHERE chat=? AND receipt=? AND receipt>0", x.Chat, x.Msg).Scan(&x.UID)
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
		}
	}
	x.m, err = x.state(x.ctx, x.Chat, x.UID)
	if err != nil {
		return err
	}
	if x.Kind == "batch" {
		if group.ActiveAfter < 0 || group.ActiveAfter > 0 && x.Date <= group.ActiveAfter {
			return nil
		}
		return x.batchAction()
	}
	if x.Kind == "case_action" {
		// apply may repurpose Generation for a member sequence on a 429 retry.
		if x.ReplyDate == 0 {
			x.ReplyDate = x.Generation
		}
		if !x.rules.Community.Reports || x.Date < now()-120 || x.m.Stamp >= x.ReplyDate {
			return nil
		}
		target, err := x.api.member(x.ctx, x.Chat, x.UID)
		if err != nil {
			return err
		}
		if target.admin() || target.User.Bot || !target.inside() {
			return nil
		}
		switch x.Op {
		case "delete":
			return x.send("deleteMessage", Params{"chat_id": x.Chat, "message_id": x.Msg}, nil)
		case "warn":
			return x.warning(false)
		case "mute", "ban":
			return x.moderate()
		}
		return nil
	}
	if x.Kind == "mod" || x.Kind == "penalty" {
		return x.moderate()
	}
	if x.Kind == "ask_unmute" || x.Kind == "self_unmute" || x.Kind == "answer" && strings.HasPrefix(x.SID, "u_") {
		return x.handleAppeal()
	}
	if x.SID != "" && x.SID != x.m.SID {
		if x.Kind == "review" {
			return errConflict
		}
		return nil
	}
	switch x.Kind {
	case "notice", "prompt", "welcome", "receipt", "private":
		if x.Kind == "welcome" || x.Kind == "notice" {
			if level, err := x.raidLevel(); err != nil {
				return err
			} else if level >= 2 {
				return nil
			}
		}
		if x.Phase != "" && x.Kind != "receipt" && (x.Phase != x.m.Phase || x.Generation != x.m.Seq) {
			return nil
		}
		if (x.Kind == "notice" || x.Kind == "prompt") && !x.rules.Verify {
			return nil
		}
		return x.deliver()
	case "mute", "unmute", "del":
		return x.command()
	case "expire":
		if x.Generation != x.m.Seq || x.m.Manual > now() || x.m.Owned <= 0 || x.m.verifying() || x.m.Phase == "review" {
			return nil
		}
		live, e := x.api.member(x.ctx, x.Chat, x.UID)
		if e != nil {
			return e
		}
		if live.Status != "member" {
			return errConflict
		}
		x.m.Manual = 0
		x.m.Owned = -1
		x.m.Receipt = 0
		x.dirty = true
		return nil
	case "join", "leave", "external":
		if x.Date < x.m.Stamp || x.Date == x.m.Stamp && x.Seq <= x.m.Seq {
			return nil
		}
		x.m.Stamp = x.Date
		x.m.Seq = x.Seq
		x.dirty = true
		if x.Kind == "external" {
			if x.Arg == "member" && x.m.Owned > 0 && x.m.Owned <= x.Date && !x.m.verifying() {
				x.m.Manual = 0
				x.m.Owned = -1
				x.m.Receipt = 0
			} else if x.m.Owned >= 0 || x.m.verifying() {
				if x.m.Phase != "review" {
					x.m.ReviewFrom = x.m.Phase
				}
				x.m.Phase = "review"
				x.cleanup()
			}
			return nil
		}
		if x.Kind == "leave" && x.m.Phase == "kicked" {
			return nil
		}
		x.cleanup()
		x.m = State{Chat: x.Chat, UID: x.UID, Phase: "left", Name: x.Name, Owned: -1, Stamp: x.Date, Seq: x.Seq}
		if x.Kind == "leave" {
			if x.rules.Community.Farewell != "" {
				x.follow = append(x.follow, Event{Chat: x.Chat, UID: x.UID, Kind: "farewell", Name: x.Name, Date: x.Date})
			}
			return nil
		}
		x.m.Phase = "none"
		skip, err := x.joinPolicy()
		if err != nil || skip {
			return err
		}
		if !x.rules.Verify || x.basic {
			if x.rules.Community.Welcome != "" && x.Arg == "member" {
				x.add("welcome", 0, "", x.Date)
			}
			return nil
		}
		if x.Arg == "restricted" {
			x.m.Phase = "review"
			x.m.ReviewFrom = "pending"
			return nil
		}
		x.m.Policy = x.rules
		x.m.SID = randomID()
		x.m.Phase = "pending"
		x.m.Deadline = now() + int64(x.rules.Minutes)*60
		x.add("timeout", x.m.Deadline+60, "", 0)
		x.add("notice", 0, "", 0)
		return x.apply()
	case "cancel":
		if !x.m.verifying() || x.rules.Verify {
			return nil
		}
		x.cleanup()
		x.m.Phase = "none"
		return x.apply()
	case "scan", "review":
		if x.Kind == "scan" && group.ActiveAfter < 0 {
			return nil
		}
		if x.Kind == "scan" && (x.m.Revision != x.Generation || x.m.Phase != "review") {
			return nil
		}
		if err := x.requireCurrentMember(); err != nil {
			return err
		}
		if x.Generation != x.m.Revision || x.Phase != x.m.Phase {
			return errConflict
		}
		if x.m.Phase != "review" && x.m.Phase != "unlocking" && x.m.Phase != "kicking" {
			return errConflict
		}
		live, err := x.api.member(x.ctx, x.Chat, x.UID)
		if err != nil {
			return err
		}
		if err := x.recordCheck(live); err != nil {
			return err
		}
		if live.Status != "member" {
			if live.admin() || live.Status == "left" || live.Status == "kicked" {
				if err := x.requireCurrentMember(); err != nil {
					return err
				}
				x.m.Phase = live.Status
				if live.admin() {
					x.m.Phase = "passed"
				}
				x.m.ReviewFrom = ""
				x.m.Manual = 0
				x.m.Owned = -1
				x.m.SID = ""
				x.dirty = true
				return nil
			}
			if x.Kind == "scan" {
				return nil
			}
			return errConflict
		}
		if err := x.requireCurrentMember(); err != nil {
			return err
		}
		if x.m.ReviewFrom == "black_pending" {
			policy, e := x.listPolicy()
			if e != nil {
				return e
			}
			if policy == "black" {
				if x.Kind == "scan" {
					return nil
				}
				return errConflict
			}
		}
		from := x.m.ReviewFrom
		if x.m.Phase != "review" {
			from = x.m.Phase
		}
		x.cleanup()
		x.m = State{Chat: x.Chat, UID: x.UID, Name: x.m.Name, Stamp: x.m.Stamp, Seq: x.m.Seq, Owned: -1, Phase: "none", CommandDate: x.m.CommandDate, CommandSeq: x.m.CommandSeq}
		x.dirty = true
		switch from {
		case "passed", "unlocking", "releasing":
			x.m.Phase = "passed"
		case "none", "cancelling", "cancelled":
			// The previous administrator already cancelled this verification.
		default:
			if x.rules.Verify {
				x.m.Phase = "held"
				x.m.Policy = x.rules
				x.m.SID = randomID()
			}
		}
		return nil
	default:
		return x.verify()
	}
}
func randomID() string { b := make([]byte, 16); rand.Read(b); return hex.EncodeToString(b) }
func (x *task) cleanup() {
	if x.m.Notice > 0 {
		x.add("cleanup", 0, "", x.m.Notice)
		x.m.Notice = 0
	}
}
func (x *task) move(t *sql.Tx) error {
	if x.Chat >= 0 || x.Other >= 0 || x.Other == x.Chat {
		return errConflict
	}
	var n int
	if err := t.QueryRow("SELECT COUNT(*) FROM managed_groups WHERE chat=?", x.Chat).Scan(&n); err != nil || n == 0 {
		return err
	}
	if err := t.QueryRow("SELECT COUNT(*) FROM managed_groups WHERE chat=?", x.Other).Scan(&n); err != nil {
		return err
	}
	if n != 0 {
		return errConflict
	}
	if _, err := t.Exec("INSERT IGNORE INTO bot_chats(chat,title,kind) SELECT ?,title,'supergroup' FROM bot_chats WHERE chat=?", x.Other, x.Chat); err != nil {
		return err
	}
	if _, err := t.Exec("INSERT INTO chat_moves VALUES(?,?,?)", x.Chat, x.Other, now()); err != nil {
		return err
	}
	if err := moveScopes(t, x.Chat, x.Other); err != nil {
		return err
	}
	for _, table := range []string{"applications", "activity", "activity_days", "violation_days", "invitations", "reply_limits", "rule_history", "guard_hits", "announcement_progress", "announcement_slots", "external_mutes", "member_profiles", "tickets", "access_list", "warnings", "arrivals", "raids", "member_checks", "managed_groups", "members", "verification_sessions"} {
		if _, err := t.Exec("UPDATE "+table+" SET chat=? WHERE chat=?", x.Other, x.Chat); err != nil {
			return err
		}
	}
	if _, err := t.Exec("UPDATE external_mutes SET prompt=0,approved=FALSE,deadline=0,question='' WHERE chat=?", x.Other); err != nil {
		return err
	}
	if _, err := t.Exec("UPDATE managed_groups SET revision=revision+1 WHERE chat=?", x.Other); err != nil {
		return err
	}
	// Message IDs belong to the old chat. Never delete, pin, or punish
	// a member on the strength of an old message in a different chat.
	if _, err := t.Exec("UPDATE managed_groups SET rules=JSON_SET(rules,'$.community.LogChat',?),revision=revision+1 WHERE rules->>'$.community.LogChat'=?", x.Other, fmt.Sprint(x.Chat)); err != nil {
		return err
	}
	if _, err := t.Exec("UPDATE tickets SET status='check',failure_reason='群升级，请重新核对原消息' WHERE chat=? AND status IN ('open','queued') AND kind='report'", x.Other); err != nil {
		return err
	}
	if _, err := t.Exec("UPDATE scheduled_jobs SET status='review',note='群升级，请核对旧消息',updated=? WHERE chat=? AND status='wait' AND kind IN ('guard','case_action','mod','del','ticket_notice','ticket_click','clean_event','keyword','self_unmute','decision','penalty','mute','unmute','batch')", now(), x.Chat); err != nil {
		return err
	}
	if _, err := t.Exec("UPDATE scheduled_jobs SET chat=?,payload=JSON_SET(payload,'$.Chat',?) WHERE chat=? AND status='review' AND kind<>'migrate'", x.Other, x.Other, x.Chat); err != nil {
		return err
	}
	if _, err := t.Exec("UPDATE bot_chats SET kind='supergroup' WHERE chat=?", x.Other); err != nil {
		return err
	}
	if _, err := t.Exec("UPDATE bot_chats SET state='migrated' WHERE chat=?", x.Chat); err != nil {
		return err
	}
	if _, err := t.Exec(`UPDATE scheduled_jobs SET chat=?,payload=JSON_SET(payload,'$.Chat',?) WHERE chat=? AND status='wait' AND kind NOT IN('migrate','cleanup')`, x.Other, x.Other, x.Chat); err != nil {
		return err
	}
	return x.queueMenu(t, x.Other)
}
func (x *task) menu() error {
	scope := Params{"type": "chat_administrators", "chat_id": x.Chat}
	cmds := []Params{{"command": "help", "description": "群管理帮助"}, {"command": "verify", "description": "私聊验证"}}
	if x.rules.Delete {
		cmds = append(cmds, Params{"command": "del", "description": "删除消息"})
	}
	if x.rules.Mute {
		cmds = append(cmds, Params{"command": "mute", "description": "限时禁言"}, Params{"command": "unmute", "description": "解除禁言"})
	}
	return x.send("setMyCommands", Params{"scope": scope, "commands": cmds}, nil)
}
func (x *task) command() error {
	del := x.Kind == "del"
	if del && !x.rules.Delete || !del && (!x.rules.Mute || x.basic) || x.UID == x.Actor {
		return nil
	}
	for _, uid := range []int64{x.Actor, x.bot.ID} {
		a, err := x.api.member(x.ctx, x.Chat, uid)
		if err != nil {
			return err
		}
		if !a.can(del, x.basic) {
			if uid == x.bot.ID {
				return errConflict
			}
			x.add("plain", 0, "你在本群没有此操作权限。", 0)
			return nil
		}
	}
	if x.Arg != "" && x.Kind != "mute" {
		x.add("plain", 0, "该命令不接受附加参数。", 0)
		return nil
	}
	if del {
		if x.ReplyDate > 0 && now()-x.ReplyDate >= 48*3600 {
			x.add("plain", 0, "消息已超过 48 小时，无法删除。", 0)
			return nil
		}
		m, err := x.api.member(x.ctx, x.Chat, x.UID)
		if err != nil {
			return err
		}
		if m.admin() || m.User.Bot || (!m.inside() && m.Status != "left" && m.Status != "kicked") {
			x.add("plain", 0, "请选择普通成员的消息。", 0)
			return nil
		}
		x.add("plain", 0, "已删除消息。", 0)
		return x.send("deleteMessage", Params{"chat_id": x.Chat, "message_id": x.Msg}, nil)
	}
	if x.m.Phase == "review" || x.m.Phase == "unlocking" || x.m.Phase == "kicking" {
		return errConflict
	}
	if x.Date < x.m.Stamp || x.Date == x.m.Stamp && x.Seq < x.m.Seq ||
		x.Date < x.m.CommandDate || x.Date == x.m.CommandDate && x.Seq <= x.m.CommandSeq {
		return nil
	}
	// A delayed 429 retry must never undo a newer moderator decision.
	x.m.CommandDate, x.m.CommandSeq = x.Date, x.Seq
	if x.Kind == "mute" {
		d := duration(x.Arg, x.rules.Default, x.rules.Max)
		if d == 0 {
			x.add("plain", 0, "时长无效，请使用 30m、2h 或 1d，并遵守本群时长上限。", 0)
			return nil
		}
		x.m.Manual = x.Date + d
		if x.m.Manual <= now() {
			return nil
		}
		x.m.Receipt = 0
		x.add("receipt", 0, fmt.Sprintf("成员 %d 已禁言 %d 分钟。", x.UID, d/60), x.m.Manual)
		x.add("expire", x.m.Manual, "", 0)
	} else {
		if x.m.Manual <= now() {
			if x.DirectUnmute && x.m.canLiftExternal() {
				return x.liftExternal(nil)
			}
			x.dirty = true
			x.add("plain", 0, "该成员没有本机器人可解除的手动禁言。", 0)
			return nil
		}
		x.m.Manual = 0
		x.m.Receipt = 0
		msg := "已解除手动禁言。"
		if x.m.verifying() {
			msg += "入群验证尚未完成。"
		}
		x.add("plain", 0, msg, 0)
	}
	return x.apply()
}

// Reserve time for the bounded HTTP request and clock skew. A one-minute
// command must still be usable after normal polling latency.
func unsafeDeadline(until, at int64) bool { return until > 0 && until-at < 50 }
func owns(m State, r Member) bool {
	if r.Status == "member" {
		return m.Owned < 0 || m.Owned > 0 && m.Owned <= now()
	}
	return r.Status == "restricted" && r.Present && !r.Other && m.Owned >= 0 && r.Until == m.Owned
}

// A membership change can arrive while a job waits for the Telegram API.
func (x *task) requireCurrentMember() error {
	// A restart or a full poll page may still be hiding a leave/rejoin.
	if x.backlog.Load() || x.last.Load() < now()-50 {
		return errAwaitDelivery
	}
	var changed bool
	err := x.db.QueryRowContext(x.ctx, `SELECT EXISTS(SELECT 1 FROM scheduled_jobs WHERE chat=? AND uid=? AND kind IN('leave','join','external') AND status IN('wait','review') AND (CAST(payload->>'$.Date' AS UNSIGNED)>? OR (CAST(payload->>'$.Date' AS UNSIGNED)=? AND CAST(payload->>'$.Seq' AS UNSIGNED)>?)))`, x.Chat, x.UID, x.m.Stamp, x.m.Stamp, x.m.Seq).Scan(&changed)
	if err != nil {
		return err
	}
	if changed {
		return errAwaitDelivery
	}
	return nil
}
func (x *task) apply() error {
	r, err := x.api.member(x.ctx, x.Chat, x.UID)
	if err != nil {
		return err
	}
	if (x.Kind == "mute" || x.Kind == "unmute") && (r.admin() || r.User.Bot || !r.inside()) {
		x.follow = nil
		x.add("plain", 0, "请选择仍在群内的普通成员。", 0)
		return nil
	}
	if !owns(x.m, r) || r.User.Bot || x.basic {
		if x.Kind == "join" && r.Status == "restricted" {
			x.m.Phase = "review"
			x.m.ReviewFrom = "pending"
			x.follow = nil
			return nil
		}
		return errConflict
	}
	if x.Kind == "join" {
		var newer int
		err = x.db.QueryRowContext(x.ctx, "SELECT COUNT(*) FROM scheduled_jobs WHERE chat=? AND uid=? AND status='wait' AND kind IN ('leave','join') AND (CAST(payload->>'$.Date' AS UNSIGNED)>? OR (CAST(payload->>'$.Date' AS UNSIGNED)=? AND CAST(payload->>'$.Seq' AS UNSIGNED)>?))", x.Chat, x.UID, x.Date, x.Date, x.Seq).Scan(&newer)
		if err != nil {
			return err
		}
		if newer > 0 {
			x.dirty = false
			x.follow = nil
			return nil
		}
	}
	want := int64(-1)
	if x.m.verifying() {
		want = 0
	} else if x.m.Manual > now() {
		want = x.m.Manual
	}
	if unsafeDeadline(want, now()) || want > 0 && x.m.Owned == 0 && want <= now()+60 {
		if r.Status == "restricted" && r.Until == 0 {
			x.add("release", want, "", 0)
			x.dirty = true
			return nil
		}
		return errConflict
	}
	x.dirty = true
	x.PreviousOwned, x.IntendedUntil, x.Generation = x.m.Owned, want, x.m.Seq
	x.m.Owned = want
	if owns(x.m, r) {
		return nil
	}
	if x.Kind != "mute" && x.Kind != "unmute" {
		me, e := x.api.member(x.ctx, x.Chat, x.bot.ID)
		if e != nil {
			return e
		}
		if !me.can(false, false) {
			return errConflict
		}
	}
	perms := permissions(want < 0)
	if x.PreviousOwned >= 0 {
		latest, e := x.api.member(x.ctx, x.Chat, x.UID)
		if e != nil {
			return e
		}
		if !owns(State{Owned: x.PreviousOwned}, latest) {
			return errConflict
		}
	}
	if err = x.requireCurrentMember(); err != nil {
		return err
	}
	err = x.send("restrictChatMember", Params{"chat_id": x.Chat, "user_id": x.UID, "until_date": max(0, want), "permissions": perms, "use_independent_chat_permissions": true}, nil)
	var f Failure
	if err == nil && want > 0 {
		after, e := x.api.member(x.ctx, x.Chat, x.UID)
		if e != nil || !owns(x.m, after) {
			return errConflict
		}
		return nil
	}
	if errors.As(err, &f) && f.Code >= 500 {
		after, e := x.api.member(x.ctx, x.Chat, x.UID)
		// A matching restriction cannot identify who applied it after a lost acknowledgement.
		if want < 0 && e == nil && owns(x.m, after) && x.requireCurrentMember() == nil {
			return nil
		}
	}
	return err
}
