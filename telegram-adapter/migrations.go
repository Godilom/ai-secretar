package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const telegramApplicationID = 0x41495354 // AIST

type adapterMigration struct {
	name  string
	apply func(context.Context, *sql.Tx) error
}

var adapterMigrations = []adapterMigration{
	{"initial isolated telegram adapter schema", migrateAdapterV1},
}

func openAdapterDatabase(ctx context.Context, path string) (*sql.DB, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	uriPath := filepath.ToSlash(absolute)
	if !strings.HasPrefix(uriPath, "/") {
		uriPath = "/" + uriPath
	}
	uri := url.URL{Scheme: "file", Path: uriPath}
	query := url.Values{
		"_pragma": {"busy_timeout(5000)", "foreign_keys(1)", "journal_mode(WAL)"},
		"_txlock": {"immediate"},
	}
	uri.RawQuery = query.Encode()

	database, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, err
	}
	database.SetMaxOpenConns(1)
	if err := migrateAdapter(ctx, database, adapterMigrations); err != nil {
		database.Close()
		return nil, err
	}
	return database, nil
}

func migrateAdapter(ctx context.Context, db *sql.DB, migrations []adapterMigration) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var version int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version < 0 || version > len(migrations) {
		return fmt.Errorf("unsupported telegram adapter schema version %d (maximum %d)", version, len(migrations))
	}
	var appID int
	if err := tx.QueryRowContext(ctx, "PRAGMA application_id").Scan(&appID); err != nil {
		return err
	}
	if appID != 0 && appID != telegramApplicationID {
		return errors.New("SQLite file is not a telegram-adapter database")
	}
	if appID == 0 {
		if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA application_id = %d", telegramApplicationID)); err != nil {
			return err
		}
	}
	for version < len(migrations) {
		m := migrations[version]
		if err := m.apply(ctx, tx); err != nil {
			return fmt.Errorf("telegram adapter migration %d (%s): %w", version+1, m.name, err)
		}
		version++
		if _, err := tx.ExecContext(ctx, "PRAGMA user_version = "+strconv.Itoa(version)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func migrateAdapterV1(ctx context.Context, tx *sql.Tx) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS adapter_state (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL,
			updated_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS adapter_bindings (
			binding_id TEXT PRIMARY KEY,
			telegram_user_id INTEGER NOT NULL UNIQUE,
			telegram_chat_id INTEGER NOT NULL UNIQUE,
			owner_login TEXT NOT NULL DEFAULT '',
			language TEXT NOT NULL DEFAULT 'ru',
			timezone TEXT NOT NULL DEFAULT 'Europe/Moscow',
			outbox_cursor INTEGER NOT NULL DEFAULT 0,
			active INTEGER NOT NULL DEFAULT 1,
			updated_at INTEGER NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_adapter_bindings_active ON adapter_bindings(active, telegram_chat_id)`,
		`CREATE TABLE IF NOT EXISTS telegram_updates (
			update_id INTEGER PRIMARY KEY,
			chat_id INTEGER NOT NULL DEFAULT 0,
			user_id INTEGER NOT NULL DEFAULT 0,
			kind TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'processed',
			processed_at INTEGER NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_telegram_updates_time ON telegram_updates(processed_at)`,
		`CREATE TABLE IF NOT EXISTS notification_deliveries (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			binding_id TEXT NOT NULL,
			core_event_id INTEGER NOT NULL,
			event_uuid TEXT NOT NULL DEFAULT '',
			chat_id INTEGER NOT NULL,
			text TEXT NOT NULL,
			buttons_json TEXT NOT NULL DEFAULT '[]',
			status TEXT NOT NULL DEFAULT 'pending',
			attempts INTEGER NOT NULL DEFAULT 0,
			next_attempt_at INTEGER NOT NULL DEFAULT 0,
			last_error TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL,
			UNIQUE(binding_id, core_event_id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_notif_deliveries_due ON notification_deliveries(status, next_attempt_at, id)`,
		`CREATE INDEX IF NOT EXISTS idx_notif_deliveries_binding ON notification_deliveries(binding_id, id DESC)`,
		`CREATE TABLE IF NOT EXISTS delivery_attempts (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			delivery_id INTEGER NOT NULL REFERENCES notification_deliveries(id) ON DELETE CASCADE,
			attempt_no INTEGER NOT NULL,
			started_at INTEGER NOT NULL,
			finished_at INTEGER NOT NULL,
			outcome TEXT NOT NULL,
			error_code TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE TABLE IF NOT EXISTS callback_tokens (
			token TEXT PRIMARY KEY,
			binding_id TEXT NOT NULL,
			telegram_user_id INTEGER NOT NULL,
			telegram_chat_id INTEGER NOT NULL,
			action TEXT NOT NULL,
			payload_json TEXT NOT NULL DEFAULT '{}',
			expires_at INTEGER NOT NULL,
			consumed_at INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE INDEX IF NOT EXISTS idx_callback_tokens_exp ON callback_tokens(expires_at)`,
	}
	for _, s := range stmts {
		if _, err := tx.ExecContext(ctx, s); err != nil {
			return err
		}
	}
	return nil
}

func pruneAdapterHistory(ctx context.Context, db *sql.DB, now time.Time) error {
	nowUnix := now.Unix()
	cutoff := now.Add(-30 * 24 * time.Hour).Unix()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM callback_tokens WHERE expires_at < ? OR (consumed_at > 0 AND consumed_at < ?)`, nowUnix-3600, nowUnix-3600); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM telegram_updates WHERE processed_at < ? AND update_id < COALESCE((SELECT MAX(update_id) - 10000 FROM telegram_updates), 0)`, cutoff); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM notification_deliveries WHERE status IN ('sent','dead') AND updated_at < ?`, cutoff); err != nil {
		return err
	}
	// Cap retained delivery history per binding to 2000 rows so SQLite cannot grow unbounded.
	if _, err := tx.ExecContext(ctx, `DELETE FROM notification_deliveries WHERE id IN (
		SELECT id FROM (
			SELECT id, row_number() OVER (PARTITION BY binding_id ORDER BY id DESC) AS rn
			FROM notification_deliveries
			WHERE status IN ('sent','dead')
		) WHERE rn > 2000
	)`); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	_, _ = db.ExecContext(ctx, `PRAGMA wal_checkpoint(PASSIVE)`)
	return nil
}
