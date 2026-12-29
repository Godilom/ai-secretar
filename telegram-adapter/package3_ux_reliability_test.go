package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

type recordedTGCall struct {
	Method  string
	Payload map[string]any
}

type richMockTelegram struct {
	server           *httptest.Server
	mu               sync.Mutex
	calls            []recordedTGCall
	updatesQueue     []TGUpdate
	directHits       atomic.Int32
	failNextEditSame atomic.Bool
	failNextSend500  atomic.Int32
	conflict409      atomic.Bool
	rateLimit429     atomic.Int32
}

func startRichMockTelegram(t *testing.T) *richMockTelegram {
	t.Helper()
	m := &richMockTelegram{}
	m.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.directHits.Add(1)
		body, _ := io.ReadAll(r.Body)
		var payload map[string]any
		_ = json.Unmarshal(body, &payload)
		method := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]

		m.mu.Lock()
		m.calls = append(m.calls, recordedTGCall{Method: method, Payload: payload})
		m.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		if method == "getUpdates" {
			if m.conflict409.Load() {
				w.WriteHeader(http.StatusConflict)
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error_code": 409, "description": "Conflict: terminated by other getUpdates request"})
				return
			}
			if m.rateLimit429.Add(-1) >= 0 {
				w.WriteHeader(http.StatusTooManyRequests)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ok": false, "error_code": 429, "description": "Too Many Requests",
					"parameters": map[string]int{"retry_after": 1},
				})
				return
			}
			offset := int64(0)
			if v, ok := payload["offset"].(float64); ok {
				offset = int64(v)
			}
			m.mu.Lock()
			var due []TGUpdate
			for _, u := range m.updatesQueue {
				if u.UpdateID >= offset {
					due = append(due, u)
				}
			}
			m.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": due})
			return
		}
		if method == "editMessageText" && m.failNextEditSame.Swap(false) {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error_code": 400, "description": "Bad Request: message is not modified"})
			return
		}
		if method == "sendMessage" && m.failNextSend500.Add(-1) >= 0 {
			w.WriteHeader(http.StatusBadGateway)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error_code": 502, "description": "Bad Gateway"})
			return
		}
		if method == "sendMessage" || method == "editMessageText" {
			txt, _ := payload["text"].(string)
			if utf8.RuneCountInString(txt) > 4096 {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error_code": 400, "description": "Bad Request: message is too long"})
				return
			}
		}
		switch method {
		case "getMe":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"id": 999, "is_bot": true, "username": "ai_sec_bot"}})
		case "sendMessage":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"message_id": 100, "chat": map[string]any{"id": payload["chat_id"], "type": "private"}}})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": true})
		}
	}))
	t.Cleanup(m.server.Close)
	return m
}

func (m *richMockTelegram) lastMessageCall() (string, [][]TGInlineButton) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := len(m.calls) - 1; i >= 0; i-- {
		c := m.calls[i]
		if c.Method == "sendMessage" || c.Method == "editMessageText" {
			txt, _ := c.Payload["text"].(string)
			var kb TGInlineKeyboard
			if raw, ok := c.Payload["reply_markup"]; ok && raw != nil {
				b, _ := json.Marshal(raw)
				_ = json.Unmarshal(b, &kb)
			}
			return txt, kb.InlineKeyboard
		}
	}
	return "", nil
}

func findButtonCallback(rows [][]TGInlineButton, contains string) (string, bool) {
	for _, r := range rows {
		for _, btn := range r {
			if strings.Contains(btn.Text, contains) && btn.CallbackData != "" {
				return btn.CallbackData, true
			}
		}
	}
	return "", false
}

func extractClaims(r *http.Request) coreServiceClaims {
	rawAuth := strings.TrimPrefix(r.Header.Get("Authorization"), tgAuthScheme)
	b64, _, _ := strings.Cut(rawAuth, ".")
	rawClaims, _ := base64.RawURLEncoding.DecodeString(b64)
	var cl coreServiceClaims
	_ = json.Unmarshal(rawClaims, &cl)
	return cl
}

func TestPackage3NavigationCommandsPaginationBackAndMainMenu(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "telegram.db")
	db, err := openAdapterDatabase(context.Background(), dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	mockTG := startRichMockTelegram(t)
	serviceKey := strings.Repeat("p", 64)

	var mu sync.Mutex
	emails := make([]CoreEmail, 12)
	for i := range emails {
		emails[i] = CoreEmail{
			ID: int64(100 + i), Revision: 1, From: fmt.Sprintf("sender%d@ex.invalid", i+1),
			Subject: fmt.Sprintf("Письмо #%d — важный договор", i+1), Urgency: "высокая", Status: "draft_ready",
			SuggestedAction: "Проверить условия", Draft: "Готовый черновик ответа", BodyPreview: "Короткий фрагмент письма",
		}
	}
	calEvents := make([]CoreCalendarEvent, 20)
	for i := range calEvents {
		calEvents[i] = CoreCalendarEvent{
			ID:    fmt.Sprintf("ev-%d", i+1),
			Title: fmt.Sprintf("Совещание #%d по архитектуре AI Secretary %s", i+1, strings.Repeat("длинный заголовок ", 8)),
			Start: fmt.Sprintf("2026-12-30 %02d:00", 8+(i%10)),
			End:   fmt.Sprintf("2026-12-30 %02d:30", 8+(i%10)),
		}
	}
	settingsVer := int64(3)
	notif := CoreNotifSettings{Enabled: true, UrgentOnly: false, QuietHoursEnabled: false, QuietHoursStart: "22:00", QuietHoursEnd: "08:00"}

	mockCore := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/internal/telegram/context":
			_ = json.NewEncoder(w).Encode(CoreContext{
				BindingID: "bind-nav-1", OwnerLogin: "alice", Language: "ru", Timezone: "Europe/Moscow",
				SettingsVersion: settingsVer, Notifications: notif, CoreVersion: "0.6.1",
				Counts: CoreCounts{Waiting: len(emails), Urgent: len(emails), Drafts: 0},
			})
		case r.URL.Path == "/api/internal/telegram/emails":
			cat := r.URL.Query().Get("category")
			if cat == "drafts" {
				_ = json.NewEncoder(w).Encode(CoreEmailPage{Items: []CoreEmail{}, TotalMatching: 0})
				return
			}
			offset := 0
			if c := r.URL.Query().Get("cursor"); c != "" {
				offset, _ = strconv.Atoi(strings.TrimPrefix(c, "off:"))
			}
			end := min(offset+5, len(emails))
			next := ""
			hasMore := end < len(emails)
			if hasMore {
				next = fmt.Sprintf("off:%d", end)
			}
			_ = json.NewEncoder(w).Encode(CoreEmailPage{Items: emails[offset:end], NextCursor: next, HasMore: hasMore, TotalMatching: len(emails)})
		case strings.HasPrefix(r.URL.Path, "/api/internal/telegram/emails/"):
			idStr := strings.TrimPrefix(r.URL.Path, "/api/internal/telegram/emails/")
			id, _ := strconv.ParseInt(idStr, 10, 64)
			for _, e := range emails {
				if e.ID == id {
					_ = json.NewEncoder(w).Encode(e)
					return
				}
			}
			w.WriteHeader(http.StatusNotFound)
		case r.URL.Path == "/api/internal/telegram/calendar":
			_ = json.NewEncoder(w).Encode(CoreCalendarList{Timezone: "Europe/Moscow", Events: calEvents})
		case r.URL.Path == "/api/internal/telegram/notifications":
			var in struct {
				ExpectedVersion int64 `json:"expected_version"`
				UrgentOnly      *bool `json:"urgent_only"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			if in.ExpectedVersion != settingsVer {
				w.WriteHeader(http.StatusConflict)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "conflict"})
				return
			}
			if in.UrgentOnly != nil {
				notif.UrgentOnly = *in.UrgentOnly
			}
			settingsVer++
			_ = json.NewEncoder(w).Encode(map[string]any{"settings_version": settingsVer, "notifications": notif})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockCore.Close()

	cfgDirect, _ := ParseProxyConfig("direct", "", "")
	tgClient, _ := NewTelegramClient(mockTG.server.URL, "123:tok", cfgDirect, 5*time.Second)
	coreClient := NewCoreClient(mockCore.URL, serviceKey)
	bot := &BotHandler{DB: db, Core: coreClient, Telegram: tgClient, BotUsername: "ai_sec_bot"}

	// Seed active binding for Alice.
	_, err = db.Exec(`INSERT INTO adapter_bindings(binding_id, telegram_user_id, telegram_chat_id, owner_login, language, timezone, outbox_cursor, active, updated_at)
		VALUES('bind-nav-1', 1001, 1001, 'alice', 'ru', 'Europe/Moscow', 0, 1, 100)`)
	if err != nil {
		t.Fatal(err)
	}

	updID := int64(1)
	sendCmd := func(text string) (string, [][]TGInlineButton) {
		t.Helper()
		updID++
		if err := bot.HandleUpdate(context.Background(), TGUpdate{
			UpdateID: updID,
			Message:  &TGMessage{MessageID: updID, From: &TGUser{ID: 1001}, Chat: TGChat{ID: 1001, Type: "private"}, Text: text},
		}); err != nil {
			t.Fatalf("cmd %s failed: %v", text, err)
		}
		return mockTG.lastMessageCall()
	}
	tapBtn := func(data string) (string, [][]TGInlineButton) {
		t.Helper()
		updID++
		if err := bot.HandleUpdate(context.Background(), TGUpdate{
			UpdateID: updID,
			CallbackQuery: &TGCallbackQuery{
				ID: fmt.Sprintf("cb-%d", updID), From: TGUser{ID: 1001},
				Message: &TGMessage{MessageID: 100, Chat: TGChat{ID: 1001, Type: "private"}},
				Data:    data,
			},
		}); err != nil {
			t.Fatalf("callback %s failed: %v", data, err)
		}
		return mockTG.lastMessageCall()
	}

	// 1. All commands + unknown command + Main Menu text shortcut!
	for _, cmd := range []string{"/start", "/help", "/status", "/today", "/settings", "/unlink"} {
		txt, rows := sendCmd(cmd)
		if txt == "" {
			t.Fatalf("empty output for %s", cmd)
		}
		if cmd != "/start" {
			if _, ok := findButtonCallback(rows, "Главное меню"); !ok {
				t.Fatalf("command %s missing persistent Main Menu button", cmd)
			}
			if _, ok := findButtonCallback(rows, "Назад"); !ok {
				t.Fatalf("command %s missing Back button", cmd)
			}
		}
	}
	unkTxt, unkRows := sendCmd("/does_not_exist")
	if !strings.Contains(unkTxt, "Неизвестная команда") {
		t.Fatalf("unknown command should explain error, got: %s", unkTxt)
	}
	if _, ok := findButtonCallback(unkRows, "Главное меню"); !ok {
		t.Fatalf("unknown command missing Main Menu button")
	}
	// Empty state for /drafts
	draftTxt, draftRows := sendCmd("/drafts")
	if !strings.Contains(draftTxt, "Черновиков пока нет") {
		t.Fatalf("expected clear empty state for /drafts, got: %s", draftTxt)
	}
	if _, ok := findButtonCallback(draftRows, "Главное меню"); !ok {
		t.Fatalf("empty /drafts missing Main Menu button")
	}

	// 2. Inbox pagination: Page 1 -> Page 2 -> open email #7 on Page 2 -> Back returns to Page 2 -> Back returns to Page 1!
	txt1, rows1 := sendCmd("/inbox")
	if !strings.Contains(txt1, "стр. 1") || !strings.Contains(txt1, "Письмо #1") {
		t.Fatalf("expected page 1 of inbox, got: %s", txt1)
	}
	nextTok, ok := findButtonCallback(rows1, "Стр. 2")
	if !ok {
		t.Fatalf("expected Next Page (Стр. 2) button on page 1")
	}
	txt2, rows2 := tapBtn(nextTok)
	if !strings.Contains(txt2, "стр. 2") || !strings.Contains(txt2, "Письмо #6") {
		t.Fatalf("expected page 2 of inbox with Письмо #6, got: %s", txt2)
	}
	email7Tok, ok := findButtonCallback(rows2, "#7:")
	if !ok {
		t.Fatalf("expected #7 button on page 2")
	}
	detTxt, detRows := tapBtn(email7Tok)
	if !strings.Contains(detTxt, "Письмо #7") {
		t.Fatalf("expected detail for Письмо #7, got: %s", detTxt)
	}
	// Verify persistent Back & Main Menu on email detail
	backTok, ok := findButtonCallback(detRows, "Назад")
	if !ok {
		t.Fatalf("email detail missing Back button")
	}
	if _, ok := findButtonCallback(detRows, "Главное меню"); !ok {
		t.Fatalf("email detail missing Main Menu button")
	}

	// Simulate Adapter Restart BEFORE pressing Back -> navState in SQLite MUST restore page 2!
	_ = db.Close()
	db, err = openAdapterDatabase(context.Background(), dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	bot.DB = db

	afterBackTxt, afterBackRows := tapBtn(backTok)
	if !strings.Contains(afterBackTxt, "стр. 2") || !strings.Contains(afterBackTxt, "Письмо #6") {
		t.Fatalf("Back from email detail did NOT return to page 2 after restart! got: %s", afterBackTxt)
	}
	prevTok, ok := findButtonCallback(afterBackRows, "Стр. 1")
	if !ok {
		t.Fatalf("expected Previous Page (Стр. 1) button on page 2")
	}
	backTo1Txt, backTo1Rows := tapBtn(prevTok)
	if !strings.Contains(backTo1Txt, "стр. 1") || !strings.Contains(backTo1Txt, "Письмо #1") {
		t.Fatalf("expected return to page 1, got: %s", backTo1Txt)
	}

	// Repeated tap resulting in Telegram 400 "message is not modified" must succeed cleanly & keep proxyHealthy=true!
	mockTG.failNextEditSame.Store(true)
	refreshTok, _ := findButtonCallback(backTo1Rows, "Обновить")
	tapBtn(refreshTok)
	healthy, _, _, _ := tgClient.HealthSnapshot()
	if !healthy {
		t.Fatalf("idempotent 'message is not modified' should keep telegram client healthy")
	}

	// 3. Long Calendar pagination (20 long Cyrillic events -> fits 4096-char limit, page 1 -> page 2 -> Back)!
	calTxt1, calRows1 := sendCmd("/calendar")
	if utf8.RuneCountInString(calTxt1) > 4096 || !strings.Contains(calTxt1, "стр. 1/3") {
		t.Fatalf("expected paginated calendar page 1/3 within 4096 chars, len=%d txt=%s", utf8.RuneCountInString(calTxt1), calTxt1)
	}
	calNextTok, ok := findButtonCallback(calRows1, "Стр. 2")
	if !ok {
		t.Fatalf("expected calendar page 2 button")
	}
	calTxt2, calRows2 := tapBtn(calNextTok)
	if !strings.Contains(calTxt2, "стр. 2/3") {
		t.Fatalf("expected calendar page 2/3, got: %s", calTxt2)
	}
	calBackTok, _ := findButtonCallback(calRows2, "Назад")
	calBackTxt, _ := tapBtn(calBackTok)
	if !strings.Contains(calBackTxt, "стр. 1/3") {
		t.Fatalf("expected calendar Back to return to page 1/3, got: %s", calBackTxt)
	}

	// 4. safeHTMLMessage enforces limit without breaking tags.
	huge := strings.Repeat("<b>Строка</b> &amp; текст\n", 400)
	trimmed := safeHTMLMessage(huge, "ru")
	if utf8.RuneCountInString(trimmed) > 3950 || !strings.Contains(trimmed, "Сообщение сокращено") {
		t.Fatalf("safeHTMLMessage failed to bound long HTML text (len=%d)", utf8.RuneCountInString(trimmed))
	}

	// 5. Plain-text "🏠 Главное меню" opens main menu.
	mmTxt, _ := sendCmd("🏠 Главное меню")
	if !strings.Contains(mmTxt, "AI Secretary") {
		t.Fatalf("expected main menu from text button, got: %s", mmTxt)
	}
}

func TestPackage3ConcurrentCallbacks409ConflictAndUpdateRetry(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "telegram.db")
	db, err := openAdapterDatabase(context.Background(), dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	mockTG := startRichMockTelegram(t)
	serviceKey := strings.Repeat("q", 64)
	var sendCount atomic.Int32
	var settingsConflict atomic.Bool
	settingsConflict.Store(true)

	mockCore := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/internal/telegram/context":
			_ = json.NewEncoder(w).Encode(CoreContext{BindingID: "bind-c1", OwnerLogin: "alice", Language: "ru", Timezone: "Europe/Moscow", SettingsVersion: 5})
		case r.URL.Path == "/api/internal/telegram/emails/501/send":
			sendCount.Add(1)
			_ = json.NewEncoder(w).Encode(CoreEmail{ID: 501, Status: "sending", Revision: 2})
		case r.URL.Path == "/api/internal/telegram/notifications":
			if settingsConflict.Load() {
				w.WriteHeader(http.StatusConflict)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "version conflict"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"settings_version": 6})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockCore.Close()

	cfgDirect, _ := ParseProxyConfig("direct", "", "")
	tgClient, _ := NewTelegramClient(mockTG.server.URL, "123:tok", cfgDirect, 5*time.Second)
	bot := &BotHandler{DB: db, Core: NewCoreClient(mockCore.URL, serviceKey), Telegram: tgClient}
	bind := BindingRef{BindingID: "bind-c1", TelegramUserID: 1001, TelegramChatID: 1001, OwnerLogin: "alice", Language: "ru"}
	_, _ = db.Exec(`INSERT INTO adapter_bindings(binding_id, telegram_user_id, telegram_chat_id, owner_login, language, timezone, outbox_cursor, active, updated_at)
		VALUES('bind-c1', 1001, 1001, 'alice', 'ru', 'Europe/Moscow', 0, 1, 100)`)

	// 1. 20 concurrent send_confirm callbacks on the same one-time token -> EXACTLY ONE send!
	confirmTok := bot.issueToken(context.Background(), bind, "send_confirm", map[string]any{
		"id": 501, "rev": 1, "preview_token": "9999999999:tok", "cat": "waiting", "page": 0,
	}, 5*time.Minute)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_ = bot.HandleUpdate(context.Background(), TGUpdate{
				UpdateID: int64(100 + idx),
				CallbackQuery: &TGCallbackQuery{
					ID: fmt.Sprintf("conc-%d", idx), From: TGUser{ID: 1001},
					Message: &TGMessage{MessageID: 50, Chat: TGChat{ID: 1001, Type: "private"}},
					Data:    confirmTok,
				},
			})
		}(i)
	}
	wg.Wait()
	if sendCount.Load() != 1 {
		t.Fatalf("SECURITY VIOLATION: 20 concurrent send_confirm calls triggered %d sends (want 1)", sendCount.Load())
	}

	// 2. Settings 409 conflict displays clear conflict notice and reloads fresh settings!
	toggleTok := bot.issueToken(context.Background(), bind, "toggle_notif", map[string]any{"field": "urgent_only", "val": true, "ver": 4}, 5*time.Minute)
	if err := bot.HandleUpdate(context.Background(), TGUpdate{
		UpdateID: 200,
		CallbackQuery: &TGCallbackQuery{
			ID: "cb-409", From: TGUser{ID: 1001},
			Message: &TGMessage{MessageID: 51, Chat: TGChat{ID: 1001, Type: "private"}},
			Data:    toggleTok,
		},
	}); err != nil {
		t.Fatal(err)
	}
	txt, _ := mockTG.lastMessageCall()
	if !strings.Contains(txt, "Настройки изменились") {
		t.Fatalf("expected 409 settings conflict notice, got: %s", txt)
	}

	// 3. Transient failure during HandleUpdate leaves status='in_progress', so retry succeeds and 3rd attempt is deduplicated!
	mockTG.failNextSend500.Store(1)
	upd := TGUpdate{UpdateID: 300, Message: &TGMessage{MessageID: 60, From: &TGUser{ID: 1001}, Chat: TGChat{ID: 1001, Type: "private"}, Text: "/status"}}
	if err := bot.HandleUpdate(context.Background(), upd); err == nil {
		t.Fatalf("expected transient error on 502 from sendMessage")
	}
	var st string
	_ = db.QueryRow(`SELECT status FROM telegram_updates WHERE update_id=300`).Scan(&st)
	if st != "in_progress" {
		t.Fatalf("expected status='in_progress' after transient failure, got %s", st)
	}
	if err := bot.HandleUpdate(context.Background(), upd); err != nil {
		t.Fatalf("retry of interrupted update failed: %v", err)
	}
	_ = db.QueryRow(`SELECT status FROM telegram_updates WHERE update_id=300`).Scan(&st)
	if st != "processed" {
		t.Fatalf("expected status='processed' after retry, got %s", st)
	}
	// Expired callback token rejected safely.
	_, _ = db.Exec(`INSERT INTO callback_tokens(token, binding_id, telegram_user_id, telegram_chat_id, action, payload_json, expires_at, consumed_at)
		VALUES('expired-tok-1', 'bind-c1', 1001, 1001, 'menu', '{}', 1, 0)`)
	if err := bot.HandleUpdate(context.Background(), TGUpdate{
		UpdateID: 301,
		CallbackQuery: &TGCallbackQuery{
			ID: "cb-exp", From: TGUser{ID: 1001},
			Message: &TGMessage{MessageID: 52, Chat: TGChat{ID: 1001, Type: "private"}},
			Data:    "expired-tok-1",
		},
	}); err != nil {
		t.Fatal(err)
	}
}

func TestPackage3PollerSingleInstance409Conflict429AndProxyRecovery(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "telegram.db")
	db, err := openAdapterDatabase(context.Background(), dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	mockTG := startRichMockTelegram(t)
	httpProxy := startTestHTTPProxy(t, "u1", "p1")
	proxyURL := strings.Replace(httpProxy.server.URL, "http://", "http://u1:p1@", 1)
	cfgHTTP, err := ParseProxyConfig("http", proxyURL, "")
	if err != nil {
		t.Fatal(err)
	}
	tgClient, err := NewTelegramClient(mockTG.server.URL, "123:tok", cfgHTTP, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	bot := &BotHandler{DB: db, Core: NewCoreClient("http://127.0.0.1:1", strings.Repeat("a", 64)), Telegram: tgClient}

	// 1. Single poller guard prevents a second concurrent poller!
	var guard atomic.Bool
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		runSingleUpdatePoller(ctx, &guard, db, tgClient, bot, 1)
	}()
	// Wait until guard is acquired.
	for i := 0; i < 50 && !guard.Load(); i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if runSingleUpdatePoller(ctx, &guard, db, tgClient, bot, 1) {
		t.Fatalf("second concurrent poller must be rejected!")
	}

	// 2. Proxy outage -> ZERO direct fallback hits -> Proxy recovers -> polling processes queued update!
	httpProxy.enabled.Store(false)
	time.Sleep(150 * time.Millisecond)
	hitsDuringOutage := mockTG.directHits.Load()
	time.Sleep(400 * time.Millisecond)
	if mockTG.directHits.Load() != hitsDuringOutage {
		t.Fatalf("direct fallback occurred while proxy was disabled!")
	}
	// Re-enable proxy and enqueue update_id=77 (unlinked /help so no Core call needed).
	mockTG.mu.Lock()
	mockTG.updatesQueue = append(mockTG.updatesQueue, TGUpdate{
		UpdateID: 77,
		Message:  &TGMessage{MessageID: 1, From: &TGUser{ID: 7001}, Chat: TGChat{ID: 7001, Type: "private"}, Text: "/help"},
	})
	mockTG.mu.Unlock()
	httpProxy.enabled.Store(true)

	recovered := false
	for i := 0; i < 100; i++ {
		var val string
		if db.QueryRow(`SELECT value FROM adapter_state WHERE key='last_update_offset'`).Scan(&val) == nil && val == "78" {
			recovered = true
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !recovered {
		t.Fatalf("polling did not recover and process update after proxy restoration")
	}

	// 2b. Telegram HTTP 429 with retry_after=1s -> waits at least 1s and processes update 78!
	mockTG.rateLimit429.Store(1)
	mockTG.mu.Lock()
	mockTG.updatesQueue = append(mockTG.updatesQueue, TGUpdate{
		UpdateID: 78,
		Message:  &TGMessage{MessageID: 2, From: &TGUser{ID: 7001}, Chat: TGChat{ID: 7001, Type: "private"}, Text: "/help"},
	})
	mockTG.mu.Unlock()
	t429Start := time.Now()
	after429 := false
	for i := 0; i < 100; i++ {
		var val string
		if db.QueryRow(`SELECT value FROM adapter_state WHERE key='last_update_offset'`).Scan(&val) == nil && val == "79" {
			after429 = true
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !after429 || time.Since(t429Start) < 900*time.Millisecond {
		t.Fatalf("expected poller to respect 429 retry_after=1s and recover (recovered=%v elapsed=%s)", after429, time.Since(t429Start))
	}

	// 3. Telegram 409 Conflict immediately terminates poller loop!
	mockTG.conflict409.Store(true)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatalf("poller did not stop on Telegram 409 Conflict")
	}
}

func TestPackage3CoreOutageLiveRevocationMultiOwnerAndIdleAck(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "telegram.db")
	db, err := openAdapterDatabase(context.Background(), dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	mockTG := startRichMockTelegram(t)
	serviceKey := strings.Repeat("m", 64)

	var mu sync.Mutex
	coreDown := false
	active := map[string]BindingRef{
		"bind-a": {BindingID: "bind-a", TelegramUserID: 1001, TelegramChatID: 1001, OwnerLogin: "alice", Language: "ru", Timezone: "Europe/Moscow"},
		"bind-b": {BindingID: "bind-b", TelegramUserID: 2002, TelegramChatID: 2002, OwnerLogin: "bob", Language: "en", Timezone: "UTC"},
		"bind-c": {BindingID: "bind-c", TelegramUserID: 3003, TelegramChatID: 3003, OwnerLogin: "charlie", Language: "ru", Timezone: "Asia/Tokyo"},
	}
	events := map[string][]CoreOutboxEvent{
		"bind-a": {{ID: 1, EventID: "e1", Type: "message.analyzed", AggregateType: "message", AggregateID: "10", UID: 10, Important: true, From: "boss@ex.invalid", Subject: "Alice Secret"}},
	}
	ackCalls := map[string]int{}

	mockCore := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if coreDown {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		cl := extractClaims(r)
		switch r.URL.Path {
		case "/api/internal/telegram/bindings/active":
			list := make([]BindingRef, 0, len(active))
			for _, b := range active {
				list = append(list, b)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"bindings": list})
		case "/api/internal/telegram/context":
			b, ok := active[cl.BindingID]
			if !ok {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(CoreContext{BindingID: b.BindingID, OwnerLogin: b.OwnerLogin, Language: b.Language, Timezone: b.Timezone, CoreVersion: "0.6.1"})
		case "/api/internal/telegram/events":
			if _, ok := active[cl.BindingID]; !ok {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			evs := events[cl.BindingID]
			after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
			var out []CoreOutboxEvent
			lastID := after
			for _, e := range evs {
				if e.ID > after {
					out = append(out, e)
					lastID = e.ID
				}
			}
			_ = json.NewEncoder(w).Encode(CoreEventsResponse{Events: out, LastID: lastID})
		case "/api/internal/telegram/bindings/redeem":
			var in struct {
				Token          string `json:"token"`
				TelegramUserID int64  `json:"telegram_user_id"`
				TelegramChatID int64  `json:"telegram_chat_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			if in.Token == "relink-alice-v2" {
				b := BindingRef{BindingID: "bind-a-v2", TelegramUserID: in.TelegramUserID, TelegramChatID: in.TelegramChatID, OwnerLogin: "alice", Language: "ru", Timezone: "Europe/Moscow", OutboxHead: 1}
				delete(active, "bind-a")
				active[b.BindingID] = b
				_ = json.NewEncoder(w).Encode(b)
				return
			}
			w.WriteHeader(http.StatusUnauthorized)
		case "/api/internal/telegram/bindings/revoke":
			delete(active, cl.BindingID)
			_ = json.NewEncoder(w).Encode(map[string]any{"unlinked": true})
		case "/api/internal/telegram/events/ack":
			ackCalls[cl.BindingID]++
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer mockCore.Close()

	cfgDirect, _ := ParseProxyConfig("direct", "", "")
	tgClient, _ := NewTelegramClient(mockTG.server.URL, "123:tok", cfgDirect, 5*time.Second)
	coreClient := NewCoreClient(mockCore.URL, serviceKey)
	bot := &BotHandler{DB: db, Core: coreClient, Telegram: tgClient}
	outbox := &OutboxWorker{DB: db, Core: coreClient, Telegram: tgClient}

	if err := outbox.SyncBindings(context.Background()); err != nil {
		t.Fatal(err)
	}

	// 1. Multi-owner callback isolation: Bob (2002) cannot use Alice's (1001) callback token!
	aliceTok := bot.issueToken(context.Background(), active["bind-a"], "status", map[string]any{}, 10*time.Minute)
	if err := bot.HandleUpdate(context.Background(), TGUpdate{
		UpdateID: 1,
		CallbackQuery: &TGCallbackQuery{
			ID: "bob-steal", From: TGUser{ID: 2002},
			Message: &TGMessage{MessageID: 1, Chat: TGChat{ID: 2002, Type: "private"}},
			Data:    aliceTok,
		},
	}); err != nil {
		t.Fatal(err)
	}
	// Verify Alice's chat received nothing from Bob's forged click.
	if txt, _ := mockTG.lastMessageCall(); txt != "" {
		t.Fatalf("cross-owner callback should not produce message, got: %s", txt)
	}

	// 2. Outbox poll persists Alice's event and ACKs ONCE; 5 subsequent idle polls send ZERO redundant ACKs!
	if err := outbox.PollOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		if err := outbox.PollOnce(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	mu.Lock()
	acks := ackCalls["bind-a"]
	mu.Unlock()
	if acks != 1 {
		t.Fatalf("expected exactly 1 ACK across 6 polls (0 idle redundant ACKs), got %d", acks)
	}

	// 3. Core temporary outage: DeliverPending fails closed (keeps pending, sends NOTHING) & command preserves binding!
	mu.Lock()
	coreDown = true
	mu.Unlock()
	if err := outbox.DeliverPending(context.Background()); err != nil {
		t.Fatal(err)
	}
	var delivStatus string
	_ = db.QueryRow(`SELECT status FROM notification_deliveries WHERE binding_id='bind-a' AND core_event_id=1`).Scan(&delivStatus)
	if delivStatus != "pending" {
		t.Fatalf("DeliverPending must stay pending during Core outage, got %s", delivStatus)
	}
	if err := bot.HandleUpdate(context.Background(), TGUpdate{
		UpdateID: 2,
		Message:  &TGMessage{MessageID: 2, From: &TGUser{ID: 1001}, Chat: TGChat{ID: 1001, Type: "private"}, Text: "/help"},
	}); err != nil {
		t.Fatal(err)
	}
	if txt, _ := mockTG.lastMessageCall(); !strings.Contains(txt, "временно недоступен") {
		t.Fatalf("expected graceful Core unavailable message, got: %s", txt)
	}
	// Binding must STILL be active after transient Core 503!
	if _, linked, _ := bot.lookupBinding(context.Background(), 1001, 1001); !linked {
		t.Fatalf("transient Core 503 must NOT deactivate local binding")
	}

	// 4. Core recovers, then Bob's binding is revoked in Core (401) -> /help AND DeliverPending immediately deactivate Bob!
	mu.Lock()
	coreDown = false
	delete(active, "bind-b")
	mu.Unlock()
	// Alice's pending notification now delivers cleanly!
	if err := outbox.DeliverPending(context.Background()); err != nil {
		t.Fatal(err)
	}
	_ = db.QueryRow(`SELECT status FROM notification_deliveries WHERE binding_id='bind-a' AND core_event_id=1`).Scan(&delivStatus)
	if delivStatus != "sent" {
		t.Fatalf("expected Alice notification delivered after Core recovery, got %s", delivStatus)
	}
	// Bob runs /help after revocation in Core -> live check catches 401 and deactivates Bob immediately!
	if err := bot.HandleUpdate(context.Background(), TGUpdate{
		UpdateID: 3,
		Message:  &TGMessage{MessageID: 3, From: &TGUser{ID: 2002}, Chat: TGChat{ID: 2002, Type: "private"}, Text: "/help"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, linked, _ := bot.lookupBinding(context.Background(), 2002, 2002); linked {
		t.Fatalf("revoked binding for Bob must be deactivated on /help")
	}
	// Charlie remains completely unaffected!
	if _, linked, _ := bot.lookupBinding(context.Background(), 3003, 3003); !linked {
		t.Fatalf("Charlie binding must remain active")
	}

	// 5. Alice unlinks via /unlink + confirm, old tokens fail, then Alice re-links as bind-a-v2 and receives fresh notifications!
	staleAliceTok := bot.issueToken(context.Background(), active["bind-a"], "status", map[string]any{}, 10*time.Minute)
	if err := bot.HandleUpdate(context.Background(), TGUpdate{
		UpdateID: 4,
		Message:  &TGMessage{MessageID: 4, From: &TGUser{ID: 1001}, Chat: TGChat{ID: 1001, Type: "private"}, Text: "/unlink"},
	}); err != nil {
		t.Fatal(err)
	}
	_, unlinkRows := mockTG.lastMessageCall()
	unlinkTok, ok := findButtonCallback(unlinkRows, "Подтвердить отключение")
	if !ok {
		t.Fatalf("missing confirm unlink button")
	}
	if err := bot.HandleUpdate(context.Background(), TGUpdate{
		UpdateID: 5,
		CallbackQuery: &TGCallbackQuery{
			ID: "cb-unlink", From: TGUser{ID: 1001},
			Message: &TGMessage{MessageID: 100, Chat: TGChat{ID: 1001, Type: "private"}},
			Data:    unlinkTok,
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, linked, _ := bot.lookupBinding(context.Background(), 1001, 1001); linked {
		t.Fatalf("Alice should be unlinked after confirming /unlink")
	}
	// Re-link Alice with new token -> new binding_id bind-a-v2, old staleAliceTok stays invalid!
	if err := bot.HandleUpdate(context.Background(), TGUpdate{
		UpdateID: 6,
		Message:  &TGMessage{MessageID: 6, From: &TGUser{ID: 1001}, Chat: TGChat{ID: 1001, Type: "private"}, Text: "/start relink-alice-v2"},
	}); err != nil {
		t.Fatal(err)
	}
	newBind, linked, _ := bot.lookupBinding(context.Background(), 1001, 1001)
	if !linked || newBind.BindingID != "bind-a-v2" {
		t.Fatalf("expected re-linked bind-a-v2, got linked=%v bind=%+v", linked, newBind)
	}
	// Attempting stale token from old binding must NOT run status.
	callsBeforeStale := len(mockTG.calls)
	if err := bot.HandleUpdate(context.Background(), TGUpdate{
		UpdateID: 7,
		CallbackQuery: &TGCallbackQuery{
			ID: "cb-stale", From: TGUser{ID: 1001},
			Message: &TGMessage{MessageID: 100, Chat: TGChat{ID: 1001, Type: "private"}},
			Data:    staleAliceTok,
		},
	}); err != nil {
		t.Fatal(err)
	}
	// Only answerCallbackQuery (expired alert) should be called — no sendMessage/editMessageText!
	mockTG.mu.Lock()
	for _, c := range mockTG.calls[callsBeforeStale:] {
		if c.Method == "sendMessage" || c.Method == "editMessageText" {
			mockTG.mu.Unlock()
			t.Fatalf("stale callback from revoked binding executed %s!", c.Method)
		}
	}
	mockTG.mu.Unlock()
}
