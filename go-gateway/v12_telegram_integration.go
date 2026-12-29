package main

import (
	"context"
	"database/sql"
)

func migrateTelegramIntegration(ctx context.Context, tx *sql.Tx, _ string) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS telegram_link_tokens (
			token_hash TEXT PRIMARY KEY,
			owner_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			auth_version INTEGER NOT NULL,
			created_at INTEGER NOT NULL,
			expires_at INTEGER NOT NULL,
			redeemed_at INTEGER NOT NULL DEFAULT 0,
			revoked_at INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE INDEX IF NOT EXISTS idx_telegram_link_tokens_owner ON telegram_link_tokens(owner_id, expires_at DESC)`,
		`CREATE TABLE IF NOT EXISTS telegram_bindings (
			owner_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
			telegram_user_id INTEGER NOT NULL UNIQUE,
			telegram_chat_id INTEGER NOT NULL UNIQUE,
			binding_id TEXT NOT NULL UNIQUE,
			auth_version INTEGER NOT NULL,
			bot_username TEXT NOT NULL DEFAULT '',
			linked_at INTEGER NOT NULL,
			revoked_at INTEGER NOT NULL DEFAULT 0,
			last_seen_at INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE INDEX IF NOT EXISTS idx_telegram_bindings_active ON telegram_bindings(revoked_at, binding_id)`,
		`CREATE TABLE IF NOT EXISTS telegram_service_nonces (
			nonce TEXT PRIMARY KEY,
			service_id TEXT NOT NULL,
			owner_id INTEGER NOT NULL DEFAULT 0,
			scope TEXT NOT NULL,
			expires_at INTEGER NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_telegram_service_nonces_exp ON telegram_service_nonces(expires_at)`,
		`CREATE TABLE IF NOT EXISTS telegram_command_idempotency (
			owner_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			binding_id TEXT NOT NULL,
			command_key TEXT NOT NULL,
			response_status INTEGER NOT NULL,
			response_json TEXT NOT NULL,
			created_at INTEGER NOT NULL,
			PRIMARY KEY (owner_id, binding_id, command_key)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_telegram_cmd_idem_created ON telegram_command_idempotency(created_at)`,
	}
	for _, stmt := range stmts {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}
