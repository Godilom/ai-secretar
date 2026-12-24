package main

import (
	"context"
	"database/sql"
)

// migrateMailCalendarReliability (v10 -> v11) adds:
// - controlled full-history backfill, incremental UID cursors, sent folder & trusted auth hosts;
// - message unread/remote_deleted flags, RFC5322 Message-ID, sent_message_id, trusted auth results JSON, attachment_count;
// - owner-scoped message_attachments table with bounded content & blocked_reason;
// - calendar_reconciliations audit log & standalone calendar_operations unknown-outcome tracker;
// - durable_jobs_archive redacted DLQ archive table;
// - composite pagination index on messages(owner_id, received_at DESC, id DESC).
func migrateMailCalendarReliability(ctx context.Context, tx *sql.Tx, _ string) error {
	statements := []string{
		`ALTER TABLE mail_accounts ADD COLUMN sync_mode TEXT NOT NULL DEFAULT 'all'`,
		`ALTER TABLE mail_accounts ADD COLUMN initial_backfill_days INTEGER NOT NULL DEFAULT 30`,
		`ALTER TABLE mail_accounts ADD COLUMN sent_folder TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE mail_accounts ADD COLUMN trusted_auth_hosts TEXT NOT NULL DEFAULT ''`,

		`ALTER TABLE mail_account_sync_state ADD COLUMN backfill_completed INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE mail_account_sync_state ADD COLUMN backfill_before_uid INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE mail_account_sync_state ADD COLUMN last_sync_removed INTEGER NOT NULL DEFAULT 0`,

		`ALTER TABLE messages ADD COLUMN is_unread INTEGER NOT NULL DEFAULT 1`,
		`ALTER TABLE messages ADD COLUMN remote_deleted INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE messages ADD COLUMN message_id_header TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE messages ADD COLUMN sent_message_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE messages ADD COLUMN auth_results_json TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE messages ADD COLUMN attachment_count INTEGER NOT NULL DEFAULT 0`,

		`CREATE INDEX IF NOT EXISTS idx_messages_owner_received_id
			ON messages(owner_id, received_at DESC, id DESC) WHERE deleted_at IS NULL`,
		`CREATE INDEX IF NOT EXISTS idx_messages_owner_account_status
			ON messages(owner_id, account_id, status) WHERE deleted_at IS NULL`,

		`CREATE TABLE IF NOT EXISTS message_attachments (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			owner_id INTEGER NOT NULL,
			message_id INTEGER NOT NULL,
			filename TEXT NOT NULL,
			content_type TEXT NOT NULL,
			size_bytes INTEGER NOT NULL,
			sha256 TEXT NOT NULL DEFAULT '',
			disposition TEXT NOT NULL DEFAULT 'attachment',
			blocked_reason TEXT NOT NULL DEFAULT '',
			content BLOB,
			created_at INTEGER NOT NULL DEFAULT (unixepoch()),
			FOREIGN KEY(owner_id, message_id) REFERENCES messages(owner_id, id) ON DELETE CASCADE
		)`,
		`CREATE INDEX IF NOT EXISTS idx_message_attachments_owner_msg
			ON message_attachments(owner_id, message_id, id)`,

		`CREATE TABLE IF NOT EXISTS calendar_reconciliations (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			owner_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			message_id INTEGER,
			operation_id INTEGER,
			calendar_event_id TEXT NOT NULL DEFAULT '',
			operation TEXT NOT NULL,
			decision TEXT NOT NULL,
			verified_via_mcp INTEGER NOT NULL DEFAULT 0,
			previous_status TEXT NOT NULL DEFAULT '',
			resolved_status TEXT NOT NULL DEFAULT '',
			expected_revision INTEGER NOT NULL DEFAULT 0,
			note TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL DEFAULT (unixepoch())
		)`,
		`CREATE INDEX IF NOT EXISTS idx_calendar_reconciliations_owner_msg
			ON calendar_reconciliations(owner_id, message_id, id DESC)`,

		`CREATE TABLE IF NOT EXISTS calendar_operations (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			owner_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			operation_key TEXT NOT NULL,
			operation TEXT NOT NULL,
			event_id TEXT NOT NULL DEFAULT '',
			title TEXT NOT NULL DEFAULT '',
			start_rfc3339 TEXT NOT NULL DEFAULT '',
			end_rfc3339 TEXT NOT NULL DEFAULT '',
			timezone TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'unknown',
			resolved_decision TEXT NOT NULL DEFAULT '',
			last_error_code TEXT NOT NULL DEFAULT '',
			revision INTEGER NOT NULL DEFAULT 1,
			created_at INTEGER NOT NULL DEFAULT (unixepoch()),
			updated_at INTEGER NOT NULL DEFAULT (unixepoch()),
			UNIQUE(owner_id, operation_key)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_calendar_operations_owner_status
			ON calendar_operations(owner_id, status, id DESC)`,

		`CREATE TABLE IF NOT EXISTS durable_jobs_archive (
			id INTEGER PRIMARY KEY,
			owner_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			account_id INTEGER,
			message_id INTEGER,
			kind TEXT NOT NULL,
			status TEXT NOT NULL,
			attempts INTEGER NOT NULL,
			max_attempts INTEGER NOT NULL,
			error_code TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL,
			finished_at INTEGER NOT NULL,
			archived_at INTEGER NOT NULL DEFAULT (unixepoch())
		)`,
		`CREATE INDEX IF NOT EXISTS idx_durable_jobs_archive_owner
			ON durable_jobs_archive(owner_id, archived_at DESC, id DESC)`,
	}
	for _, stmt := range statements {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}
