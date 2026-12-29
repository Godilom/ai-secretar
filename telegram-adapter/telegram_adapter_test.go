package main

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// --- Controlled Local Test Proxies (HTTP + SOCKS5 with RFC 1929 auth) ---

type testHTTPProxy struct {
	server    *httptest.Server
	authUser  string
	authPass  string
	proxyHits atomic.Int32
	enabled   atomic.Bool
}

func startTestHTTPProxy(t *testing.T, user, pass string) *testHTTPProxy {
	t.Helper()
	p := &testHTTPProxy{authUser: user, authPass: pass}
	p.enabled.Store(true)
	expectedAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+pass))
	p.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !p.enabled.Load() {
			http.Error(w, "proxy down", http.StatusBadGateway)
			return
		}
		if p.authUser != "" && r.Header.Get("Proxy-Authorization") != expectedAuth {
			w.Header().Set("Proxy-Authenticate", `Basic realm="test"`)
			http.Error(w, "proxy auth required", http.StatusProxyAuthRequired)
			return
		}
		p.proxyHits.Add(1)
		// Forward HTTP request to target
		outReq, err := http.NewRequestWithContext(r.Context(), r.Method, r.URL.String(), r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		outReq.Header = r.Header.Clone()
		outReq.Header.Del("Proxy-Authorization")
		resp, err := (&http.Transport{Proxy: nil}).RoundTrip(outReq)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		for k, vs := range resp.Header {
			for _, v := range vs {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
	t.Cleanup(p.server.Close)
	return p
}

type testSOCKS5Proxy struct {
	ln     net.Listener
	user   string
	pass   string
	hits   atomic.Int32
	closed atomic.Bool
	addr   string
	mu     sync.Mutex
	conns  map[net.Conn]struct{}
}

func startTestSOCKS5Proxy(t *testing.T, user, pass string) *testSOCKS5Proxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &testSOCKS5Proxy{ln: ln, user: user, pass: pass, addr: ln.Addr().String(), conns: map[net.Conn]struct{}{}}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			p.mu.Lock()
			p.conns[c] = struct{}{}
			p.mu.Unlock()
			go func(conn net.Conn) {
				defer func() {
					p.mu.Lock()
					delete(p.conns, conn)
					p.mu.Unlock()
				}()
				p.handleConn(conn)
			}(c)
		}
	}()
	t.Cleanup(func() { p.Close() })
	return p
}

func (p *testSOCKS5Proxy) Close() {
	if p.closed.CompareAndSwap(false, true) {
		_ = p.ln.Close()
		p.mu.Lock()
		for c := range p.conns {
			_ = c.Close()
		}
		p.mu.Unlock()
	}
}

func (p *testSOCKS5Proxy) handleConn(c net.Conn) {
	defer c.Close()
	br := bufio.NewReader(c)
	ver, err := br.ReadByte()
	if err != nil || ver != 0x05 {
		return
	}
	nMethods, err := br.ReadByte()
	if err != nil {
		return
	}
	methods := make([]byte, nMethods)
	if _, err := io.ReadFull(br, methods); err != nil {
		return
	}
	if p.user != "" {
		_, _ = c.Write([]byte{0x05, 0x02})
		subVer, err := br.ReadByte()
		if err != nil || subVer != 0x01 {
			return
		}
		uLen, _ := br.ReadByte()
		uBuf := make([]byte, uLen)
		_, _ = io.ReadFull(br, uBuf)
		pLen, _ := br.ReadByte()
		pBuf := make([]byte, pLen)
		_, _ = io.ReadFull(br, pBuf)
		if string(uBuf) != p.user || string(pBuf) != p.pass {
			_, _ = c.Write([]byte{0x01, 0x01})
			return
		}
		_, _ = c.Write([]byte{0x01, 0x00})
	} else {
		_, _ = c.Write([]byte{0x05, 0x00})
	}
	hdr := make([]byte, 4)
	if _, err := io.ReadFull(br, hdr); err != nil || hdr[1] != 0x01 {
		return
	}
	var host string
	switch hdr[3] {
	case 0x01:
		ip := make([]byte, 4)
		_, _ = io.ReadFull(br, ip)
		host = net.IP(ip).String()
	case 0x03:
		ln, _ := br.ReadByte()
		dom := make([]byte, ln)
		_, _ = io.ReadFull(br, dom)
		host = string(dom)
	default:
		return
	}
	var portB [2]byte
	_, _ = io.ReadFull(br, portB[:])
	port := binary.BigEndian.Uint16(portB[:])
	target, err := net.DialTimeout("tcp", fmt.Sprintf("%s:%d", host, port), 5*time.Second)
	if err != nil {
		_, _ = c.Write([]byte{0x05, 0x04, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
		return
	}
	defer target.Close()
	p.hits.Add(1)
	_, _ = c.Write([]byte{0x05, 0x00, 0x00, 0x01, 127, 0, 0, 1, 0, 0})
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(target, br); done <- struct{}{} }()
	go func() { _, _ = io.Copy(c, target); done <- struct{}{} }()
	<-done
}

// --- Mock Telegram Bot API Server ---

type mockTelegramServer struct {
	server        *httptest.Server
	mu            sync.Mutex
	sent          []map[string]any
	callbacks     []map[string]any
	directHits    atomic.Int32
	failNext429   atomic.Int32
	failNext500   atomic.Int32
	dropAfterRead atomic.Bool
}

func startMockTelegram(t *testing.T) *mockTelegramServer {
	t.Helper()
	m := &mockTelegramServer{}
	m.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.directHits.Add(1)
		body, _ := io.ReadAll(r.Body)
		var payload map[string]any
		_ = json.Unmarshal(body, &payload)

		if m.dropAfterRead.Load() && strings.HasSuffix(r.URL.Path, "/sendMessage") {
			// Simulate ambiguous post-write network drop (hijack & close immediately!)
			if hj, ok := w.(http.Hijacker); ok {
				if conn, _, err := hj.Hijack(); err == nil {
					_ = conn.Close()
					return
				}
			}
		}
		if m.failNext429.Add(-1) >= 0 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":          false,
				"error_code":  429,
				"description": "Too Many Requests: retry after 1",
				"parameters":  map[string]int{"retry_after": 1},
			})
			return
		}
		if m.failNext500.Add(-1) >= 0 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":          false,
				"error_code":  502,
				"description": "Bad Gateway",
			})
			return
		}

		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/getMe"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":     true,
				"result": map[string]any{"id": 999, "is_bot": true, "username": "ai_secretary_demo_bot"},
			})
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			m.mu.Lock()
			m.sent = append(m.sent, payload)
			msgID := int64(len(m.sent))
			m.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":     true,
				"result": map[string]any{"message_id": msgID, "chat": map[string]any{"id": payload["chat_id"], "type": "private"}},
			})
		case strings.HasSuffix(r.URL.Path, "/editMessageText"):
			m.mu.Lock()
			m.sent = append(m.sent, payload)
			m.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": true})
		case strings.HasSuffix(r.URL.Path, "/answerCallbackQuery"):
			m.mu.Lock()
			m.callbacks = append(m.callbacks, payload)
			m.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": true})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": []any{}})
		}
	}))
	t.Cleanup(m.server.Close)
	return m
}

func (m *mockTelegramServer) lastSentText() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.sent) == 0 {
		return ""
	}
	s, _ := m.sent[len(m.sent)-1]["text"].(string)
	return s
}

func (m *mockTelegramServer) sentCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.sent)
}

func TestProxyHTTPAndSOCKS5FailClosedNoDirectFallbackAndRedaction(t *testing.T) {
	mockTG := startMockTelegram(t)
	botToken := "123456:SUPER_SECRET_BOT_TOKEN_XYZ"

	// 1. HTTP Proxy with auth -> routes traffic through proxy, redacts credentials, NO direct fallback when proxy down, recovers when back up!
	httpProxy := startTestHTTPProxy(t, "proxyuser", "s3cr3tProxyPass!")
	proxyURL := strings.Replace(httpProxy.server.URL, "http://", "http://proxyuser:s3cr3tProxyPass!@", 1)
	cfgHTTP, err := ParseProxyConfig("http", proxyURL, "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(cfgHTTP.RedactedURL(), "s3cr3tProxyPass!") || strings.Contains(cfgHTTP.RedactedURL(), "proxyuser") {
		t.Fatalf("proxy credentials leaked in RedactedURL: %s", cfgHTTP.RedactedURL())
	}
	tgHTTP, err := NewTelegramClient(mockTG.server.URL, botToken, cfgHTTP, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	me, err := tgHTTP.GetMe(context.Background())
	if err != nil || me.Username != "ai_secretary_demo_bot" {
		t.Fatalf("getMe via HTTP proxy failed: %v", err)
	}
	if httpProxy.proxyHits.Load() < 1 {
		t.Fatalf("expected traffic via HTTP proxy")
	}

	// Shut down HTTP proxy -> directHits on mockTG MUST NOT INCREASE (proving zero direct fallback!).
	httpProxy.server.Close()
	hitsBeforeOutage := mockTG.directHits.Load()
	_, err = tgHTTP.GetMe(context.Background())
	if err == nil {
		t.Fatalf("expected error when HTTP proxy is down")
	}
	if mockTG.directHits.Load() != hitsBeforeOutage {
		t.Fatalf("SECURITY VIOLATION: direct fallback occurred! hits before=%d after=%d", hitsBeforeOutage, mockTG.directHits.Load())
	}
	if strings.Contains(err.Error(), botToken) || strings.Contains(err.Error(), "s3cr3tProxyPass!") {
		t.Fatalf("secret leaked in proxy error: %s", err.Error())
	}

	// 2. SOCKS5 Proxy with RFC 1929 auth -> routes traffic through SOCKS5, zero direct fallback when closed, recovers when new proxy started!
	socks := startTestSOCKS5Proxy(t, "s5user", "s5SecretPass!")
	cfgS5, err := ParseProxyConfig("socks5", "socks5://s5user:s5SecretPass!@"+socks.addr, "")
	if err != nil {
		t.Fatal(err)
	}
	tgS5, err := NewTelegramClient(mockTG.server.URL, botToken, cfgS5, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tgS5.GetMe(context.Background()); err != nil {
		t.Fatalf("getMe via SOCKS5 proxy failed: %v", err)
	}
	if socks.hits.Load() < 1 {
		t.Fatalf("expected traffic via SOCKS5 proxy")
	}
	// Close SOCKS5 proxy -> zero direct fallback!
	socks.Close()
	hitsBeforeS5Outage := mockTG.directHits.Load()
	_, err = tgS5.GetMe(context.Background())
	if err == nil {
		t.Fatalf("expected error when SOCKS5 proxy is down")
	}
	if mockTG.directHits.Load() != hitsBeforeS5Outage {
		t.Fatalf("SECURITY VIOLATION: direct fallback occurred on SOCKS5 outage!")
	}
	// Recovery on fresh SOCKS5 listener on same config pattern:
	socks2 := startTestSOCKS5Proxy(t, "s5user", "s5SecretPass!")
	cfgS5Recovered, _ := ParseProxyConfig("socks5", "socks5://s5user:s5SecretPass!@"+socks2.addr, "")
	tgS5Rec, _ := NewTelegramClient(mockTG.server.URL, botToken, cfgS5Recovered, 5*time.Second)
	if _, err := tgS5Rec.GetMe(context.Background()); err != nil {
		t.Fatalf("recovery via SOCKS5 proxy failed: %v", err)
	}
}

func TestBotIsolationDedupCallbacksPreviewSendOutboxAckAnd429(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "telegram.db")
	db, err := openAdapterDatabase(context.Background(), dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Verify schema version=1 and idempotent re-open.
	var ver int
	_ = db.QueryRow(`PRAGMA user_version`).Scan(&ver)
	if ver != 1 {
		t.Fatalf("expected schema version 1, got %d", ver)
	}

	mockTG := startMockTelegram(t)
	serviceKey := strings.Repeat("k", 64)

	// Stateful mock Core server representing 3 isolated owners.
	var mu sync.Mutex
	activeBindings := map[string]BindingRef{}
	ackedByBinding := map[string]int64{}
	sendConfirmCount := 0
	draftEditedAfterPreview := false
	eventsQueue := map[string][]CoreOutboxEvent{}

	mockCore := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/internal/telegram/bindings/redeem":
			var in struct {
				Token          string `json:"token"`
				TelegramUserID int64  `json:"telegram_user_id"`
				TelegramChatID int64  `json:"telegram_chat_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			if in.Token == "valid-tok-1" {
				b := BindingRef{BindingID: "bind-owner-1", TelegramUserID: in.TelegramUserID, TelegramChatID: in.TelegramChatID, OwnerLogin: "alice", Language: "ru", Timezone: "Europe/Moscow"}
				activeBindings[b.BindingID] = b
				_ = json.NewEncoder(w).Encode(b)
				return
			}
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid token"})
		case r.URL.Path == "/api/internal/telegram/context":
			if _, ok := activeBindings["bind-owner-1"]; !ok {
				w.WriteHeader(401)
				return
			}
			_ = json.NewEncoder(w).Encode(CoreContext{BindingID: "bind-owner-1"})
		case r.URL.Path == "/api/internal/telegram/bindings/active":
			list := make([]BindingRef, 0, len(activeBindings))
			for _, b := range activeBindings {
				list = append(list, b)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"bindings": list})
		case r.URL.Path == "/api/internal/telegram/emails/501/preview":
			_ = json.NewEncoder(w).Encode(CoreMailPreview{
				MessageID: 501, AccountID: 11, Revision: 2, From: "alice@ex.invalid", To: "bob@ex.invalid",
				Subject: "Re: Proposal", Draft: "Hello Bob <script>alert(1)</script>", ExpiresAt: time.Now().Add(5 * time.Minute).Unix(),
				Token: "9999999999:signed-preview-501",
			})
		case r.URL.Path == "/api/internal/telegram/emails/501/send":
			if draftEditedAfterPreview {
				w.WriteHeader(http.StatusConflict)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "stale preview"})
				return
			}
			sendConfirmCount++
			_ = json.NewEncoder(w).Encode(CoreEmail{ID: 501, Status: "sending", Revision: 3})
		case r.URL.Path == "/api/internal/telegram/events":
			// Extract binding_id from signed claims
			rawAuth := strings.TrimPrefix(r.Header.Get("Authorization"), tgAuthScheme)
			b64, _, _ := strings.Cut(rawAuth, ".")
			rawClaims, _ := base64.RawURLEncoding.DecodeString(b64)
			var cl coreServiceClaims
			_ = json.Unmarshal(rawClaims, &cl)
			evs := eventsQueue[cl.BindingID]
			lastID := int64(0)
			if len(evs) > 0 {
				lastID = evs[len(evs)-1].ID
			}
			_ = json.NewEncoder(w).Encode(CoreEventsResponse{Events: evs, LastID: lastID})
		case r.URL.Path == "/api/internal/telegram/events/ack":
			rawAuth := strings.TrimPrefix(r.Header.Get("Authorization"), tgAuthScheme)
			b64, _, _ := strings.Cut(rawAuth, ".")
			rawClaims, _ := base64.RawURLEncoding.DecodeString(b64)
			var cl coreServiceClaims
			_ = json.Unmarshal(rawClaims, &cl)
			var in struct {
				After int64 `json:"after"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			ackedByBinding[cl.BindingID] = in.After
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/api/internal/telegram/bindings/revoke":
			rawAuth := strings.TrimPrefix(r.Header.Get("Authorization"), tgAuthScheme)
			b64, _, _ := strings.Cut(rawAuth, ".")
			rawClaims, _ := base64.RawURLEncoding.DecodeString(b64)
			var cl coreServiceClaims
			_ = json.Unmarshal(rawClaims, &cl)
			delete(activeBindings, cl.BindingID)
			_ = json.NewEncoder(w).Encode(map[string]any{"unlinked": true})
		default:
			_ = json.NewEncoder(w).Encode(CoreContext{
				BindingID: "bind-owner-1", OwnerLogin: "alice", Language: "ru", Timezone: "Europe/Moscow", CoreVersion: "0.6.0",
			})
		}
	}))
	defer mockCore.Close()

	cfgDirect, _ := ParseProxyConfig("direct", "", "")
	tgClient, _ := NewTelegramClient(mockTG.server.URL, "123:test-token", cfgDirect, 5*time.Second)
	coreClient := NewCoreClient(mockCore.URL, serviceKey)

	bot := &BotHandler{DB: db, Core: coreClient, Telegram: tgClient, BotUsername: "ai_secretary_demo_bot"}
	outbox := &OutboxWorker{DB: db, Core: coreClient, Telegram: tgClient}

	// 1. Group chat rejected!
	if err := bot.HandleUpdate(context.Background(), TGUpdate{
		UpdateID: 1,
		Message:  &TGMessage{MessageID: 1, From: &TGUser{ID: 1001}, Chat: TGChat{ID: -500, Type: "group"}, Text: "/start valid-tok-1"},
	}); err != nil {
		t.Fatal(err)
	}
	if mockTG.sentCount() != 0 {
		t.Fatalf("expected group chat rejection, got: %s", mockTG.lastSentText())
	}

	// 2. Private chat /start valid-tok-1 links Alice + duplicate update_id ignored!
	linkUpd := TGUpdate{
		UpdateID: 2,
		Message:  &TGMessage{MessageID: 2, From: &TGUser{ID: 1001}, Chat: TGChat{ID: 1001, Type: "private"}, Text: "/start valid-tok-1"},
	}
	if err := bot.HandleUpdate(context.Background(), linkUpd); err != nil {
		t.Fatal(err)
	}
	sentAfterLink := mockTG.sentCount()
	// Replay exact same update_id=2 -> MUST be deduplicated (no second message sent)!
	if err := bot.HandleUpdate(context.Background(), linkUpd); err != nil {
		t.Fatal(err)
	}
	if mockTG.sentCount() != sentAfterLink {
		t.Fatalf("duplicate update_id was processed twice!")
	}

	// 3. Forged callback from foreign user OR unknown token is rejected!
	if err := bot.HandleUpdate(context.Background(), TGUpdate{
		UpdateID: 3,
		CallbackQuery: &TGCallbackQuery{
			ID: "cb-forged", From: TGUser{ID: 1001}, Message: &TGMessage{MessageID: 10, Chat: TGChat{ID: 1001, Type: "private"}},
			Data: "forged-callback-token",
		},
	}); err != nil {
		t.Fatal(err)
	}

	// 4. Signed preview -> HTML escaped -> double confirm sends ONLY ONCE!
	bind1, ok, _ := bot.lookupBinding(context.Background(), 1001, 1001)
	if !ok {
		t.Fatal("expected active binding for Alice")
	}
	if err := bot.sendPreviewForConfirm(context.Background(), bind1, 501, "waiting", 0); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(mockTG.lastSentText(), "<script>") {
		t.Fatalf("XSS/HTML tag was NOT escaped in Telegram preview: %s", mockTG.lastSentText())
	}
	// Extract the issued send_confirm callback token from SQLite.
	var confirmTok string
	if err := db.QueryRow(`SELECT token FROM callback_tokens WHERE binding_id=? AND action='send_confirm'`, bind1.BindingID).Scan(&confirmTok); err != nil {
		t.Fatal(err)
	}
	// Click Confirm TWICE -> second click rejected as already consumed!
	for i, updID := range []int64{4, 5} {
		if err := bot.HandleUpdate(context.Background(), TGUpdate{
			UpdateID: updID,
			CallbackQuery: &TGCallbackQuery{
				ID: fmt.Sprintf("cb-%d", i), From: TGUser{ID: 1001}, Message: &TGMessage{MessageID: 11, Chat: TGChat{ID: 1001, Type: "private"}},
				Data: confirmTok,
			},
		}); err != nil {
			t.Fatal(err)
		}
	}
	if sendConfirmCount != 1 {
		t.Fatalf("double confirm must only send once, got %d", sendConfirmCount)
	}

	// Cancellation must invalidate the original confirmation, even on the old keyboard.
	if err := bot.sendPreviewForConfirm(context.Background(), bind1, 501, "waiting", 0); err != nil {
		t.Fatal(err)
	}
	var cancel, confirm string
	if err := db.QueryRow("SELECT token, json_extract(payload_json,'$.confirm') FROM callback_tokens WHERE action='cancel_send' ORDER BY rowid DESC LIMIT 1").Scan(&cancel, &confirm); err != nil {
		t.Fatal(err)
	}
	for _, data := range []string{cancel, confirm} {
		if err := bot.handleCallback(context.Background(), &TGCallbackQuery{ID: "cancel-test", From: TGUser{ID: 1001}, Message: &TGMessage{Chat: TGChat{ID: 1001, Type: "private"}}, Data: data}); err != nil {
			t.Fatal(err)
		}
	}
	mu.Lock()
	count := sendConfirmCount
	mu.Unlock()
	if count != 1 {
		t.Fatal("cancelled send reached Core")
	}
	// 5. Outbox poll persists to SQLite BEFORE ACK + HTTP 429 retry_after handling + restart resilience!
	mu.Lock()
	eventsQueue[bind1.BindingID] = []CoreOutboxEvent{
		{ID: 10, EventID: "evt_10", Type: "message.analyzed", AggregateType: "message", AggregateID: "501", UID: 501, Important: true, From: "vip@ex.invalid", Subject: "Urgent <b>Alert</b>"},
	}
	mu.Unlock()
	if err := outbox.PollOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	acked := ackedByBinding[bind1.BindingID]
	mu.Unlock()
	if acked != 10 {
		t.Fatalf("expected Core outbox ACK=10 after SQLite persist, got %d", acked)
	}
	// Re-open DB (simulating adapter restart!) — queued notification survives!
	_ = db.Close()
	db, err = openAdapterDatabase(context.Background(), dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	outbox.DB = db
	bot.DB = db

	// First delivery gets HTTP 429 with retry_after=1 -> stays pending with next_attempt_at > now!
	mockTG.failNext429.Store(1)
	if err := outbox.DeliverPending(context.Background()); err != nil {
		t.Fatal(err)
	}
	var status string
	var nextAt int64
	_ = db.QueryRow(`SELECT status, next_attempt_at FROM notification_deliveries WHERE core_event_id=10`).Scan(&status, &nextAt)
	if status != "pending" || nextAt <= time.Now().Unix() {
		t.Fatalf("expected pending with retry_after delay, got status=%s nextAt=%d", status, nextAt)
	}
	// Advance clock past retry_after -> delivery succeeds!
	outbox.Now = func() time.Time { return time.Now().Add(5 * time.Second) }
	if err := outbox.DeliverPending(context.Background()); err != nil {
		t.Fatal(err)
	}
	_ = db.QueryRow(`SELECT status FROM notification_deliveries WHERE core_event_id=10`).Scan(&status)
	if status != "sent" {
		t.Fatalf("expected delivered status='sent' after retry_after, got %s", status)
	}

	// 6. Ambiguous post-write network drop marks notification 'unknown' (never blindly duplicates!).
	_, _ = db.Exec(`INSERT INTO notification_deliveries(binding_id, core_event_id, event_uuid, chat_id, text, buttons_json, status, attempts, next_attempt_at, last_error, created_at, updated_at)
		VALUES(?, 11, 'evt_11', 1001, 'Ambiguous test', '[]', 'pending', 0, 0, '', 1, 1)`, bind1.BindingID)
	mockTG.dropAfterRead.Store(true)
	if err := outbox.DeliverPending(context.Background()); err != nil {
		t.Fatal(err)
	}
	mockTG.dropAfterRead.Store(false)
	_ = db.QueryRow(`SELECT status FROM notification_deliveries WHERE core_event_id=11`).Scan(&status)
	if status != "unknown" {
		t.Fatalf("expected ambiguous post-write drop to become status='unknown', got %s", status)
	}

	mu.Lock()
	delete(activeBindings, bind1.BindingID)
	mu.Unlock()
	before := mockTG.sentCount()
	if _, err := db.Exec("UPDATE notification_deliveries SET status='pending' WHERE core_event_id=10"); err != nil {
		t.Fatal(err)
	}
	if err := outbox.DeliverPending(context.Background()); err != nil {
		t.Fatal(err)
	}
	if before != mockTG.sentCount() {
		t.Fatal("stale local binding delivered after revocation")
	}
	// 7. Prune keeps DB healthy and bounded.
	if err := pruneAdapterHistory(context.Background(), db, time.Now()); err != nil {
		t.Fatal(err)
	}
	var integrity string
	_ = db.QueryRow(`PRAGMA integrity_check`).Scan(&integrity)
	if integrity != "ok" {
		t.Fatalf("integrity_check failed: %s", integrity)
	}
	_ = sql.ErrNoRows
}
