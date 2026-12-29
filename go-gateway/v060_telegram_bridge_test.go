package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func signedTGRequest(t *testing.T, key, method, rawURL string, body []byte, scopes []string, bindingID string, tgUser, tgChat int64, nonce string) *http.Request {
	t.Helper()
	if body == nil {
		body = []byte{}
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(body)
	now := time.Now().Unix()
	if nonce == "" {
		nonce, _ = randomHexToken(16)
	}
	claims := telegramServiceClaims{
		Version:    telegramTokenVersion,
		Issuer:     "telegram-adapter",
		Scopes:     scopes,
		IssuedAt:   now,
		ExpiresAt:  now + 60,
		Nonce:      nonce,
		Method:     method,
		Path:       canonicalTelegramPath(u),
		BodySHA256: hex.EncodeToString(sum[:]),
		TGUserID:   tgUser,
		TGChatID:   tgChat,
		BindingID:  bindingID,
	}
	authz, err := signTelegramClaims(key, claims)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(method, rawURL, bytes.NewReader(body))
	req.Header.Set("Authorization", authz)
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	return req
}

func TestV060TelegramBridgeAuthLinkingIsolationAndSendSafety(t *testing.T) {
	database, q := durableFixture(t)
	tgKey := strings.Repeat("a", 64)
	t.Setenv("TELEGRAM_SERVICE_KEY", tgKey)
	t.Setenv("TELEGRAM_BOT_USERNAME", "ai_secretary_test_bot")
	t.Setenv("TELEGRAM_ADAPTER_URL", "")

	if err := createUser("charlie", "charlie-pass-12345"); err != nil {
		t.Fatal(err)
	}
	var charlieID int64
	if err := database.QueryRow(`SELECT id FROM users WHERE login='charlie'`).Scan(&charlieID); err != nil {
		t.Fatal(err)
	}

	durableAccount(t, database, 1, 11)
	durableAccount(t, database, 2, 21)
	durableAccount(t, database, charlieID, 31)
	migrationExec(t, database, `INSERT INTO mailbox_epochs(owner_id,account_id,folder,uidvalidity) VALUES(1,11,'INBOX',1),(2,21,'INBOX',1),(?,31,'INBOX',1)`, charlieID)
	migrationExec(t, database, `INSERT INTO messages(id,owner_id,account_id,folder,uidvalidity,uid,from_addr,subject,body,received_at,urgency,status,draft,revision)
		VALUES(801,1,11,'INBOX',1,1,'client1@example.invalid','Secret Deal Owner 1','Body 1',1700000100,'высокая','draft_ready','Draft reply 1',1),
		      (802,2,21,'INBOX',1,1,'client2@example.invalid','Secret Deal Owner 2','Body 2',1700000200,'средняя','draft_ready','Draft reply 2',1),
		      (803,?,31,'INBOX',1,1,'client3@example.invalid','Secret Deal Owner 3','Body 3',1700000300,'высокая','pending','',1)`, charlieID)

	var sendCalls atomic.Int32
	var uncertainSend atomic.Bool
	app := durableApp(t, database, q)
	app.SendOwnedMail = func(ctx context.Context, acc mailAccount, p mailPreview) error {
		sendCalls.Add(1)
		if uncertainSend.Load() {
			return errors.New("connection reset after DATA")
		}
		return nil
	}
	handler := newAPIHandler(nil, app)

	// 1. Proxy must block /api/internal/telegram/* completely.
	origin, _ := url.Parse("https://localhost:8443")
	upstream, _ := url.Parse("http://core:8080")
	proxyH := newTLSProxyHandler(origin, upstream)
	preq := httptest.NewRequest(http.MethodGet, "https://localhost:8443/api/internal/telegram/bindings/active", nil)
	preq.Host = "localhost:8443"
	prec := httptest.NewRecorder()
	proxyH.ServeHTTP(prec, preq)
	if prec.Code != http.StatusForbidden {
		t.Fatalf("proxy must block /api/internal/telegram/*, got %d", prec.Code)
	}

	tok1, _, _ := newSession(1)
	tok2, _, _ := newSession(2)
	tok3, _, _ := newSession(charlieID)

	// 2. Three owners create one-time link tokens (plaintext NEVER stored in DB).
	createCode := func(sessionTok string) string {
		req := httptest.NewRequest(http.MethodPost, "/api/telegram/link-token", nil)
		req.Header.Set("Authorization", "Bearer "+sessionTok)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create link-token failed: %d %s", rec.Code, rec.Body.String())
		}
		var out struct {
			Code     string `json:"code"`
			DeepLink string `json:"deep_link"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.Code == "" || !strings.Contains(out.DeepLink, out.Code) {
			t.Fatalf("bad link-token response: %s", rec.Body.String())
		}
		migrationScalar(t, database, 0, `SELECT count(*) FROM telegram_link_tokens WHERE token_hash=?`, out.Code)
		migrationScalar(t, database, 1, `SELECT count(*) FROM telegram_link_tokens WHERE token_hash=?`, hashToken(out.Code))
		return out.Code
	}
	code1 := createCode(tok1)
	code2 := createCode(tok2)
	code3 := createCode(tok3)

	// 3. Security checks on internal signed endpoint: wrong sig, wrong scope, owner_id injection, group chat rejected.
	badSig := signedTGRequest(t, strings.Repeat("f", 64), http.MethodGet, "/api/internal/telegram/bindings/active", nil, []string{tgScopeRead}, "", 0, 0, "")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, badSig)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad sig expected 401, got %d", rec.Code)
	}
	injReq := signedTGRequest(t, tgKey, http.MethodGet, "/api/internal/telegram/bindings/active?owner_id=1", nil, []string{tgScopeRead}, "", 0, 0, "")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, injReq)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("owner_id injection expected 400, got %d", rec.Code)
	}
	groupBody, _ := json.Marshal(map[string]any{"token": code1, "telegram_user_id": 1001, "telegram_chat_id": -9999, "chat_type": "group"})
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, signedTGRequest(t, tgKey, http.MethodPost, "/api/internal/telegram/bindings/redeem", groupBody, []string{tgScopeLink}, "", 0, 0, ""))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("group chat link expected 403, got %d %s", rec.Code, rec.Body.String())
	}

	// 4. Redeem link tokens for 3 owners + test replay nonce rejection + test token reuse rejection + cross-owner hijack rejection!
	redeem := func(code string, tgUser int64, nonce string) (int, string) {
		body, _ := json.Marshal(map[string]any{"token": code, "telegram_user_id": tgUser, "telegram_chat_id": tgUser, "chat_type": "private", "bot_username": "ai_secretary_test_bot"})
		r := httptest.NewRecorder()
		handler.ServeHTTP(r, signedTGRequest(t, tgKey, http.MethodPost, "/api/internal/telegram/bindings/redeem", body, []string{tgScopeLink}, "", 0, 0, nonce))
		var out struct {
			BindingID string `json:"binding_id"`
		}
		_ = json.Unmarshal(r.Body.Bytes(), &out)
		return r.Code, out.BindingID
	}
	for _, query := range []string{"limit=1&limit=2", "x=bad;limit=2"} {
		r := httptest.NewRecorder()
		handler.ServeHTTP(r, signedTGRequest(t, tgKey, "GET", "/api/internal/telegram/bindings/active?"+query, nil, []string{tgScopeRead}, "", 0, 0, ""))
		if r.Code != 400 {
			t.Fatal("ambiguous query", r.Code)
		}
	}
	fixedNonce := strings.Repeat("9", 32)
	st, bind1 := redeem(code1, 1001, fixedNonce)
	if st != 200 || bind1 == "" {
		t.Fatalf("redeem owner 1 failed: %d", st)
	}
	// Replay exact same nonce must fail 401!
	if st2, _ := redeem(code1, 1001, fixedNonce); st2 != http.StatusUnauthorized {
		t.Fatalf("replayed nonce expected 401, got %d", st2)
	}
	// Reusing already redeemed token with a fresh nonce must fail 401!
	if st3, _ := redeem(code1, 1001, ""); st3 != http.StatusUnauthorized {
		t.Fatalf("reused link token expected 401, got %d", st3)
	}
	// Cross-owner hijack: tgUser 1001 (linked to owner 1) tries to redeem owner 2's code -> 409!
	if stHijack, _ := redeem(code2, 1001, ""); stHijack != http.StatusConflict {
		t.Fatalf("cross-owner tg hijack expected 409, got %d", stHijack)
	}
	// Redeem owner 2 and owner 3 with distinct Telegram users (fresh code2 since previous failed before commit? Wait: token was already marked redeemed in rolled-back tx, so code2 is still valid!).
	st2, bind2 := redeem(code2, 2002, "")
	if st2 != 200 || bind2 == "" {
		t.Fatalf("redeem owner 2 failed: %d", st2)
	}
	type result struct {
		code    int
		binding string
	}
	results := make(chan result, 2)
	for i := 0; i < 2; i++ {
		go func() { code, id := redeem(code3, 3003, ""); results <- result{code, id} }()
	}
	one, two := <-results, <-results
	if two.code == 200 {
		one, two = two, one
	}
	if two.code == 200 {
		t.Fatal("duplicate redemption")
	}
	st3, bind3 := one.code, one.binding
	if st3 != 200 || bind3 == "" {
		t.Fatalf("redeem owner 3 failed: %d", st3)
	}

	// 5. Strict 3-owner isolation across Telegram read API!
	for _, tc := range []struct {
		bind       string
		tgUser     int64
		foreignID  int64
		ownSubject string
	}{
		{bind1, 1001, 802, "Secret Deal Owner 1"},
		{bind2, 2002, 801, "Secret Deal Owner 2"},
		{bind3, 3003, 801, "Secret Deal Owner 3"},
	} {
		r := httptest.NewRecorder()
		handler.ServeHTTP(r, signedTGRequest(t, tgKey, http.MethodGet, "/api/internal/telegram/emails?category=all", nil, []string{tgScopeRead}, tc.bind, tc.tgUser, tc.tgUser, ""))
		if r.Code != 200 || !strings.Contains(r.Body.String(), tc.ownSubject) {
			t.Fatalf("owner list failed: %d %s", r.Code, r.Body.String())
		}
		if strings.Contains(r.Body.String(), "Secret Deal Owner ") && strings.Count(r.Body.String(), "Secret Deal Owner ") != 1 {
			t.Fatalf("cross-owner email leak in Telegram list: %s", r.Body.String())
		}
		r2 := httptest.NewRecorder()
		handler.ServeHTTP(r2, signedTGRequest(t, tgKey, http.MethodGet, fmt.Sprintf("/api/internal/telegram/emails/%d", tc.foreignID), nil, []string{tgScopeRead}, tc.bind, tc.tgUser, tc.tgUser, ""))
		if r2.Code != http.StatusNotFound {
			t.Fatalf("foreign email IDOR expected 404, got %d", r2.Code)
		}
	}

	// 5b. Minimal email text privacy: detail endpoint must never send full body (>240 runes + ellipsis).
	longBody := strings.Repeat("CONFIDENTIAL_TEXT_BLOCK ", 80)
	migrationExec(t, database, `UPDATE messages SET body=? WHERE id=801`, longBody)
	rDet := httptest.NewRecorder()
	handler.ServeHTTP(rDet, signedTGRequest(t, tgKey, http.MethodGet, "/api/internal/telegram/emails/801", nil, []string{tgScopeRead}, bind1, 1001, 1001, ""))
	if rDet.Code != 200 {
		t.Fatalf("detail failed: %d %s", rDet.Code, rDet.Body.String())
	}
	var detOut struct {
		BodyPreview string `json:"body_preview"`
	}
	_ = json.Unmarshal(rDet.Body.Bytes(), &detOut)
	if len([]rune(detOut.BodyPreview)) > 245 {
		t.Fatalf("body_preview leaked excessive email text (%d runes): %s", len([]rune(detOut.BodyPreview)), detOut.BodyPreview)
	}

	// 6. Preview -> Flutter draft edit invalidates old preview_token!
	rPrev := httptest.NewRecorder()
	handler.ServeHTTP(rPrev, signedTGRequest(t, tgKey, http.MethodGet, "/api/internal/telegram/emails/801/preview", nil, []string{tgScopeSend}, bind1, 1001, 1001, ""))
	if rPrev.Code != 200 {
		t.Fatalf("preview failed: %d %s", rPrev.Code, rPrev.Body.String())
	}
	var prev1 mailPreview
	_ = json.Unmarshal(rPrev.Body.Bytes(), &prev1)
	if prev1.Token == "" {
		t.Fatalf("missing preview token")
	}

	// Edit draft via Flutter API (bumps revision 1 -> 2).
	editReq := httptest.NewRequest(http.MethodPost, "/api/emails/801/draft", strings.NewReader(`{"draft":"Edited in Flutter","expected_revision":1}`))
	editReq.Header.Set("Authorization", "Bearer "+tok1)
	rEdit := httptest.NewRecorder()
	handler.ServeHTTP(rEdit, editReq)
	if rEdit.Code != 200 {
		t.Fatalf("flutter draft edit failed: %d %s", rEdit.Code, rEdit.Body.String())
	}

	// Attempt to send with stale preview token -> MUST fail 409!
	staleSendBody, _ := json.Marshal(map[string]string{"preview_token": prev1.Token})
	rStale := httptest.NewRecorder()
	handler.ServeHTTP(rStale, signedTGRequest(t, tgKey, http.MethodPost, "/api/internal/telegram/emails/801/send", staleSendBody, []string{tgScopeSend}, bind1, 1001, 1001, ""))
	if rStale.Code != http.StatusConflict {
		t.Fatalf("stale preview after Flutter edit expected 409, got %d %s", rStale.Code, rStale.Body.String())
	}

	// Fresh preview -> double confirm with same Idempotency-Key -> only ONE send job!
	rPrev2 := httptest.NewRecorder()
	handler.ServeHTTP(rPrev2, signedTGRequest(t, tgKey, http.MethodGet, "/api/internal/telegram/emails/801/preview", nil, []string{tgScopeSend}, bind1, 1001, 1001, ""))
	var prev2 mailPreview
	_ = json.Unmarshal(rPrev2.Body.Bytes(), &prev2)

	sendBody, _ := json.Marshal(map[string]string{"preview_token": prev2.Token})
	for i := 0; i < 2; i++ {
		reqS := signedTGRequest(t, tgKey, http.MethodPost, "/api/internal/telegram/emails/801/send", sendBody, []string{tgScopeSend}, bind1, 1001, 1001, "")
		reqS.Header.Set("Idempotency-Key", "send-801-rev2")
		rS := httptest.NewRecorder()
		handler.ServeHTTP(rS, reqS)
		if rS.Code != http.StatusAccepted {
			t.Fatalf("send attempt %d expected 202, got %d %s", i+1, rS.Code, rS.Body.String())
		}
	}
	migrationScalar(t, database, 1, `SELECT count(*) FROM durable_jobs WHERE owner_id=1 AND message_id=801 AND kind='send'`)

	// Execute uncertain SMTP -> stays send_unknown + dead, NEVER auto-retries!
	uncertainSend.Store(true)
	j, err := q.claim(context.Background(), "w1")
	if err != nil {
		t.Fatal(err)
	}
	app.runDurableJob(context.Background(), j)
	if sendCalls.Load() != 1 {
		t.Fatalf("expected 1 SMTP call, got %d", sendCalls.Load())
	}
	migrationScalar(t, database, 1, `SELECT count(*) FROM messages WHERE id=801 AND status='send_unknown'`)
	migrationScalar(t, database, 1, `SELECT count(*) FROM durable_jobs WHERE id=? AND status='dead'`, j.ID)

	// 7. Password change invalidates Owner 2's Telegram binding immediately!
	if err := setPassword("user2", "new-strong-password-999"); err != nil {
		// durableFixture login name might be different; look up actual login for owner 2.
		var login2 string
		_ = database.QueryRow(`SELECT login FROM users WHERE id=2`).Scan(&login2)
		if err2 := setPassword(login2, "new-strong-password-999"); err2 != nil {
			t.Fatal(err2)
		}
	}
	rAfterPass := httptest.NewRecorder()
	handler.ServeHTTP(rAfterPass, signedTGRequest(t, tgKey, http.MethodGet, "/api/internal/telegram/context", nil, []string{tgScopeRead}, bind2, 2002, 2002, ""))
	if rAfterPass.Code != http.StatusUnauthorized {
		t.Fatalf("binding must be invalidated immediately after password change, got %d", rAfterPass.Code)
	}

	// 8. Unlink from Flutter invalidates Owner 1's binding immediately!
	unlinkReq := httptest.NewRequest(http.MethodPost, "/api/telegram/unlink", nil)
	unlinkReq.Header.Set("Authorization", "Bearer "+tok1)
	rUnlink := httptest.NewRecorder()
	handler.ServeHTTP(rUnlink, unlinkReq)
	if rUnlink.Code != 200 {
		t.Fatalf("unlink failed: %d", rUnlink.Code)
	}
	rAfterUnlink := httptest.NewRecorder()
	handler.ServeHTTP(rAfterUnlink, signedTGRequest(t, tgKey, http.MethodGet, "/api/internal/telegram/context", nil, []string{tgScopeRead}, bind1, 1001, 1001, ""))
	if rAfterUnlink.Code != http.StatusUnauthorized {
		t.Fatalf("binding must be revoked immediately after unlink, got %d", rAfterUnlink.Code)
	}
}

func TestV060UrgencyAfterAnalysisAndQuietHoursOutbox(t *testing.T) {
	database, q := durableFixture(t)
	tgKey := strings.Repeat("c", 64)
	t.Setenv("TELEGRAM_SERVICE_KEY", tgKey)
	durableAccount(t, database, 1, 11)
	migrationExec(t, database, `INSERT INTO mailbox_epochs(owner_id,account_id,folder,uidvalidity) VALUES(1,11,'INBOX',1)`)

	// Configure owner 1: notifications enabled=true, urgent_only=true, quiet_hours=false.
	store := mailStore{db: database, ownerID: 1}
	s, err := store.getSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	tr, fa := true, false
	_, err = store.updateSettings(context.Background(), settingsPatch{
		ExpectedVersion: &s.Version,
		Notifications: &struct {
			Enabled           *bool   `json:"enabled"`
			UrgentOnly        *bool   `json:"urgent_only"`
			QuietHoursEnabled *bool   `json:"quiet_hours_enabled"`
			QuietHoursStart   *string `json:"quiet_hours_start"`
			QuietHoursEnd     *string `json:"quiet_hours_end"`
		}{Enabled: &tr, UrgentOnly: &tr, QuietHoursEnabled: &fa},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Insert unanalyzed email -> initial message.received has empty urgency -> NOT important under urgent_only!
	migrationExec(t, database, `INSERT INTO messages(id,owner_id,account_id,folder,uidvalidity,uid,from_addr,subject,body,received_at,urgency,status,analysis_status,revision)
		VALUES(901,1,11,'INBOX',1,1,'boss@example.invalid','Urgent Server Outage','Please check ASAP',1700000100,'','pending','pending',1)`)

	app := durableApp(t, database, q)
	app.Analyzer = func(ctx context.Context, from, subject, body string) (EmailDecision, error) {
		return EmailDecision{Urgency: "высокая", RequiresConfirmation: true, SuggestedAction: "Ответить срочно"}, nil
	}
	if err := app.scheduleAnalysis(context.Background()); err != nil {
		t.Fatal(err)
	}
	j, err := q.claim(context.Background(), "w-analysis")
	if err != nil {
		t.Fatal(err)
	}
	app.runDurableJob(context.Background(), j)

	// Verify message.analyzed event was emitted and marked Important=true under urgent_only!
	events, _, _, err := app.outboxStore.read(context.Background(), 1, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	foundAnalyzed := false
	for _, ev := range events {
		if ev.Type == "message.analyzed" && ev.UID == 901 && ev.Important {
			foundAnalyzed = true
		}
	}
	if !foundAnalyzed {
		t.Fatalf("expected message.analyzed important=true after high-urgency analysis, got %+v", events)
	}

	// Now enable quiet_hours covering 00:00..23:59 -> Important MUST become false!
	s2, _ := store.getSettings(context.Background())
	qStart, qEnd := "00:00", "23:59"
	_, err = store.updateSettings(context.Background(), settingsPatch{
		ExpectedVersion: &s2.Version,
		Notifications: &struct {
			Enabled           *bool   `json:"enabled"`
			UrgentOnly        *bool   `json:"urgent_only"`
			QuietHoursEnabled *bool   `json:"quiet_hours_enabled"`
			QuietHoursStart   *string `json:"quiet_hours_start"`
			QuietHoursEnd     *string `json:"quiet_hours_end"`
		}{Enabled: &tr, UrgentOnly: &tr, QuietHoursEnabled: &tr, QuietHoursStart: &qStart, QuietHoursEnd: &qEnd},
	})
	if err != nil {
		t.Fatal(err)
	}
	eventsQuiet, _, _, err := app.outboxStore.read(context.Background(), 1, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range eventsQuiet {
		if ev.Important {
			t.Fatalf("expected all events suppressed during quiet hours, got important=true for %+v", ev)
		}
	}
}

func TestReviewV060Migration(t *testing.T) {
	d := t.TempDir()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	for _, v := range []int{11, 12, 12} {
		if err = migrateGateway(context.Background(), db, d, gatewayMigrations[:v]); err != nil {
			t.Fatal(err)
		}
		migrationScalar(t, db, v, "PRAGMA user_version")
	}
	migrationScalar(t, db, 0, "SELECT count(*) FROM telegram_bindings")
}
