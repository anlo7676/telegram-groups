package groups

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/go-chi/chi/v5"
	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"
	"golang.org/x/crypto/argon2"
	"golang.org/x/term"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"telegram-groups/internal/repository"
	"time"
)

type Options struct {
	LogDays      int64 `json:"logDays"`
	AuditDays    int64 `json:"auditDays"`
	SessionHours int64 `json:"sessionHours"`
}

func (o Options) valid() bool {
	return o.LogDays >= 7 && o.LogDays <= 365 && o.AuditDays >= 30 && o.AuditDays <= 730 && o.SessionHours >= 1 && o.SessionHours <= 24
}
func (s *Service) options() Options {
	var raw []byte
	var o Options
	if s.db.QueryRow("SELECT v FROM settings WHERE k='options'").Scan(&raw) == nil && json.Unmarshal(raw, &o) == nil && o.valid() {
		return o
	}
	return Options{90, 180, 8}
}
func password(pass, salt []byte) []byte { return argon2.IDKey(pass, salt, 3, 32*1024, 2, 32) }
func digest(s string) string            { b := sha256.Sum256([]byte(s)); return hex.EncodeToString(b[:]) }
func createAdmin(db *sql.DB, args []string) error {
	if len(args) < 1 || len(args) > 2 || len(args) == 2 && args[1] != "--totp" || strings.TrimSpace(args[0]) == "" || strings.TrimSpace(args[0]) != args[0] || len(args[0]) > 64 {
		return errors.New("admin <username> [--totp]")
	}
	name := args[0]
	fmt.Print("管理员密码（至少 12 位） ")
	pass, err := term.ReadPassword(0)
	if err != nil {
		return err
	}
	if len(pass) < 12 {
		return errors.New("password too short")
	}
	salt, _ := hex.DecodeString(randomID())
	secret := ""
	if len(args) == 2 && args[1] == "--totp" {
		k, err := totp.Generate(totp.GenerateOpts{Issuer: "Telegram Groups", AccountName: name})
		if err != nil {
			return err
		}
		secret = k.Secret()
		fmt.Println("\n请立即保存验证器密钥", secret)
	}
	var n int
	if err = db.QueryRow("SELECT COUNT(*) FROM admin_users").Scan(&n); err != nil {
		return err
	}
	role := "viewer"
	if n == 0 {
		role = "owner"
	}
	_, err = db.Exec("INSERT INTO admin_users(username,salt,hash,totp,access_role) VALUES(?,?,?,?,?)", name, salt, password(pass, salt), secret, role)
	return err
}
func respond(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(data)
}
func parse(r *http.Request, v any) bool {
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return err == nil && media == "application/json" && d.Decode(v) == nil && d.Decode(&struct{}{}) == io.EOF
}

type loginLimiter struct {
	sync.Mutex
	buckets map[string]int
	minute  int64
}

func (l *loginLimiter) allow(name, addr string, at int64) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	account := "user:" + strings.ToLower(strings.TrimSpace(name))
	source := "ip:" + host
	l.Lock()
	defer l.Unlock()
	if l.buckets == nil || l.minute != at/60 {
		l.buckets = make(map[string]int)
		l.minute = at / 60
	}
	if l.buckets[account] >= 10 || l.buckets[source] >= 60 || len(l.buckets) >= 8192 {
		return false
	}
	l.buckets[account]++
	l.buckets[source]++
	return true
}

func (s *Service) signIn(w http.ResponseWriter, r *http.Request) {
	var p struct{ User, Pass, Code string }
	if !parse(r, &p) {
		http.Error(w, "格式错误", 400)
		return
	}
	if !s.loginRate.allow(p.User, r.RemoteAddr, now()) {
		http.Error(w, "登录请求过多，请稍后重试", 429)
		return
	}
	select {
	case s.login <- struct{}{}:
	default:
		http.Error(w, "请稍后登录", 429)
		return
	}
	var salt, hash []byte
	var key, canonical string
	err := s.db.QueryRowContext(r.Context(), "SELECT salt,hash,totp,username FROM admin_users WHERE username=?", p.User).Scan(&salt, &hash, &key, &canonical)
	valid := subtle.ConstantTimeCompare(password([]byte(p.Pass), salt), hash) == 1 && err == nil
	<-s.login
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "登录服务暂不可用", 503)
		return
	}
	if valid && key != "" {
		valid, _ = totp.ValidateCustom(p.Code, key, time.Now(), totp.ValidateOpts{Period: 30, Skew: 0, Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1})
		if valid {
			step := now() / 30
			res, e := s.db.Exec("UPDATE admin_users SET last_step=? WHERE username=? AND last_step<?", step, p.User, step)
			if e != nil {
				valid = false
			} else {
				n, _ := res.RowsAffected()
				valid = n == 1
			}
		}
	}
	if !valid {
		time.Sleep(2 * time.Second)
		http.Error(w, "登录信息无效", 401)
		return
	}
	ttl := s.options().SessionHours * 3600
	token := randomID() + randomID()
	csrf := randomID() + randomID()
	_, err = s.db.Exec("INSERT INTO admin_sessions VALUES(?,?,?,?)", digest(token), canonical, csrf, now()+ttl)
	if err != nil {
		http.Error(w, "会话不可用", 503)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: "tg_admin", Value: token, HttpOnly: true, Secure: !s.local, SameSite: http.SameSiteStrictMode, Path: "/", MaxAge: int(ttl)})
	respond(w, Params{"csrf": csrf})
}
func (s *Service) routes(site fs.FS) http.Handler {
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			limit := int64(8192)
			if r.URL.Path == "/api/save" || r.URL.Path == "/api/keyword-test" {
				limit = 128 << 10
			}
			r.Body = http.MaxBytesReader(w, r.Body, limit)
			next.ServeHTTP(w, r)
		})
	})
	r.Get("/metrics", s.metrics)
	r.Get("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if s.last.Load() < now()-90 || s.db.PingContext(r.Context()) != nil {
			http.Error(w, "not ready", 503)
			return
		}
		respond(w, true)
	})
	r.Post("/api/login", s.signIn)
	r.HandleFunc("/api/*", func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie("tg_admin")
		if err != nil {
			http.Error(w, "未登录", 401)
			return
		}
		q := repository.New(s.db)
		id := digest(cookie.Value)
		sess, err := q.GetSession(r.Context(), id)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				http.Error(w, "会话失效", 401)
			} else {
				slog.Error("session lookup failed", "error", err)
				http.Error(w, "会话服务暂不可用", 503)
			}
			return
		}
		acl, err := readAccess(r.Context(), s.db, sess.Username)
		if err != nil {
			http.Error(w, "无法核对授权", 403)
			return
		}
		if r.Method == "GET" && r.URL.Path == "/api/runtime" {
			respond(w, Params{"poll": s.last.Load(), "connections": s.db.Stats().InUse, "time": now()})
			return
		}
		if r.Method == "GET" && r.URL.Path == "/api/review-status" {
			id, e := strconv.ParseInt(r.URL.Query().Get("id"), 10, 64)
			var status, note string
			var group, uid int64
			if e != nil || id <= 0 {
				http.Error(w, "编号无效", 400)
				return
			}
			if e = s.db.QueryRowContext(r.Context(), "SELECT status,note,chat,uid FROM scheduled_jobs WHERE id=? AND kind='review'", id).Scan(&status, &note, &group, &uid); e != nil {
				http.Error(w, "无法获取复核结果", 503)
				return
			}
			if !acl.allows(group) {
				http.Error(w, "无此群权限", 403)
				return
			}
			out := Params{"status": status, "note": note}
			if status == "review" || status == "done" {
				var live, reason string
				var checked int64
				if e = s.db.QueryRowContext(r.Context(), "SELECT live,reason,checked FROM member_checks WHERE chat=? AND uid=?", group, uid).Scan(&live, &reason, &checked); e == nil {
					out["live"], out["reason"], out["checked"] = live, reason, checked
				} else if !errors.Is(e, sql.ErrNoRows) {
					http.Error(w, "核对信息不可用", 503)
					return
				}
			}
			respond(w, out)
			return
		}
		if r.Method == "GET" {
			if !acl.canRead(strings.TrimPrefix(r.URL.Path, "/api/")) {
				http.Error(w, "无权访问", 403)
				return
			}
			data, err := s.scopedList(r, acl)
			if err != nil {
				http.Error(w, "查询失败", 400)
				return
			}
			respond(w, Params{"csrf": sess.Csrf, "user": sess.Username, "role": acl.role, "bot": s.bot.Username, "observe": s.observe, "time": now(), "poll": s.last.Load(), "connections": s.db.Stats().InUse, "items": data, "defaults": defaults(), "settings": s.options()})
			return
		}
		if r.Method != "POST" || r.Header.Get("X-CSRF-Token") != sess.Csrf {
			http.Error(w, "请求校验失败", 403)
			return
		}
		if r.URL.Path == "/api/logout" {
			if err = q.Logout(r.Context(), id); err != nil {
				http.Error(w, "退出失败", 503)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "tg_admin", Path: "/", MaxAge: -1, HttpOnly: true, Secure: !s.local, SameSite: http.SameSiteStrictMode})
			respond(w, true)
			return
		}
		var p struct {
			Chat, UID, ID          int64
			Rules                  Rules
			Settings               Options
			ConfirmPending         *int
			ConfirmOffline         bool
			Revision               *int64
			ConfirmSensitive, Bulk bool
			Policy, Reason         string
			IDs                    []int64
			Expires                int64
			Sample                 string
			User                   string
			Versions               map[int64]string
			Version                string
		}
		if !parse(r, &p) {
			http.Error(w, "请求参数错误", 400)
			return
		}
		action := strings.TrimPrefix(r.URL.Path, "/api/")
		if !acl.canWrite(action, p.Chat) || action == "save" && p.Rules.Community.LogChat != 0 && !acl.allows(p.Rules.Community.LogChat) {
			http.Error(w, "没有该群或操作的权限", 403)
			return
		}
		if action == "keyword-test" {
			if len([]rune(p.Sample)) > 4096 {
				http.Error(w, "测试文本最多 4096 字", 400)
				return
			}
			p.Rules.KeywordEnabled = true
			matcher, err := p.Rules.compileKeywords()
			if err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			index, reply := matcher.match(p.Sample)
			respond(w, Params{"matched": index >= 0, "number": index + 1, "reply": reply})
			return
		}
		if action == "inspect" {
			chat, me, err := s.inspect(r.Context(), p.Chat)
			if err != nil {
				http.Error(w, "无法检查机器人权限", 400)
				return
			}
			var revision int64
			var existing json.RawMessage
			var pending int
			if err = s.db.QueryRowContext(r.Context(), "SELECT rules,revision FROM managed_groups WHERE chat=?", p.Chat).Scan(&existing, &revision); err != nil && !errors.Is(err, sql.ErrNoRows) {
				http.Error(w, "读取配置失败", 503)
				return
			}
			if err = s.db.QueryRowContext(r.Context(), pendingSQL, p.Chat).Scan(&pending); err != nil {
				http.Error(w, "读取成员失败", 503)
				return
			}
			respond(w, Params{"revision": revision, "rules": existing, "pending": pending, "title": chat.Title, "type": chat.Type, "status": me.Status, "delete": me.can(true, chat.Type == "group"), "restrict": me.can(false, false) && chat.Type == "supergroup"})
			return
		}
		if s.observe {
			http.Error(w, "观察模式禁止变更", 403)
			return
		}
		lock := s.lock(p.Chat)
		lock.Lock()
		defer lock.Unlock()
		var c Chat
		var me Member
		var offline bool
		var reviewID int64
		if action == "save" {
			if e := p.Rules.validateActions(); e != nil {
				http.Error(w, e.Error(), 400)
				return
			}
			if err := p.Rules.validateKeywords(); err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			if p.Rules.Guard.AI && os.Getenv("LOCAL_CLASSIFIER_PORT") == "" {
				http.Error(w, "请先配置本机分类器", 400)
				return
			}
			if p.Chat >= 0 || !p.Rules.valid() || p.Rules.SelfUnmute && !p.Rules.Mute {
				http.Error(w, "配置超出范围或群 ID 无效", 400)
				return
			}
			c, me, err = s.inspect(r.Context(), p.Chat)
			if errors.Is(err, errConflict) {
				http.Error(w, "群 ID 或类型不支持", 400)
				return
			}
			var f Failure
			offline = errors.As(err, &f) && (f.Code == 400 || f.Code == 403) ||
				err == nil && (me.Status == "left" || me.Status == "kicked")
			if !offline && (err != nil || !me.inside()) {
				http.Error(w, "暂时无法核对机器人权限，未修改群规则，请稍后重试", 503)
				return
			}
			if p.Rules.Community.Admission != "" && (!me.Invite && me.Status != "creator" || c.Type != "supergroup") {
				http.Error(w, "入群审批需要超级群邀请权限", 400)
				return
			}
			if offline && (p.Rules.Community.Announcement != "" || p.Rules.Community.Reports || p.Rules.Guard.Tools || p.Rules.Guard.Emergency || p.Rules.Guard.enabled() || p.Rules.Verify || p.Rules.Mute || p.Rules.Delete || p.Rules.KeywordEnabled) ||
				(p.Rules.Delete || p.Rules.Guard.uses("delete") || p.Rules.Guard.CleanService) && !me.can(true, c.Type == "group") ||
				(p.Rules.Guard.uses("mute") && !p.Rules.Mute) || (p.Rules.Guard.uses("ban") || p.Rules.Guard.uses("kick") || p.Rules.Guard.uses("steps") || p.Rules.Guard.RaidAt > 0 || p.Rules.Guard.Emergency) && (c.Type != "supergroup" || !me.can(false, false)) ||
				(p.Rules.Verify || p.Rules.Mute) && (c.Type != "supergroup" || !me.can(false, false)) {
				http.Error(w, "群类型不支持或机器人权限不足", 400)
				return
			}
			if offline && !p.ConfirmOffline {
				http.Error(w, "请确认离线停用", http.StatusPreconditionFailed)
				return
			}
			if !offline && p.ConfirmOffline {
				http.Error(w, "机器人已恢复在线，请核对后重新保存", 409)
				return
			}
		}
		err = transact(r.Context(), s.db, func(t *sql.Tx) error {
			if err := s.fence(r.Context(), t); err != nil {
				return err
			}
			var validSession bool
			if err := t.QueryRow("SELECT EXISTS(SELECT 1 FROM admin_sessions WHERE digest=? AND expires>UNIX_TIMESTAMP() FOR SHARE)", id).Scan(&validSession); err != nil || !validSession {
				return errConflict
			}
			var batchID string
			var targets, details any
			if action == "batch" || action == "list" {
				batchID = randomID()
				targets = encode(p.IDs)
				detail := Params{"policy": p.Policy, "count": len(p.IDs)}
				if action == "list" {
					detail["expires"] = p.Expires
					detail["reason"] = p.Reason
				} else {
					detail["versions"] = p.Versions
				}
				details = encode(detail)
			}
			switch action {
			case "grant":
				if err := grantAccess(t, sess.Username, p.User, p.Policy, p.IDs); err != nil {
					return err
				}
				action = fmt.Sprintf("grant %s %.40s", p.Policy, p.User)
			case "batch":
				if err := queueBatch(t, p.Chat, p.IDs, p.Policy, p.Versions, batchID); err != nil {
					return err
				}
				action = "batch " + p.Policy
			case "settings":
				if !p.Settings.valid() {
					return errConflict
				}
				if _, err := t.Exec("INSERT INTO settings VALUES('options',?) ON DUPLICATE KEY UPDATE v=?", encode(p.Settings), encode(p.Settings)); err != nil {
					return err
				}
			case "save":
				if e := checkRevision(t, p.Chat, p.Revision, p.Rules, p.ConfirmSensitive, p.Bulk); e != nil {
					return e
				}
				if _, err := t.Exec("INSERT INTO rule_history(chat,username,rules,created) SELECT chat,?,rules,? FROM managed_groups WHERE chat=?", sess.Username, now(), p.Chat); err != nil {
					return err
				}
				if !p.Rules.SelfUnmute || !p.Rules.Mute {
					if _, err := t.Exec("UPDATE external_mutes SET prompt=0,question='',deadline=0,approved=FALSE WHERE chat=?", p.Chat); err != nil {
						return err
					}
				}
				var pending int
				if p.Rules.Verify {
					var cancelling bool
					if err := t.QueryRow("SELECT EXISTS(SELECT 1 FROM scheduled_jobs WHERE chat=? AND kind='cancel' AND status IN ('wait','running','sending'))", p.Chat).Scan(&cancelling); err != nil || cancelling {
						return errConflict
					}
				} else {
					if err := t.QueryRow(pendingSQL, p.Chat).Scan(&pending); err != nil {
						return err
					}
					if (p.ConfirmPending == nil && pending > 0) || (p.ConfirmPending != nil && *p.ConfirmPending != pending) {
						return errConflict
					}
				}
				if offline {
					if err := disableOffline(t, p.Chat, p.Rules, me.Status); err != nil {
						return err
					}
					action = "disable_offline"
					break
				}
				if _, err := t.Exec("INSERT INTO bot_chats(chat,title,kind,state,stamp) VALUES(?,?,?,?,?) ON DUPLICATE KEY UPDATE title=?,kind=?,state=?,stamp=GREATEST(stamp,?)", c.ID, c.Title, c.Type, me.Status, now(), c.Title, c.Type, me.Status, now()); err != nil {
					return err
				}
				if _, err := t.Exec(`INSERT INTO managed_groups(chat,rules) VALUES(?,?)
       ON DUPLICATE KEY UPDATE revision=revision+1,active_after=IF(active_after<0,UNIX_TIMESTAMP(),active_after),rules=?`, p.Chat, encode(p.Rules), encode(p.Rules)); err != nil {
					return err
				}
				if p.Rules.Community.Announcement != "" {
					sig := digest(encode(p.Rules.Community))
					if _, e := t.Exec("INSERT INTO announcement_progress VALUES(?,?,?) ON DUPLICATE KEY UPDATE last_slot=IF(signature=VALUES(signature),last_slot,VALUES(last_slot)),signature=VALUES(signature)", p.Chat, sig, now()/60*60-60); e != nil {
						return e
					}
				} else if _, e := t.Exec("DELETE FROM announcement_progress WHERE chat=?", p.Chat); e != nil {
					return e
				}
				if pending > 0 {
					_, err := t.Exec(`INSERT INTO scheduled_jobs(chat,uid,kind,payload,due,updated)
     SELECT m.chat,m.uid,'cancel',JSON_OBJECT('Kind','cancel','Chat',m.chat,'UID',m.uid,'SID',m.sid),?,?
     FROM members m LEFT JOIN scheduled_jobs j ON j.chat=m.chat AND j.uid=m.uid AND j.kind='cancel'
       AND j.status IN ('wait','running','sending') AND j.payload->>'$.SID'=m.sid
     WHERE m.chat=? AND m.phase IN('held','pending','unlocking','kicking') AND j.id IS NULL`, now(), now(), p.Chat)
					if err != nil {
						return err
					}
				}
				if err := s.queueMenu(t, p.Chat); err != nil {
					return err
				}
			case "decide":
				if err := decide(t, p.Chat, p.UID, p.ID, p.Policy); err != nil {
					return err
				}
			case "ticket":
				if err := ticketAction(t, p.Chat, p.ID, p.Policy); err != nil {
					return err
				}
			case "list":
				if err := saveList(t, p.Chat, p.IDs, p.Policy, p.Reason, p.Expires); err != nil {
					return err
				}
			case "scan":
				if p.Chat >= 0 {
					return errConflict
				}
				if err := scanMembers(t, p.Chat, p.UID, false); err != nil {
					return err
				}
			case "review":
				if p.Chat >= 0 || p.UID <= 0 {
					return errConflict
				}
				m, e := readState(r.Context(), t, p.Chat, p.UID)
				if e != nil {
					return e
				}
				if p.Version != memberVersion(m) || m.Phase != "review" && m.Phase != "unlocking" && m.Phase != "kicking" {
					return errConflict
				}
				var busy bool
				if e = t.QueryRow("SELECT EXISTS(SELECT 1 FROM scheduled_jobs WHERE chat=? AND uid=? AND kind='review' AND status IN('wait','running','sending'))", p.Chat, p.UID).Scan(&busy); e != nil || busy {
					return errConflict
				}
				ev := Event{Chat: p.Chat, UID: p.UID, Kind: "review", Generation: m.Revision, Phase: m.Phase, SID: m.SID}
				if e = queue(t, ev, now()); e != nil {
					return e
				}
				if e = t.QueryRow("SELECT LAST_INSERT_ID()").Scan(&reviewID); e != nil {
					return e
				}
			case "close":
				if err := closeReview(t, p.ID, p.Chat); err != nil {
					return err
				}
			default:
				return errConflict
			}
			if reviewID > 0 {
				p.ID = reviewID
			}
			if p.ID > 0 {
				action += " " + strconv.FormatInt(p.ID, 10)
			}
			_, err := t.Exec("INSERT INTO audit_logs(username,action,chat,uid,created,batch_id,targets,details) VALUES(?,?,?,?,?,NULLIF(?,''),?,?)", sess.Username, action, p.Chat, p.UID, now(), batchID, targets, details)
			return err
		})
		if err != nil {
			if errors.Is(err, errVersion) || errors.Is(err, errSensitive) {
				http.Error(w, err.Error(), 409)
				return
			}
			http.Error(w, "操作未完成，请核对数据", 409)
			return
		}
		if reviewID > 0 {
			respond(w, Params{"job": reviewID})
			return
		}
		if offline {
			respond(w, Params{"offline": true})
			return
		}
		respond(w, true)
	})
	r.Handle("/*", http.FileServerFS(site))
	return r
}

func memberVersion(m State) string {
	return strconv.FormatInt(m.Revision, 10)
}

func closeReview(t *sql.Tx, id, chat int64) error {
	var raw []byte
	var kind string
	if err := t.QueryRow("SELECT kind,payload FROM scheduled_jobs WHERE id=? AND chat=? AND status='review' FOR UPDATE", id, chat).Scan(&kind, &raw); err != nil {
		return err
	}
	var j Job
	j.ID = id
	if err := json.Unmarshal(raw, &j.Event); err != nil {
		return err
	}
	if j.Kind == kind && chat < 0 {
		if err := flagReviewTx(context.Background(), t, j); err != nil {
			return err
		}
	}
	// Keep the outcome on this round, not the submitted answer. Both changes
	// must be visible together to a racing timeout on the group worker.
	if _, err := t.Exec(`UPDATE verification_sessions v JOIN scheduled_jobs j ON `+timelySubmission+`
 SET v.submission_failed=TRUE
 WHERE j.id=? AND j.chat=? AND j.status='review' AND v.ended=0 AND v.deadline>0`, id, chat); err != nil {
		return err
	}
	res, err := t.Exec("UPDATE scheduled_jobs SET status='done',note='人工核对完毕',updated=?,payload=JSON_OBJECT() WHERE id=? AND chat=? AND status='review'", now(), id, chat)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return errConflict
	}
	return nil
}

// An unreachable group can only be disabled. Preserve existing restrictions
// for human review instead of scheduling remote actions on the next rejoin.
func disableOffline(t *sql.Tx, chat int64, rules Rules, status string) error {
	var existing int64
	if err := t.QueryRow("SELECT chat FROM managed_groups WHERE chat=? FOR UPDATE", chat).Scan(&existing); err != nil {
		return err
	}
	if status != "left" && status != "kicked" {
		status = "unknown"
	}
	if _, err := t.Exec("UPDATE bot_chats SET state=?,stamp=GREATEST(stamp,?) WHERE chat=?", status, now(), chat); err != nil {
		return err
	}
	if _, err := t.Exec("UPDATE managed_groups SET revision=revision+1,rules=?, active_after=-1 WHERE chat=?", encode(rules), chat); err != nil {
		return err
	}
	if _, err := t.Exec("UPDATE applications SET status='check',processing=0 WHERE chat=? AND (processing<>0 OR status IN ('approve','decline'))", chat); err != nil {
		return err
	}
	if _, err := t.Exec("UPDATE tickets SET status='skipped',completed_at=?,failure_reason='已离线停用' WHERE chat=? AND status='queued'", now(), chat); err != nil {
		return err
	}
	// Keep membership observations and local housekeeping, but never replay a
	// queued moderation command or start a stale verification on rejoining.
	if _, err := t.Exec(`UPDATE scheduled_jobs SET status=IF(kind='join','review','done'),
      kind=IF(kind='join','seen_join',kind),note='已离线停用',updated=?,payload=JSON_OBJECT()
      WHERE chat=? AND kind NOT IN ('leave','external','expire','migrate') AND status IN ('wait','running')`, now(), chat); err != nil {
		return err
	}
	if _, err := t.Exec("DELETE p FROM verification_prompts p JOIN verification_sessions s ON s.sid=p.sid WHERE s.chat=? AND s.ended=0", chat); err != nil {
		return err
	}
	if _, err := t.Exec("UPDATE verification_sessions SET ended=? WHERE chat=? AND ended=0", now(), chat); err != nil {
		return err
	}
	_, err := t.Exec(`UPDATE members SET revision=revision+1,review_from=phase,phase='review',sid=''
      WHERE chat=? AND phase<>'review' AND (phase IN ('held','pending','unlocking','kicking') OR owned=0)`, chat)
	return err
}

func (s *Service) inspect(ctx context.Context, chat int64) (Chat, Member, error) {
	var c Chat
	if chat >= 0 {
		return c, Member{}, errConflict
	}
	if err := s.api.call(ctx, "getChat", Params{"chat_id": chat}, &c); err != nil {
		return c, Member{}, err
	}
	if c.ID != chat || c.Type != "group" && c.Type != "supergroup" {
		return c, Member{}, errConflict
	}
	m, err := s.api.member(ctx, chat, s.bot.ID)
	return c, m, err
}

const pendingSQL = "SELECT COUNT(*) FROM members WHERE chat=? AND phase IN ('held','pending','unlocking','kicking')"

var views = map[string]string{
	"history":      "SELECT id,chat,username,rules,created FROM rule_history ORDER BY id DESC",
	"alerts":       "SELECT chat,reason,created FROM alerts ORDER BY id DESC",
	"activity":     "SELECT chat,day_id*86400-28800 AS created,messages,active_users,joins,departures,passes FROM activity_days ORDER BY day_id DESC,chat DESC",
	"ranking":      "SELECT chat,uid,day_id*86400-28800 AS created,messages FROM activity ORDER BY day_id DESC,messages DESC,chat,uid",
	"invites":      "SELECT chat,source,day_id*86400-28800 AS created,joins FROM invitations ORDER BY day_id DESC,joins DESC,chat,source",
	"violations":   "SELECT chat,reason,amount,day_id*86400-28800 AS created FROM violation_days ORDER BY day_id DESC,amount DESC,chat,reason",
	"applications": "SELECT chat,uid,seq AS id,IF(processing>0,'processing',status) AS status,created,deadline FROM (SELECT * FROM applications WHERE current_round=1) current_app ORDER BY created DESC,seq DESC",
	"tickets":      "SELECT id,chat,uid,actor,kind,msg,detail,requested_action,job_id,status,failure_reason,completed_at,created FROM tickets ORDER BY id DESC",
	"overview": `SELECT (SELECT COUNT(*) FROM managed_groups) managed,
 (SELECT COUNT(*) FROM members WHERE phase='review') review,
 (SELECT COUNT(*) FROM members WHERE phase IN('pending','held')) waiting,
 (SELECT COUNT(*) FROM members WHERE manual_until>UNIX_TIMESTAMP()) muted,
 (SELECT COUNT(*) FROM scheduled_jobs WHERE status='review') failed,
 (SELECT COUNT(*) FROM scheduled_jobs WHERE status='wait' AND due<=UNIX_TIMESTAMP()) queued,
 (SELECT COALESCE(MAX(UNIX_TIMESTAMP()-due),0) FROM scheduled_jobs WHERE status='wait' AND due<=UNIX_TIMESTAMP()) AS queue_lag,
 COALESCE((SELECT amount FROM daily_metrics WHERE day_id=FLOOR((UNIX_TIMESTAMP()+28800)/86400) AND event_type='today_join'),0) today_join,
 COALESCE((SELECT amount FROM daily_metrics WHERE day_id=FLOOR((UNIX_TIMESTAMP()+28800)/86400) AND event_type='today_pass'),0) today_pass,
 COALESCE((SELECT amount FROM daily_metrics WHERE day_id=FLOOR((UNIX_TIMESTAMP()+28800)/86400) AND event_type='today_fail'),0) today_fail,
 COALESCE((SELECT amount FROM daily_metrics WHERE day_id=FLOOR((UNIX_TIMESTAMP()+28800)/86400) AND event_type='api_errors'),0) api_errors,
 (SELECT COUNT(*) FROM members WHERE phase='passed') passed`,
	"legacy":   `SELECT source_id,summary->>'$.chat' AS chat,summary->>'$.uid' AS uid,summary->>'$.action' AS action,summary->>'$.result' AS result,summary->>'$.delivery' AS delivery,summary->>'$.stamp' AS created FROM migration_map WHERE summary->>'$.type'='action' ORDER BY imported DESC,source_id`,
	"groups":   `SELECT b.chat,b.title,b.kind,b.state,g.rules,COALESCE(g.revision,0) revision,(SELECT COUNT(*) FROM members m WHERE m.chat=b.chat AND m.phase IN ('held','pending','unlocking','kicking')) AS pending FROM bot_chats b LEFT JOIN managed_groups g ON g.chat=b.chat ORDER BY b.stamp DESC,b.chat`,
	"warnings": "SELECT chat,uid,actor,reason,created,expires,revoked FROM warnings ORDER BY job DESC",
	"lists":    "SELECT chat,uid,policy,reason,expires FROM access_list ORDER BY chat,uid",
	"raids":    "SELECT chat,level_no,expires FROM raids ORDER BY expires DESC",
	"hits":     "SELECT chat,uid,msg,reason,decision,created FROM guard_hits ORDER BY created DESC,chat,msg",
	"members": `SELECT chat,uid,name,phase,review_from,manual_until,stamp,CAST(revision AS CHAR) AS version,COALESCE(c.username,p.handle) AS username,c.live,c.reason,c.checked,c.failures,c.last_attempt,c.next_check,p.joined_at,p.verified_at,IF(manual_until>UNIX_TIMESTAMP(),'手动',IF(owned=0,'长期限制记录',IF(owned>UNIX_TIMESTAMP(),'定时限制记录',''))) AS restriction, GREATEST(0,CAST(manual_until AS SIGNED)-CAST(UNIX_TIMESTAMP() AS SIGNED)) AS remaining,
 IF(a.expires=0 OR a.expires>UNIX_TIMESTAMP(),a.policy,NULL) AS policy,
 (SELECT COUNT(*) FROM warnings w WHERE w.chat=members.chat AND w.uid=members.uid AND w.revoked=0 AND w.expires>UNIX_TIMESTAMP()) AS warn_count,
 (SELECT MAX(w.created) FROM warnings w WHERE w.chat=members.chat AND w.uid=members.uid) AS last_warning
 FROM members FORCE INDEX (member_list)
 LEFT JOIN member_checks c USING(chat,uid)
 LEFT JOIN member_profiles p USING(chat,uid)
 LEFT JOIN access_list a USING(chat,uid) ORDER BY needs_review DESC,stamp DESC,chat DESC,uid DESC`,
	"jobs":       "SELECT id,chat,uid,kind,status,attempts,note,due,batch_id,archived_at,IF(status='review',payload->>'$.IntendedUntil',NULL) AS intended_until FROM scheduled_jobs FORCE INDEX (job_list) ORDER BY needs_review DESC,id DESC",
	"actions":    "SELECT job,chat,uid,actor,action,result,created FROM moderation_actions ORDER BY job DESC",
	"deliveries": "SELECT job,chat,msg,status,created FROM message_deliveries ORDER BY job DESC",
	"audit":      "SELECT username,action,chat,uid,batch_id,CAST(targets AS CHAR) AS targets,CAST(details AS CHAR) AS details,created FROM audit_logs ORDER BY id DESC",
	"admins":     "SELECT username,access_role,CAST(scope_ids AS CHAR) AS scope_ids,IF(totp='','未启用','已启用') AS otp FROM admin_users ORDER BY username",
}

func (s *Service) scopedList(r *http.Request, acl access) ([]Params, error) {
	view := strings.TrimPrefix(r.URL.Path, "/api/")
	if !acl.canRead(view) {
		return nil, errConflict
	}
	query, ok := views[view]
	var clauses []string
	if !ok {
		return nil, errConflict
	}
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	args := []any{}
	cursor := r.URL.Query().Get("before")
	if cursor != "" {
		var values []int64
		if json.Unmarshal([]byte(cursor), &values) != nil {
			return nil, errConflict
		}
		switch {
		case (view == "actions" || view == "deliveries" || view == "tickets" || view == "history") && len(values) == 1:
			column := "id"
			if view == "actions" || view == "deliveries" {
				column = "job"
			}
			clauses = append(clauses, column+"<?")
			args = append(args, values[0])
		case r.URL.Path == "/api/jobs" && len(values) == 2:
			clauses = append(clauses, "(needs_review<? OR (needs_review=? AND id<?))")
			args = []any{values[0], values[0], values[1]}
		case r.URL.Path == "/api/members" && len(values) == 4:
			clauses = append(clauses, "(needs_review<? OR (needs_review=? AND (stamp<? OR (stamp=? AND (chat<? OR (chat=? AND uid<?))))))")
			args = []any{values[0], values[0], values[1], values[1], values[2], values[2], values[3]}
		default:
			return nil, errConflict
		}
		page = 1
	}
	if acl.role != "owner" {
		if view == "overview" {
			query = acl.overview()
		} else {
			field := "chat"
			if view == "groups" {
				field = "b.chat"
			}
			clauses = append(clauses, field+acl.scope())
		}
	}
	if term := strings.TrimSpace(r.URL.Query().Get("q")); term != "" {
		fields := map[string]string{"members": "chat,uid,name,phase,review_from,c.username,p.handle,c.live,c.reason", "jobs": "id,chat,uid,kind,status,note,batch_id", "groups": "b.chat,b.title,b.state", "hits": "chat,uid,reason,decision", "actions": "chat,uid,actor,action,result", "audit": "chat,uid,username,action,batch_id,targets", "deliveries": "job,chat,msg,status"}[strings.TrimPrefix(r.URL.Path, "/api/")]
		if fields == "" || len(term) > 240 {
			return nil, errConflict
		}
		if _, e := hex.DecodeString(term); e == nil && len(term) == 32 && (view == "jobs" || view == "audit") {
			clauses = append(clauses, "batch_id=?")
			args = append(args, term)
			query = strings.Replace(query, " FORCE INDEX (job_list)", "", 1)
		} else if expr, params := numericSearch(view, term); expr != "" {
			query = strings.Replace(query, " FORCE INDEX (job_list)", "", 1)
			query = strings.Replace(query, " FORCE INDEX (member_list)", "", 1)
			clauses = append(clauses, expr)
			args = append(args, params...)
		} else {
			clauses = append(clauses, "LOCATE(LOWER(?),LOWER(CONCAT_WS(' ', "+fields+")))>0")
			args = append(args, term)
		}
	}
	dateField := map[string]string{"members": "stamp", "jobs": "due", "actions": "created", "audit": "created", "hits": "created", "deliveries": "created", "warnings": "created", "tickets": "created", "applications": "created", "alerts": "created", "history": "created", "activity": "day_id", "ranking": "day_id", "invites": "day_id", "violations": "day_id"}[view]
	if dateField != "" {
		for _, limit := range []struct{ key, sign string }{{"since", ">="}, {"until", "<"}} {
			raw := r.URL.Query().Get(limit.key)
			if raw == "" {
				continue
			}
			v, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || v <= 0 {
				return nil, errConflict
			}
			clauses = append(clauses, dateField+limit.sign+"?")
			if dateField == "day_id" {
				if limit.sign == "<" {
					v = dayID(v-1) + 1
				} else {
					v = dayID(v)
				}
			}
			args = append(args, v)
		}
	}
	if len(clauses) > 0 {
		idx := strings.LastIndex(query, " ORDER BY ")
		if idx < 0 {
			return nil, errConflict
		}
		query = query[:idx] + " WHERE " + strings.Join(clauses, " AND ") + query[idx:]
	}
	args = append(args, max(0, min(page-1, 100000))*50)
	rows, err := s.db.QueryContext(r.Context(), query+" LIMIT 50 OFFSET ?", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	names, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	result := []Params{}
	for rows.Next() {
		data := make([]any, len(names))
		ptr := make([]any, len(names))
		for i := range data {
			ptr[i] = &data[i]
		}
		if err = rows.Scan(ptr...); err != nil {
			return nil, err
		}
		item := Params{}
		for i, v := range data {
			if b, ok := v.([]byte); ok {
				if names[i] == "rules" {
					v = json.RawMessage(b)
				} else {
					v = string(b)
				}
			}
			item[names[i]] = v
		}
		result = append(result, item)
	}
	return result, rows.Err()
}
