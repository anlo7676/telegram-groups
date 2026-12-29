package groups

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/go-sql-driver/mysql"
	"github.com/pressly/goose/v3"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

//go:embed migrations/*.sql web/dist
var assets embed.FS

func openDB(dsn string) (*sql.DB, error) {
	return openWithTimeout(dsn, 5*time.Second)
}
func openWithTimeout(dsn string, readTimeout time.Duration) (*sql.DB, error) {
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil || cfg.User == "" || cfg.User == "root" {
		return nil, errors.New("use a dedicated database account")
	}
	if cfg.DBName != "tg_groups" && cfg.DBName != "tg_groups_test" &&
		!(cfg.DBName == "telegram-groups" && cfg.User == "telegram-groups") {
		return nil, errors.New("unsupported group database or account")
	}
	cfg.Timeout = 5 * time.Second
	cfg.ReadTimeout = readTimeout
	cfg.WriteTimeout = 5 * time.Second
	cfg.MultiStatements = false
	cfg.ParseTime = true
	cfg.AllowAllFiles = false
	db, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(10)
	db.SetMaxIdleConns(2)
	db.SetConnMaxLifetime(30 * time.Minute)
	db.SetConnMaxIdleTime(5 * time.Minute)
	return db, nil
}
func migrate(db *sql.DB) error {
	goose.SetBaseFS(assets)
	if err := goose.SetDialect("mysql"); err != nil {
		return err
	}
	return goose.Up(db, "migrations")
}

// Use only SELECT with the runtime account. Goose's version helper can
// try to create its tracking table if it cannot read it.
func checkSchema(ctx context.Context, conn *sql.Conn) error {
	files, err := fs.Glob(assets, "migrations/*.sql")
	if err != nil || len(files) == 0 {
		return errors.New("missing embedded migrations")
	}
	for _, file := range files {
		version, err := goose.NumericComponent(file)
		if err != nil {
			return err
		}
		var applied bool
		if err := conn.QueryRowContext(ctx, "SELECT is_applied FROM goose_db_version WHERE version_id=? ORDER BY id DESC LIMIT 1", version).Scan(&applied); err != nil || !applied {
			return errors.New("cannot verify " + file + ": check database access and run migrate before starting")
		}
	}
	return nil
}

func Main(ctx context.Context, args []string) error {
	if len(args) == 0 {
		args = []string{"serve"}
	}
	timeout := 5 * time.Second
	if args[0] == "migrate" {
		timeout = 30 * time.Minute
	} // Large offline index builds can take minutes.
	db, err := openWithTimeout(os.Getenv("DB_DSN"), timeout)
	if err != nil {
		return err
	}
	defer db.Close()
	if db.Ping() != nil {
		return errors.New("cannot connect to group database")
	}
	if args[0] == "admin" {
		return createAdmin(db, args[1:])
	}
	// Keep a dedicated connection throughout the process. Losing the lock stops service.
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	var locked int
	if err = conn.QueryRowContext(ctx, "SELECT GET_LOCK(CONCAT(DATABASE(),'.writer'),0)").Scan(&locked); err != nil || locked != 1 {
		return errors.New("database already in use")
	}
	switch args[0] {
	case "migrate":
		return migrate(db)
	case "import", "check", "serve":
		if err := checkSchema(ctx, conn); err != nil {
			return err
		}
		if args[0] != "serve" {
			return importLegacy(ctx, db, os.Stdin, args[0] == "import")
		}
	default:
		return errors.New("expected serve, migrate, admin, check or import")
	}
	token := os.Getenv("BOT_TOKEN")
	if !strings.Contains(token, ":") || strings.ContainsAny(token, "/ ?#") {
		return errors.New("invalid BOT_TOKEN")
	}
	s := &Service{db: db, observe: os.Getenv("BOT_MODE") != "active", local: os.Getenv("LOCAL_HTTP") == "1", login: make(chan struct{}, 3),
		api: Client{"https://api.telegram.org/bot" + token + "/", &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}}
	if err = conn.QueryRowContext(ctx, "SELECT CONNECTION_ID()").Scan(&s.writer); err != nil {
		return err
	}
	if err = s.api.call(ctx, "getMe", nil, &s.bot); err != nil {
		return err
	}
	if !s.bot.Bot || s.bot.ID <= 0 || s.bot.Username == "" {
		return errors.New("invalid bot identity")
	}
	var info struct{ URL string }
	if err = s.api.call(ctx, "getWebhookInfo", nil, &info); err != nil {
		return err
	}
	if info.URL != "" {
		return errors.New("refusing a bot with a registered webhook")
	}
	var identities int
	if err = db.QueryRow("SELECT COUNT(*) FROM polling_state WHERE bot<>?", s.bot.ID).Scan(&identities); err != nil || identities != 0 {
		return errors.New("different bot bound to this database")
	}
	if _, err = db.Exec("INSERT IGNORE INTO polling_state(bot) VALUES(?)", s.bot.ID); err != nil {
		return err
	}
	if s.observe {
		// Remember the queue boundary even if Telegram delivers no events while observing.
		if err = s.recordObservationBoundary(ctx); err != nil {
			return err
		}
	} else {
		langs, extra, e := menuConfig(os.Getenv("MENU_EXTRA_LANGUAGES"), os.Getenv("MENU_EXTRA_TARGETS"))
		if e != nil {
			return e
		}
		s.menuLanguages = langs
		if err = s.quarantinePreviousMode(ctx); err != nil {
			return err
		}
		if err = s.recoverJobs(ctx, 0); err != nil {
			return err
		}
		if err = s.reconcileObservations(ctx); err != nil {
			return err
		}
		if err = s.fence(ctx, db); err != nil {
			return err
		}
		if err = s.api.call(ctx, "setMyCommands", Params{"commands": []Params{{"command": "verify", "description": "入群验证与补验"}, {"command": "unmute", "description": "私聊申请自助解禁"}, {"command": "help", "description": "群管理帮助"}}}, nil); err != nil {
			return err
		}
		if err = s.syncMenus(ctx, extra); err != nil {
			return err
		}
	}
	addr := os.Getenv("LISTEN")
	if addr == "" {
		addr = "127.0.0.1:7100"
	}
	if s.local && !strings.HasPrefix(addr, "127.0.0.1:") {
		return errors.New("LOCAL_HTTP requires loopback")
	}
	site, err := fs.Sub(assets, "web/dist")
	if err != nil {
		return err
	}
	server := &http.Server{Addr: addr, Handler: s.routes(site), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 20 * time.Second, IdleTimeout: 45 * time.Second}
	ctx, cancel := context.WithCancel(ctx)
	var background sync.WaitGroup
	defer func() { cancel(); background.Wait() }()
	ready := make(chan error, 1)
	go func() { ready <- server.ListenAndServe() }()
	background.Go(func() { s.poll(ctx) })
	background.Go(func() { s.prune(ctx) })
	if !s.observe {
		background.Go(func() { s.dispatch(ctx) })
		background.Go(func() { s.maintenance(ctx) })
	}
	slog.Info("started", "bot", s.bot.Username, "observe", s.observe, "address", addr)
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return server.Close()
		case err = <-ready:
			return err
		case <-tick.C:
			if conn.PingContext(ctx) != nil {
				cancel()
				server.Close()
				return errors.New("lost database lock")
			}
		}
	}
}

// A zero cutoff means startup, when no worker is still running.
// At runtime quarantine only stalled jobs, without replaying a possible mutation.
func (s *Service) recoverJobs(ctx context.Context, cutoff int64) error {
	// Repair audit records from versions that could persist review separately.
	if err := transact(ctx, s.db, func(t *sql.Tx) error {
		if err := s.fence(ctx, t); err != nil {
			return err
		}
		for _, q := range []string{
			"UPDATE moderation_actions a JOIN scheduled_jobs j ON j.id=a.job SET a.result='unknown' WHERE j.status='review' AND a.result='sending'",
			"UPDATE message_deliveries d JOIN scheduled_jobs j ON j.id=d.job SET d.status='unknown' WHERE j.status='review' AND d.status='sending'",
		} {
			if _, err := t.Exec(q); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	var after int64
	for {
		var j Job
		var state string
		err := s.db.QueryRowContext(ctx, `SELECT id,chat,status FROM scheduled_jobs WHERE id>? AND (
 (status IN('running','sending') AND (?=0 OR updated<?)) OR
 (status='review' AND kind IN `+transitionKinds+` AND NOT JSON_CONTAINS_PATH(payload,'one','$.Reconciled')))
 ORDER BY id LIMIT 1`, after, cutoff, cutoff).Scan(&j.ID, &j.Chat, &state)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		after = j.ID
		l := s.lock(j.Chat)
		l.Lock()
		err = transact(ctx, s.db, func(t *sql.Tx) error {
			if err := s.fence(ctx, t); err != nil {
				return err
			}
			var raw []byte
			var updated, chat int64
			if err := t.QueryRow("SELECT status,payload,updated,chat FROM scheduled_jobs WHERE id=? FOR UPDATE", j.ID).Scan(&state, &raw, &updated, &chat); err != nil {
				return err
			}
			if chat != j.Chat || state != "review" && (state != "running" && state != "sending" || cutoff != 0 && updated >= cutoff) {
				return nil
			}
			if err := json.Unmarshal(raw, &j.Event); err != nil {
				return err
			}
			if state == "running" && cutoff == 0 {
				_, err := t.Exec("UPDATE scheduled_jobs SET status='wait',note='任务已恢复' WHERE id=?", j.ID)
				return err
			}
			for _, q := range []string{
				"UPDATE moderation_actions SET result='unknown' WHERE job=? AND result='sending'",
				"UPDATE message_deliveries SET status='unknown' WHERE job=? AND status='sending'",
			} {
				if _, err := t.Exec(q, j.ID); err != nil {
					return err
				}
			}
			if state != "review" {
				if _, err := t.Exec("UPDATE scheduled_jobs SET status='review',note='任务中断，请核对实际结果',updated=? WHERE id=?", now(), j.ID); err != nil {
					return err
				}
			}
			return flagReviewTx(ctx, t, j)
		})
		l.Unlock()
		if err != nil {
			return fmt.Errorf("recover job %d: %w", j.ID, err)
		}
	}
}

// The lock owner is a dedicated MySQL connection, independent of the pool.
func (s *Service) fence(ctx context.Context, q rowReader) error {
	if s.writer == 0 {
		return nil
	}
	var owner sql.NullInt64
	if err := q.QueryRowContext(ctx, "SELECT IS_USED_LOCK(CONCAT(DATABASE(),'.writer'))").Scan(&owner); err != nil {
		return err
	}
	if !owner.Valid || owner.Int64 != s.writer {
		return errConflict
	}
	return nil
}

func (s *Service) lockJob(j Job) func() {
	a := uint64(j.Chat) % uint64(len(s.locks))
	b := a
	if j.Kind == "migrate" {
		b = uint64(j.Other) % uint64(len(s.locks))
	}
	if a > b {
		a, b = b, a
	}
	s.locks[a].Lock()
	if a == b {
		return s.locks[a].Unlock
	}
	s.locks[b].Lock()
	return func() { s.locks[b].Unlock(); s.locks[a].Unlock() }
}

func (s *Service) recordObservationBoundary(ctx context.Context) error {
	if err := s.fence(ctx, s.db); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, "INSERT INTO settings(k,v) VALUES('observe_boundary',(SELECT COALESCE(MAX(id),0) FROM scheduled_jobs)) ON DUPLICATE KEY UPDATE v=VALUES(v)")
	return err
}

// Do not resume punishments across an interval without active enforcement.
func (s *Service) quarantinePreviousMode(ctx context.Context) error {
	return transact(ctx, s.db, func(t *sql.Tx) error {
		if err := s.fence(ctx, t); err != nil {
			return err
		}
		var boundary int64
		err := t.QueryRow("SELECT v FROM settings WHERE k='observe_boundary' FOR UPDATE").Scan(&boundary)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if _, err = t.Exec(`UPDATE scheduled_jobs SET status='review',updated=?,note='观察模式切换，旧任务需人工核对'
 WHERE id<=? AND status IN ('wait','running') AND kind IN
 ('join','mute','unmute','self_unmute','ask_unmute','del','kick','unlock','cancel','release','timeout','ask','review','cleanup','keyword','guard','mod','penalty','ticket_notice','ticket_click','custom','clean_event','batch','case_action','application','decision','ticket','bulletin','farewell')`, now(), boundary); err != nil {
			return err
		}
		if _, err = t.Exec("DELETE FROM external_mutes"); err != nil {
			return err
		}
		_, err = t.Exec("DELETE FROM settings WHERE k='observe_boundary'")
		return err
	})
}

// Apply observations once, before active workers or the admin API start.
func (s *Service) reconcileObservations(ctx context.Context) error {
	return transact(ctx, s.db, func(t *sql.Tx) error {
		if err := s.fence(ctx, t); err != nil {
			return err
		}
		rows, err := t.Query("SELECT chat,uid,MAX(due),MAX(id) FROM scheduled_jobs WHERE kind IN ('seen_join','seen_leave','seen_external') AND status='review' AND note='观察期变动，仅供核对' GROUP BY chat,uid")
		if err != nil {
			return err
		}
		var changes [][4]int64
		for rows.Next() {
			var c [4]int64
			if err := rows.Scan(&c[0], &c[1], &c[2], &c[3]); err != nil {
				rows.Close()
				return err
			}
			changes = append(changes, c)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, c := range changes {
			m, err := readState(ctx, t, c[0], c[1])
			if err != nil {
				return err
			}
			if m.Stamp <= c[2] && (m.Stamp != 0 || m.verifying() || m.Owned >= 0 || m.Phase == "review") {
				m.Stamp = c[2]
				if m.Phase != "review" {
					m.ReviewFrom = m.Phase
				}
				m.Phase = "review"
				m.Receipt = 0
				if err := m.save(t); err != nil {
					return err
				}
			}
			if _, err := t.Exec("UPDATE scheduled_jobs SET status='done',payload=JSON_OBJECT(),note='观察期成员变动，旧任务已取消',updated=? WHERE chat=? AND uid=? AND id<? AND status='wait' AND kind NOT IN ('cleanup','migrate')", now(), c[0], c[1], c[3]); err != nil {
				return err
			}
		}
		_, err = t.Exec("UPDATE scheduled_jobs SET note='观察期变动，已隔离旧任务' WHERE kind IN ('seen_join','seen_leave','seen_external') AND status='review' AND note='观察期变动，仅供核对'")
		return err
	})
}
