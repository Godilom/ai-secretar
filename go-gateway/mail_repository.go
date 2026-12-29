package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

type accountSyncState struct {
	Folder            string `json:"folder"`
	Status            string `json:"status"`
	LastUIDValidity   uint32 `json:"last_uidvalidity"`
	LastUID           uint32 `json:"last_uid"`
	BackfillCompleted bool   `json:"backfill_completed"`
	BackfillBefore    uint32 `json:"-"`
	LastSyncRemoved   int    `json:"last_sync_removed"`
	LastAttemptAt     string `json:"last_attempt_at,omitempty"`
	LastSuccessAt     string `json:"last_success_at,omitempty"`
	LastErrorCode     string `json:"last_error_code,omitempty"`
	LastError         string `json:"last_error,omitempty"`
	ConsecutiveErrors int    `json:"consecutive_errors"`
	SyncedMessages    int    `json:"synced_messages"`
	PendingAI         int    `json:"pending_ai"`
}

type mailAccount struct {
	ID                  int64            `json:"id"`
	OwnerID             int64            `json:"-"`
	Provider            string           `json:"provider"`
	Key                 string           `json:"account_key"`
	DisplayName         string           `json:"display_name"`
	Sender              string           `json:"sender"`
	Enabled             bool             `json:"enabled"`
	IsDefault           bool             `json:"is_default"`
	Archived            bool             `json:"archived"`
	ArchivedAt          string           `json:"archived_at,omitempty"`
	IMAPHost            string           `json:"imap_host,omitempty"`
	IMAPPort            int              `json:"imap_port"`
	IMAPUsername        string           `json:"imap_username,omitempty"`
	HasIMAPPassword     bool             `json:"has_imap_password"`
	SMTPHost            string           `json:"smtp_host,omitempty"`
	SMTPPort            int              `json:"smtp_port"`
	SMTPUsername        string           `json:"smtp_username,omitempty"`
	HasSMTPPassword     bool             `json:"has_smtp_password"`
	Folder              string           `json:"folder"`
	SyncMode            string           `json:"sync_mode"`
	InitialBackfillDays int              `json:"initial_backfill_days"`
	SentFolder          string           `json:"sent_folder,omitempty"`
	TrustedAuthHosts    string           `json:"trusted_auth_hosts,omitempty"`
	SyncIntervalSeconds int              `json:"sync_interval_seconds"`
	MaxPerSync          int              `json:"max_per_sync"`
	ConfigRevision      int64            `json:"-"`
	SecretRef           string           `json:"-"`
	CreatedAt           string           `json:"created_at,omitempty"`
	UpdatedAt           string           `json:"updated_at,omitempty"`
	Sync                accountSyncState `json:"sync"`
}

type scopedMessage struct {
	ID                   int64               `json:"id"`
	ClientID             int64               `json:"uid"` // Flutter's legacy field now carries the stable message ID.
	AccountID            int64               `json:"account_id"`
	SourceUID            uint32              `json:"source_uid"`
	Folder               string              `json:"folder"`
	UIDValidity          uint32              `json:"uidvalidity"`
	From                 string              `json:"from"`
	Subject              string              `json:"subject"`
	Body                 string              `json:"body"`
	ReceivedAt           time.Time           `json:"received_at"`
	Urgency              string              `json:"urgency"`
	RequiresConfirmation bool                `json:"requires_confirmation"`
	SuggestedAction      string              `json:"suggested_action"`
	Suspicious           bool                `json:"suspicious"`
	SuspicionReason      string              `json:"suspicion_reason"`
	Status               string              `json:"status"`
	Draft                string              `json:"draft"`
	Revision             int64               `json:"revision"`
	AnalysisStatus       string              `json:"analysis_status"`
	MeetingTitle         string              `json:"meeting_title"`
	MeetingStart         string              `json:"meeting_start"`
	MeetingEnd           string              `json:"meeting_end"`
	CalendarNote         string              `json:"calendar_note"`
	CalendarEventID      string              `json:"calendar_event_id"`
	CalendarStatus       string              `json:"calendar_status,omitempty"`
	IsUnread             bool                `json:"is_unread"`
	RemoteDeleted        bool                `json:"remote_deleted,omitempty"`
	MessageIDHeader      string              `json:"message_id_header,omitempty"`
	SentMessageID        string              `json:"sent_message_id,omitempty"`
	AttachmentCount      int                 `json:"attachment_count"`
	Attachments          []messageAttachment `json:"attachments,omitempty"`
	AuthResults          *mailAuthResults    `json:"auth_results,omitempty"`
}

type messageCounts struct {
	Waiting         int `json:"waiting"`
	All             int `json:"all"`
	Drafts          int `json:"drafts"`
	Urgent          int `json:"urgent"`
	Sent            int `json:"sent"`
	Spam            int `json:"spam"`
	Unread          int `json:"unread"`
	SendUnknown     int `json:"send_unknown"`
	CalendarUnknown int `json:"calendar_unknown"`
}

const scopedMessageColumns = `id,account_id,uid,folder,uidvalidity,from_addr,subject,body,received_at,
 urgency,requires_confirmation,suggested_action,suspicious,suspicion_reason,status,draft,revision,analysis_status,
 meeting_title,meeting_start,meeting_end,calendar_note,calendar_event_id,calendar_status,
 is_unread,remote_deleted,message_id_header,sent_message_id,auth_results_json,attachment_count`

const mailAccountSelectSQL = `SELECT
 a.id, a.owner_id, a.provider, a.account_key, a.display_name, a.sender_address,
 a.enabled, a.is_default, a.archived_at,
 a.imap_host, a.imap_port, a.imap_username,
 a.smtp_host, a.smtp_port, a.smtp_username,
 a.folder, a.sync_mode, a.initial_backfill_days, a.sent_folder, a.trusted_auth_hosts,
 a.sync_interval_seconds, a.max_per_sync, a.secret_ref,
 a.created_at, a.updated_at, a.config_revision,
 EXISTS(SELECT 1 FROM account_secrets s WHERE s.owner_id=a.owner_id AND s.account_id=a.id AND s.kind='imap_password'),
 EXISTS(SELECT 1 FROM account_secrets s WHERE s.owner_id=a.owner_id AND s.account_id=a.id AND s.kind='smtp_password'),
 COALESCE(st.status, CASE WHEN a.enabled=1 AND a.archived_at IS NULL THEN 'idle' ELSE 'disabled' END),
 COALESCE(st.last_uidvalidity, 0),
 COALESCE(st.last_uid, 0),
 COALESCE(st.backfill_completed, 0),
 COALESCE(st.backfill_before_uid,0),
 COALESCE(st.last_sync_removed, 0),
 COALESCE(st.last_attempt_at, 0),
 COALESCE(st.last_success_at, 0),
 COALESCE(st.last_error_code, ''),
 COALESCE(st.last_error, ''),
 COALESCE(st.consecutive_errors, 0),
 COALESCE(st.synced_messages, 0),
 COALESCE(st.pending_ai, 0)
 FROM mail_accounts a
 LEFT JOIN mail_account_sync_state st
   ON st.owner_id=a.owner_id AND st.account_id=a.id AND st.folder=a.folder`

type mailStore struct {
	db      *sql.DB
	ownerID int64 // only supplied by the authenticated handler, never by request decoding
}

func formatUnixOptional(ts int64) string {
	if ts <= 0 {
		return ""
	}
	return time.Unix(ts, 0).UTC().Format(time.RFC3339)
}

func scanScopedMessage(row interface{ Scan(...any) error }) (scopedMessage, error) {
	var message scopedMessage
	var unix int64
	var unreadInt, remoteDelInt int
	var authRaw string
	err := row.Scan(&message.ID, &message.AccountID, &message.SourceUID, &message.Folder, &message.UIDValidity,
		&message.From, &message.Subject, &message.Body, &unix, &message.Urgency, &message.RequiresConfirmation,
		&message.SuggestedAction, &message.Suspicious, &message.SuspicionReason, &message.Status, &message.Draft,
		&message.Revision, &message.AnalysisStatus,
		&message.MeetingTitle, &message.MeetingStart, &message.MeetingEnd,
		&message.CalendarNote, &message.CalendarEventID, &message.CalendarStatus,
		&unreadInt, &remoteDelInt, &message.MessageIDHeader, &message.SentMessageID, &authRaw, &message.AttachmentCount)
	message.ClientID = message.ID
	message.ReceivedAt = time.Unix(unix, 0).UTC()
	message.IsUnread = unreadInt != 0
	message.RemoteDeleted = remoteDelInt != 0
	message.AuthResults = parseAuthResultsJSON(authRaw)
	return message, err
}

func (s mailStore) get(ctx context.Context, id int64) (scopedMessage, error) {
	message, err := scanScopedMessage(s.db.QueryRowContext(ctx, `SELECT `+scopedMessageColumns+
		` FROM messages WHERE owner_id=? AND id=? AND deleted_at IS NULL`, s.ownerID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return message, ErrEmailNotFound
	}
	if err != nil {
		return message, err
	}
	if message.AttachmentCount > 0 {
		message.Attachments, err = s.listAttachments(ctx, message.ID)
		if err != nil {
			return message, err
		}
	}
	return message, nil
}

func parsePageCursor(raw string) (int64, int64, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, 0, false
	}
	tsStr, idStr, ok := strings.Cut(raw, ":")
	if !ok {
		return 0, 0, false
	}
	ts, err1 := strconv.ParseInt(tsStr, 10, 64)
	id, err2 := strconv.ParseInt(idStr, 10, 64)
	if err1 != nil || err2 != nil || id <= 0 || ts < -62135596800 || ts > 253402300799 || raw != fmt.Sprintf("%d:%d", ts, id) {
		return 0, 0, false
	}
	return ts, id, true
}

func formatPageCursor(m scopedMessage) string {
	return fmt.Sprintf("%d:%d", m.ReceivedAt.UTC().Unix(), m.ID)
}

func categoryWhereSQL(category string) string {
	switch category {
	case "waiting":
		return ` AND (status IN ('pending','drafting','draft_ready','draft_failed','sending','send_unknown') OR calendar_status='unknown')`
	case "drafts":
		return ` AND status IN ('drafting','draft_ready','draft_failed')`
	case "urgent":
		return ` AND status <> 'spam' AND (lower(urgency) LIKE 'высок%' OR lower(urgency) LIKE 'срочн%' OR urgency GLOB 'Высок*' OR urgency GLOB 'Срочн*' OR lower(urgency)='high' OR lower(urgency)='urgent')`
	case "sent":
		return ` AND status IN ('sent','sending','send_unknown')`
	case "spam":
		return ` AND status='spam'`
	case "all":
		return ` AND status <> 'spam'`
	default:
		return ""
	}
}

type messagePage struct {
	Items         []scopedMessage `json:"items"`
	NextCursor    string          `json:"next_cursor,omitempty"`
	HasMore       bool            `json:"has_more"`
	TotalMatching int             `json:"total_matching"`
	Counts        messageCounts   `json:"counts"`
}

func (s mailStore) list(ctx context.Context, accountID int64, status, query string, limit int) ([]scopedMessage, error) {
	items, _, _, _, err := s.listPaginated(ctx, accountID, status, "", query, false, "", limit)
	return items, err
}

func (s mailStore) listPaginated(
	ctx context.Context,
	accountID int64,
	status, category, query string,
	unreadOnly bool,
	cursor string,
	limit int,
) (items []scopedMessage, nextCursor string, hasMore bool, totalMatching int, err error) {
	qLower := strings.ToLower(strings.TrimSpace(query))
	where := `WHERE owner_id=? AND deleted_at IS NULL AND (?=0 OR account_id=?) AND (?='' OR status=?)`
	baseArgs := []any{s.ownerID, accountID, accountID, status, status}
	where += categoryWhereSQL(category)
	if unreadOnly {
		where += ` AND is_unread=1`
	}

	cursorWhere := ""
	cursorArgs := []any{}
	if ts, id, ok := parsePageCursor(cursor); ok {
		cursorWhere = ` AND (received_at < ? OR (received_at = ? AND id < ?))`
		cursorArgs = []any{ts, ts, id}
	}

	if qLower == "" {
		if err = s.db.QueryRowContext(ctx, `SELECT count(*) FROM messages `+where, baseArgs...).Scan(&totalMatching); err != nil {
			return nil, "", false, 0, err
		}
		args := append(append([]any{}, baseArgs...), cursorArgs...)
		args = append(args, limit+1)
		rows, qerr := s.db.QueryContext(ctx, `SELECT `+scopedMessageColumns+` FROM messages `+where+cursorWhere+` ORDER BY received_at DESC, id DESC LIMIT ?`, args...)
		if qerr != nil {
			return nil, "", false, 0, qerr
		}
		defer rows.Close()
		items = []scopedMessage{}
		for rows.Next() {
			m, serr := scanScopedMessage(rows)
			if serr != nil {
				return nil, "", false, 0, serr
			}
			items = append(items, m)
		}
		if err = rows.Err(); err != nil {
			return nil, "", false, 0, err
		}
		if len(items) > limit {
			hasMore = true
			items = items[:limit]
			nextCursor = formatPageCursor(items[len(items)-1])
		}
		return items, nextCursor, hasMore, totalMatching, nil
	}

	// Unicode case-insensitive search (SQLite lower() is ASCII-only): scan in stable order
	// so total_matching, cursor, and page boundaries stay 100% consistent.
	rows, qerr := s.db.QueryContext(ctx, `SELECT `+scopedMessageColumns+` FROM messages `+where+` ORDER BY received_at DESC, id DESC`, baseArgs...)
	if qerr != nil {
		return nil, "", false, 0, qerr
	}
	defer rows.Close()
	curTS, curID, hasCursor := parsePageCursor(cursor)
	items = []scopedMessage{}
	for rows.Next() {
		m, serr := scanScopedMessage(rows)
		if serr != nil {
			return nil, "", false, 0, serr
		}
		if !strings.Contains(strings.ToLower(m.Subject), qLower) &&
			!strings.Contains(strings.ToLower(m.From), qLower) &&
			!strings.Contains(strings.ToLower(m.Body), qLower) {
			continue
		}
		totalMatching++
		if hasCursor {
			mts := m.ReceivedAt.UTC().Unix()
			if mts > curTS || (mts == curTS && m.ID >= curID) {
				continue
			}
		}
		if len(items) < limit {
			items = append(items, m)
		} else {
			hasMore = true
		}
	}
	if err = rows.Err(); err != nil {
		return nil, "", false, 0, err
	}
	if hasMore && len(items) > 0 {
		nextCursor = formatPageCursor(items[len(items)-1])
	}
	return items, nextCursor, hasMore, totalMatching, nil
}

func (s mailStore) counts(ctx context.Context, accountID int64) (messageCounts, error) {
	var c messageCounts
	err := s.db.QueryRowContext(ctx, `SELECT
		COALESCE(SUM(CASE WHEN status IN ('pending','drafting','draft_ready','draft_failed','sending','send_unknown') OR calendar_status='unknown' THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN status <> 'spam' THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN status IN ('drafting','draft_ready','draft_failed') THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN status <> 'spam' AND (lower(urgency) LIKE 'высок%' OR lower(urgency) LIKE 'срочн%' OR urgency GLOB 'Высок*' OR urgency GLOB 'Срочн*' OR lower(urgency)='high' OR lower(urgency)='urgent') THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN status IN ('sent','sending','send_unknown') THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN status='spam' THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN status <> 'spam' AND is_unread=1 THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN status='send_unknown' THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN calendar_status='unknown' THEN 1 ELSE 0 END), 0)
		FROM messages
		WHERE owner_id=? AND deleted_at IS NULL AND (?=0 OR account_id=?)`,
		s.ownerID, accountID, accountID).Scan(
		&c.Waiting, &c.All, &c.Drafts, &c.Urgent, &c.Sent, &c.Spam, &c.Unread, &c.SendUnknown, &c.CalendarUnknown,
	)
	return c, err
}

var errAccountNotFound = errors.New("почтовый аккаунт не найден")

func scanMailAccount(row interface{ Scan(...any) error }) (mailAccount, error) {
	var account mailAccount
	var enabledInt, defaultInt, hasIMAP, hasSMTP, backfillInt int
	var archivedAt sql.NullInt64
	var createdAt, updatedAt int64
	var lastAttempt, lastSuccess int64
	err := row.Scan(
		&account.ID, &account.OwnerID, &account.Provider, &account.Key, &account.DisplayName, &account.Sender,
		&enabledInt, &defaultInt, &archivedAt,
		&account.IMAPHost, &account.IMAPPort, &account.IMAPUsername,
		&account.SMTPHost, &account.SMTPPort, &account.SMTPUsername,
		&account.Folder, &account.SyncMode, &account.InitialBackfillDays, &account.SentFolder, &account.TrustedAuthHosts,
		&account.SyncIntervalSeconds, &account.MaxPerSync, &account.SecretRef,
		&createdAt, &updatedAt, &account.ConfigRevision,
		&hasIMAP, &hasSMTP,
		&account.Sync.Status, &account.Sync.LastUIDValidity, &account.Sync.LastUID,
		&backfillInt, &account.Sync.BackfillBefore, &account.Sync.LastSyncRemoved,
		&lastAttempt, &lastSuccess, &account.Sync.LastErrorCode, &account.Sync.LastError,
		&account.Sync.ConsecutiveErrors, &account.Sync.SyncedMessages, &account.Sync.PendingAI,
	)
	if err != nil {
		return account, err
	}
	account.Enabled = enabledInt != 0
	account.IsDefault = defaultInt != 0
	account.HasIMAPPassword = hasIMAP != 0
	account.HasSMTPPassword = hasSMTP != 0
	account.Sync.BackfillCompleted = backfillInt != 0
	if account.SyncMode == "" {
		account.SyncMode = "all"
	}
	if account.InitialBackfillDays <= 0 {
		account.InitialBackfillDays = 30
	}
	if archivedAt.Valid {
		account.Archived = true
		account.ArchivedAt = formatUnixOptional(archivedAt.Int64)
	}
	account.CreatedAt = formatUnixOptional(createdAt)
	account.UpdatedAt = formatUnixOptional(updatedAt)
	account.Sync.Folder = account.Folder
	account.Sync.LastAttemptAt = formatUnixOptional(lastAttempt)
	account.Sync.LastSuccessAt = formatUnixOptional(lastSuccess)
	return account, nil
}

func (s mailStore) account(ctx context.Context, id int64) (mailAccount, error) {
	account, err := scanMailAccount(s.db.QueryRowContext(ctx, mailAccountSelectSQL+
		` WHERE a.owner_id=? AND a.id=?`, s.ownerID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return account, errAccountNotFound
	}
	return account, err
}

func (s mailStore) accounts(ctx context.Context) ([]mailAccount, error) {
	return s.accountsWithArchived(ctx, false)
}

func (s mailStore) accountsWithArchived(ctx context.Context, includeArchived bool) ([]mailAccount, error) {
	query := mailAccountSelectSQL + ` WHERE a.owner_id=?`
	if !includeArchived {
		query += ` AND a.archived_at IS NULL`
	}
	query += ` ORDER BY a.archived_at IS NOT NULL, a.is_default DESC, a.id ASC`
	rows, err := s.db.QueryContext(ctx, query, s.ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	accounts := []mailAccount{}
	for rows.Next() {
		account, err := scanMailAccount(rows)
		if err != nil {
			return nil, err
		}
		accounts = append(accounts, account)
	}
	return accounts, rows.Err()
}

// update applies each permitted state change atomically within the same owner.
func (s mailStore) update(ctx context.Context, id, revision int64, set string, values []any, from ...string) (scopedMessage, error) {
	args := append(append([]any{}, values...), s.ownerID, id, revision, revision)
	marks := make([]string, len(from))
	for i, state := range from {
		marks[i] = "?"
		args = append(args, state)
	}
	message, err := scanScopedMessage(s.db.QueryRowContext(ctx, `UPDATE messages SET `+set+`, revision=revision+1
   WHERE owner_id=? AND id=? AND deleted_at IS NULL AND (?=0 OR revision=?)
     AND status IN (`+strings.Join(marks, ",")+`) RETURNING `+scopedMessageColumns, args...))
	if !errors.Is(err, sql.ErrNoRows) {
		return message, err
	}
	current, err := s.get(ctx, id)
	if err != nil {
		return current, err
	}
	if revision != 0 && current.Revision != revision {
		return current, errStalePreview
	}
	return current, ErrWrongStatus{current.Status}
}
