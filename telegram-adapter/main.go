package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/joho/godotenv"
)

type AdapterConfig struct {
	ListenAddr  string
	DBPath      string
	CoreURL     string
	ServiceKey  string
	BotToken    string
	BotAPIBase  string
	WebAppURL   string
	Proxy       ProxyConfig
	PollTimeout int
}

func loadAdapterConfig() (AdapterConfig, error) {
	addr := strings.TrimSpace(os.Getenv("TELEGRAM_ADAPTER_ADDR"))
	if addr == "" {
		addr = "127.0.0.1:8096"
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil || (host != "127.0.0.1" && host != "::1" && !(os.Getenv("SECRETARY_CONTAINER") == "1" && host == "0.0.0.0")) {
		return AdapterConfig{}, errors.New("TELEGRAM_ADAPTER_ADDR must bind to loopback outside container")
	}
	dbPath := strings.TrimSpace(os.Getenv("TELEGRAM_DB"))
	if dbPath == "" {
		dbPath = "telegram.db"
	}
	if _, err := os.Lstat(filepath.Join(filepath.Dir(dbPath), "restore.offline")); !os.IsNotExist(err) {
		return AdapterConfig{}, errors.New("offline recovery: Telegram polling blocked")
	}
	coreURL := strings.TrimSpace(os.Getenv("CORE_URL"))
	if coreURL == "" {
		coreURL = "http://127.0.0.1:8080"
	}
	if u, err := url.Parse(coreURL); err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return AdapterConfig{}, errors.New("CORE_URL must be an HTTP(S) URL without credentials")
	}
	serviceKey := strings.TrimSpace(os.Getenv("TELEGRAM_SERVICE_KEY"))
	if len(serviceKey) < 32 {
		return AdapterConfig{}, errors.New("TELEGRAM_SERVICE_KEY must be at least 32 characters")
	}
	botToken := strings.TrimSpace(os.Getenv("TELEGRAM_BOT_TOKEN"))
	if botToken == "" {
		return AdapterConfig{}, errors.New("TELEGRAM_BOT_TOKEN is required")
	}
	apiBase := strings.TrimSpace(os.Getenv("TELEGRAM_API_BASE_URL"))
	if apiBase == "" {
		apiBase = "https://api.telegram.org"
	}
	if u, err := url.Parse(apiBase); err != nil || (u.Scheme != "https" && !net.ParseIP(u.Hostname()).IsLoopback()) || u.Hostname() == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return AdapterConfig{}, errors.New("TELEGRAM_API_BASE_URL must be a valid HTTP(S) URL")
	}
	proxyCfg, err := ParseProxyConfig(
		os.Getenv("TELEGRAM_PROXY_MODE"),
		os.Getenv("TELEGRAM_PROXY_URL"),
		os.Getenv("TELEGRAM_PROXY_CA_FILE"),
	)
	if err != nil {
		return AdapterConfig{}, err
	}
	return AdapterConfig{
		ListenAddr:  addr,
		DBPath:      dbPath,
		CoreURL:     coreURL,
		ServiceKey:  serviceKey,
		BotToken:    botToken,
		BotAPIBase:  apiBase,
		WebAppURL:   strings.TrimSpace(os.Getenv("PUBLIC_HTTPS_ORIGIN")),
		Proxy:       proxyCfg,
		PollTimeout: 20,
	}, nil
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "migrate-db" {
		if len(os.Args) != 3 {
			log.Fatal("usage: migrate-db <sqlite path>")
		}
		db, err := openAdapterDatabase(context.Background(), os.Args[2])
		if err != nil {
			log.Fatal(err)
		}
		_ = db.Close()
		fmt.Println("telegram-adapter schema=1")
		return
	}
	if os.Getenv("SECRETARY_MANAGED") != "1" {
		if err := godotenv.Load(); err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Fatal("invalid local .env")
		}
	}
	if err := runAdapter(); err != nil {
		log.Fatal(err)
	}
}

func runAdapter() error {
	cfg, err := loadAdapterConfig()
	if err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	watchStopFile(ctx, cancel)

	db, err := openAdapterDatabase(ctx, cfg.DBPath)
	if err != nil {
		return err
	}
	defer db.Close()

	coreClient := NewCoreClient(cfg.CoreURL, cfg.ServiceKey)
	tgClient, err := NewTelegramClient(cfg.BotAPIBase, cfg.BotToken, cfg.Proxy, time.Duration(cfg.PollTimeout+15)*time.Second)
	if err != nil {
		return err
	}

	log.Printf("telegram-adapter starting addr=%s proxy=%s", cfg.ListenAddr, cfg.Proxy.RedactedURL())

	bot := &BotHandler{
		DB:        db,
		Core:      coreClient,
		Telegram:  tgClient,
		WebAppURL: cfg.WebAppURL,
	}
	outbox := &OutboxWorker{
		DB:       db,
		Core:     coreClient,
		Telegram: tgClient,
	}

	// Best-effort initial getMe; do not crash if Telegram/proxy is temporarily down.
	initCtx, initCancel := context.WithTimeout(ctx, 10*time.Second)
	if me, err := tgClient.GetMe(initCtx); err == nil && me.Username != "" {
		bot.BotUsername = me.Username
		_, _ = db.ExecContext(initCtx, `INSERT INTO adapter_state(key,value,updated_at) VALUES('bot_username',?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`, me.Username, time.Now().Unix())
		log.Printf("telegram-adapter connected as @%s via %s", me.Username, cfg.Proxy.RedactedURL())
	} else if err != nil {
		log.Print("telegram-adapter initial getMe deferred")
	}
	initCancel()

	// HTTP health/readiness/operator diagnostics server (never exposes secrets).
	var pollingStopped atomic.Bool
	mux := http.NewServeMux()
	mux.HandleFunc("GET /livez", func(w http.ResponseWriter, r *http.Request) {
		writeAdapterJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		var ok int
		if err := db.QueryRowContext(r.Context(), `SELECT 1 FROM sqlite_schema LIMIT 1`).Scan(&ok); err != nil {
			writeAdapterJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable"})
			return
		}
		writeAdapterJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /diag", func(w http.ResponseWriter, r *http.Request) {
		healthy, botUser, lastErr, lastCheck := tgClient.HealthSnapshot()
		var activeBindings, pendingNotifs, deadNotifs, unknownNotifs int
		_ = db.QueryRowContext(r.Context(), `SELECT count(*) FROM adapter_bindings WHERE active=1`).Scan(&activeBindings)
		_ = db.QueryRowContext(r.Context(), `SELECT count(*) FROM notification_deliveries WHERE status='pending'`).Scan(&pendingNotifs)
		_ = db.QueryRowContext(r.Context(), `SELECT count(*) FROM notification_deliveries WHERE status='dead'`).Scan(&deadNotifs)
		_ = db.QueryRowContext(r.Context(), `SELECT count(*) FROM notification_deliveries WHERE status='unknown'`).Scan(&unknownNotifs)
		writeAdapterJSON(w, http.StatusOK, map[string]any{
			"status":                "ok",
			"proxy_mode":            cfg.Proxy.Mode,
			"proxy_target":          cfg.Proxy.RedactedURL(),
			"telegram_reachable":    healthy,
			"polling_stopped":       pollingStopped.Load(),
			"bot_username":          botUser,
			"last_telegram_error":   lastErr,
			"last_telegram_check":   lastCheck.Format(time.RFC3339),
			"active_bindings":       activeBindings,
			"pending_notifications": pendingNotifs,
			"dead_notifications":    deadNotifs,
			"unknown_notifications": unknownNotifs,
		})
	})

	srv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	listener, err := net.Listen("tcp", cfg.ListenAddr)
	if err != nil {
		return err
	}

	// Background loop 1: Telegram long-polling with exponential backoff & retry_after.
	var pollerGuard atomic.Bool
	var loops sync.WaitGroup
	loops.Go(func() {
		defer pollingStopped.Store(true)
		runSingleUpdatePoller(ctx, &pollerGuard, db, tgClient, bot, cfg.PollTimeout)
	})

	// Background loop 2: Core outbox sync & notification delivery worker + SQLite retention.
	loops.Go(func() { runOutboxLoop(ctx, db, outbox) })
	// Stop both SQLite users before closing their database, including on Serve error.
	defer func() {
		cancel()
		loops.Wait()
	}()

	serveErr := make(chan error, 1)
	go func() {
		serveErr <- srv.Serve(listener)
	}()

	select {
	case err := <-serveErr:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		log.Print("telegram-adapter shutting down gracefully")
		shCtx, shCancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer shCancel()
		_ = srv.Shutdown(shCtx)
		return nil
	}
}

// runSingleUpdatePoller guarantees at most one active getUpdates loop per adapter instance.
func runSingleUpdatePoller(ctx context.Context, guard *atomic.Bool, db *sql.DB, tg *TelegramClient, bot *BotHandler, pollTimeout int) bool {
	if guard != nil && !guard.CompareAndSwap(false, true) {
		log.Print("telegram duplicate polling loop prevented")
		return false
	}
	if guard != nil {
		defer guard.Store(false)
	}
	runUpdatePoller(ctx, db, tg, bot, pollTimeout)
	return true
}

func runUpdatePoller(ctx context.Context, db *sql.DB, tg *TelegramClient, bot *BotHandler, pollTimeout int) {
	var offset int64
	var raw string
	if err := db.QueryRowContext(ctx, `SELECT value FROM adapter_state WHERE key='last_update_offset'`).Scan(&raw); err == nil {
		offset, _ = strconv.ParseInt(raw, 10, 64)
	}
	failStreak := 0
	for ctx.Err() == nil {
		updates, err := tg.GetUpdates(ctx, offset, pollTimeout)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			failStreak++
			retryAfter := 0
			var te TGAPIError
			if errors.As(err, &te) {
				if te.StatusCode == 409 {
					log.Print("telegram polling stopped: conflict 409")
					return
				}
				retryAfter = te.RetryAfter
			}
			delay := backoffWithJitter(failStreak, retryAfter)
			log.Printf("telegram getUpdates error (attempt=%d, next=%s, code=%d)", failStreak, delay, te.StatusCode)
			if !waitCtx(ctx, delay) {
				return
			}
			continue
		}
		failStreak = 0
		for _, u := range updates {
			if u.UpdateID < offset {
				continue
			}
			if err := bot.HandleUpdate(ctx, u); err != nil {
				log.Print("telegram update processing interrupted")
				if !waitCtx(ctx, time.Second) {
					return
				}
				break
			}
			next := u.UpdateID + 1
			if _, err = db.ExecContext(ctx, `INSERT INTO adapter_state(key,value,updated_at) VALUES('last_update_offset',?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`,
				strconv.FormatInt(next, 10), time.Now().Unix()); err != nil {
				if !waitCtx(ctx, time.Second) {
					return
				}
				break
			}
			offset = next
		}
	}
}

func runOutboxLoop(ctx context.Context, db *sql.DB, outbox *OutboxWorker) {
	syncTicker := time.NewTicker(10 * time.Second)
	pollTicker := time.NewTicker(2 * time.Second)
	pruneTicker := time.NewTicker(5 * time.Minute)
	defer syncTicker.Stop()
	defer pollTicker.Stop()
	defer pruneTicker.Stop()

	_ = outbox.SyncBindings(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-syncTicker.C:
			if err := outbox.SyncBindings(ctx); err != nil && ctx.Err() == nil {
				log.Printf("telegram binding sync deferred: %v", err)
			}
		case <-pollTicker.C:
			if err := outbox.PollOnce(ctx); err != nil && ctx.Err() == nil {
				log.Printf("telegram outbox poll deferred: %v", err)
			}
			if err := outbox.DeliverPending(ctx); err != nil && ctx.Err() == nil {
				log.Printf("telegram delivery cycle error: %v", err)
			}
		case <-pruneTicker.C:
			if err := pruneAdapterHistory(ctx, db, time.Now()); err != nil && ctx.Err() == nil {
				log.Printf("telegram retention prune error: %v", err)
			}
		}
	}
}

func writeAdapterJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
