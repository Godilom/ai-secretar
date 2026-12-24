package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/mail"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
)

const suspiciousSafeSuggestion = "Подозрительное письмо: не переходите по ссылкам и не отправляйте данные"

type fetchedMailbox struct {
	Folder       string
	UIDValidity  uint32
	ExistingUIDs []uint32 // Optional non-nil snapshot of UIDs currently in folder for remote delete/move reconciliation.
}

type fetchedMessage struct {
	UID        uint32
	From       string
	Subject    string
	MessageID  string
	Seen       bool
	ReceivedAt time.Time
	Raw        []byte
	BodyErr    bool
}

type MailboxFetcher interface {
	FetchBatch(ctx context.Context, account mailAccount, password string, isKnown func(uidvalidity, uid uint32) (bool, error)) (fetchedMailbox, []fetchedMessage, bool, error)
}

type MailAnalyzer func(ctx context.Context, from, subject, body string) (EmailDecision, error)

type accountGuardKey struct {
	ownerID   int64
	accountID int64
}

// MailSyncService synchronises mail accounts independently using the owner-scoped schema.
// Every fetched email is committed to SQLite before any AI call so Ollama unavailability
// never causes message loss.
type MailSyncService struct {
	db       *sql.DB
	secrets  *secretBox
	fetcher  MailboxFetcher
	analyzer MailAnalyzer
	events   *ScopedEventHub
	durable  bool
	guardCfg GuardConfig
	now      func() time.Time

	mu         sync.Mutex
	guards     map[accountGuardKey]*Guard
	operations accountOperationSet
}

func newMailSyncService(database *sql.DB, secrets *secretBox, fetcher MailboxFetcher, analyzer MailAnalyzer) *MailSyncService {
	return &MailSyncService{
		db:       database,
		secrets:  secrets,
		fetcher:  fetcher,
		analyzer: analyzer,
		guardCfg: loadGuardConfig(),
		now:      time.Now,
		guards:   map[accountGuardKey]*Guard{},
	}
}

func (s *MailSyncService) guardFor(ownerID, accountID int64) *Guard {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := accountGuardKey{ownerID: ownerID, accountID: accountID}
	if g, ok := s.guards[key]; ok {
		return g
	}
	g := NewGuard(s.guardCfg)
	g.now = s.now
	g.Known = func(addr string) bool {
		rows, err := s.db.Query(`SELECT DISTINCT from_addr FROM messages
			WHERE owner_id=? AND account_id=? AND deleted_at IS NULL AND status='sent'`, ownerID, accountID)
		if err != nil {
			return false
		}
		defer rows.Close()
		for rows.Next() {
			var from string
			if rows.Scan(&from) == nil && strings.EqualFold(normalizeAddr(from), addr) {
				return true
			}
		}
		return false
	}
	s.guards[key] = g
	return g
}

// SyncAllEnabled syncs every enabled, non-archived account of ownerID independently.
// Failure on one account never stops or impacts other accounts.
func (s *MailSyncService) SyncAllEnabled(ctx context.Context, ownerID int64) map[int64]error {
	store := mailStore{db: s.db, ownerID: ownerID}
	accounts, err := store.accounts(ctx)
	if err != nil {
		return map[int64]error{0: err}
	}
	results := make(map[int64]error, len(accounts))
	for _, account := range accounts {
		if ctx.Err() != nil {
			break
		}
		if !account.Enabled || account.Archived || account.IMAPHost == "" {
			continue
		}
		results[account.ID] = s.SyncAccount(ctx, ownerID, account.ID)
	}
	return results
}

func (s *MailSyncService) SyncAccount(ctx context.Context, ownerID, accountID int64) error {
	if s.fetcher == nil {
		return ErrNotConfigured{"IMAP-транспорт синхронизации"}
	}
	ctx, release, err := s.operations.acquire(ctx, accountGuardKey{ownerID, accountID}, true, false)
	if err != nil {
		return err
	}
	defer release()

	store := mailStore{db: s.db, ownerID: ownerID}
	account, err := store.account(ctx, accountID)
	if err != nil {
		return err
	}
	if account.Archived || !account.Enabled {
		return fmt.Errorf("%w: аккаунт отключён или архивирован", errAccountConflict)
	}
	if _, err = validateMailServerHost(account.IMAPHost); err != nil {
		s.recordSyncError(ctx, ownerID, accountID, account.Folder, err)
		return err
	}
	if err = validateIMAPPort(account.IMAPPort); err != nil {
		s.recordSyncError(ctx, ownerID, accountID, account.Folder, err)
		return err
	}

	secrets := accountSecretStore{db: s.db, box: s.secrets}
	password, err := secrets.get(ctx, ownerID, accountID, secretKindIMAPPassword)
	if err != nil {
		s.recordSyncError(ctx, ownerID, accountID, account.Folder, err)
		return err
	}

	nowUnix := s.now().Unix()
	if err = s.markSyncing(ctx, ownerID, accountID, account.Folder, nowUnix); err != nil {
		return err
	}
	defer func() {
		if ctx.Err() != nil && !s.durable {
			cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, _ = s.db.ExecContext(cleanup, `UPDATE mail_account_sync_state SET status='idle'
				WHERE owner_id=? AND account_id=? AND folder=? AND status='syncing'`, ownerID, accountID, account.Folder)
		}
	}()

	isKnown := func(uidvalidity, uid uint32) (bool, error) {
		if uidvalidity == 0 || uid == 0 {
			return false, errors.New("invalid IMAP source key")
		}
		var exists int
		err := s.db.QueryRowContext(ctx, `SELECT 1 FROM mail_receipts
			WHERE owner_id=? AND account_id=? AND folder=? AND uidvalidity=? AND uid=?`,
			ownerID, accountID, account.Folder, uidvalidity, uid).Scan(&exists)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return err == nil, err
	}

	mbox, batch, more, err := s.fetcher.FetchBatch(ctx, account, password, isKnown)
	if err != nil && len(batch) == 0 {
		s.recordSyncError(ctx, ownerID, accountID, account.Folder, err)
		return err
	}
	fetchErr := err
	if mbox.UIDValidity == 0 {
		err = errors.New("mailbox returned zero UIDVALIDITY")
		s.recordSyncError(ctx, ownerID, accountID, account.Folder, err)
		return err
	}

	folder := account.Folder
	if mbox.Folder != "" && mbox.Folder != folder {
		err = errors.New("mailbox folder mismatch")
		s.recordSyncError(ctx, ownerID, accountID, folder, err)
		return err
	}

	// Ensure epoch exists even if batch is empty, and track highest UID observed in this epoch.
	if _, err = fencedSyncExec(ctx, s.db, `INSERT INTO mailbox_epochs(owner_id,account_id,folder,uidvalidity)
		VALUES(?,?,?,?) ON CONFLICT(owner_id,account_id,folder,uidvalidity) DO NOTHING`,
		ownerID, accountID, folder, mbox.UIDValidity); err != nil {
		s.recordSyncError(ctx, ownerID, accountID, folder, err)
		return err
	}

	guard := s.guardFor(ownerID, accountID)
	var maxUID uint32
	incomplete := fetchErr
	for _, msg := range batch {
		if ctx.Err() != nil {
			if maxUID > 0 {
				_ = s.advanceSyncCursor(context.Background(), ownerID, accountID, folder, mbox.UIDValidity, maxUID)
			}
			return ctx.Err()
		}
		if msg.UID == 0 || msg.BodyErr {
			// Incomplete read: do NOT insert into mail_receipts so next sync can retry.
			incomplete = errors.New("incomplete IMAP message")
			continue
		}
		if err = s.persistFetchedMessage(ctx, ownerID, accountID, folder, mbox.UIDValidity, account.TrustedAuthHosts, msg, guard); err != nil {
			log.Printf("sync persist failed for account %d", accountID)
			incomplete = err
			continue
		}
		if msg.UID > maxUID {
			maxUID = msg.UID
			_ = s.advanceSyncCursor(ctx, ownerID, accountID, folder, mbox.UIDValidity, maxUID)
		}
	}

	// Reconcile remotely deleted/moved messages in the active epoch without touching user decisions.
	removedCount := 0
	if incomplete == nil && !more && mbox.ExistingUIDs != nil {
		removedCount = s.reconcileRemoteDeletions(ctx, ownerID, accountID, folder, mbox.UIDValidity, mbox.ExistingUIDs)
	}

	// Run AI analysis ONLY AFTER all messages are durably persisted in SQLite.
	settings, settingsErr := store.getSettings(ctx)
	if !s.durable && settingsErr == nil && settings.AI.AutoAnalyze && s.analyzer != nil {
		s.analyzePendingMessages(ctx, ownerID, accountID, account.MaxPerSync)
	}

	if incomplete != nil {
		s.recordSyncError(ctx, ownerID, accountID, folder, incomplete)
		return incomplete
	}
	return s.recordSyncSuccess(ctx, ownerID, accountID, folder, mbox.UIDValidity, maxUID, !more, removedCount)
}

func (s *MailSyncService) advanceSyncCursor(ctx context.Context, ownerID, accountID int64, folder string, uidvalidity, maxUID uint32) error {
	_, err := fencedSyncExec(ctx, s.db, `UPDATE mail_account_sync_state SET
		last_uid=CASE
			WHEN last_uidvalidity <> ? THEN ?
			WHEN ? > last_uid THEN ?
			ELSE last_uid
		END,
		last_uidvalidity=?
		WHERE owner_id=? AND account_id=? AND folder=?`,
		uidvalidity, maxUID, maxUID, maxUID, uidvalidity, ownerID, accountID, folder)
	return err
}

func (s *MailSyncService) reconcileRemoteDeletions(ctx context.Context, ownerID, accountID int64, folder string, uidvalidity uint32, existingUIDs []uint32) int {
	present := make(map[uint32]bool, len(existingUIDs))
	for _, u := range existingUIDs {
		present[u] = true
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, uid FROM messages
		WHERE owner_id=? AND account_id=? AND folder=? AND uidvalidity=? AND deleted_at IS NULL AND remote_deleted=0`,
		ownerID, accountID, folder, uidvalidity)
	if err != nil {
		return 0
	}
	var vanished []int64
	for rows.Next() {
		var id int64
		var uid uint32
		if rows.Scan(&id, &uid) == nil && !present[uid] {
			vanished = append(vanished, id)
		}
	}
	rows.Close()
	removed := 0
	for _, id := range vanished {
		if res, err := fencedSyncExec(ctx, s.db, `UPDATE messages SET remote_deleted=1 WHERE owner_id=? AND id=? AND remote_deleted=0`, ownerID, id); err == nil {
			if n, _ := res.RowsAffected(); n > 0 {
				removed++
			}
		}
	}
	return removed
}

func (s *MailSyncService) persistFetchedMessage(
	ctx context.Context,
	ownerID, accountID int64,
	folder string,
	uidvalidity uint32,
	trustedAuthHosts string,
	msg fetchedMessage,
	guard *Guard,
) error {
	var header mail.Header
	if parsed, err := mail.ReadMessage(bytes.NewReader(msg.Raw)); err == nil {
		header = parsed.Header
	}
	msgIDHeader := strings.TrimSpace(msg.MessageID)
	if msgIDHeader == "" && header != nil {
		msgIDHeader = strings.TrimSpace(header.Get("Message-ID"))
	}
	if len(msgIDHeader) > 256 {
		msgIDHeader = msgIDHeader[:256]
	}
	subject := cleanText(msg.Subject)
	body := ""
	var attachments []extractedAttachment
	if len(msg.Raw) > 0 {
		plain, atts := extractAttachmentsAndText(msg.Raw)
		body = truncate(cleanText(plain), 4000)
		attachments = atts
	}
	authRes := parseTrustedAuthResults(header["Authentication-Results"], trustedAuthHosts)
	authJSONBytes, _ := json.Marshal(authRes)
	receivedAt := msg.ReceivedAt
	if receivedAt.IsZero() {
		receivedAt = s.now().UTC()
	}

	// Guard.Known can query SQLite: run it before acquiring the sole connection.
	verdict := guard.checkSource(guardSourceKey{folder: folder, epoch: uidvalidity, uid: msg.UID}, msg.From, header)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyJobLease(ctx, tx); err != nil {
		return err
	}

	if _, err = tx.ExecContext(ctx, `INSERT INTO mailbox_epochs(owner_id,account_id,folder,uidvalidity)
		VALUES(?,?,?,?) ON CONFLICT(owner_id,account_id,folder,uidvalidity) DO NOTHING`,
		ownerID, accountID, folder, uidvalidity); err != nil {
		return err
	}

	// Skip empty-body system alerts or known automated security bounce if no body
	if strings.EqualFold(normalizeAddr(msg.From), "no-reply@accounts.google.com") {
		if _, err = tx.ExecContext(ctx, `INSERT INTO mail_receipts(owner_id,account_id,folder,uidvalidity,uid)
			VALUES(?,?,?,?,?) ON CONFLICT DO NOTHING`, ownerID, accountID, folder, uidvalidity, msg.UID); err != nil {
			return err
		}
		return tx.Commit()
	}

	status := "pending"
	analysisStatus := "pending"
	urgency := ""
	suggestedAction := ""
	suspicious := 0
	suspicionReason := ""

	if v := verdict; v.Spam {
		status = "spam"
		analysisStatus = "skipped"
		urgency = "низкая"
		suggestedAction = "Ничего не делать — похоже на спам"
		suspicious = 1
		suspicionReason = v.Reason
	} else if authRes.Trusted && authRes.Warning != "" {
		suspicious = 1
		suspicionReason = authRes.Warning
	}

	res, err := tx.ExecContext(ctx, `INSERT INTO messages(
		owner_id, account_id, folder, uidvalidity, uid,
		from_addr, subject, body, received_at,
		status, draft, urgency, requires_confirmation, suggested_action,
		suspicious, suspicion_reason, analysis_status, analysis_error,
		is_unread, message_id_header, auth_results_json, attachment_count)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(owner_id,account_id,folder,uidvalidity,uid) DO NOTHING`,
		ownerID, accountID, folder, uidvalidity, msg.UID,
		msg.From, subject, body, receivedAt.UTC().Unix(),
		status, "", urgency, 0, suggestedAction,
		suspicious, suspicionReason, analysisStatus, "",
		boolToInt(!msg.Seen), msgIDHeader, string(authJSONBytes), len(attachments))
	if err != nil {
		return err
	}
	insertedRows, _ := res.RowsAffected()
	insertedID, _ := res.LastInsertId()

	if insertedRows == 1 && insertedID > 0 && len(attachments) > 0 {
		for _, att := range attachments {
			if _, err = tx.ExecContext(ctx, `INSERT INTO message_attachments(
				owner_id, message_id, filename, content_type, size_bytes, sha256, disposition, blocked_reason, content)
				VALUES(?,?,?,?,?,?,?,?,?)`,
				ownerID, insertedID, att.Filename, att.ContentType, att.SizeBytes, att.SHA256, att.Disposition, att.BlockedReason, att.Content); err != nil {
				return err
			}
		}
	}

	if _, err = tx.ExecContext(ctx, `INSERT INTO mail_receipts(owner_id,account_id,folder,uidvalidity,uid)
		VALUES(?,?,?,?,?) ON CONFLICT DO NOTHING`,
		ownerID, accountID, folder, uidvalidity, msg.UID); err != nil {
		return err
	}

	if err = tx.Commit(); err != nil {
		return err
	}
	if insertedRows == 1 && insertedID > 0 && s.events != nil {
		_, _ = s.events.Publish(context.Background(), ScopedEvent{
			Type:          "message.received",
			OwnerID:       ownerID,
			AccountID:     accountID,
			AggregateType: "message",
			AggregateID:   strconv.FormatInt(insertedID, 10),
			UID:           insertedID,
			Revision:      1,
			Status:        status,
			Important:     status == "pending",
		})
	}
	return nil
}

func (s *MailSyncService) analyzePendingMessages(ctx context.Context, ownerID, accountID int64, limit int) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, revision, from_addr, subject, body FROM messages
		WHERE owner_id=? AND account_id=? AND deleted_at IS NULL
		  AND analysis_status IN ('pending','failed') AND status='pending'
		ORDER BY id ASC LIMIT ?`, ownerID, accountID, limit)
	if err != nil {
		return
	}
	type pendingItem struct {
		id       int64
		revision int64
		from     string
		subject  string
		body     string
	}
	var items []pendingItem
	for rows.Next() {
		var item pendingItem
		if err := rows.Scan(&item.id, &item.revision, &item.from, &item.subject, &item.body); err == nil {
			items = append(items, item)
		}
	}
	rows.Close()

	for _, item := range items {
		if ctx.Err() != nil {
			return
		}
		decision, err := s.analyzer(ctx, item.from, item.subject, item.body)
		if err != nil {
			// Email stays safely stored in SQLite with status='pending'; mark analysis failed for later retry.
			_, _ = s.db.ExecContext(ctx, `UPDATE messages
				SET analysis_status='failed', analysis_error='ai_unavailable'
				WHERE owner_id=? AND account_id=? AND id=? AND deleted_at IS NULL
				  AND status='pending' AND revision=? AND analysis_status IN ('pending','failed')`, ownerID, accountID, item.id, item.revision)
			continue
		}
		if decision.Suspicious {
			decision.RequiresConfirmation = false
			decision.SuggestedAction = suspiciousSafeSuggestion
		}
		_, _ = s.db.ExecContext(ctx, `UPDATE messages
			SET urgency=?, requires_confirmation=?, suggested_action=?,
			    suspicious=?, suspicion_reason=?, analysis_status='done', analysis_error=''
			WHERE owner_id=? AND account_id=? AND id=? AND deleted_at IS NULL
			  AND status='pending' AND revision=? AND analysis_status IN ('pending','failed')`,
			decision.Urgency, boolToInt(decision.RequiresConfirmation), decision.SuggestedAction,
			boolToInt(decision.Suspicious), decision.SuspicionReason,
			ownerID, accountID, item.id, item.revision)
	}
}

func (s *MailSyncService) markSyncing(ctx context.Context, ownerID, accountID int64, folder string, nowUnix int64) error {
	_, err := fencedSyncExec(ctx, s.db, `INSERT INTO mail_account_sync_state(owner_id,account_id,folder,status,last_attempt_at)
		VALUES(?,?,?,'syncing',?)
		ON CONFLICT(owner_id,account_id,folder) DO UPDATE SET
			status='syncing', last_attempt_at=excluded.last_attempt_at`,
		ownerID, accountID, folder, nowUnix)
	return err
}

func (s *MailSyncService) recordSyncError(ctx context.Context, ownerID, accountID int64, folder string, syncErr error) {
	code, msg := classifySafeMailError(syncErr)
	nowUnix := s.now().Unix()
	_, _ = fencedSyncExec(ctx, s.db, `INSERT INTO mail_account_sync_state(
		owner_id,account_id,folder,status,last_attempt_at,last_error_code,last_error,consecutive_errors)
		VALUES(?,?,?,'error',?,?,?,1)
		ON CONFLICT(owner_id,account_id,folder) DO UPDATE SET
			status='error',
			last_attempt_at=excluded.last_attempt_at,
			last_error_code=excluded.last_error_code,
			last_error=excluded.last_error,
			consecutive_errors=mail_account_sync_state.consecutive_errors+1`,
		ownerID, accountID, folder, nowUnix, code, msg)
}

func (s *MailSyncService) recordSyncSuccess(ctx context.Context, ownerID, accountID int64, folder string, uidvalidity, maxUID uint32, backfillDone bool, removed int) error {
	nowUnix := s.now().Unix()
	var syncedCount, pendingAI int
	_ = s.db.QueryRowContext(ctx, `SELECT
		COUNT(*),
		COALESCE(SUM(CASE WHEN analysis_status IN ('pending','failed') AND status='pending' THEN 1 ELSE 0 END), 0)
		FROM messages WHERE owner_id=? AND account_id=? AND folder=? AND deleted_at IS NULL`,
		ownerID, accountID, folder).Scan(&syncedCount, &pendingAI)

	_, err := fencedSyncExec(ctx, s.db, `INSERT INTO mail_account_sync_state(
		owner_id,account_id,folder,last_uidvalidity,last_uid,backfill_completed,last_sync_removed,status,
		last_attempt_at,last_success_at,last_error_code,last_error,consecutive_errors,
		synced_messages,pending_ai)
		VALUES(?,?,?,?,?,?,?,'ok',?,?, '', '', 0, ?, ?)
		ON CONFLICT(owner_id,account_id,folder) DO UPDATE SET
			last_uid=CASE
				WHEN mail_account_sync_state.last_uidvalidity <> excluded.last_uidvalidity THEN excluded.last_uid
				WHEN excluded.last_uid > mail_account_sync_state.last_uid THEN excluded.last_uid
				ELSE mail_account_sync_state.last_uid
			END,
			backfill_completed=CASE
				WHEN mail_account_sync_state.last_uidvalidity <> excluded.last_uidvalidity THEN excluded.backfill_completed
				WHEN excluded.backfill_completed=1 THEN 1
				ELSE mail_account_sync_state.backfill_completed
			END,
			last_sync_removed=excluded.last_sync_removed,
			last_uidvalidity=excluded.last_uidvalidity,
			status='ok',
			last_attempt_at=excluded.last_attempt_at,
			last_success_at=excluded.last_success_at,
			last_error_code='',
			last_error='',
			consecutive_errors=0,
			synced_messages=excluded.synced_messages,
			pending_ai=excluded.pending_ai`,
		ownerID, accountID, folder, uidvalidity, maxUID, boolToInt(backfillDone), removed, nowUnix, nowUnix, syncedCount, pendingAI)
	return err
}

// realIMAPFetcher implements MailboxFetcher over TLS using safeMailDialer (SSRF-safe).
type realIMAPFetcher struct {
	dialer *safeMailDialer
}

func (f realIMAPFetcher) dialAndLogin(ctx context.Context, account mailAccount, password string) (*client.Client, *imap.MailboxStatus, error) {
	dialer := f.dialer
	if dialer == nil {
		dialer = newSafeMailDialer(10 * time.Second)
	}
	conn, err := dialer.dialTLS(ctx, account.IMAPHost, account.IMAPPort)
	if err != nil {
		return nil, nil, err
	}
	c, err := client.New(conn)
	if err != nil {
		conn.Close()
		return nil, nil, err
	}
	c.Timeout = 20 * time.Second
	if err = c.Login(account.IMAPUsername, password); err != nil {
		_ = c.Logout()
		return nil, nil, fmt.Errorf("imap auth failed: %w", err)
	}
	// Open folder read-only so syncing does not silently mutate server flags.
	mbox, err := c.Select(account.Folder, true)
	if err != nil {
		_ = c.Logout()
		return nil, nil, fmt.Errorf("imap select mailbox failed: %w", err)
	}
	return c, mbox, nil
}

func (f realIMAPFetcher) TestIMAP(ctx context.Context, account mailAccount, password string) error {
	c, _, err := f.dialAndLogin(ctx, account, password)
	if err != nil {
		return err
	}
	_ = c.Logout()
	return nil
}

func (f realIMAPFetcher) FetchBatch(
	ctx context.Context,
	account mailAccount,
	password string,
	isKnown func(uidvalidity, uid uint32) (bool, error),
) (fetchedMailbox, []fetchedMessage, bool, error) {
	c, mbox, err := f.dialAndLogin(ctx, account, password)
	if err != nil {
		return fetchedMailbox{}, nil, false, err
	}
	defer c.Logout()

	meta := fetchedMailbox{Folder: account.Folder, UIDValidity: mbox.UidValidity}
	if mbox.UidValidity == 0 {
		return meta, nil, false, errors.New("imap mailbox returned zero UIDVALIDITY")
	}

	criteria := imap.NewSearchCriteria()
	if strings.EqualFold(account.SyncMode, "unseen") {
		criteria.WithoutFlags = []string{imap.SeenFlag}
	} else if account.Sync.LastUIDValidity == mbox.UidValidity && account.Sync.BackfillCompleted && account.Sync.LastUID > 0 {
		// Incremental cursor sync: fetch only UIDs strictly after last_uid in the same epoch.
		uidRange := new(imap.SeqSet)
		uidRange.AddRange(account.Sync.LastUID+1, 0)
		criteria.Uid = uidRange
	} else {
		// Controlled initial history backfill (read + unread messages within initial_backfill_days).
		days := account.InitialBackfillDays
		if days <= 0 {
			days = 30
		}
		criteria.Since = time.Now().UTC().AddDate(0, 0, -days)
	}
	uids, err := c.UidSearch(criteria)
	if err != nil {
		return meta, nil, false, err
	}
	if !strings.EqualFold(account.SyncMode, "unseen") {
		// Snapshot current UIDs in folder (non-fatal) so SyncAccount can mark remotely deleted/moved messages.
		if allUIDs, aerr := c.UidSearch(imap.NewSearchCriteria()); aerr == nil {
			meta.ExistingUIDs = allUIDs
		}
	}

	var fresh []uint32
	for _, uid := range uids {
		if account.Sync.LastUIDValidity == mbox.UidValidity && account.Sync.BackfillCompleted && uid <= account.Sync.LastUID {
			continue
		}
		known, kerr := isKnown(mbox.UidValidity, uid)
		if kerr != nil {
			return meta, nil, false, kerr
		}
		if !known {
			fresh = append(fresh, uid)
		}
	}
	if len(fresh) == 0 {
		return meta, nil, false, nil
	}

	slices.Sort(fresh)
	maxPerSync := account.MaxPerSync
	if maxPerSync <= 0 {
		maxPerSync = 20
	}
	more := false
	if len(fresh) > maxPerSync {
		fresh = fresh[:maxPerSync]
		more = true
	}

	uidset := new(imap.SeqSet)
	uidset.AddNum(fresh...)
	boundedFetch := imap.FetchItem(fmt.Sprintf("BODY.PEEK[]<0.%d>", maxMIMEMessageBytes))
	items := []imap.FetchItem{imap.FetchUid, imap.FetchFlags, imap.FetchEnvelope, imap.FetchInternalDate, boundedFetch}

	ch := make(chan *imap.Message, 10)
	done := make(chan error, 1)
	go func() {
		done <- c.UidFetch(uidset, items, ch)
	}()

	var result []fetchedMessage
	for msg := range ch {
		if msg == nil || msg.Uid == 0 || msg.Envelope == nil {
			continue
		}
		seen := false
		for _, fl := range msg.Flags {
			if fl == imap.SeenFlag {
				seen = true
				break
			}
		}
		fm := fetchedMessage{
			UID:        msg.Uid,
			Subject:    decodeHeader(msg.Envelope.Subject),
			MessageID:  strings.TrimSpace(msg.Envelope.MessageId),
			Seen:       seen,
			ReceivedAt: msg.InternalDate.UTC(),
		}
		if fm.ReceivedAt.IsZero() && !msg.Envelope.Date.IsZero() {
			fm.ReceivedAt = msg.Envelope.Date.UTC()
		}
		if len(msg.Envelope.From) > 0 {
			fm.From = msg.Envelope.From[0].Address()
		}
		fm.BodyErr = true
		for _, lit := range msg.Body {
			if lit == nil {
				continue
			}
			raw, rerr := io.ReadAll(io.LimitReader(lit, maxMIMEMessageBytes))
			if rerr != nil {
				fm.BodyErr = true
				break
			}
			fm.Raw = raw
			fm.BodyErr = false
			break
		}
		result = append(result, fm)
	}
	if err = <-done; err != nil {
		return meta, nil, more, err
	}
	if len(result) != len(fresh) {
		return meta, result, more, errors.New("IMAP returned an incomplete batch")
	}
	return meta, result, more, nil
}

func (f realIMAPFetcher) CheckSentMessage(ctx context.Context, account mailAccount, password, sentMessageID, to, subject string, since time.Time) (SentCheckOutcome, error) {
	dialer := f.dialer
	if dialer == nil {
		dialer = newSafeMailDialer(10 * time.Second)
	}
	conn, err := dialer.dialTLS(ctx, account.IMAPHost, account.IMAPPort)
	if err != nil {
		return SentCheckOutcome{}, err
	}
	c, err := client.New(conn)
	if err != nil {
		conn.Close()
		return SentCheckOutcome{}, err
	}
	defer c.Logout()
	c.Timeout = 20 * time.Second
	if err = c.Login(account.IMAPUsername, password); err != nil {
		return SentCheckOutcome{}, fmt.Errorf("imap auth failed: %w", err)
	}

	sentFolder := strings.TrimSpace(account.SentFolder)
	if sentFolder == "" {
		mailboxes := make(chan *imap.MailboxInfo, 32)
		done := make(chan error, 1)
		go func() {
			done <- c.List("", "*", mailboxes)
		}()
		var candidates []string
		for m := range mailboxes {
			if m == nil {
				continue
			}
			for _, attr := range m.Attributes {
				if strings.EqualFold(attr, `\Sent`) {
					sentFolder = m.Name
					break
				}
			}
			lower := strings.ToLower(m.Name)
			if lower == "sent" || lower == "sent items" || lower == "sent mail" || strings.HasSuffix(lower, "/sent mail") || strings.Contains(lower, "отправленные") {
				candidates = append(candidates, m.Name)
			}
		}
		_ = <-done
		if sentFolder == "" && len(candidates) > 0 {
			sentFolder = candidates[0]
		}
	}
	if sentFolder == "" {
		return SentCheckOutcome{Supported: false, Detail: "папка «Отправленные» не обнаружена на IMAP-сервере"}, nil
	}
	if _, err = c.Select(sentFolder, true); err != nil {
		return SentCheckOutcome{Supported: false, Folder: sentFolder, Detail: "не удалось открыть папку «Отправленные»"}, nil
	}

	criteria := imap.NewSearchCriteria()
	if strings.TrimSpace(sentMessageID) != "" {
		criteria.Header.Set("Message-ID", strings.TrimSpace(sentMessageID))
	} else {
		if strings.TrimSpace(to) != "" {
			criteria.Header.Set("To", strings.TrimSpace(to))
		}
		if strings.TrimSpace(subject) != "" {
			criteria.Header.Set("Subject", strings.TrimSpace(subject))
		}
		if !since.IsZero() {
			criteria.Since = since.Add(-24 * time.Hour)
		}
	}
	uids, err := c.UidSearch(criteria)
	if err != nil {
		return SentCheckOutcome{Supported: true, Folder: sentFolder, Detail: "ошибка поиска в папке «Отправленные»"}, err
	}
	if len(uids) > 0 {
		return SentCheckOutcome{
			Supported:  true,
			Found:      true,
			Folder:     sentFolder,
			MatchedUID: uids[len(uids)-1],
			Detail:     fmt.Sprintf("совпадение найдено в папке «%s» (UID %d)", sentFolder, uids[len(uids)-1]),
		}, nil
	}
	return SentCheckOutcome{
		Supported: true,
		Found:     false,
		Folder:    sentFolder,
		Detail:    fmt.Sprintf("письмо не найдено в папке «%s»", sentFolder),
	}, nil
}

// startScopedSyncLoop polls enabled accounts of the confirmed local owner according to each
// account's independent sync_interval_seconds. Only started when explicitly opted in.
func startScopedSyncLoop(ctx context.Context, app *App, tickInterval time.Duration) {
	if app == nil || app.SyncService == nil {
		return
	}
	if tickInterval <= 0 || tickInterval > 30*time.Second {
		tickInterval = 15 * time.Second
	}
	app.background(func() {
		for {
			if ctx.Err() != nil {
				return
			}
			var ownerID int64
			if err := db.QueryRowContext(ctx, `SELECT id FROM users WHERE login=?`, ownerLogin).Scan(&ownerID); err == nil {
				store := mailStore{db: db, ownerID: ownerID}
				if accounts, err := store.accounts(ctx); err == nil {
					now := time.Now()
					for _, account := range accounts {
						if ctx.Err() != nil {
							return
						}
						if !account.Enabled || account.Archived || account.IMAPHost == "" {
							continue
						}
						if !accountDueForSync(account, now) {
							continue
						}
						_ = app.SyncService.SyncAccount(ctx, ownerID, account.ID)
					}
				}
			}
			if !waitPeriod(ctx, tickInterval) {
				return
			}
		}
	})
}

func accountDueForSync(account mailAccount, now time.Time) bool {
	if account.Sync.LastAttemptAt == "" {
		return true
	}
	lastAttempt, err := time.Parse(time.RFC3339, account.Sync.LastAttemptAt)
	if err != nil {
		return true
	}
	interval := time.Duration(account.SyncIntervalSeconds) * time.Second
	if interval < 30*time.Second {
		interval = 30 * time.Second
	}
	// Exponential backoff on consecutive errors (capped at 1 hour)
	if account.Sync.ConsecutiveErrors > 0 {
		shift := min(account.Sync.ConsecutiveErrors, 5)
		backoff := interval * time.Duration(1<<shift)
		if backoff > time.Hour {
			backoff = time.Hour
		}
		interval = backoff
	}
	return now.Sub(lastAttempt) >= interval
}
