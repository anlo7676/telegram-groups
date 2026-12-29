package groups

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"telegram-groups/internal/repository"
	"time"
)

const metricSQL = "INSERT INTO daily_metrics VALUES(FLOOR((UNIX_TIMESTAMP()+28800)/86400),?,1) ON DUPLICATE KEY UPDATE amount=amount+1"

type Service struct {
	filters        sync.Map
	limits         limiter
	admissionGate  sync.Mutex
	keywordReplies sync.Map
	db             *sql.DB
	api            Client
	bot            User
	observe        bool
	local          bool
	last           atomic.Int64
	backlog        atomic.Bool
	locks          [127]sync.Mutex
	login          chan struct{}
	writer         int64
	loginRate      loginLimiter
	menuLanguages  []string
}

func (s *Service) lock(chat int64) *sync.Mutex { return &s.locks[uint64(chat)%uint64(len(s.locks))] }
func now() int64                               { return time.Now().Unix() }
func encode(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}
func transact(ctx context.Context, db *sql.DB, fn func(*sql.Tx) error) error {
	t, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer t.Rollback()
	if err = fn(t); err != nil {
		return err
	}
	return t.Commit()
}
func queue(t *sql.Tx, e Event, due int64) error {
	_, err := t.Exec("INSERT INTO scheduled_jobs(chat,uid,kind,payload,due,updated) VALUES(?,?,?,?,?,?)", e.Chat, e.UID, e.Kind, encode(e), due, now())
	return err
}
func (s *Service) ingest(ctx context.Context, list []Update) error {
	for _, u := range list {
		if u.Request != nil {
			s.admissionGate.Lock()
			defer s.admissionGate.Unlock()
			break
		}
	}
	return transact(ctx, s.db, func(t *sql.Tx) error {
		if err := s.fence(ctx, t); err != nil {
			return err
		}
		var next int64
		keywords := make(map[int64]groupFilter)
		for _, u := range list {
			next = max(next, u.ID+1)
			chat, state, e := normalize(u, s.bot)
			var dynamicReply string
			var guardEvent Event
			msg := u.Message
			if u.Edited != nil {
				msg = u.Edited
				chat = msg.Chat
				e = Event{Seq: u.ID, Chat: chat.ID, Date: msg.EditDate, Topic: msg.Topic, Actor: msg.From.ID}
			}
			var g Guard
			if !s.observe && groupMessage(msg) && e.Date >= now()-keywordMaxAge {
				m, ok := keywords[chat.ID]
				if !ok {
					var raw []byte
					err := t.QueryRowContext(ctx, "SELECT rules,active_after FROM managed_groups WHERE chat=? AND active_after>=0", chat.ID).Scan(&raw, &m.after)
					if err != nil && !errors.Is(err, sql.ErrNoRows) {
						return err
					}
					if err == nil {
						m = s.filterFor(chat.ID, raw, m.after)
					}
					keywords[chat.ID] = m
				}
				if m.after == 0 || e.Date > m.after {
					g = m.guard
				}
				if g.Tools && u.Edited == nil {
					if _, err := t.Exec("INSERT IGNORE INTO purge_messages VALUES(?,?,?,?)", msg.Chat.ID, msg.From.ID, msg.ID, msg.Date); err != nil {
						return err
					}
				}
				if g.enabled() {
					reason, err := g.inspect(t, msg, u.Edited != nil)
					if err != nil {
						return err
					}
					if reason != "" {
						guardEvent = Event{Kind: "guard", Chat: chat.ID, Msg: msg.ID, UID: msg.From.ID, Date: e.Date, Seq: u.ID, Topic: msg.Topic, Arg: reason, Phase: digest(encode(g))}
					}
				}
				if g.CleanService && (len(msg.NewMembers) > 0 || msg.Gone != nil || msg.Pinned != nil) && e.Kind == "" {
					e.Kind = "clean_event"
					e.Msg = msg.ID
				}
				if g.AI && g.enabled() && guardEvent.Kind == "" && e.Kind == "" && os.Getenv("LOCAL_CLASSIFIER_PORT") != "" && strings.TrimSpace(msg.Text+msg.Caption) != "" {
					guardEvent = Event{Kind: "guard", Op: "ai", Chat: chat.ID, Msg: msg.ID, UID: msg.From.ID, Date: e.Date, Seq: u.ID, Phase: digest(encode(g)), ReplyKey: s.cacheReply(msg.Text + " " + msg.Caption)}
				}
				if e.Kind == "" && u.Edited == nil && len(m.commands) > 0 {
					cmd, to, tag := strings.Cut(strings.TrimSpace(msg.Text), "@")
					if value := m.commands[cmd]; value != "" && (!tag || strings.EqualFold(to, s.bot.Username)) {
						e.Kind = "custom"
						e.Arg = cmd
						e.Phase = digest(value)
						e.Msg = msg.ID
					}
				}
				if guardEvent.Kind != "" && e.Kind == "" && guardEvent.Op != "ai" {
					e = guardEvent
					guardEvent = Event{}
				}
				if i, reply := m.match(msg.Text); i >= 0 && e.Kind == "" && u.Edited == nil && keywordCandidate(msg) {
					k := m.rules[i]
					e.Kind, e.Msg, e.Arg = "keyword", u.Message.ID, digest(encode(k))
					if k.Mode == "regex" && reply != k.Reply {
						dynamicReply = reply
					}
				}
			}
			// Only actions and bot membership changes require a replay guard.
			// Other messages can still discover a group and advance the cursor.
			countMessage := g.Stats && u.Message != nil && groupMessage(msg) && u.Edited == nil
			if e.Kind != "" || guardEvent.Kind != "" || u.Me != nil || countMessage {
				res, err := t.Exec("INSERT IGNORE INTO telegram_updates VALUES(?,?,?)", s.bot.ID, u.ID, now())
				if err != nil {
					return err
				}
				if n, _ := res.RowsAffected(); n == 0 {
					continue
				}
			}
			if chat.ID < 0 && (chat.Type == "group" || chat.Type == "supergroup") {
				stamp := e.Date
				if u.Me != nil {
					stamp = u.Me.Date
				}
				_, err := t.Exec(`INSERT INTO bot_chats(chat,title,kind,state,stamp) VALUES(?,?,?,IF(?='','seen',?),?)
    ON DUPLICATE KEY UPDATE kind=VALUES(kind),title=IF(stamp<=? AND ?<>'',?,title),state=IF(stamp<=? AND ?<>'',?,state),stamp=GREATEST(stamp,?)`, chat.ID, chat.Title, chat.Type, state, state, stamp, stamp, chat.Title, chat.Title, stamp, state, state, stamp)
				if err != nil {
					return err
				}
			}
			if s.observe {
				// Preserve a read-only handoff list, never replay observation traffic.
				if e.Kind == "join" || e.Kind == "leave" || e.Kind == "external" {
					_, err := t.Exec("INSERT INTO scheduled_jobs(chat,uid,kind,payload,due,status,note,updated) VALUES(?,?,?,JSON_OBJECT(),?,'review','观察期变动，仅供核对',?)", e.Chat, e.UID, "seen_"+e.Kind, e.Date, now())
					if err != nil {
						return err
					}
				}
				continue
			}
			if countMessage {
				if _, err := t.Exec("INSERT INTO activity(chat,day_id,uid,messages) VALUES(?,?,?,1) ON DUPLICATE KEY UPDATE messages=messages+1", chat.ID, dayID(msg.Date), msg.From.ID); err != nil {
					return err
				}
				if _, err := t.Exec("INSERT INTO activity_days SELECT chat,day_id,1,(messages=1),0,0,0 FROM activity WHERE chat=? AND day_id=? AND uid=? ON DUPLICATE KEY UPDATE messages=activity_days.messages+1,active_users=activity_days.active_users+VALUES(active_users)", chat.ID, dayID(msg.Date), msg.From.ID); err != nil {
					return err
				}
			}
			if u.Me != nil && chat.ID < 0 && (state == "kicked" || state == "left" || u.Me.Old.admin() && (!u.Me.New.admin() || u.Me.Old.Restrict && !u.Me.New.Restrict || u.Me.Old.Delete && !u.Me.New.Delete || u.Me.Old.Invite && !u.Me.New.Invite)) {
				if err := alert(t, chat.ID, "机器人离群或管理权限减少"); err != nil {
					return err
				}
			}
			if guardEvent.Kind != "" {
				if err := queue(t, guardEvent, now()); err != nil {
					return err
				}
			}
			if e.Kind == "" {
				continue
			}
			if e.Kind == "keyword" && g.Cooldown > 0 {
				ok, err := allowReply(t, e, g.Cooldown)
				if err != nil {
					return err
				}
				if !ok {
					continue
				}
			}
			if dynamicReply != "" {
				e.ReplyKey = s.cacheReply(dynamicReply)
			}
			if e.Kind == "application" || e.Kind == "appeal" || e.Kind == "report" {
				ok, err := acceptCommunity(t, &e)
				if err != nil {
					return err
				}
				if !ok {
					continue
				}
			}
			if e.Kind == "answer" {
				err := resolvePrompt(t.QueryRowContext(ctx, promptSQL, e.UID, e.Msg, e.UID, e.Msg, e.UID, e.Msg), &e)
				if errors.Is(err, sql.ErrNoRows) {
					// The user may answer between sendMessage and committing its message ID.
					e.Kind = "resolve"
					if err = queue(t, e, now()+2); err != nil {
						return err
					}
					continue
				}
				if err != nil {
					return err
				}
			}
			if err := queue(t, e, now()); err != nil {
				return err
			}
		}
		_, err := t.Exec("UPDATE polling_state SET next_id=IF(?=0,next_id,?),last_ok=? WHERE bot=?", next, next, now(), s.bot.ID)
		return err
	})
}

const promptSQL = "SELECT s.chat,s.sid FROM verification_prompts p JOIN verification_sessions s ON s.sid=p.sid WHERE p.uid=? AND p.msg=? AND s.ended=0 UNION ALL SELECT chat,sid FROM external_mutes WHERE uid=? AND prompt=? AND prompt>0 UNION ALL SELECT chat,sid FROM applications WHERE current_round=1 AND uid=? AND prompt=? AND prompt>0 AND status='open'"

func resolvePrompt(row *sql.Row, e *Event) error { return row.Scan(&e.Chat, &e.SID) }

var errAwaitDelivery = errors.New("waiting for incoming updates")

func (s *Service) poll(ctx context.Context) {
	for ctx.Err() == nil {
		cursor, err := repository.New(s.db).GetCursor(ctx, s.bot.ID)
		var list []Update
		if err == nil {
			err = s.api.call(ctx, "getUpdates", Params{"offset": cursor, "timeout": 30, "allowed_updates": []string{"message", "edited_message", "chat_join_request", "callback_query", "chat_member", "my_chat_member"}}, &list)
		}
		if err == nil {
			err = s.ingest(ctx, list)
		}
		if err == nil {
			s.backlog.Store(len(list) >= 100)
			s.last.Store(now())
			continue
		}
		if ctx.Err() != nil {
			return
		}
		var f Failure
		errors.As(err, &f)
		slog.Warn("poll delayed", "code", f.Code)
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Duration(max(3, f.Retry)) * time.Second):
		}
	}
}

type Job struct {
	ID       int64
	Attempts int
	Event
}

func (s *Service) claim(ctx context.Context) (j Job, err error) {
	err = transact(ctx, s.db, func(t *sql.Tx) error {
		if err := s.fence(ctx, t); err != nil {
			return err
		}
		var raw []byte
		err := t.QueryRow(`SELECT id,payload,attempts FROM scheduled_jobs j WHERE status='wait' AND due<=?
   AND NOT EXISTS(SELECT 1 FROM scheduled_jobs k WHERE k.chat=j.chat AND k.status IN ('running','sending'))
   AND NOT EXISTS(SELECT 1 FROM scheduled_jobs m WHERE m.kind='migrate' AND m.status IN ('wait','running') AND m.id<j.id AND m.target_chat=j.chat)
   ORDER BY due,id LIMIT 1 FOR UPDATE SKIP LOCKED`, now()).Scan(&j.ID, &raw, &j.Attempts)
		if err != nil {
			return err
		}
		if err = json.Unmarshal(raw, &j.Event); err != nil {
			return err
		}
		_, err = t.Exec("UPDATE scheduled_jobs SET status='running',updated=? WHERE id=?", now(), j.ID)
		return err
	})
	return
}
func (s *Service) worker(ctx context.Context, jobs <-chan Job) {
	for j := range jobs {
		unlock := s.lockJob(j)
		err := s.run(ctx, j)
		if err != nil {
			saveErr := s.fail(ctx, j, err)
			slog.Warn("job delayed or failed", "id", j.ID, "kind", j.Kind, "persisted", saveErr == nil)
		}
		unlock()
	}
}

func (s *Service) fail(ctx context.Context, j Job, err error) error {
	return transact(ctx, s.db, func(t *sql.Tx) error {
		if e := s.fence(ctx, t); e != nil {
			return e
		}
		var raw []byte
		var current string
		if e := t.QueryRow("SELECT status,payload FROM scheduled_jobs WHERE id=? FOR UPDATE", j.ID).Scan(&current, &raw); e != nil {
			return e
		}
		if current != "running" && current != "sending" {
			return nil
		}
		j.Event = Event{}
		if e := json.Unmarshal(raw, &j.Event); e != nil {
			return e
		}
		if errors.Is(err, errAwaitDelivery) && current == "running" {
			if j.FirstWait == 0 {
				j.FirstWait = now()
			}
			if now()-j.FirstWait < 1800 {
				_, e := t.Exec("UPDATE scheduled_jobs SET status='wait',due=?,updated=?,payload=?,note='等待同步成员或答题事件' WHERE id=?", now()+5+rand.Int64N(4), now(), encode(j.Event), j.ID)
				return e
			}
			err = errConflict
		}

		var f Failure
		api := errors.As(err, &f)
		status := "review"
		note := "本地处理失败"
		delay := retryDelay(j.Attempts)
		if api {
			if _, e := t.Exec(metricSQL, "api_errors"); e != nil {
				return e
			}
			note = f.Error()
			delay = max(delay, f.Retry)
		}
		if errors.Is(err, errConflict) {
			note = errConflict.Error()
		}
		if !errors.Is(err, errConflict) && (!api || f.Code == 429 || f.Code >= 500) && j.Attempts < 5 {
			status = "wait"
		}
		// A crash or ambiguous response after publishing a mutation must not replay it.
		outcome := "unknown"
		if f.Code >= 400 && f.Code < 500 {
			outcome = "denied"
		}
		_, saveErr := t.Exec(`UPDATE scheduled_jobs j
 LEFT JOIN moderation_actions a ON a.job=j.id AND a.result='sending'
 LEFT JOIN message_deliveries d ON d.job=j.id AND d.status='sending'
 SET j.note=?,j.attempts=j.attempts+1,j.due=?,j.updated=?,a.result=?,d.status=?,
 j.status=IF(j.status='sending' AND ?<>429,'review',?) WHERE j.id=? AND j.status IN('running','sending')`,
			note, now()+int64(delay), now(), outcome, outcome, f.Code, status, j.ID)
		if saveErr != nil {
			return saveErr
		}
		if current == "sending" && f.Code == 429 && status == "wait" {
			if _, e := t.Exec("UPDATE applications SET processing=0 WHERE sid=? AND processing=?", j.SID, j.ID); e != nil {
				return e
			}
		}
		return flagReviewTx(ctx, t, j)
	})
}

func retryDelay(attempt int) int {
	base := 2 << min(max(attempt, 0), 9)
	return min(900, base+rand.IntN(base/2+1))
}

// A failed transition must remain visible on the member page. Job closure alone
// must not operate on Telegram or silently lose a pending restriction.
func (s *Service) flagReview(ctx context.Context, j Job) error {
	return transact(ctx, s.db, func(t *sql.Tx) error { return flagReviewTx(ctx, t, j) })
}

const transitionKinds = "('join','ask','cancel','unlock','kick','timeout','release','mute','unmute','self_unmute','expire','external','leave','mod','penalty','batch','case_action','decision','answer','scan')"

func flagReviewTx(ctx context.Context, t *sql.Tx, j Job) error {
	var status string
	var marked bool
	if err := t.QueryRowContext(ctx, "SELECT status,JSON_CONTAINS_PATH(payload,'one','$.Reconciled') FROM scheduled_jobs WHERE id=? FOR UPDATE", j.ID).Scan(&status, &marked); err != nil {
		return err
	}
	if status != "review" || marked {
		return nil
	}
	if _, err := t.Exec("UPDATE scheduled_jobs SET payload=JSON_SET(payload,'$.Reconciled',1) WHERE id=?", j.ID); err != nil {
		return err
	}
	if j.Kind == "scan" {
		return failScan(t, j)
	}
	if err := reconcileFailure(t, j); err != nil {
		return err
	}
	if j.Kind == "batch" && (j.Op == "mute" || j.Op == "unmute") {
		j.Kind = j.Op
	}
	if (j.Kind == "penalty" || j.Kind == "mod" || j.Kind == "case_action") && (j.Op == "mute" || j.Op == "raid") {
		j.Kind = "mute"
	}
	switch j.Kind {
	case "join", "ask", "cancel", "unlock", "kick", "timeout", "release", "mute", "unmute", "self_unmute", "expire", "external", "leave":
	default:
		return nil
	}
	if j.Kind == "mute" || j.Kind == "unmute" || j.Kind == "self_unmute" {
		var target int64
		err := t.QueryRow("SELECT uid FROM moderation_actions WHERE job=? AND result='unknown' AND action='restrictChatMember'", j.ID).Scan(&target)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		j.UID = target
	}
	m, err := readState(ctx, t, j.Chat, j.UID)
	if err != nil {
		return err
	}
	if j.Kind == "external" || j.Kind == "leave" {
		if j.Date < m.Stamp || j.Date == m.Stamp && j.Seq <= m.Seq {
			return nil
		}
		m.Stamp, m.Seq = j.Date, j.Seq
		if m.Phase == "review" {
			return m.save(t)
		}
	} else if j.Kind == "join" {
		if j.Date < m.Stamp || j.Date == m.Stamp && j.Seq <= m.Seq {
			return nil
		}
		m = State{Chat: j.Chat, UID: j.UID, Name: j.Name, Phase: "pending", Owned: -1, Stamp: j.Date, Seq: j.Seq}
	} else if j.Kind == "mute" || j.Kind == "unmute" || j.Kind == "self_unmute" {
		if m.Phase == "review" || (j.Generation != 0 && j.Generation != m.Seq) || j.Date < m.Stamp || j.Date < m.CommandDate || j.Date == m.CommandDate && j.Seq <= m.CommandSeq {
			return nil
		}
		m.CommandDate, m.CommandSeq = j.Date, j.Seq
		if j.Kind == "mute" && j.IntendedUntil > 0 {
			m.Manual = j.IntendedUntil
		}
	} else if j.Kind == "expire" {
		if m.Seq != j.Generation || m.Phase == "review" || m.Owned <= 0 || m.Manual > now() || m.verifying() {
			return nil
		}
	} else if j.Kind == "release" {
		if m.Owned != 0 || m.verifying() || m.Phase == "review" || j.Generation != m.Seq {
			return nil
		}
	} else if j.SID == "" || m.SID != j.SID || m.Phase == "review" {
		return nil
	}
	// Only a held member without our restriction could have been muted by
	// this request. A failed request for a question is handled by the timer.
	if j.Kind == "ask" && (m.Phase != "held" || m.Owned == 0) {
		return nil
	}
	m.ReviewFrom = m.Phase
	m.Phase = "review"
	if m.Notice > 0 {
		if err := queue(t, Event{Kind: "cleanup", Chat: j.Chat, Msg: m.Notice}, now()); err != nil {
			return err
		}
	}
	return m.save(t)
}
func (s *Service) dispatch(ctx context.Context) {
	jobs := make(chan Job)
	var workers sync.WaitGroup
	defer func() { close(jobs); workers.Wait() }()
	for range 4 {
		workers.Go(func() { s.worker(ctx, jobs) })
	}
	for ctx.Err() == nil {
		j, err := s.claim(ctx)
		if err == nil {
			select {
			case jobs <- j:
			case <-ctx.Done():
				return
			}
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			slog.Warn("job claim failed")
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(250 * time.Millisecond):
		}
	}
}
func (s *Service) prune(ctx context.Context) {
	for ctx.Err() == nil {
		o := s.options()
		if err := s.retire(ctx); err != nil {
			slog.Warn("lifecycle cleanup failed")
		}
		// Running tasks have bounded HTTP and SQL calls. After a lost DB write,
		// leave stale actions for reconciliation without replaying a possible mutation.
		if !s.observe {
			if err := s.recoverJobs(ctx, now()-300); err != nil {
				slog.Warn("stale job check failed")
			}
		}
		for _, pair := range []struct {
			condition string
			days      int64
		}{
			{"alerts WHERE created", o.LogDays}, {"rule_history WHERE created", o.AuditDays}, {"tickets WHERE status NOT IN ('open','queued','check') AND created", o.LogDays}, {"applications WHERE processing=0 AND status NOT IN ('check','approve','decline') AND deadline", 7}, {"announcement_slots WHERE slot", 8}, {"arrivals WHERE stamp", 8}, {"purge_messages WHERE stamp", 2}, {"traffic WHERE stamp", 1}, {"reply_limits WHERE stamp", 1}, {"guard_hits WHERE created", o.LogDays}, {"external_mutes WHERE until_ts>0 AND until_ts", 0}, {"telegram_updates WHERE received", 7}, {"scheduled_jobs WHERE status='done' AND updated", 7},
			{"verification_sessions WHERE ended>0 AND ended", 30}, {"moderation_actions WHERE created", o.LogDays},
			{"message_deliveries WHERE created", o.LogDays}, {"audit_logs WHERE created", o.AuditDays}, {"admin_sessions WHERE expires", 0},
		} {
			until := time.Now().Add(2 * time.Second)
			for batch := 0; batch < 40; batch++ {
				res, err := s.db.ExecContext(ctx, fmt.Sprintf("DELETE FROM %s < ? LIMIT 1000", pair.condition), now()-pair.days*86400)
				if err != nil {
					slog.Warn("retention failed", "table", pair.condition)
					break
				}
				n, _ := res.RowsAffected()
				if n < 1000 {
					break
				}
				if batch == 39 || time.Now().After(until) {
					slog.Warn("retention budget reached", "table", pair.condition)
					break
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(15 * time.Minute):
		}
	}
}
