package groups

import (
	"database/sql"
	"fmt"
	"strconv"
	"strings"
)

func callbackEvent(b *Callback, seq int64) Event {
	if b.Message == nil || b.Message.Chat.ID >= 0 || b.Message.ID <= 0 || b.From.ID <= 0 || b.From.Bot || b.ID == "" {
		return Event{}
	}
	parts := strings.Split(b.Data, ":")
	if len(parts) != 4 || parts[0] != "ticket" {
		return Event{}
	}
	chat, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || chat >= 0 {
		return Event{}
	}
	id, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil || id <= 0 {
		return Event{}
	}
	switch parts[3] {
	case "warn", "mute", "ban", "delete", "ignore":
	default:
		return Event{}
	}
	return Event{Kind: "ticket_click", Chat: chat, Actor: b.From.ID, Op: parts[3], Generation: id, Seq: seq, Msg: b.Message.ID, Other: b.Message.Chat.ID, Arg: b.ID, Date: now()}
}
func (x *task) ticketNotice() error {
	if !x.rules.Community.Reports || x.rules.Community.LogChat != x.Other || x.Other >= 0 || x.Date < now()-120 {
		return nil
	}
	var active bool
	if err := x.db.QueryRowContext(x.ctx, "SELECT EXISTS(SELECT 1 FROM managed_groups WHERE chat=? AND active_after>=0)", x.Other).Scan(&active); err != nil || !active {
		return err
	}
	text := fmt.Sprintf("群 %d · 工单 #%d · 成员 %d", x.Chat, x.Generation, x.UID)
	p := Params{"chat_id": x.Other, "text": text + " · 申诉，请在后台查看"}
	if x.Op == "report" {
		p["text"] = text + fmt.Sprintf(" · 被举报消息 %d", x.Msg)
		var buttons []Params
		for _, action := range [][2]string{{"delete", "删帖"}, {"warn", "警告"}, {"mute", "禁言"}, {"ban", "封禁"}, {"ignore", "忽略"}} {
			buttons = append(buttons, Params{"text": action[1], "callback_data": fmt.Sprintf("ticket:%d:%d:%s", x.Chat, x.Generation, action[0])})
		}
		p["reply_markup"] = Params{"inline_keyboard": [][]Params{buttons[:3], buttons[3:]}}
	}
	var result Message
	if err := x.send("sendMessage", p, &result); err != nil {
		return err
	}
	if result.ID <= 0 {
		return errConflict
	}
	x.delivery = result.ID
	return nil
}
func (x *task) ticketClick() error {
	note := "工单已处理、失效或没有权限"
	defer func() {
		_ = x.api.call(x.ctx, "answerCallbackQuery", Params{"callback_query_id": x.Arg, "text": note}, nil)
	}()
	if !x.rules.Community.Reports || x.rules.Community.LogChat != x.Other || x.Date < now()-30 {
		return nil
	}
	admin, err := x.api.member(x.ctx, x.Chat, x.Actor)
	if err != nil || !admin.can(x.Op == "delete", x.basic) {
		return nil
	}
	err = transact(x.ctx, x.db, func(t *sql.Tx) error {
		if e := x.fence(x.ctx, t); e != nil {
			return e
		}
		var uid int64
		if e := t.QueryRow("SELECT uid FROM tickets WHERE chat=? AND id=? AND notice=? AND notified_chat=? AND kind='report' AND status='open' FOR UPDATE", x.Chat, x.Generation, x.Msg, x.Other).Scan(&uid); e != nil {
			return e
		}
		if uid == x.Actor {
			return errConflict
		}
		if e := ticketAction(t, x.Chat, x.Generation, x.Op); e != nil {
			return e
		}
		_, e := t.Exec("INSERT INTO audit_logs(username,action,chat,uid,created) VALUES(?,?,?,?,?)", fmt.Sprintf("tg:%d", x.Actor), "ticket "+x.Op, x.Chat, uid, now())
		return e
	})
	if err == nil {
		note = "已提交处理，请核对执行结果"
	}
	if err == sql.ErrNoRows || err == errConflict {
		return nil
	}
	return err
}
