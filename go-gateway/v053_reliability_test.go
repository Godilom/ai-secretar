package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fakeV053Fetcher struct {
	batches     []fakeV053Batch
	callCount   int
	sentOutcome SentCheckOutcome
	sentErr     error
	sentChecks  int
}

type fakeV053Batch struct {
	mbox fetchedMailbox
	msgs []fetchedMessage
	more bool
	err  error
}

func (f *fakeV053Fetcher) FetchBatch(ctx context.Context, account mailAccount, password string, isKnown func(uidvalidity, uid uint32) (bool, error)) (fetchedMailbox, []fetchedMessage, bool, error) {
	idx := f.callCount
	f.callCount++
	if idx >= len(f.batches) {
		return fetchedMailbox{Folder: account.Folder, UIDValidity: 100}, nil, false, nil
	}
	b := f.batches[idx]
	var out []fetchedMessage
	for _, m := range b.msgs {
		known, err := isKnown(b.mbox.UIDValidity, m.UID)
		if err != nil {
			return b.mbox, nil, false, err
		}
		if !known {
			out = append(out, m)
		}
	}
	return b.mbox, out, b.more, b.err
}

func (f *fakeV053Fetcher) CheckSentMessage(ctx context.Context, account mailAccount, password, sentMessageID, to, subject string, since time.Time) (SentCheckOutcome, error) {
	f.sentChecks++
	return f.sentOutcome, f.sentErr
}

type fakeV053Calendar struct {
	events map[int64]map[string]calendarEvent
	nextID int
}

func newFakeV053Calendar() *fakeV053Calendar {
	return &fakeV053Calendar{events: map[int64]map[string]calendarEvent{}}
}

func (c *fakeV053Calendar) put(ownerID int64, ev calendarEvent) {
	if c.events[ownerID] == nil {
		c.events[ownerID] = map[string]calendarEvent{}
	}
	c.events[ownerID][ev.ID] = ev
}

func (c *fakeV053Calendar) ListScopedEvents(ctx context.Context, caller calendarCaller, from, to, timezone string) (calendarListResult, error) {
	out := []calendarEvent{}
	for _, ev := range c.events[caller.OwnerID] {
		out = append(out, ev)
	}
	return calendarListResult{Timezone: timezone, Events: out}, nil
}

func (c *fakeV053Calendar) GetScopedEvent(ctx context.Context, caller calendarCaller, id, timezone string) (calendarEvent, error) {
	if ev, ok := c.events[caller.OwnerID][id]; ok {
		return ev, nil
	}
	return calendarEvent{}, CalendarToolError{Code: "not_found"}
}

func (c *fakeV053Calendar) SearchScopedEvents(ctx context.Context, caller calendarCaller, query, from, to, timezone string) (calendarListResult, error) {
	q := strings.ToLower(strings.TrimSpace(query))
	out := []calendarEvent{}
	for _, ev := range c.events[caller.OwnerID] {
		if q == "" || strings.Contains(strings.ToLower(ev.Title), q) || strings.Contains(strings.ToLower(ev.Description), q) {
			out = append(out, ev)
		}
	}
	return calendarListResult{Timezone: timezone, Events: out}, nil
}

func (c *fakeV053Calendar) CheckScopedConflicts(ctx context.Context, caller calendarCaller, start, end string, durationMinutes int, excludeEventID, timezone string) (calendarConflictsResult, error) {
	out := []calendarEvent{}
	for _, ev := range c.events[caller.OwnerID] {
		if ev.ID == excludeEventID {
			continue
		}
		if ev.Start < end && ev.End > start {
			out = append(out, ev)
		}
	}
	return calendarConflictsResult{HasConflicts: len(out) > 0, Conflicts: out}, nil
}

func (c *fakeV053Calendar) FindScopedFreeSlots(ctx context.Context, caller calendarCaller, date string, durationMinutes int, workStartHour, workEndHour *int, timezone string) (calendarFreeSlotsResult, error) {
	return calendarFreeSlotsResult{Date: date, Timezone: timezone}, nil
}

func (c *fakeV053Calendar) CreateScopedEvent(ctx context.Context, caller calendarCaller, params calendarCreateParams) (createdEvent, error) {
	c.nextID++
	ev := calendarEvent{
		ID:           fmt.Sprintf("ev-%d", c.nextID),
		Title:        params.Title,
		Start:        params.Start,
		End:          params.End,
		StartRFC3339: params.Start,
		EndRFC3339:   params.End,
		Timezone:     params.Timezone,
		Source:       params.Source,
		SourceRef:    params.SourceRef,
		Revision:     1,
	}
	c.put(caller.OwnerID, ev)
	return createdEvent{Event: ev}, nil
}

func (c *fakeV053Calendar) UpdateScopedEvent(ctx context.Context, caller calendarCaller, id string, params calendarUpdateParams) (createdEvent, error) {
	ev, ok := c.events[caller.OwnerID][id]
	if !ok {
		return createdEvent{}, CalendarToolError{Code: "not_found"}
	}
	if params.Title != nil {
		ev.Title = *params.Title
	}
	ev.Revision++
	c.put(caller.OwnerID, ev)
	return createdEvent{Event: ev}, nil
}

func (c *fakeV053Calendar) DeleteScopedEvent(ctx context.Context, caller calendarCaller, id string) error {
	if _, ok := c.events[caller.OwnerID][id]; !ok {
		return CalendarToolError{Code: "not_found"}
	}
	delete(c.events[caller.OwnerID], id)
	return nil
}

func TestV053MigrationV10ToV11RollbackAndPreservation(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "core.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if err = migrateGateway(ctx, raw, dir, gatewayMigrations[:10]); err != nil {
		t.Fatal(err)
	}
	migrationScalar(t, raw, 10, "PRAGMA user_version")
	migrationExec(t, raw, `INSERT INTO users(id,login,password_hash,created_at) VALUES(1,'alice','h',100)`)
	migrationExec(t, raw, `INSERT INTO mail_accounts(id,owner_id,provider,account_key,display_name,sender_address) VALUES(10,1,'imap','a@ex.invalid','A','a@ex.invalid')`)
	migrationExec(t, raw, `INSERT INTO mailbox_epochs(owner_id,account_id,folder,uidvalidity) VALUES(1,10,'INBOX',1)`)
	migrationExec(t, raw, `INSERT INTO messages(id,owner_id,account_id,folder,uidvalidity,uid,from_addr,subject,body,received_at,status) VALUES(50,1,10,'INBOX',1,5,'x@ex.invalid','Preserved','hello',1000,'pending')`)

	// Inject DDL failure on v11 -> must roll back cleanly to v10.
	failing := append(append([]gatewayMigration{}, gatewayMigrations[:10]...), gatewayMigration{
		name: "injected v11 failure",
		apply: func(ctx context.Context, tx *sql.Tx, d string) error {
			if err := migrateMailCalendarReliability(ctx, tx, d); err != nil {
				return err
			}
			return errors.New("injected rollback")
		},
	})
	if err = migrateGateway(ctx, raw, dir, failing); err == nil {
		t.Fatal("expected injected migration failure")
	}
	migrationScalar(t, raw, 10, "PRAGMA user_version")

	// Clean upgrade v10 -> v11 preserves all rows and creates new tables/columns.
	if err = migrateGateway(ctx, raw, dir, gatewayMigrations); err != nil {
		t.Fatal(err)
	}
	migrationScalar(t, raw, len(gatewayMigrations), "PRAGMA user_version")
	migrationScalar(t, raw, 1, `SELECT count(*) FROM messages WHERE id=50 AND subject='Preserved' AND is_unread=1`)
	migrationScalar(t, raw, 0, `SELECT count(*) FROM message_attachments`)
	migrationScalar(t, raw, 0, `SELECT count(*) FROM calendar_reconciliations`)
	migrationScalar(t, raw, 0, `SELECT count(*) FROM durable_jobs_archive`)
}

func TestV053IncrementalSyncBackfillUIDValidityDeleteAndInterrupt(t *testing.T) {
	database, _ := durableFixture(t)
	ctx := context.Background()
	box, _ := newSecretBoxFromHex(strings.Repeat("a", 64))
	durableAccount(t, database, 1, 11)
	tx, _ := database.Begin()
	if err := (accountSecretStore{db: database, box: box}).putTx(ctx, tx, 1, 11, secretKindIMAPPassword, "imap-pass"); err != nil {
		t.Fatal(err)
	}
	_ = tx.Commit()
	migrationExec(t, database, `UPDATE mail_accounts SET imap_host='imap.example.com', imap_port=993, imap_username='a@example.com', sync_mode='all', initial_backfill_days=30 WHERE owner_id=1 AND id=11`)

	fetcher := &fakeV053Fetcher{
		batches: []fakeV053Batch{
			// 1. Initial backfill with BOTH read (Seen=true) and unread (Seen=false), plus an interrupted message (BodyErr=true).
			{
				mbox: fetchedMailbox{Folder: "INBOX", UIDValidity: 500},
				msgs: []fetchedMessage{
					{UID: 1, From: "boss@ex.invalid", Subject: "Read history", Seen: true, MessageID: "<m1@ex.invalid>", ReceivedAt: time.Unix(1700000100, 0), Raw: []byte("Subject: Read history\r\n\r\nAlready read body")},
					{UID: 2, From: "peer@ex.invalid", Subject: "Interrupted", Seen: false, BodyErr: true},
				},
			},
			// 2. Retry after interruption: UID 1 is skipped (deduped), UID 2 + UID 3 succeed; ExistingUIDs=[1,2,3].
			{
				mbox: fetchedMailbox{Folder: "INBOX", UIDValidity: 500, ExistingUIDs: []uint32{1, 2, 3}},
				msgs: []fetchedMessage{
					{UID: 1, From: "boss@ex.invalid", Subject: "Read history", Seen: true, Raw: []byte("Subject: Read history\r\n\r\nAlready read body")},
					{UID: 2, From: "peer@ex.invalid", Subject: "Recovered", Seen: false, MessageID: "<m2@ex.invalid>", ReceivedAt: time.Unix(1700000200, 0), Raw: []byte("Subject: Recovered\r\n\r\nRecovered body")},
					{UID: 3, From: "team@ex.invalid", Subject: "Unread 3", Seen: false, MessageID: "<m3@ex.invalid>", ReceivedAt: time.Unix(1700000300, 0), Raw: []byte("Subject: Unread 3\r\n\r\nBody 3")},
				},
			},
			// 3. Remote deletion/move of UID 1 (only UIDs 2,3 remain in folder).
			{
				mbox: fetchedMailbox{Folder: "INBOX", UIDValidity: 500, ExistingUIDs: []uint32{2, 3}},
				msgs: nil,
			},
			// 4. UIDVALIDITY changes 500 -> 600 with colliding UID=1! Previous decisions must NOT be overwritten.
			{
				mbox: fetchedMailbox{Folder: "INBOX", UIDValidity: 600, ExistingUIDs: []uint32{1}},
				msgs: []fetchedMessage{
					{UID: 1, From: "newepoch@ex.invalid", Subject: "Epoch 600 UID 1", Seen: false, ReceivedAt: time.Unix(1700000400, 0), Raw: []byte("Subject: Epoch 600\r\n\r\nNew epoch")},
				},
			},
		},
	}

	svc := newMailSyncService(database, box, fetcher, nil)
	// Batch 1 fails with incomplete message, but UID 1 MUST already be durably persisted with is_unread=0.
	if err := svc.SyncAccount(ctx, 1, 11); err == nil {
		t.Fatal("expected error on interrupted batch")
	}
	migrationScalar(t, database, 1, `SELECT count(*) FROM messages WHERE owner_id=1 AND account_id=11 AND uid=1 AND is_unread=0`)
	migrationScalar(t, database, 1, `SELECT last_uid FROM mail_account_sync_state WHERE owner_id=1 AND account_id=11`)

	// Batch 2 completes recovery without duplicating UID 1.
	if err := svc.SyncAccount(ctx, 1, 11); err != nil {
		t.Fatalf("recovery sync failed: %v", err)
	}
	migrationScalar(t, database, 3, `SELECT count(*) FROM messages WHERE owner_id=1 AND account_id=11`)
	migrationScalar(t, database, 3, `SELECT last_uid FROM mail_account_sync_state WHERE owner_id=1 AND account_id=11`)
	migrationScalar(t, database, 1, `SELECT backfill_completed FROM mail_account_sync_state WHERE owner_id=1 AND account_id=11`)

	// User edits status of UID 1 before remote deletion + UIDVALIDITY change.
	migrationExec(t, database, `UPDATE messages SET status='draft_ready', draft='User decision' WHERE owner_id=1 AND account_id=11 AND uidvalidity=500 AND uid=1`)

	// Batch 3 detects UID 1 vanished remotely -> marks remote_deleted=1 while preserving draft/status!
	if err := svc.SyncAccount(ctx, 1, 11); err != nil {
		t.Fatalf("delete reconciliation sync failed: %v", err)
	}
	migrationScalar(t, database, 1, `SELECT count(*) FROM messages WHERE owner_id=1 AND uidvalidity=500 AND uid=1 AND remote_deleted=1 AND status='draft_ready' AND draft='User decision'`)

	// Batch 4 switches UIDVALIDITY to 600 with colliding UID 1 -> stored as separate row, old row preserved!
	if err := svc.SyncAccount(ctx, 1, 11); err != nil {
		t.Fatalf("UIDVALIDITY epoch change sync failed: %v", err)
	}
	migrationScalar(t, database, 4, `SELECT count(*) FROM messages WHERE owner_id=1 AND account_id=11`)
	migrationScalar(t, database, 600, `SELECT last_uidvalidity FROM mail_account_sync_state WHERE owner_id=1 AND account_id=11`)
	migrationScalar(t, database, 1, `SELECT count(*) FROM messages WHERE owner_id=1 AND uidvalidity=500 AND uid=1 AND draft='User decision'`)
}

func TestV053AttachmentsSafetyAndThreeOwnerIsolation(t *testing.T) {
	database, q := durableFixture(t)
	ctx := context.Background()
	box, _ := newSecretBoxFromHex(strings.Repeat("b", 64))
	if err := createUser("alice", "alice-password-12345"); err != nil {
		t.Fatal(err)
	}
	if err := createUser("bob", "bob-password-12345"); err != nil {
		t.Fatal(err)
	}
	if err := createUser("charlie", "charlie-password-12345"); err != nil {
		t.Fatal(err)
	}
	var aliceID, bobID, charlieID int64
	_ = database.QueryRow(`SELECT id FROM users WHERE login='alice'`).Scan(&aliceID)
	_ = database.QueryRow(`SELECT id FROM users WHERE login='bob'`).Scan(&bobID)
	_ = database.QueryRow(`SELECT id FROM users WHERE login='charlie'`).Scan(&charlieID)
	durableAccount(t, database, aliceID, 101)
	tx, _ := database.Begin()
	_ = (accountSecretStore{db: database, box: box}).putTx(ctx, tx, aliceID, 101, secretKindIMAPPassword, "pw")
	_ = tx.Commit()
	migrationExec(t, database, `UPDATE mail_accounts SET imap_host='imap.example.com', imap_port=993, imap_username='a@example.com' WHERE owner_id=? AND id=101`, aliceID)

	safePayload := base64.StdEncoding.EncodeToString([]byte("%PDF-1.4\nInvoice PDF contents"))
	exePayload := base64.StdEncoding.EncodeToString([]byte("MZ-fake-executable"))
	oversized := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte("A"), maxAttachmentBytes+100))

	rawMIME := strings.Join([]string{
		"From: billing@vendor.invalid",
		"To: alice@example.com",
		"Subject: Invoice with attachments",
		"MIME-Version: 1.0",
		`Content-Type: multipart/mixed; boundary="b123"`,
		"",
		"--b123",
		"Content-Type: text/plain; charset=utf-8",
		"",
		"Please find attached invoice.",
		"--b123",
		"Content-Type: application/pdf",
		`Content-Disposition: attachment; filename="../../invoices/Q4_2026.pdf"`,
		"Content-Transfer-Encoding: base64",
		"",
		safePayload,
		"--b123",
		"Content-Type: application/x-msdownload",
		`Content-Disposition: attachment; filename="payload.exe"`,
		"Content-Transfer-Encoding: base64",
		"",
		exePayload,
		"--b123",
		"Content-Type: application/octet-stream",
		`Content-Disposition: attachment; filename="huge.bin"`,
		"Content-Transfer-Encoding: base64",
		"",
		oversized,
		"--b123--",
		"",
	}, "\r\n")

	fetcher := &fakeV053Fetcher{
		batches: []fakeV053Batch{{
			mbox: fetchedMailbox{Folder: "INBOX", UIDValidity: 10},
			msgs: []fetchedMessage{{UID: 1, From: "billing@vendor.invalid", Subject: "Invoice", Raw: []byte(rawMIME)}},
		}},
	}
	svc := newMailSyncService(database, box, fetcher, nil)
	if err := svc.SyncAccount(ctx, aliceID, 101); err != nil {
		t.Fatalf("sync failed: %v", err)
	}

	var msgID int64
	if err := database.QueryRow(`SELECT id FROM messages WHERE owner_id=? AND account_id=101`, aliceID).Scan(&msgID); err != nil {
		t.Fatal(err)
	}
	app := durableApp(t, database, q)
	handler := newAPIHandler(nil, app)

	aliceTok, _, _ := newSession(aliceID)
	bobTok, _, _ := newSession(bobID)
	charlieTok, _, _ := newSession(charlieID)

	// Alice reads message -> sees 3 attachment metadata entries (sanitized filename, 1 downloadable, 2 blocked).
	req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/emails/%d", msgID), nil)
	req.Header.Set("Authorization", "Bearer "+aliceTok)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("GET email failed: %d %s", rec.Code, rec.Body.String())
	}
	var msg scopedMessage
	_ = json.Unmarshal(rec.Body.Bytes(), &msg)
	if len(msg.Attachments) != 3 {
		t.Fatalf("expected 3 attachments, got %d: %+v", len(msg.Attachments), msg.Attachments)
	}
	if msg.Attachments[0].Filename != "Q4_2026.pdf" || !msg.Attachments[0].Downloadable || msg.Attachments[0].SHA256 == "" {
		t.Fatalf("unexpected safe attachment: %+v", msg.Attachments[0])
	}
	if msg.Attachments[1].BlockedReason != "blocked_file_type" || msg.Attachments[1].Downloadable {
		t.Fatalf("exe attachment not blocked: %+v", msg.Attachments[1])
	}
	if msg.Attachments[2].BlockedReason != "size_limit_exceeded" || msg.Attachments[2].Downloadable {
		t.Fatalf("oversized attachment not blocked: %+v", msg.Attachments[2])
	}

	// Alice downloads safe attachment with sandbox CSP & attachment disposition.
	dlURL := fmt.Sprintf("/api/emails/%d/attachments/%d", msgID, msg.Attachments[0].ID)
	req = httptest.NewRequest(http.MethodGet, dlURL, nil)
	req.Header.Set("Authorization", "Bearer "+aliceTok)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != 200 || rec.Body.String() != "%PDF-1.4\nInvoice PDF contents" {
		t.Fatalf("safe attachment download failed: %d %q", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Header().Get("Content-Disposition"), "attachment") || !strings.Contains(rec.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("missing safe download headers: %v", rec.Header())
	}

	// Blocked executable attachment returns 403 even for Alice.
	req = httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/emails/%d/attachments/%d", msgID, msg.Attachments[1].ID), nil)
	req.Header.Set("Authorization", "Bearer "+aliceTok)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for blocked attachment, got %d", rec.Code)
	}

	// Bob and Charlie get 404 (strict 3-owner isolation).
	for name, tok := range map[string]string{"bob": bobTok, "charlie": charlieTok} {
		req = httptest.NewRequest(http.MethodGet, dlURL, nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		rec = httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s accessed alice attachment: %d", name, rec.Code)
		}
	}
}

func TestV053TrustedAuthenticationResultsOnly(t *testing.T) {
	// Untrusted header must NEVER be accepted as verified.
	spoofed := parseTrustedAuthResults([]string{"attacker.invalid; spf=pass dkim=pass dmarc=pass"}, "mx.yandex.ru")
	if spoofed.Trusted || spoofed.Source != "unverified_header" || spoofed.SPF != "" || spoofed.CryptographicallyVerified {
		t.Fatalf("untrusted auth header leaked as trusted: %+v", spoofed)
	}

	// Trusted host header parsed honestly with CryptographicallyVerified=false and warning on dmarc=fail.
	trustedFail := parseTrustedAuthResults([]string{"mx1.mx.yandex.ru; spf=fail dkim=fail dmarc=fail"}, "mx.yandex.ru")
	if trustedFail.Trusted || trustedFail.Source != "unverified_header" || trustedFail.CryptographicallyVerified || trustedFail.DMARC != "fail" || trustedFail.Warning == "" {
		t.Fatalf("trusted fail auth header not parsed properly: %+v", trustedFail)
	}

	trustedPass := parseTrustedAuthResults([]string{"mx.yandex.ru; spf=pass dkim=pass dmarc=pass"}, "mx.yandex.ru")
	if trustedPass.Trusted || trustedPass.SPF != "pass" || trustedPass.DKIM != "pass" || trustedPass.DMARC != "pass" || trustedPass.CryptographicallyVerified || trustedPass.Warning != "" {
		t.Fatalf("trusted pass auth header mismatch: %+v", trustedPass)
	}
}

func TestV053SentFolderSendUnknownReconcileNeverAutoResends(t *testing.T) {
	database, q := durableFixture(t)
	ctx := context.Background()
	box, _ := newSecretBoxFromHex(strings.Repeat("c", 64))
	durableAccount(t, database, 1, 11)
	durableAccount(t, database, 2, 22)
	tx, _ := database.Begin()
	_ = (accountSecretStore{db: database, box: box}).putTx(ctx, tx, 1, 11, secretKindIMAPPassword, "pw")
	_ = tx.Commit()
	migrationExec(t, database, `INSERT INTO mailbox_epochs(owner_id,account_id,folder,uidvalidity) VALUES(1,11,'INBOX',1)`)
	migrationExec(t, database, `INSERT INTO messages(id,owner_id,account_id,folder,uidvalidity,uid,from_addr,subject,body,received_at,status,draft,revision,sent_message_id)
		VALUES(801,1,11,'INBOX',1,1,'client@ex.invalid','Quote','hi',1700000000,'send_unknown','Draft reply',3,'<aisec.1.801.3.abc@ex.invalid>')`)

	sendCalls := 0
	fetcher := &fakeV053Fetcher{
		sentOutcome: SentCheckOutcome{Supported: true, Found: false, Folder: "Sent", Detail: "not found"},
	}
	app := durableApp(t, database, q)
	app.Secrets = box
	app.SentChecker = fetcher
	app.SendOwnedMail = func(context.Context, mailAccount, mailPreview) error {
		sendCalls++
		return nil
	}
	handler := newAPIHandler(nil, app)
	tok1, _, _ := newSession(1)
	tok2, _, _ := newSession(2)

	// 1. Not found in Sent -> status remains send_unknown, ZERO auto-resend!
	req := httptest.NewRequest(http.MethodPost, "/api/emails/801/reconcile", strings.NewReader(`{"action":"check_sent","apply":true,"expected_revision":3}`))
	req.Header.Set("Authorization", "Bearer "+tok1)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != 200 || sendCalls != 0 {
		t.Fatalf("unexpected check_sent response: %d sendCalls=%d body=%s", rec.Code, sendCalls, rec.Body.String())
	}
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out["found"] != false || out["resolved"] != false {
		t.Fatalf("expected found=false resolved=false, got %+v", out)
	}
	migrationScalar(t, database, 1, `SELECT count(*) FROM messages WHERE id=801 AND status='send_unknown'`)

	// 2. Owner 2 blocked (404).
	req = httptest.NewRequest(http.MethodPost, "/api/emails/801/reconcile", strings.NewReader(`{"action":"check_sent","apply":true,"expected_revision":3}`))
	req.Header.Set("Authorization", "Bearer "+tok2)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("owner 2 accessed owner 1 send_unknown reconcile: %d", rec.Code)
	}

	// 3. Found in Sent with apply=true -> transitions send_unknown -> sent cleanly without resending!
	fetcher.sentOutcome = SentCheckOutcome{Supported: true, Found: true, Folder: "Sent", MatchedUID: 42, Detail: "found UID 42"}
	req = httptest.NewRequest(http.MethodPost, "/api/emails/801/reconcile", strings.NewReader(`{"action":"check_sent","apply":true,"expected_revision":3}`))
	req.Header.Set("Authorization", "Bearer "+tok1)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != 200 || sendCalls != 0 {
		t.Fatalf("check_sent apply failed: %d sendCalls=%d body=%s", rec.Code, sendCalls, rec.Body.String())
	}
	migrationScalar(t, database, 1, `SELECT count(*) FROM messages WHERE id=801 AND status='sent' AND revision=4`)
}

func TestV053CalendarUnknownReconcileHistoryMultiDayAndPurge(t *testing.T) {
	database, q := durableFixture(t)
	durableAccount(t, database, 1, 11)
	durableAccount(t, database, 2, 22)
	migrationExec(t, database, `UPDATE mail_accounts SET archived_at=unixepoch(), enabled=0 WHERE owner_id=1 AND id=11`)
	migrationExec(t, database, `INSERT INTO mailbox_epochs(owner_id,account_id,folder,uidvalidity) VALUES(1,11,'INBOX',1)`)
	migrationExec(t, database, `INSERT INTO messages(id,owner_id,account_id,folder,uidvalidity,uid,from_addr,subject,body,received_at,status,revision,meeting_title,meeting_start,meeting_end,calendar_status)
		VALUES(901,1,11,'INBOX',1,1,'a@ex.invalid','Sync Call','body',1700000000,'pending',2,'Sync Call','2026-12-26 10:00','2026-12-26 11:00','unknown'),
		      (902,1,11,'INBOX',1,2,'b@ex.invalid','Lost Event','body',1700000100,'pending',2,'Lost Event','2026-12-27 10:00','2026-12-27 11:00','unknown')`)
	migrationExec(t, database, `INSERT INTO message_calendar_links(owner_id,message_id,idempotency_key,status,title,timezone)
		VALUES(1,901,'owner:1:message:901','unknown','Sync Call','Europe/Moscow'),
		      (1,902,'owner:1:message:902','unknown','Lost Event','Europe/Moscow')`)

	cal := newFakeV053Calendar()
	cal.put(1, calendarEvent{ID: "cal-901", Title: "Sync Call", Start: "2026-12-26 10:00", End: "2026-12-26 11:00", Source: "email", SourceRef: "message:901", Revision: 1})

	app := durableApp(t, database, q)
	app.ScopedCalendar = cal
	handler := newAPIHandler(nil, app)
	tok1, _, _ := newSession(1)
	tok2, _, _ := newSession(2)

	// 1. Account purge MUST be blocked (409) while calendar_status='unknown' exists!
	req := httptest.NewRequest(http.MethodPost, "/api/accounts/11/purge", strings.NewReader(`{"confirm":true}`))
	req.Header.Set("Authorization", "Bearer "+tok1)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 purge blocked by calendar_status=unknown, got %d", rec.Code)
	}

	// 2. Stale revision rejected (409); foreign owner rejected (404).
	req = httptest.NewRequest(http.MethodPost, "/api/emails/901/calendar/reconcile", strings.NewReader(`{"action":"verify","apply":true,"expected_revision":99}`))
	req.Header.Set("Authorization", "Bearer "+tok1)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 stale revision, got %d", rec.Code)
	}
	req = httptest.NewRequest(http.MethodPost, "/api/emails/901/calendar/reconcile", strings.NewReader(`{"action":"verify","apply":true,"expected_revision":2}`))
	req.Header.Set("Authorization", "Bearer "+tok2)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("owner 2 accessed owner 1 calendar reconcile: %d", rec.Code)
	}

	// 3. Reconcile 901 via verify+apply -> finds cal-901 in Calendar MCP and marks created!
	req = httptest.NewRequest(http.MethodPost, "/api/emails/901/calendar/reconcile", strings.NewReader(`{"action":"verify","apply":true,"expected_revision":2}`))
	req.Header.Set("Authorization", "Bearer "+tok1)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("reconcile 901 failed: %d %s", rec.Code, rec.Body.String())
	}
	migrationScalar(t, database, 1, `SELECT count(*) FROM messages WHERE id=901 AND calendar_status='created' AND calendar_event_id='cal-901' AND revision=3`)

	// 4. Reconcile 902 -> verify finds nothing, then confirm_absent resets status and records history.
	req = httptest.NewRequest(http.MethodPost, "/api/emails/902/calendar/reconcile", strings.NewReader(`{"action":"verify","apply":true,"expected_revision":2}`))
	req.Header.Set("Authorization", "Bearer "+tok1)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("verify 902 failed: %d", rec.Code)
	}
	req = httptest.NewRequest(http.MethodPost, "/api/emails/902/calendar/reconcile", strings.NewReader(`{"action":"confirm_absent","expected_revision":2,"note":"verified missing"}`))
	req.Header.Set("Authorization", "Bearer "+tok1)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("confirm_absent 902 failed: %d %s", rec.Code, rec.Body.String())
	}
	migrationScalar(t, database, 2, `SELECT count(*) FROM calendar_reconciliations WHERE owner_id=1`)

	// 5. Now all unknown calendar ops are resolved -> purgeAccount SUCCEEDS (204)!
	req = httptest.NewRequest(http.MethodPost, "/api/accounts/11/purge", strings.NewReader(`{"confirm":true}`))
	req.Header.Set("Authorization", "Bearer "+tok1)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected 204 purge after reconciliation, got %d %s", rec.Code, rec.Body.String())
	}

	// 6. Standalone unknown calendar operation create/update/delete reconciliation.
	migrationExec(t, database, `INSERT INTO calendar_operations(id,owner_id,operation_key,operation,event_id,title,status,revision)
		VALUES(50,1,'op-key-50','delete','cal-gone','Old Meeting','unknown',1)`)
	req = httptest.NewRequest(http.MethodPost, "/api/calendar/operations/50/reconcile", strings.NewReader(`{"action":"verify","apply":true,"expected_revision":1}`))
	req.Header.Set("Authorization", "Bearer "+tok1)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("standalone op reconcile failed: %d %s", rec.Code, rec.Body.String())
	}
	migrationScalar(t, database, 1, `SELECT count(*) FROM calendar_operations WHERE id=50 AND status='resolved' AND resolved_decision='confirm_applied'`)
}

func TestV053PaginationCountsTwoThousandMessagesAndThreeOwners(t *testing.T) {
	database, q := durableFixture(t)
	if err := createUser("charlie", "charlie-pass-12345"); err != nil {
		t.Fatal(err)
	}
	var charlieID int64
	_ = database.QueryRow(`SELECT id FROM users WHERE login='charlie'`).Scan(&charlieID)

	durableAccount(t, database, 1, 11)
	durableAccount(t, database, 1, 12)
	durableAccount(t, database, 2, 21)
	durableAccount(t, database, charlieID, 31)
	migrationExec(t, database, `INSERT INTO mailbox_epochs(owner_id,account_id,folder,uidvalidity) VALUES(1,11,'INBOX',1),(1,12,'INBOX',1),(2,21,'INBOX',1),(?,31,'INBOX',1)`, charlieID)

	// Insert 2000 synthetic messages for Owner 1 (with intentional tied timestamps to test (received_at,id) tie-breaking!),
	// plus foreign messages for Owner 2 and Owner 3.
	tx, err := database.Begin()
	if err != nil {
		t.Fatal(err)
	}
	stmt, err := tx.Prepare(`INSERT INTO messages(owner_id,account_id,folder,uidvalidity,uid,from_addr,subject,body,received_at,status,urgency,is_unread) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 2000; i++ {
		acc := int64(11)
		if i%2 == 0 {
			acc = 12
		}
		status := "pending"
		urgency := "обычная"
		if i%10 == 0 {
			status = "sent"
		} else if i%7 == 0 {
			status = "draft_ready"
			urgency = "высокая"
		}
		unread := 1
		if i%3 == 0 {
			unread = 0
		}
		subj := fmt.Sprintf("Message #%04d", i)
		if i%50 == 0 {
			subj = fmt.Sprintf("Договор специальный #%04d", i)
		}
		// Group 5 messages per timestamp to exercise exact (received_at, id) keyset tie-breaking.
		ts := int64(1700000000 + (i / 5))
		if _, err = stmt.Exec(1, acc, "INBOX", 1, i, "sender@ex.invalid", subj, "body text", ts, status, urgency, unread); err != nil {
			t.Fatal(err)
		}
	}
	_, _ = stmt.Exec(2, 21, "INBOX", 1, 1, "foreign@ex.invalid", "Договор специальный Bob", "secret", 1700999999, "pending", "высокая", 1)
	_, _ = stmt.Exec(charlieID, 31, "INBOX", 1, 1, "foreign@ex.invalid", "Договор специальный Charlie", "secret", 1700999999, "pending", "высокая", 1)
	stmt.Close()
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}

	app := durableApp(t, database, q)
	handler := newAPIHandler(nil, app)
	tok1, _, _ := newSession(1)

	// 1. Walk EVERY page of all 2000 messages (limit=150) -> 0 duplicates, 0 skips, strict DESC order!
	seen := map[int64]bool{}
	cursor := ""
	var prevTS, prevID int64 = 1<<62 - 1, 1<<62 - 1
	pages := 0
	for {
		u := "/api/emails?category=all&limit=150"
		if cursor != "" {
			u += "&cursor=" + cursor
		}
		req := httptest.NewRequest(http.MethodGet, u, nil)
		req.Header.Set("Authorization", "Bearer "+tok1)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("page %d failed: %d %s", pages, rec.Code, rec.Body.String())
		}
		var items []scopedMessage
		if err := json.Unmarshal(rec.Body.Bytes(), &items); err != nil {
			t.Fatal(err)
		}
		for _, m := range items {
			if seen[m.ID] {
				t.Fatalf("duplicate message ID %d on page %d", m.ID, pages)
			}
			seen[m.ID] = true
			mts := m.ReceivedAt.Unix()
			if mts > prevTS || (mts == prevTS && m.ID >= prevID) {
				t.Fatalf("out-of-order message (%d,%d) after (%d,%d)", mts, m.ID, prevTS, prevID)
			}
			prevTS, prevID = mts, m.ID
			if strings.Contains(m.Subject, "Bob") || strings.Contains(m.Subject, "Charlie") {
				t.Fatalf("cross-owner leak: %s", m.Subject)
			}
		}
		pages++
		if rec.Header().Get("X-Has-More") != "1" {
			break
		}
		cursor = rec.Header().Get("X-Next-Cursor")
		if cursor == "" || pages > 30 {
			t.Fatalf("invalid pagination termination: cursor=%q pages=%d", cursor, pages)
		}
	}
	if len(seen) != 2000 {
		t.Fatalf("expected 2000 unique messages across pages, got %d", len(seen))
	}

	// 2. Verify server counts endpoint matches exact SQLite counts (global + account-scoped).
	req := httptest.NewRequest(http.MethodGet, "/api/emails/counts", nil)
	req.Header.Set("Authorization", "Bearer "+tok1)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("counts failed: %d", rec.Code)
	}
	var counts messageCounts
	_ = json.Unmarshal(rec.Body.Bytes(), &counts)
	if counts.All != 2000 || counts.Sent != 200 || counts.Waiting != 1800 {
		t.Fatalf("unexpected counts: %+v", counts)
	}

	// 3. Verify Unicode search + pagination together (40 matches of "договор специальный" across 2000 messages, 0 foreign).
	searchSeen := map[int64]bool{}
	cursor = ""
	for {
		u := "/api/emails?category=all&limit=15&envelope=1&q=%D0%B4%D0%BE%D0%B3%D0%BE%D0%B2%D0%BE%D1%80"
		if cursor != "" {
			u += "&cursor=" + cursor
		}
		req := httptest.NewRequest(http.MethodGet, u, nil)
		req.Header.Set("Authorization", "Bearer "+tok1)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("search page failed: %d %s", rec.Code, rec.Body.String())
		}
		var page messagePage
		_ = json.Unmarshal(rec.Body.Bytes(), &page)
		if page.TotalMatching != 40 {
			t.Fatalf("expected 40 search matches, got %d", page.TotalMatching)
		}
		for _, m := range page.Items {
			if searchSeen[m.ID] {
				t.Fatalf("duplicate search item %d", m.ID)
			}
			searchSeen[m.ID] = true
		}
		if !page.HasMore {
			break
		}
		cursor = page.NextCursor
	}
	if len(searchSeen) != 40 {
		t.Fatalf("expected 40 unique search results, got %d", len(searchSeen))
	}
}

func TestV053SQLiteFullENOSPCAndDLQArchivePolicy(t *testing.T) {
	// 1. Isolated SQLITE_FULL / ENOSPC test using PRAGMA max_page_count (does NOT touch host disk space!).
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "full.db")
	fullDB, err := openGatewayDatabase(ctx, path, false)
	if err != nil {
		t.Fatal(err)
	}
	defer fullDB.Close()

	var curPages int64
	if err := fullDB.QueryRowContext(ctx, `PRAGMA page_count`).Scan(&curPages); err != nil {
		t.Fatal(err)
	}
	// Cap database strictly to curPages+1 so a multi-page insert hits genuine SQLITE_FULL (code 13).
	if _, err := fullDB.ExecContext(ctx, fmt.Sprintf(`PRAGMA max_page_count = %d`, curPages+1)); err != nil {
		t.Fatal(err)
	}
	tx, err := fullDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = tx.ExecContext(ctx, `INSERT INTO users(id,login,password_hash,created_at) VALUES(1,'alice','h',100)`)
	_, _ = tx.ExecContext(ctx, `INSERT INTO mail_accounts(id,owner_id,provider,account_key,display_name,sender_address) VALUES(1,1,'imap','a@ex.invalid','A','a@ex.invalid')`)
	_, _ = tx.ExecContext(ctx, `INSERT INTO mailbox_epochs(owner_id,account_id,folder,uidvalidity) VALUES(1,1,'INBOX',1)`)
	bigBody := strings.Repeat("X", 64*1024)
	var fullErr error
	for i := 1; i <= 20; i++ {
		if _, err := tx.ExecContext(ctx, `INSERT INTO messages(owner_id,account_id,folder,uidvalidity,uid,from_addr,subject,body,received_at,status) VALUES(1,1,'INBOX',1,?,'a@ex.invalid','big',?,1000,'pending')`, i, bigBody); err != nil {
			fullErr = err
			break
		}
	}
	_ = tx.Rollback()
	if fullErr == nil || !strings.Contains(strings.ToLower(fullErr.Error()), "full") {
		t.Fatalf("expected SQLITE_FULL error, got: %v", fullErr)
	}
	// Integrity check must remain ok and database must recover once space is available.
	var integrity string
	if err := fullDB.QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&integrity); err != nil || integrity != "ok" {
		t.Fatalf("integrity compromised after SQLITE_FULL rollback: %q err=%v", integrity, err)
	}
	if _, err := fullDB.ExecContext(ctx, `PRAGMA max_page_count = 100000`); err != nil {
		t.Fatal(err)
	}
	if _, err := fullDB.ExecContext(ctx, `INSERT INTO users(id,login,password_hash,created_at) VALUES(1,'alice','h',100)`); err != nil {
		t.Fatalf("DB did not recover after restoring space: %v", err)
	}

	// 2. DLQ archive policy: archives resolved aged dead jobs while preserving dead jobs tied to unresolved send_unknown!
	database, q := durableFixture(t)
	durableAccount(t, database, 1, 11)
	migrationExec(t, database, `INSERT INTO mailbox_epochs(owner_id,account_id,folder,uidvalidity) VALUES(1,11,'INBOX',1)`)
	migrationExec(t, database, `INSERT INTO messages(id,owner_id,account_id,folder,uidvalidity,uid,from_addr,subject,body,received_at,status)
		VALUES(701,1,11,'INBOX',1,1,'a@ex.invalid','Unresolved','body',1000,'send_unknown'),
		      (702,1,11,'INBOX',1,2,'b@ex.invalid','Resolved','body',1000,'sent')`)
	oldMs := time.Now().Add(-20 * 24 * time.Hour).UnixMilli()
	migrationExec(t, database, `INSERT INTO durable_jobs(id,owner_id,account_id,message_id,kind,dedupe_key,status,run_at,attempts,max_attempts,error_code,payload,result,created_at,updated_at)
		VALUES(1001,1,11,701,'send','k1','dead',?,1,1,'send_unknown','{"secret":"keep-blocked"}','res',?,?),
		      (1002,1,11,702,'send','k2','dead',?,1,1,'send_unknown','{"secret":"must-redact"}','res',?,?)`, oldMs, oldMs, oldMs, oldMs, oldMs, oldMs)

	app := durableApp(t, database, q)
	handler := newAPIHandler(nil, app)
	tok1, _, _ := newSession(1)

	req := httptest.NewRequest(http.MethodPost, "/api/jobs/dlq/archive", strings.NewReader(`{"min_age_seconds":3600}`))
	req.Header.Set("Authorization", "Bearer "+tok1)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("DLQ archive failed: %d %s", rec.Code, rec.Body.String())
	}
	// Job 1001 (unresolved send_unknown) MUST remain in durable_jobs; Job 1002 moved to durable_jobs_archive!
	migrationScalar(t, database, 1, `SELECT count(*) FROM durable_jobs WHERE id=1001 AND status='dead'`)
	migrationScalar(t, database, 0, `SELECT count(*) FROM durable_jobs WHERE id=1002`)
	migrationScalar(t, database, 1, `SELECT count(*) FROM durable_jobs_archive WHERE id=1002 AND owner_id=1`)

	req = httptest.NewRequest(http.MethodGet, "/api/jobs/dlq/archive", nil)
	req.Header.Set("Authorization", "Bearer "+tok1)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "must-redact") {
		t.Fatalf("DLQ archive leaked payload or failed: %d %s", rec.Code, rec.Body.String())
	}
	_ = io.Discard
}
