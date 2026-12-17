package groups

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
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
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil || cfg.DBName != "tg_groups" && cfg.DBName != "tg_groups_test" || cfg.User == "" || cfg.User == "root" {
		return nil, errors.New("use a dedicated tg_groups account and schema")
	}
	cfg.Timeout = 5 * time.Second
	cfg.ReadTimeout = 5 * time.Second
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
	db, err := openDB(os.Getenv("DB_DSN"))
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
	s := &Service{db: db, observe: os.Getenv("BOT_MODE") != "active", local: os.Getenv("LOCAL_HTTP") == "1", login: make(chan struct{}, 1),
		api: Client{"https://api.telegram.org/bot" + token + "/", &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}}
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
	if !s.observe {
		if err = s.recoverJobs(ctx, 0); err != nil {
			return err
		}
		if err = s.api.call(ctx, "setMyCommands", Params{"commands": []Params{{"command": "verify", "description": "入群验证与补验"}, {"command": "help", "description": "群管理帮助"}}}, nil); err != nil {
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
	}
	slog.Info("started", "bot", s.bot.Username, "observe", s.observe, "address", addr)
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return server.Close()
		case err = <-ready:
			return err
		case <-tick.C:
			if conn.PingContext(ctx) != nil {
				server.Close()
				return errors.New("lost database lock")
			}
		}
	}
}

// A zero cutoff means startup, when no worker is still running.
// At runtime quarantine only stalled jobs, without replaying a possible mutation.
func (s *Service) recoverJobs(ctx context.Context, cutoff int64) error {
	var changed int64
	err := transact(ctx, s.db, func(t *sql.Tx) error {
		for _, q := range []string{
			"UPDATE moderation_actions a JOIN scheduled_jobs j ON j.id=a.job SET a.result='unknown' WHERE j.status IN ('sending','review') AND a.result='sending' AND (?=0 OR j.updated<?)",
			"UPDATE message_deliveries d JOIN scheduled_jobs j ON j.id=d.job SET d.status='unknown' WHERE j.status IN ('sending','review') AND d.status='sending' AND (?=0 OR j.updated<?)",
		} {
			if _, err := t.Exec(q, cutoff, cutoff); err != nil {
				return err
			}
		}
		res, err := t.Exec(`UPDATE scheduled_jobs SET note=IF(status='running' AND ?=0,'任务已恢复','任务中断，请核对实际结果'),
			status=IF(status='running' AND ?=0,'wait','review')
			WHERE status IN('running','sending') AND (?=0 OR updated<?)`, cutoff, cutoff, cutoff, cutoff)
		if err != nil {
			return err
		}
		changed, err = res.RowsAffected()
		return err
	})
	if err != nil || cutoff != 0 && changed == 0 {
		return err
	}
	// Close each page before acquiring a chat lock or using another connection.
	var after int64
	for {
		rows, err := s.db.QueryContext(ctx, `SELECT id,payload FROM scheduled_jobs WHERE id>? AND status='review'
			AND kind IN('join','ask','cancel','unlock','kick','timeout','release') ORDER BY id LIMIT 100`, after)
		if err != nil {
			return err
		}
		var jobs []Job
		for rows.Next() {
			var j Job
			var payload []byte
			if err = rows.Scan(&j.ID, &payload); err == nil {
				err = json.Unmarshal(payload, &j.Event)
			}
			if err != nil {
				rows.Close()
				return err
			}
			jobs = append(jobs, j)
		}
		rows.Close()
		if err = rows.Err(); err != nil {
			return err
		}
		for _, j := range jobs {
			after = j.ID
			if j.Chat >= 0 || j.UID <= 0 {
				continue
			}
			lock := s.lock(j.Chat)
			lock.Lock()
			err = s.flagReview(ctx, j)
			lock.Unlock()
			if err != nil {
				return err
			}
		}
		if len(jobs) < 100 {
			return nil
		}
	}
}
