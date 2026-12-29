package groups

import (
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"regexp"
	"strings"
	"time"
)

type Guard struct {
	compiled                                                         *regexp.Regexp
	FloodAction                                                      string
	NightStart, NightEnd, NewHours                                   int
	BlockMedia                                                       string
	AI, StrictLift, CleanService                                     bool
	Stats                                                            bool
	Tools, GlobalBan, Emergency                                      bool
	WarnDays, AlertAt, RaidAt, RaidMinutes                           int
	Steps, RulesText                                                 string
	AutoCheck, Links, Telegram, Forward, Mentions, Emoji, ByTopic    bool
	Pattern, Words, Action                                           string
	Flood, Repeat, Cross, Media, Stickers, LinkLimit, Tags, Cooldown int
}
type groupFilter struct {
	keywordMatcher
	guard    Guard
	after    int64
	commands map[string]string
}

func (g Guard) enabled() bool { return g.Action != "" }
func (g Guard) uses(action string) bool {
	return g.enabled() && (g.Action == action || g.FloodAction == action)
}
func (g Guard) decision(reason string) string {
	switch reason {
	case "发言过快", "重复消息", "媒体刷屏", "贴纸刷屏", "链接刷屏", "多人重复":
		if g.FloodAction != "" {
			return g.FloodAction
		}
	}
	return g.Action
}
func (g Guard) valid() bool {
	if g.NewHours < 0 || g.NewHours > 168 || g.NightStart < 0 || g.NightEnd < 0 || g.NightStart > 23 || g.NightEnd > 23 || len(g.BlockMedia) > 160 {
		return false
	}
	for _, op := range []string{g.Action, g.FloodAction} {
		switch op {
		case "", "log", "delete", "review", "warn", "mute", "kick", "ban", "steps":
		default:
			return false
		}
	}
	for _, v := range []int{g.Flood, g.Repeat, g.Cross, g.Media, g.Stickers, g.LinkLimit, g.Tags} {
		if v < 0 || v > 500 {
			return false
		}
	}
	if !g.validTools() {
		return false
	}
	if len(g.Words) > 2048 || len(g.Pattern) > 512 || g.Cooldown < 0 || g.Cooldown > 86400 {
		return false
	}
	if g.Pattern != "" {
		_, err := compilePattern(KeywordRule{Word: g.Pattern})
		return err == nil
	}
	return true
}
func groupMessage(m *Message) bool {
	return m != nil && m.Chat.ID < 0 && (m.Chat.Type == "group" || m.Chat.Type == "supergroup") && m.ID > 0 && m.From.ID > 0 && !m.From.Bot && m.Sender == nil
}

var urlPattern = regexp.MustCompile(`(?i)https?://|www\.|(?:t|telegram)\.me/`)
var tgPattern = regexp.MustCompile(`(?i)(?:t|telegram)\.me/|tg://`)

func (m *Message) media() string {
	switch {
	case m.Sticker != nil:
		return "sticker"
	case m.Photo != nil:
		return "photo"
	case m.Video != nil:
		return "video"
	case m.Document != nil:
		return "document"
	case m.Audio != nil || m.Voice != nil:
		return "audio"
	case m.Animation != nil:
		return "animation"
	}
	return ""
}
func (g Guard) content(m *Message) (string, bool) {
	text := strings.TrimSpace(m.Text + " " + m.Caption)
	link, tg := urlPattern.MatchString(text), tgPattern.MatchString(text)
	tags := 0
	for _, e := range append(m.Entities, m.CaptionEntities...) {
		switch e.Type {
		case "url", "text_link":
			link = true
			tg = tg || tgPattern.MatchString(e.URL)
		case "mention", "text_mention":
			tags++
		case "custom_emoji":
			if g.Emoji {
				return "自定义表情", link
			}
		}
	}
	switch {
	case g.Forward && m.Forward != nil:
		return "转发", link
	case g.Telegram && tg:
		return "Telegram 链接", true
	case g.Links && link:
		return "链接", true
	case g.Mentions && tags > 0 || g.Tags > 0 && tags > g.Tags:
		return "提及成员", link
	}
	for _, w := range strings.Split(g.Words, "\n") {
		if w = strings.TrimSpace(w); w != "" && strings.Contains(strings.ToLower(text), strings.ToLower(w)) {
			return "敏感词", link
		}
	}
	if g.Pattern != "" {
		re := g.compiled
		if re == nil {
			re, _ = regexp.Compile(g.Pattern)
		}
		if re != nil && re.MatchString(text) {
			return "正则审核", link
		}
	}
	return "", link
}
func (g Guard) inspect(t *sql.Tx, m *Message, edited bool) (string, error) {
	reason, link := g.content(m)
	if reason == "" {
		var err error
		reason, err = g.extraCheck(t, m, link)
		if err != nil {
			return "", err
		}
	}
	if edited || g.Flood+g.Repeat+g.Media+g.Stickers+g.LinkLimit+g.Cross == 0 {
		return reason, nil
	}
	topic := int64(0)
	if g.ByTopic {
		topic = m.Topic
	}
	text := strings.ToLower(strings.Join(strings.Fields(m.Text+" "+m.Caption), " "))
	fp := digest(text)
	res, err := t.Exec("INSERT IGNORE INTO traffic VALUES(?,?,?,?,?,?,?,?)", m.Chat.ID, m.ID, m.From.ID, topic, m.Date, fp, m.media(), link)
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); n == 0 || reason != "" {
		return reason, nil
	}
	var total, repeats, media, stickers, links int
	err = t.QueryRow(`SELECT COUNT(IF(stamp>?,1,NULL)),COUNT(IF(stamp>? AND fingerprint=?,1,NULL)),COUNT(IF(stamp>? AND media IN ('photo','video','document','audio','animation'),1,NULL)),COUNT(IF(stamp>? AND media='sticker',1,NULL)),COUNT(IF(link,1,NULL)) FROM traffic WHERE chat=? AND uid=? AND topic=? AND stamp>?`, m.Date-10, m.Date-30, fp, m.Date-10, m.Date-10, m.Chat.ID, m.From.ID, topic, m.Date-60).Scan(&total, &repeats, &media, &stickers, &links)
	if err != nil {
		return "", err
	}
	switch {
	case g.Flood > 0 && total > g.Flood:
		return "发言过快", nil
	case text != "" && g.Repeat > 0 && repeats > g.Repeat:
		return "重复消息", nil
	case g.Media > 0 && media > g.Media && m.media() != "" && m.Sticker == nil:
		return "媒体刷屏", nil
	case g.Stickers > 0 && stickers > g.Stickers && m.Sticker != nil:
		return "贴纸刷屏", nil
	case link && g.LinkLimit > 0 && links > g.LinkLimit:
		return "链接刷屏", nil
	}
	if text != "" && g.Cross > 0 {
		var n int
		if err = t.QueryRow("SELECT COUNT(DISTINCT uid) FROM traffic WHERE chat=? AND fingerprint=? AND stamp>? AND topic=?", m.Chat.ID, fp, m.Date-30, topic).Scan(&n); err != nil {
			return "", err
		}
		if n > g.Cross {
			return "多人重复", nil
		}
	}
	return "", nil
}
func allowReply(t *sql.Tx, e Event, seconds int) (bool, error) {
	res, err := t.Exec("INSERT INTO reply_limits VALUES(?,?,?,?) ON DUPLICATE KEY UPDATE stamp=IF(stamp<=?, ?,stamp)", e.Chat, e.Actor, e.Arg, now(), now()-int64(seconds), now())
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}
func (x *task) guardAction() error {
	g := x.rules.Guard
	if !g.enabled() || x.Phase != digest(encode(g)) || x.Date < now()-120 {
		return nil
	}
	m, err := x.api.member(x.ctx, x.Chat, x.UID)
	if err != nil {
		return err
	}
	if m.admin() || m.User.Bot || !m.inside() {
		return nil
	}
	if policy, err := x.listPolicy(); err != nil {
		return err
	} else if policy == "white" || policy == "filter" {
		return nil
	}
	g.Action = g.decision(x.Arg)
	if x.Op == "ai" {
		text, ok := x.keywordReplies.Load(x.ReplyKey)
		if !ok || !g.AI {
			return nil
		}
		flagged, err := classify(x.ctx, text.(string))
		if err != nil || !flagged {
			return err
		}
		g.Action = "review"
		x.Arg = "本机分类器建议复核"
	}
	var first int64
	err = transact(x.ctx, x.db, func(tx *sql.Tx) error {
		at := now()
		res, e := tx.Exec("INSERT IGNORE INTO guard_hits VALUES(?,?,?,?,?,?,?)", x.ID, x.Chat, x.Msg, x.UID, x.Arg, g.Action, at)
		if e != nil {
			return e
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return tx.QueryRow("SELECT job FROM guard_hits WHERE chat=? AND msg=?", x.Chat, x.Msg).Scan(&first)
		}
		first = x.ID
		_, e = tx.Exec("INSERT INTO violation_days VALUES(?,?,?,1) ON DUPLICATE KEY UPDATE amount=amount+1", x.Chat, dayID(at), x.Arg)
		return e
	})
	if err != nil || first != x.ID {
		return err
	}
	switch g.Action {
	case "review":
		return errConflict
	case "delete":
		return x.send("deleteMessage", Params{"chat_id": x.Chat, "message_id": x.Msg}, nil)
	case "warn", "steps":
		return x.warning(g.Action == "steps")
	case "mute", "kick", "ban":
		x.penalty(g.Action, "")
	}
	return nil
}
func (x *task) recordCheck(live Member) error {
	why := "已核对"
	if live.Status == "restricted" {
		why = "仍受限制，保留原权限"
		if x.m.Owned == 0 && x.m.Receipt == 0 {
			why = "长期限制，缺少操作回执"
		}
	}
	_, err := x.db.ExecContext(x.ctx, "INSERT INTO member_checks(chat,uid,username,live,reason,checked,last_attempt) VALUES(?,?,?,?,?,?,UNIX_TIMESTAMP()) ON DUPLICATE KEY UPDATE username=VALUES(username),live=VALUES(live),reason=VALUES(reason),checked=VALUES(checked),last_attempt=UNIX_TIMESTAMP(),failures=0,next_check=0", x.Chat, x.UID, live.User.Username, live.Status, why, now())
	if err == nil && live.User.Name != "" {
		x.m.Name = live.User.Name
		_, err = x.db.ExecContext(x.ctx, "UPDATE members SET name=? WHERE chat=? AND uid=? AND revision=?", x.m.Name, x.Chat, x.UID, x.m.Revision)
	}
	return err
}
func scanMembers(t *sql.Tx, chat, uid int64, auto bool) error {
	return scanWithBatch(t, chat, uid, auto, "")
}
func scanWithBatch(t *sql.Tx, chat, uid int64, auto bool, batch string) error {
	cutoff := now() + 1
	if auto {
		cutoff = now() - 3600
	}
	_, err := t.Exec(`INSERT INTO scheduled_jobs(batch_id,chat,uid,kind,payload,due,updated)
 SELECT NULLIF(?,''),m.chat,m.uid,'scan',JSON_OBJECT('Kind','scan','Op',IF(?,'auto','manual'),'Chat',m.chat,'UID',m.uid,'Phase','review','Generation',m.revision),UNIX_TIMESTAMP(),UNIX_TIMESTAMP()
 FROM members m LEFT JOIN member_checks c ON c.chat=m.chat AND c.uid=m.uid
 WHERE m.chat=? AND (?=0 OR m.uid=?) AND m.phase='review' AND COALESCE(c.checked,0)<? AND (NOT ? OR COALESCE(c.next_check,0)<=UNIX_TIMESTAMP()) AND NOT EXISTS(SELECT 1 FROM scheduled_jobs j WHERE j.chat=m.chat AND j.uid=m.uid AND j.kind IN ('review','scan') AND j.status IN('wait','running','sending')) ORDER BY COALESCE(c.last_attempt,0),m.uid LIMIT 100`, batch, auto, chat, uid, uid, cutoff, auto)
	return err
}
func (s *Service) maintenance(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.monitor(ctx)
			rows, err := s.db.QueryContext(ctx, "SELECT chat,rules FROM managed_groups WHERE active_after>=0")
			if err != nil {
				continue
			}
			for rows.Next() {
				var chat int64
				var raw []byte
				var r Rules
				if rows.Scan(&chat, &raw) != nil || json.Unmarshal(raw, &r) != nil {
					continue
				}
				if r.Community.Announcement != "" {
					if err := s.schedule(ctx, chat, r.Community, time.Now()); err != nil {
						slog.Warn("schedule failed", "chat", chat)
					}
				}
				if r.Guard.AutoCheck {
					_ = transact(ctx, s.db, func(t *sql.Tx) error {
						if err := s.fence(ctx, t); err != nil {
							return err
						}
						return scanMembers(t, chat, 0, true)
					})
				}
			}
			rows.Close()
		}
	}
}
