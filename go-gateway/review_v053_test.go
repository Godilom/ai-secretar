package main

import (
	"bufio"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"github.com/emersion/go-imap/client"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func reviewSync(t *testing.T, batches ...fakeV053Batch) (*sql.DB, *MailSyncService) {
	t.Helper()
	database, _ := durableFixture(t)
	durableAccount(t, database, 1, 11)
	box, _ := testSecretBox(t)
	tx, err := database.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err = (accountSecretStore{db: database, box: box}).putTx(context.Background(), tx, 1, 11, secretKindIMAPPassword, "fixture"); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	svc := newMailSyncService(database, box, &fakeV053Fetcher{batches: batches}, nil)
	svc.durable = true
	return database, svc
}

func TestReviewV053CursorPrefixRollbackFlags(t *testing.T) {
	ctx := context.Background()
	message := func(uid uint32) fetchedMessage {
		return fetchedMessage{UID: uid, From: "sender@example.invalid", Raw: []byte("Content-Type: text/plain\r\nContent-Disposition: attachment; filename=data.txt\r\n\r\nhello")}
	}
	box := fetchedMailbox{Folder: "INBOX", UIDValidity: 1, Requested: []uint32{4, 8, 12}, BackfillBefore: 10}
	database, svc := reviewSync(t,
		fakeV053Batch{mbox: box, msgs: []fetchedMessage{message(12), message(4)}, err: errors.New("disconnected")},
		fakeV053Batch{mbox: fetchedMailbox{UIDValidity: 1, Requested: []uint32{8, 12}}, msgs: []fetchedMessage{message(12), message(8)}},
		fakeV053Batch{mbox: fetchedMailbox{UIDValidity: 1, Requested: []uint32{8, 12}, ExistingUIDs: []uint32{4, 8, 12}, UnseenUIDs: []uint32{8}}, msgs: []fetchedMessage{message(12), message(8)}},
		fakeV053Batch{mbox: fetchedMailbox{UIDValidity: 2, Requested: []uint32{1, 2}}, msgs: []fetchedMessage{message(1), {UID: 2, BodyErr: true}}})
	if svc.SyncAccount(ctx, 1, 11) == nil {
		t.Fatal("accepted partial fetch")
	}
	migrationScalar(t, database, 4, "SELECT last_uid FROM mail_account_sync_state")
	migrationScalar(t, database, 10, "SELECT backfill_before_uid FROM mail_account_sync_state")
	migrationExec(t, database, "CREATE TRIGGER fail_attachment BEFORE INSERT ON message_attachments BEGIN SELECT RAISE(ABORT,'test'); END")
	if svc.SyncAccount(ctx, 1, 11) == nil {
		t.Fatal("accepted failed write")
	}
	for _, table := range []string{"messages", "mail_receipts", "message_attachments"} {
		migrationScalar(t, database, 1, "SELECT count(*) FROM "+table)
	}
	migrationScalar(t, database, 1, "SELECT count(*) FROM outbox_events WHERE type='message.received'")
	migrationScalar(t, database, 4, "SELECT last_uid FROM mail_account_sync_state")
	migrationExec(t, database, "DROP TRIGGER fail_attachment")
	migrationExec(t, database, "UPDATE messages SET draft='mine',status='draft_ready' WHERE uid=4")
	if err := svc.SyncAccount(ctx, 1, 11); err != nil {
		t.Fatal(err)
	}
	migrationScalar(t, database, 3, "SELECT count(*) FROM messages")
	migrationScalar(t, database, 1, "SELECT count(*) FROM messages WHERE is_unread=1")
	migrationScalar(t, database, 1, "SELECT count(*) FROM messages WHERE uid=4 AND draft='mine' AND status='draft_ready'")
	migrationScalar(t, database, 12, "SELECT last_uid FROM mail_account_sync_state")
	if svc.SyncAccount(ctx, 1, 11) == nil {
		t.Fatal("accepted partial epoch")
	}
	migrationScalar(t, database, 0, "SELECT backfill_completed FROM mail_account_sync_state")
	migrationScalar(t, database, 1, "SELECT last_uid FROM mail_account_sync_state")
	if validMailboxSnapshot([]uint32{1, 2}, 3, 5) || validMailboxSnapshot([]uint32{1, 1}, 2, 5) || !validMailboxSnapshot([]uint32{4, 1}, 2, 5) {
		t.Fatal("incomplete UID snapshot")
	}
}

func TestReviewV053AccountModeChange(t *testing.T) {
	database, q := durableFixture(t)
	durableAccount(t, database, 1, 11)
	migrationExec(t, database, "INSERT INTO mail_account_sync_state(owner_id,account_id,folder,last_uid,backfill_completed,backfill_before_uid) VALUES(1,11,'INBOX',47,1,39)")
	handler := newAPIHandler(nil, durableApp(t, database, q))
	token, _, _ := newSession(1)
	for _, body := range []string{`{"sync_mode":"unseen_only"}`, `{"sync_mode":"all"}`, `{"initial_backfill_days":60}`} {
		req := httptest.NewRequest("PATCH", "/api/accounts/11", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatal(rec.Code, rec.Body.String())
		}
		migrationScalar(t, database, 0, "SELECT last_uid+backfill_completed+backfill_before_uid FROM mail_account_sync_state")
		migrationExec(t, database, "UPDATE mail_account_sync_state SET last_uid=47,backfill_completed=1")
	}
}

func TestReviewV053UntrustedMIME(t *testing.T) {
	for _, name := range []string{"report.exe.pdf", "photo.\u202eexe", "invoice.cmd .txt", "file.js.txt"} {
		if attachmentBlockedReason(sanitizeAttachmentFilename(name, 1), "text/plain") == "" {
			t.Fatal(name)
		}
	}
	if sanitizeAttachmentFilename("..\\CON.txt", 1) != "_CON.txt" {
		t.Fatal("reserved filename")
	}
	for _, raw := range []string{
		"Content-Type: application/pdf\r\nContent-Disposition: attachment; filename=test.pdf\r\n\r\nMZfake",
		"Content-Type: text/plain\r\nContent-Disposition: attachment; filename=test.txt\r\nContent-Transfer-Encoding: base64\r\n\r\nYWJj!!",
		"Content-Type: multipart/mixed; boundary=b\r\n\r\n--b\r\nContent-Disposition: attachment; filename=test.txt\r\n\r\npartial",
	} {
		_, atts := extractAttachmentsAndText([]byte(raw))
		if len(atts) != 1 || atts[0].BlockedReason == "" || len(atts[0].Content) != 0 {
			t.Fatalf("unsafe attachment: %+v", atts)
		}
	}
	a := parseTrustedAuthResults([]string{"mx.example.org; dmarc=pass", "mx.example.org; dmarc=fail"}, "mx.example.org")
	if a.Trusted || a.DMARC != "" || a.Warning == "" {
		t.Fatal(a)
	}
	if parseAuthResultsJSON(`{"trusted":true,"source":"trusted_header"}`).Trusted {
		t.Fatal("legacy trust")
	}
}

func TestReviewV053SendIntent(t *testing.T) {
	database, q := durableFixture(t)
	durableAccount(t, database, 1, 11)
	durableMessage(t, database, 1, 11, 100, "draft_ready")
	ctx := context.Background()
	store := mailStore{db: database, ownerID: 1}
	account, _ := store.account(ctx, 11)
	m, _ := store.get(ctx, 100)
	claim := func(msg scopedMessage) scopedMessage {
		v, err := q.claimMessage(ctx, msg, 1, "send", "", account.ConfigRevision, "draft_ready")
		if err != nil || v.SentMessageID == "" {
			t.Fatal(err)
		}
		return v
	}
	first := claim(m)
	j := mustClaim(t, q)
	app := durableApp(t, database, q)
	app.SendOwnedMail = func(ctx context.Context, a mailAccount, p mailPreview) error {
		stored, err := store.get(ctx, 100)
		if err != nil || p.MessageIDHeader != first.SentMessageID || p.MessageIDHeader != stored.SentMessageID {
			t.Fatal("ID not committed before dispatch")
		}
		return errors.New("lost reply")
	}
	out := app.runSend(ctx, j, store)
	if !out.uncertain || out.retry {
		t.Fatal("unsafe retry")
	}
	if err := q.finish(ctx, j, out); err != nil {
		t.Fatal(err)
	}
	unknown, _ := store.get(ctx, 100)
	ready, err := store.update(ctx, 100, unknown.Revision, "status='draft_ready'", nil, "send_unknown")
	if err != nil {
		t.Fatal(err)
	}
	if claim(ready).SentMessageID == first.SentMessageID {
		t.Fatal("reused message id")
	}
	for _, h := range []string{"prefix" + first.SentMessageID, first.SentMessageID + "\r\nMessage-ID: <other@example.org>"} {
		if matched, _ := exactSentHeader([]byte("Message-ID: "+h+"\r\n\r\n"), first.SentMessageID); matched {
			t.Fatal("false match")
		}
	}
	if matched, ok := exactSentHeader([]byte("Message-ID: "+first.SentMessageID+"\r\n\r\n"), first.SentMessageID); !matched || !ok {
		t.Fatal("missing exact match")
	}
}

func TestReviewV053CalendarEvidenceAndArchive(t *testing.T) {
	database, q := durableFixture(t)
	ctx := context.Background()
	p := queuedCalendar{Create: calendarCreateParams{Title: "Meeting", Start: "2030-02-01 10:00", End: "2030-02-02 11:00", Timezone: "UTC", Source: "manual", SourceRef: "operation:key", IdempotencyKey: "key"}}
	req := durableJob{OwnerID: 1, Kind: "calendar_create", Key: "key", Payload: encodeCalendar(p), MaxAttempts: 1}
	mustEnqueue(t, q, req)
	j := mustClaim(t, q)
	if err := q.finish(ctx, j, jobOutcome{code: "calendar_outcome_unknown", uncertain: true}); err != nil {
		t.Fatal(err)
	}
	migrationExec(t, database, "UPDATE durable_jobs SET error_code='private fixture text'")
	cutoff := time.Now().Add(time.Hour).UnixMilli()
	if n, err := archiveDeadJobs(ctx, database, 1, cutoff); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	app := durableApp(t, database, q)
	cal := newFakeV053Calendar()
	app.ScopedCalendar = cal
	handler := newAPIHandler(nil, app)
	token, _, _ := newSession(1)
	check := func(body string) int {
		r := httptest.NewRequest(http.MethodPost, "/api/calendar/operations/1/reconcile", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, r)
		return rec.Code
	}
	verify := `{"action":"verify","apply":true,"expected_revision":1}`
	if check(`{"action":"verify","apply":true}`) != 409 {
		t.Fatal("missing revision")
	}
	ev := calendarEvent{ID: "id", Title: "Meeting", Source: "manual", SourceRef: "other", Start: p.Create.Start, End: p.Create.End, Timezone: "UTC"}
	cal.put(1, ev)
	if check(verify) != 200 {
		t.Fatal("lookup")
	}
	ev.SourceRef = p.Create.SourceRef
	ev.End = "2030-02-02 12:00"
	cal.put(1, ev)
	if check(verify) != 200 {
		t.Fatal("lookup")
	}
	migrationScalar(t, database, 1, "SELECT count(*) FROM calendar_operations WHERE status='unknown'")
	ev.End = p.Create.End
	cal.put(1, ev)
	var wg sync.WaitGroup
	results := make(chan int, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); results <- check(verify) }()
	}
	wg.Wait()
	close(results)
	count := 0
	for status := range results {
		if status == 200 {
			count++
		}
	}
	if count != 1 {
		t.Fatal(count)
	}
	migrationScalar(t, database, 1, "SELECT count(*) FROM calendar_reconciliations")
	migrationExec(t, database, "CREATE TRIGGER fail_archive BEFORE DELETE ON durable_jobs BEGIN SELECT RAISE(ABORT,'test'); END")
	if _, err := archiveDeadJobs(ctx, database, 1, cutoff); err == nil {
		t.Fatal("expected rollback")
	}
	migrationScalar(t, database, 0, "SELECT count(*) FROM durable_jobs_archive")
	migrationExec(t, database, "DROP TRIGGER fail_archive")
	if n, err := archiveDeadJobs(ctx, database, 1, cutoff); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	migrationScalar(t, database, "redacted", "SELECT error_code FROM durable_jobs_archive")
	if _, err := q.enqueue(ctx, req); !errors.Is(err, errJobConflict) {
		t.Fatal("lost idempotency")
	}
}

func TestReviewV053PageIdentity(t *testing.T) {
	database, _ := durableFixture(t)
	for _, id := range []int64{11, 12} {
		durableAccount(t, database, 1, id)
	}
	for i := 1; i <= 3; i++ {
		account := 11 + i%2
		migrationExec(t, database, "INSERT INTO mailbox_epochs(owner_id,account_id,folder,uidvalidity) VALUES(1,?,'INBOX',?)", account, i)
		migrationExec(t, database, "INSERT INTO messages(id,owner_id,account_id,folder,uidvalidity,uid,from_addr,subject,body,received_at,status) VALUES(?,1,?,'INBOX',?,1,'a','title','text',100,'pending')", i, account, i)
	}
	store := mailStore{db: database, ownerID: 1}
	ctx := context.Background()
	page, cursor, more, _, err := store.listPaginated(ctx, 0, "", "waiting", "", false, "", 1)
	if err != nil || !more || page[0].ClientID != 3 || page[0].SourceUID != 1 {
		t.Fatal(err)
	}
	durableMessage(t, database, 1, 11, 4, "pending")
	migrationExec(t, database, "UPDATE messages SET deleted_at=1 WHERE id=3")
	page, _, _, _, err = store.listPaginated(ctx, 0, "", "waiting", "", false, cursor, 2)
	if err != nil || len(page) != 2 || page[0].ClientID != 2 || page[1].ClientID != 1 {
		t.Fatal(err, page)
	}
	for _, raw := range []string{"1:0", "1:+1", "1:1:1", fmt.Sprintf("%d:1", int64(1<<62))} {
		if _, _, ok := parsePageCursor(raw); ok {
			t.Fatal(raw)
		}
	}
}

// No sockets or provider credentials. Exercise the actual go-imap command and literal parser.
func reviewIMAP(t *testing.T, respond func(string) string) *client.Client {
	t.Helper()
	local, server := net.Pipe()
	t.Cleanup(func() { local.Close(); server.Close() })
	_ = server.SetDeadline(time.Now().Add(5 * time.Second))
	go func() {
		defer server.Close()
		fmt.Fprint(server, "* PREAUTH [CAPABILITY IMAP4rev1] ready\r\n")
		reader := bufio.NewReader(server)
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				return
			}
			tag, cmd, _ := strings.Cut(line, " ")
			var data string
			switch {
			case strings.HasPrefix(cmd, "CAPABILITY"):
				data = "* CAPABILITY IMAP4rev1\r\n"
			case strings.HasPrefix(cmd, "EXAMINE"):
				data = "* 2 EXISTS\r\n* OK [UIDVALIDITY 9] epoch\r\n* OK [UIDNEXT 13] next\r\n"
			default:
				data = respond(cmd)
			}
			fmt.Fprintf(server, "%s%s OK complete\r\n", data, tag)
		}
	}()
	c, err := client.New(local)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestReviewV053SentWire(t *testing.T) {
	const expected = "<id@example.invalid>"
	for _, tc := range []struct {
		name    string
		headers []string
		found   bool
	}{
		{"substring", []string{"prefix" + expected}, false},
		{"multiple", []string{expected, expected}, false},
		{"unique", []string{expected, "prefix" + expected}, true},
		{"missing", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := reviewIMAP(t, func(cmd string) string {
				if strings.HasPrefix(cmd, "UID SEARCH") {
					ids := "* SEARCH"
					for i := range tc.headers {
						ids += fmt.Sprintf(" %d", i+1)
					}
					return ids + "\r\n"
				}
				var response strings.Builder
				for i, id := range tc.headers {
					raw := "Message-ID: " + id + "\r\n\r\n"
					fmt.Fprintf(&response, "* %d FETCH (UID %d BODY[HEADER.FIELDS (MESSAGE-ID)]<0> {%d}\r\n%s)\r\n", i+1, i+1, len(raw), raw)
				}
				return response.String()
			})
			if _, err := c.Select("Sent", true); err != nil {
				t.Fatal(err)
			}
			got, err := checkSelectedSent(c, "Sent", expected)
			if err != nil || got.Found != tc.found {
				t.Fatal(got, err)
			}
		})
	}
}

func TestReviewV053BackfillWire(t *testing.T) {
	c := reviewIMAP(t, func(cmd string) string {
		switch {
		case strings.HasPrefix(cmd, "STATUS"):
			return "* STATUS INBOX (MESSAGES 2 UIDNEXT 13 UIDVALIDITY 9 UNSEEN 1)\r\n"
		case strings.Contains(cmd, "SINCE"):
			return "* SEARCH 4\r\n"
		case strings.Contains(cmd, "UNSEEN"):
			return "* SEARCH 12\r\n"
		case strings.HasPrefix(cmd, "UID SEARCH"):
			return "* SEARCH 12 4\r\n"
		}
		raw := "Subject: test\r\n\r\nhello"
		return fmt.Sprintf("* 2 FETCH (UID 12 FLAGS () RFC822.SIZE %d ENVELOPE (NIL \"test\" NIL NIL NIL NIL NIL NIL NIL NIL) BODY[]<0> {%d}\r\n%s)\r\n", len(raw), len(raw), raw)
	})
	status, err := c.Select("INBOX", true)
	if err != nil {
		t.Fatal(err)
	}
	a := mailAccount{Folder: "INBOX", SyncMode: "all", MaxPerSync: 1, Sync: accountSyncState{LastUIDValidity: 9, BackfillBefore: 10}}
	meta, batch, more, err := fetchSelectedMailbox(c, a, status, func(epoch, uid uint32) (bool, error) { return uid == 4, nil })
	if err != nil || more || len(batch) != 1 || batch[0].UID != 12 || batch[0].BodyErr || len(meta.ExistingUIDs) != 2 {
		t.Fatal(meta, batch, more, err)
	}
}

func TestReviewV053SQLiteFullAttachmentRecovery(t *testing.T) {
	raw := []byte("Content-Type: text/plain\r\nContent-Disposition: attachment; filename=large.txt\r\n\r\n" + strings.Repeat("a", 256*1024))
	batch := fakeV053Batch{mbox: fetchedMailbox{UIDValidity: 8, Requested: []uint32{19}}, msgs: []fetchedMessage{{UID: 19, Raw: raw}}}
	database, svc := reviewSync(t, batch, batch)
	ctx := context.Background()
	if err := svc.markSyncing(ctx, 1, 11, "INBOX", 1); err != nil {
		t.Fatal(err)
	}
	var pages int
	if err := database.QueryRow("PRAGMA page_count").Scan(&pages); err != nil {
		t.Fatal(err)
	}
	migrationExec(t, database, fmt.Sprintf("PRAGMA max_page_count=%d", pages+1))
	err := svc.SyncAccount(ctx, 1, 11)
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "full") {
		t.Fatalf("expected SQLITE_FULL: %v", err)
	}
	for _, table := range []string{"messages", "mail_receipts", "message_attachments"} {
		migrationScalar(t, database, 0, "SELECT count(*) FROM "+table)
	}
	migrationScalar(t, database, 0, "SELECT count(*) FROM outbox_events WHERE type='message.received'")
	migrationScalar(t, database, 0, "SELECT last_uid FROM mail_account_sync_state")
	migrationExec(t, database, "PRAGMA max_page_count=100000")
	if err = svc.SyncAccount(ctx, 1, 11); err != nil {
		t.Fatal(err)
	}
	migrationScalar(t, database, 19, "SELECT last_uid FROM mail_account_sync_state")
	migrationScalar(t, database, 1, "SELECT count(*) FROM message_attachments")
	migrationScalar(t, database, "ok", "PRAGMA integrity_check")
}
func TestReviewV053CalendarUpdateEvidence(t *testing.T) {
	title := "Updated"
	rev := int64(3)
	p := queuedCalendar{ID: "id", Timezone: "UTC", Update: calendarUpdateParams{Title: &title, ExpectedRevision: &rev}}
	ev := calendarEvent{ID: "id", Title: title, Revision: 4}
	if !matchesUpdate(ev, p) {
		t.Fatal("update missing")
	}
	ev.Title = "Original"
	if matchesUpdate(ev, p) {
		t.Fatal("original accepted")
	}
	ev.Title = title
	ev.Revision = 5
	if matchesUpdate(ev, p) {
		t.Fatal("later revision accepted")
	}
	if _, ok := calendarInstant("2026-03-29 02:30", "Europe/Berlin"); ok {
		t.Fatal("nonexistent wall time")
	}
	if _, ok := calendarInstant("2026-10-25 02:30", "Europe/Berlin"); ok {
		t.Fatal("ambiguous wall time")
	}
	if !matchesTime("2026-10-25T02:30:00+02:00", "", "2026-10-25T00:30:00Z", "UTC") {
		t.Fatal("different offset, same instant")
	}
}

func TestReviewV053OutboxReplay500(t *testing.T) {
	database, _ := durableFixture(t)
	durableAccount(t, database, 1, 11)
	ctx := context.Background()
	out := durableOutbox{db: database}
	head, err := out.head(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	migrationExec(t, database, "INSERT INTO mailbox_epochs(owner_id,account_id,folder,uidvalidity) VALUES(1,11,'INBOX',10)")
	migrationExec(t, database, `WITH RECURSIVE counter(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM counter WHERE n<500)
 INSERT INTO messages(owner_id,account_id,folder,uidvalidity,uid,from_addr,subject,body,received_at,status)
 SELECT 1,11,'INBOX',10,n,'a','subject','body',100,'pending' FROM counter`)
	token, _, err := newSession(1)
	if err != nil {
		t.Fatal(err)
	}
	consumer := hashToken(token)
	for i := 0; i < 500; {
		events, last, resync, err := out.read(ctx, 1, head, 200)
		if err != nil || resync || len(events) == 0 {
			t.Fatal(err)
		}
		if i == 0 {
			if _, _, err := out.attempt(ctx, 1, consumer, events); err != nil {
				t.Fatal(err)
			}
			out = durableOutbox{db: database}
		}
		offered, dead, err := out.attempt(ctx, 1, consumer, events)
		if err != nil || dead || len(offered) != len(events) {
			t.Fatal(err)
		}
		for _, event := range offered {
			head++
			if event.ID != head || event.Type != "message.received" {
				t.Fatal(event.ID)
			}
		}
		if last != head {
			t.Fatal("bad cursor")
		}
		if err := out.ack(ctx, 1, consumer, last); err != nil {
			t.Fatal(err)
		}
		i += len(offered)
	}
	migrationScalar(t, database, 500, "SELECT count(*) FROM outbox_deliveries WHERE status='delivered'")
	migrationScalar(t, database, 200, "SELECT count(*) FROM outbox_deliveries WHERE attempts=2")
}
