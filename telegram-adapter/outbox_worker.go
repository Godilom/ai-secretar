package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log"
	"strings"
	"time"
)

const (
	maxPendingNotificationsPerBinding = 500
	maxDeliveryAttempts               = 5
)

type OutboxWorker struct {
	DB       *sql.DB
	Core     *CoreClient
	Telegram *TelegramClient
	Now      func() time.Time
}

func (w *OutboxWorker) now() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return time.Now()
}

// SyncBindings refreshes active bindings from Core and deactivates any bindings
// revoked via Flutter, password change, or logout-all.
func (w *OutboxWorker) SyncBindings(ctx context.Context) error {
	active, err := w.Core.ActiveBindings(ctx)
	if err != nil {
		return err
	}
	activeIDs := map[string]bool{}
	nowUnix := w.now().Unix()
	tx, err := w.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, b := range active {
		activeIDs[b.BindingID] = true
		if _, err := tx.ExecContext(ctx, `INSERT INTO adapter_bindings(binding_id, telegram_user_id, telegram_chat_id, owner_login, language, timezone, outbox_cursor, active, updated_at)
			VALUES(?, ?, ?, ?, ?, ?, 0, 1, ?)
			ON CONFLICT(binding_id) DO UPDATE SET
				owner_login=excluded.owner_login,
				language=excluded.language,
				timezone=excluded.timezone,
				active=1,
				updated_at=excluded.updated_at`,
			b.BindingID, b.TelegramUserID, b.TelegramChatID, b.OwnerLogin, b.Language, b.Timezone, nowUnix); err != nil {
			// Clear stale inactive binding holding same tg user/chat if re-linked.
			_, _ = tx.ExecContext(ctx, `DELETE FROM adapter_bindings WHERE (telegram_user_id=? OR telegram_chat_id=?) AND binding_id<>?`, b.TelegramUserID, b.TelegramChatID, b.BindingID)
			if _, err2 := tx.ExecContext(ctx, `INSERT INTO adapter_bindings(binding_id, telegram_user_id, telegram_chat_id, owner_login, language, timezone, outbox_cursor, active, updated_at)
				VALUES(?, ?, ?, ?, ?, ?, 0, 1, ?)`,
				b.BindingID, b.TelegramUserID, b.TelegramChatID, b.OwnerLogin, b.Language, b.Timezone, nowUnix); err2 != nil {
				return err2
			}
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT binding_id FROM adapter_bindings WHERE active=1`)
	if err != nil {
		return err
	}
	var toDeactivate []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		if !activeIDs[id] {
			toDeactivate = append(toDeactivate, id)
		}
	}
	rows.Close()
	for _, id := range toDeactivate {
		_, _ = tx.ExecContext(ctx, `UPDATE adapter_bindings SET active=0, updated_at=? WHERE binding_id=?`, nowUnix, id)
		_, _ = tx.ExecContext(ctx, `DELETE FROM callback_tokens WHERE binding_id=?`, id)
		_, _ = tx.ExecContext(ctx, `UPDATE notification_deliveries SET status='dead', last_error='binding_revoked', updated_at=? WHERE binding_id=? AND status='pending'`, nowUnix, id)
	}
	return tx.Commit()
}

func formatMinimalNotification(lang string, ev CoreOutboxEvent) string {
	en := strings.HasPrefix(strings.ToLower(lang), "en")
	var b strings.Builder
	switch ev.Type {
	case "message.analyzed":
		if en {
			b.WriteString("🔴 <b>Urgent email</b>")
		} else {
			b.WriteString("🔴 <b>Срочное письмо</b>")
		}
	case "message.received":
		if en {
			b.WriteString("📩 <b>New email</b>")
		} else {
			b.WriteString("📩 <b>Новое письмо</b>")
		}
	case "message.draft_ready":
		if en {
			b.WriteString("✍️ <b>Draft ready</b>")
		} else {
			b.WriteString("✍️ <b>Черновик готов</b>")
		}
	case "message.draft_failed":
		if en {
			b.WriteString("⚠️ <b>Draft generation failed</b>")
		} else {
			b.WriteString("⚠️ <b>Не удалось создать черновик</b>")
		}
	case "message.sent":
		if en {
			b.WriteString("✅ <b>Reply sent</b>")
		} else {
			b.WriteString("✅ <b>Ответ отправлен</b>")
		}
	case "message.send_unknown":
		if en {
			b.WriteString("⚠️ <b>Send outcome unknown — check Sent folder in app</b>")
		} else {
			b.WriteString("⚠️ <b>Исход отправки неизвестен — сверьте папку «Отправленные»</b>")
		}
	case "calendar.event_created":
		if en {
			b.WriteString("📅 <b>Calendar event created</b>")
		} else {
			b.WriteString("📅 <b>Событие добавлено в календарь</b>")
		}
	default:
		b.WriteString("🔔 <b>" + html.EscapeString(ev.Text) + "</b>")
	}
	// Minimal privacy-safe info: sender + subject + urgency only; NEVER email body or secrets.
	if ev.From != "" {
		if en {
			b.WriteString("\nFrom: " + html.EscapeString(ev.From))
		} else {
			b.WriteString("\nОт: " + html.EscapeString(ev.From))
		}
	}
	if ev.Subject != "" {
		if en {
			b.WriteString("\nSubject: " + html.EscapeString(ev.Subject))
		} else {
			b.WriteString("\nТема: " + html.EscapeString(ev.Subject))
		}
	}
	if ev.Suspicious {
		if en {
			b.WriteString("\n⚠️ Marked as suspicious")
		} else {
			b.WriteString("\n⚠️ Помечено как подозрительное")
		}
	}
	return b.String()
}

// PollOnce polls Core's durable outbox for every active binding, durably saves
// notifications to adapter SQLite FIRST, and ONLY THEN sends ACK to Core!
func (w *OutboxWorker) PollOnce(ctx context.Context) error {
	rows, err := w.DB.QueryContext(ctx, `SELECT binding_id, telegram_user_id, telegram_chat_id, owner_login, language, timezone, outbox_cursor FROM adapter_bindings WHERE active=1`)
	if err != nil {
		return err
	}
	type rowItem struct {
		bind   BindingRef
		cursor int64
	}
	var bindings []rowItem
	for rows.Next() {
		var it rowItem
		if err := rows.Scan(&it.bind.BindingID, &it.bind.TelegramUserID, &it.bind.TelegramChatID, &it.bind.OwnerLogin, &it.bind.Language, &it.bind.Timezone, &it.cursor); err != nil {
			rows.Close()
			return err
		}
		bindings = append(bindings, it)
	}
	rows.Close()

	for _, it := range bindings {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		resp, err := w.Core.PollEvents(ctx, it.bind, it.cursor, 50)
		if err != nil {
			if isCoreUnauthorized(err) {
				_, _ = w.DB.ExecContext(ctx, `UPDATE adapter_bindings SET active=0, updated_at=? WHERE binding_id=?`, w.now().Unix(), it.bind.BindingID)
				_, _ = w.DB.ExecContext(ctx, `DELETE FROM callback_tokens WHERE binding_id=?`, it.bind.BindingID)
			}
			continue
		}
		if len(resp.Events) == 0 && resp.LastID <= it.cursor {
			if it.cursor > 0 {
				if err := w.Core.AckEvents(ctx, it.bind, it.cursor); err != nil {
					continue
				}
			}
			continue
		}

		// Persist notifications + new cursor atomically BEFORE ACKing Core!
		nowUnix := w.now().Unix()
		tx, err := w.DB.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		var pendingCount int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM notification_deliveries WHERE binding_id=? AND status IN ('pending','unknown')`, it.bind.BindingID).Scan(&pendingCount); err != nil {
			tx.Rollback()
			return err
		}
		for _, ev := range resp.Events {
			if !ev.Important {
				continue
			}
			if pendingCount >= maxPendingNotificationsPerBinding {
				// Bounded queue: stop enqueueing excess notifications; mark dead for audit.
				if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO notification_deliveries(binding_id, core_event_id, event_uuid, chat_id, text, buttons_json, status, attempts, next_attempt_at, last_error, created_at, updated_at)
					VALUES(?, ?, ?, ?, ?, '[]', 'dead', 0, 0, 'queue_cap_exceeded', ?, ?)`,
					it.bind.BindingID, ev.ID, ev.EventID, it.bind.TelegramChatID, formatMinimalNotification(it.bind.Language, ev), nowUnix, nowUnix); err != nil {
					tx.Rollback()
					return err
				}
				continue
			}
			var buttons [][]TGInlineButton
			if ev.AggregateType == "message" && ev.UID > 0 {
				tok, tokErr := issueCallbackTokenTx(ctx, tx, it.bind, "email_view", map[string]any{"id": ev.UID}, 24*time.Hour, nowUnix)
				if tokErr == nil {
					label := "Открыть письмо"
					if strings.HasPrefix(strings.ToLower(it.bind.Language), "en") {
						label = "Open email"
					}
					buttons = [][]TGInlineButton{{{Text: label, CallbackData: tok}}}
				}
			}
			btnJSON, _ := json.Marshal(buttons)
			res, insErr := tx.ExecContext(ctx, `INSERT OR IGNORE INTO notification_deliveries(binding_id, core_event_id, event_uuid, chat_id, text, buttons_json, status, attempts, next_attempt_at, last_error, created_at, updated_at)
				VALUES(?, ?, ?, ?, ?, ?, 'pending', 0, ?, '', ?, ?)`,
				it.bind.BindingID, ev.ID, ev.EventID, it.bind.TelegramChatID, formatMinimalNotification(it.bind.Language, ev), string(btnJSON), nowUnix, nowUnix, nowUnix)
			if insErr != nil {
				tx.Rollback()
				return insErr
			}
			if n, _ := res.RowsAffected(); n == 1 {
				pendingCount++
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE adapter_bindings SET outbox_cursor=?, updated_at=? WHERE binding_id=?`, resp.LastID, nowUnix, it.bind.BindingID); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}

		// ACK Core ONLY AFTER SQLite commit succeeded!
		if resp.LastID > 0 {
			if err := w.Core.AckEvents(ctx, it.bind, resp.LastID); err != nil {
				log.Printf("telegram outbox ack deferred for binding=%s: %v", it.bind.BindingID[:min(8, len(it.bind.BindingID))], err)
			}
		}
	}
	return nil
}

// DeliverPending delivers due queued notifications with bounded retries, backoff+jitter,
// retry_after handling, DLQ transition, and explicit 'unknown' state for ambiguous network writes.
func (w *OutboxWorker) DeliverPending(ctx context.Context) error {
	nowUnix := w.now().Unix()
	rows, err := w.DB.QueryContext(ctx, `SELECT d.id, d.binding_id, d.chat_id, d.text, d.buttons_json, d.attempts
		FROM notification_deliveries d
		JOIN adapter_bindings b ON b.binding_id = d.binding_id
		WHERE d.status='pending' AND d.next_attempt_at<=? AND b.active=1 AND d.chat_id=b.telegram_chat_id AND d.chat_id=b.telegram_user_id
		ORDER BY d.id ASC LIMIT 20`, nowUnix)
	if err != nil {
		return err
	}
	type item struct {
		id          int64
		bindingID   string
		chatID      int64
		text        string
		buttonsJSON string
		attempts    int
	}
	var batch []item
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.id, &it.bindingID, &it.chatID, &it.text, &it.buttonsJSON, &it.attempts); err != nil {
			rows.Close()
			return err
		}
		batch = append(batch, it)
	}
	rows.Close()

	for _, it := range batch {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		started := w.now().Unix()
		var buttons [][]TGInlineButton
		_ = json.Unmarshal([]byte(it.buttonsJSON), &buttons)
		var kb *TGInlineKeyboard
		if len(buttons) > 0 {
			kb = &TGInlineKeyboard{InlineKeyboard: buttons}
		}
		// Validate against Core immediately before dispatch. Fail closed when Core is down.
		ref := BindingRef{BindingID: it.bindingID, TelegramUserID: it.chatID, TelegramChatID: it.chatID}
		live, authErr := w.Core.GetContext(ctx, ref)
		if authErr != nil || live.BindingID != it.bindingID {
			continue
		}
		// Persist the ambiguous state BEFORE the network write. A crash cannot cause a resend.
		attemptNo := it.attempts + 1
		claim, err := w.DB.ExecContext(ctx, `UPDATE notification_deliveries SET status='unknown',last_error='dispatch_started',attempts=?,updated_at=? WHERE id=? AND status='pending' AND attempts=? AND EXISTS(SELECT 1 FROM adapter_bindings WHERE binding_id=? AND active=1 AND telegram_chat_id=?)`, attemptNo, started, it.id, it.attempts, it.bindingID, it.chatID)
		if err != nil {
			return err
		}
		if n, _ := claim.RowsAffected(); n != 1 {
			continue
		}
		_, sendErr := w.Telegram.SendMessage(ctx, it.chatID, it.text, kb)
		finished := w.now().Unix()

		outcome := "sent"
		newStatus := "sent"
		nextAt := int64(0)
		errCode := ""
		if sendErr != nil {
			var te TGAPIError
			if errors.As(sendErr, &te) {
				errCode = fmt.Sprintf("tg_%d", te.StatusCode)
				switch {
				case te.Uncertain:
					// External Telegram delivery outcome is uncertain -> NEVER blindly duplicate!
					outcome = "unknown"
					newStatus = "unknown"
				case te.StatusCode == 400 || te.StatusCode == 403:
					// Permanent error (user blocked bot / invalid chat) -> dead immediately.
					outcome = "dead"
					newStatus = "dead"
				case attemptNo >= maxDeliveryAttempts:
					outcome = "dead"
					newStatus = "dead"
				default:
					outcome = "retry"
					newStatus = "pending"
					delay := backoffWithJitter(attemptNo, te.RetryAfter)
					nextAt = w.now().Add(delay + time.Second - time.Nanosecond).Unix()
				}
			} else {
				errCode = "transport_error"
				if attemptNo >= maxDeliveryAttempts {
					outcome = "dead"
					newStatus = "dead"
				} else {
					outcome = "retry"
					newStatus = "pending"
					nextAt = w.now().Add(backoffWithJitter(attemptNo, 0)).Unix()
				}
			}
		}

		tx, err := w.DB.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE notification_deliveries SET status=?, attempts=?, next_attempt_at=?, last_error=?, updated_at=? WHERE id=?`,
			newStatus, attemptNo, nextAt, errCode, finished, it.id); err != nil {
			tx.Rollback()
			return err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO delivery_attempts(delivery_id, attempt_no, started_at, finished_at, outcome, error_code) VALUES(?, ?, ?, ?, ?, ?)`,
			it.id, attemptNo, started, finished, outcome, errCode); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			tx.Rollback()
			return err
		}
	}
	return nil
}
