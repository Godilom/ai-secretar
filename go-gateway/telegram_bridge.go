package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/mail"
	"net/url"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	telegramAuthScheme     = "AISec-Telegram-V1 "
	telegramTokenVersion   = 1
	telegramMaxTokenTTL    = 120 // seconds
	telegramMaxClockSkew   = 30  // seconds
	telegramMaxRequestBody = 64 << 10
	telegramLinkTokenTTL   = 10 * time.Minute
)

const (
	tgScopeLink     = "tg:link"
	tgScopeRead     = "tg:read"
	tgScopeDraft    = "tg:draft"
	tgScopeSend     = "tg:send"
	tgScopeSettings = "tg:settings"
	tgScopeUnlink   = "tg:unlink"
	tgScopeEvents   = "tg:events"
)

var telegramAllowedScopes = map[string]bool{
	tgScopeLink:     true,
	tgScopeRead:     true,
	tgScopeDraft:    true,
	tgScopeSend:     true,
	tgScopeSettings: true,
	tgScopeUnlink:   true,
	tgScopeEvents:   true,
}

type telegramServiceClaims struct {
	Version    int      `json:"v"`
	Issuer     string   `json:"iss"`
	Scopes     []string `json:"scopes"`
	IssuedAt   int64    `json:"iat"`
	ExpiresAt  int64    `json:"exp"`
	Nonce      string   `json:"jti"`
	Method     string   `json:"method"`
	Path       string   `json:"path"`
	BodySHA256 string   `json:"body_sha256"`
	TGUserID   int64    `json:"tg_user_id,omitempty"`
	TGChatID   int64    `json:"tg_chat_id,omitempty"`
	BindingID  string   `json:"binding_id,omitempty"`
}

type telegramBinding struct {
	OwnerID        int64
	OwnerLogin     string
	TelegramUserID int64
	TelegramChatID int64
	BindingID      string
	AuthVersion    int64
	BotUsername    string
	LinkedAt       int64
	RevokedAt      int64
	LastSeenAt     int64
}

type telegramAuthContext struct {
	Claims  telegramServiceClaims
	Binding *telegramBinding
}

type tgCtxKeyType int

const tgCtxKey tgCtxKeyType = 1

func telegramAuthFrom(r *http.Request) (telegramAuthContext, bool) {
	v, ok := r.Context().Value(tgCtxKey).(telegramAuthContext)
	return v, ok
}

func canonicalTelegramPath(u *url.URL) string {
	p := u.Path
	if p == "" {
		p = "/"
	}
	if u.RawQuery == "" {
		return p
	}
	vals := u.Query()
	keys := make([]string, 0, len(vals))
	for k := range vals {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		vs := append([]string(nil), vals[k]...)
		sort.Strings(vs)
		for _, v := range vs {
			parts = append(parts, url.QueryEscape(k)+"="+url.QueryEscape(v))
		}
	}
	return p + "?" + strings.Join(parts, "&")
}

func signTelegramClaims(key string, claims telegramServiceClaims) (string, error) {
	raw, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	payload := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte("aisec-telegram-v1:"))
	mac.Write([]byte(payload))
	return telegramAuthScheme + payload + "." + hex.EncodeToString(mac.Sum(nil)), nil
}

type telegramRedeemLimiter struct {
	mu       sync.Mutex
	attempts map[int64][]time.Time
}

func newTelegramRedeemLimiter() *telegramRedeemLimiter {
	return &telegramRedeemLimiter{attempts: map[int64][]time.Time{}}
}

func (l *telegramRedeemLimiter) allow(tgUserID int64, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	cutoff := now.Add(-15 * time.Minute)
	kept := l.attempts[tgUserID][:0]
	for _, t := range l.attempts[tgUserID] {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= 10 {
		l.attempts[tgUserID] = kept
		return false
	}
	l.attempts[tgUserID] = kept
	return true
}

func (l *telegramRedeemLimiter) fail(tgUserID int64, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.attempts[tgUserID] = append(l.attempts[tgUserID], now)
}

func (l *telegramRedeemLimiter) reset(tgUserID int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.attempts, tgUserID)
}

type telegramBridge struct {
	mail          *mailAPI
	serviceKey    string
	botUsername   string
	adapterURL    string
	now           func() time.Time
	redeemLimiter *telegramRedeemLimiter
}

func newTelegramBridge(mail *mailAPI) *telegramBridge {
	return &telegramBridge{
		mail:          mail,
		serviceKey:    strings.TrimSpace(os.Getenv("TELEGRAM_SERVICE_KEY")),
		botUsername:   strings.TrimPrefix(strings.TrimSpace(os.Getenv("TELEGRAM_BOT_USERNAME")), "@"),
		adapterURL:    strings.TrimRight(strings.TrimSpace(os.Getenv("TELEGRAM_ADAPTER_URL")), "/"),
		now:           time.Now,
		redeemLimiter: newTelegramRedeemLimiter(),
	}
}

func (b *telegramBridge) activeServiceKey() string {
	if b.serviceKey != "" {
		return b.serviceKey
	}
	return strings.TrimSpace(os.Getenv("TELEGRAM_SERVICE_KEY"))
}

func (b *telegramBridge) activeBotUsername() string {
	if b.botUsername != "" {
		return b.botUsername
	}
	return strings.TrimPrefix(strings.TrimSpace(os.Getenv("TELEGRAM_BOT_USERNAME")), "@")
}

func (b *telegramBridge) activeAdapterURL() string {
	if b.adapterURL != "" {
		return b.adapterURL
	}
	return strings.TrimRight(strings.TrimSpace(os.Getenv("TELEGRAM_ADAPTER_URL")), "/")
}

func (b *telegramBridge) nowTime() time.Time {
	if b.now != nil {
		return b.now()
	}
	return time.Now()
}

func (b *telegramBridge) consumeNonce(ctx context.Context, nonce, issuer string, ownerID int64, scope string, expiresAt, now int64) (bool, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `DELETE FROM telegram_service_nonces WHERE expires_at <= ?`, now); err != nil {
		return false, err
	}
	res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO telegram_service_nonces(nonce, service_id, owner_id, scope, expires_at) VALUES(?, ?, ?, ?, ?)`,
		nonce, issuer, ownerID, scope, expiresAt)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	return n == 1, nil
}

func lookupActiveTelegramBinding(ctx context.Context, bindingID string, tgUserID, tgChatID int64) (telegramBinding, error) {
	var tb telegramBinding
	err := db.QueryRowContext(ctx, `SELECT b.owner_id, u.login, b.telegram_user_id, b.telegram_chat_id, b.binding_id, b.auth_version, b.bot_username, b.linked_at, b.revoked_at, b.last_seen_at
		FROM telegram_bindings b
		JOIN users u ON u.id = b.owner_id
		WHERE b.binding_id=? AND b.telegram_user_id=? AND b.telegram_chat_id=? AND b.revoked_at=0 AND b.auth_version=u.auth_version`,
		bindingID, tgUserID, tgChatID).Scan(
		&tb.OwnerID, &tb.OwnerLogin, &tb.TelegramUserID, &tb.TelegramChatID, &tb.BindingID, &tb.AuthVersion, &tb.BotUsername, &tb.LinkedAt, &tb.RevokedAt, &tb.LastSeenAt,
	)
	return tb, err
}

func lookupOwnerTelegramBinding(ctx context.Context, ownerID int64) (telegramBinding, bool, error) {
	var tb telegramBinding
	err := db.QueryRowContext(ctx, `SELECT b.owner_id, u.login, b.telegram_user_id, b.telegram_chat_id, b.binding_id, b.auth_version, b.bot_username, b.linked_at, b.revoked_at, b.last_seen_at
		FROM telegram_bindings b
		JOIN users u ON u.id = b.owner_id
		WHERE b.owner_id=? AND b.revoked_at=0 AND b.auth_version=u.auth_version`, ownerID).Scan(
		&tb.OwnerID, &tb.OwnerLogin, &tb.TelegramUserID, &tb.TelegramChatID, &tb.BindingID, &tb.AuthVersion, &tb.BotUsername, &tb.LinkedAt, &tb.RevokedAt, &tb.LastSeenAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return telegramBinding{}, false, nil
	}
	if err != nil {
		return telegramBinding{}, false, err
	}
	return tb, true, nil
}

// requireTelegramService validates AISec-Telegram-V1 HMAC auth, strict scope,
// persistent replay nonce, request body hash, and (when requireBinding=true)
// resolves the trusted owner_id exclusively from Core's telegram_bindings table.
func (b *telegramBridge) requireTelegramService(scope string, requireBinding bool, next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := b.activeServiceKey()
		if len(key) < 32 {
			drainBody(r)
			writeError(w, http.StatusServiceUnavailable, "telegram service bridge is not configured")
			return
		}
		query, parseErr := url.ParseQuery(r.URL.RawQuery)
		for _, values := range query {
			if len(values) != 1 {
				writeError(w, 400, "ambiguous query")
				return
			}
		}
		if parseErr != nil || r.URL.RawPath != "" || query.Has("owner_id") || strings.TrimSpace(r.Header.Get("X-Owner-ID")) != "" {
			drainBody(r)
			writeError(w, http.StatusBadRequest, "client-supplied owner_id is forbidden")
			return
		}
		header := r.Header.Get("Authorization")
		token, ok := strings.CutPrefix(header, telegramAuthScheme)
		if !ok || token == "" {
			drainBody(r)
			writeError(w, http.StatusUnauthorized, "signed telegram service authorization required")
			return
		}
		payloadB64, sigHex, ok := strings.Cut(token, ".")
		if !ok || payloadB64 == "" || sigHex == "" {
			drainBody(r)
			writeError(w, http.StatusUnauthorized, "malformed telegram service token")
			return
		}
		rawClaims, err := base64.RawURLEncoding.DecodeString(payloadB64)
		if err != nil {
			drainBody(r)
			writeError(w, http.StatusUnauthorized, "invalid telegram service encoding")
			return
		}
		var claims telegramServiceClaims
		dec := json.NewDecoder(bytes.NewReader(rawClaims))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&claims); err != nil {
			drainBody(r)
			writeError(w, http.StatusUnauthorized, "invalid telegram service claims")
			return
		}
		var trailing json.RawMessage
		if err := dec.Decode(&trailing); err != io.EOF {
			drainBody(r)
			writeError(w, http.StatusUnauthorized, "invalid telegram service claims")
			return
		}
		if claims.Issuer != "telegram-adapter" || claims.Version != telegramTokenVersion || len(claims.Scopes) == 0 {
			drainBody(r)
			writeError(w, http.StatusUnauthorized, "unauthorized telegram service caller")
			return
		}
		sigBytes, err := hex.DecodeString(sigHex)
		if err != nil {
			drainBody(r)
			writeError(w, http.StatusUnauthorized, "invalid service signature")
			return
		}
		mac := hmac.New(sha256.New, []byte(key))
		mac.Write([]byte("aisec-telegram-v1:"))
		mac.Write([]byte(payloadB64))
		if !hmac.Equal(sigBytes, mac.Sum(nil)) {
			drainBody(r)
			writeError(w, http.StatusUnauthorized, "invalid service signature")
			return
		}
		now := b.nowTime().Unix()
		if claims.IssuedAt <= 0 || claims.ExpiresAt <= claims.IssuedAt || claims.ExpiresAt-claims.IssuedAt > telegramMaxTokenTTL {
			drainBody(r)
			writeError(w, http.StatusUnauthorized, "invalid service token lifetime")
			return
		}
		if now >= claims.ExpiresAt+telegramMaxClockSkew || claims.IssuedAt > now+telegramMaxClockSkew {
			drainBody(r)
			writeError(w, http.StatusUnauthorized, "expired service token")
			return
		}
		if len(claims.Nonce) < 16 || len(claims.Nonce) > 128 {
			drainBody(r)
			writeError(w, http.StatusUnauthorized, "invalid service nonce")
			return
		}
		for _, s := range claims.Scopes {
			if !telegramAllowedScopes[s] {
				drainBody(r)
				writeError(w, http.StatusForbidden, "scope not allowed")
				return
			}
		}
		if !slices.Contains(claims.Scopes, scope) {
			drainBody(r)
			writeError(w, http.StatusForbidden, "missing required service scope")
			return
		}
		if claims.Method != r.Method || claims.Path != canonicalTelegramPath(r.URL) {
			drainBody(r)
			writeError(w, http.StatusUnauthorized, "request method/path mismatch")
			return
		}
		bodyBytes, err := io.ReadAll(io.LimitReader(r.Body, telegramMaxRequestBody+1))
		if err != nil {
			writeError(w, http.StatusBadRequest, "failed to read request body")
			return
		}
		if len(bodyBytes) > telegramMaxRequestBody {
			writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
			return
		}
		sum := sha256.Sum256(bodyBytes)
		if !hmac.Equal([]byte(hex.EncodeToString(sum[:])), []byte(strings.ToLower(claims.BodySHA256))) {
			writeError(w, http.StatusUnauthorized, "request body hash mismatch")
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(bodyBytes))

		// Resolve binding before consuming nonce only for ownerID logging; still consume nonce to prevent replay.
		var resolved *telegramBinding
		var ownerID int64
		if requireBinding {
			if claims.BindingID == "" || claims.TGUserID <= 0 || claims.TGChatID <= 0 {
				writeError(w, http.StatusUnauthorized, "binding context required")
				return
			}
			tb, err := lookupActiveTelegramBinding(r.Context(), claims.BindingID, claims.TGUserID, claims.TGChatID)
			if err != nil {
				writeError(w, http.StatusUnauthorized, "telegram binding is inactive or revoked")
				return
			}
			resolved = &tb
			ownerID = tb.OwnerID
			_, _ = db.ExecContext(r.Context(), `UPDATE telegram_bindings SET last_seen_at=? WHERE owner_id=? AND binding_id=?`, now, tb.OwnerID, tb.BindingID)
		}
		fresh, err := b.consumeNonce(r.Context(), claims.Nonce, claims.Issuer, ownerID, scope, claims.ExpiresAt+telegramMaxClockSkew, now)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "nonce store failure")
			return
		}
		if !fresh {
			writeError(w, http.StatusUnauthorized, "replayed service request")
			return
		}
		ctx := context.WithValue(r.Context(), tgCtxKey, telegramAuthContext{Claims: claims, Binding: resolved})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func randomHexToken(nBytes int) (string, error) {
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func randomURLSafeToken(nBytes int) (string, error) {
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// --- User-facing Flutter API (authenticated via normal Core session) ---

func (b *telegramBridge) probeAdapterStatus(ctx context.Context) string {
	u := b.activeAdapterURL()
	if u == "" || len(b.activeServiceKey()) < 32 {
		return "disabled"
	}
	reqCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, u+"/readyz", nil)
	if err != nil {
		return "unavailable"
	}
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return "unavailable"
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		return "ok"
	}
	return "unavailable"
}

func (b *telegramBridge) handleUserStatus(w http.ResponseWriter, r *http.Request) {
	owner := currentUser(r)
	store := mailStore{db: db, ownerID: owner.ID}
	settings, err := store.getSettings(r.Context())
	if err != nil {
		settings = defaultUserSettings()
	}
	tb, linked, err := lookupOwnerTelegramBinding(r.Context(), owner.ID)
	if err != nil {
		writeActionError(w, err)
		return
	}
	var activeTokenExp int64
	_ = db.QueryRowContext(r.Context(), `SELECT COALESCE(MAX(expires_at),0) FROM telegram_link_tokens t
		JOIN users u ON u.id=t.owner_id
		WHERE t.owner_id=? AND t.redeemed_at=0 AND t.revoked_at=0 AND t.expires_at>? AND t.auth_version=u.auth_version`,
		owner.ID, b.nowTime().Unix()).Scan(&activeTokenExp)

	configured := len(b.activeServiceKey()) >= 32
	serviceStatus := b.probeAdapterStatus(r.Context())
	botUser := b.activeBotUsername()
	if botUser == "" && linked {
		botUser = tb.BotUsername
	}
	resp := map[string]any{
		"configured":      configured,
		"service_status":  serviceStatus,
		"bot_username":    botUser,
		"linked":          linked,
		"notifications":   settings.Notifications,
		"web_app_url":     publicOrigin(),
		"relink_required": false,
	}
	if linked {
		resp["binding_id"] = tb.BindingID
		resp["linked_at"] = time.Unix(tb.LinkedAt, 0).UTC().Format(time.RFC3339)
		if tb.LastSeenAt > 0 {
			resp["last_seen_at"] = time.Unix(tb.LastSeenAt, 0).UTC().Format(time.RFC3339)
		}
	} else {
		var priorRevoked int
		_ = db.QueryRowContext(r.Context(), `SELECT count(*) FROM telegram_bindings b JOIN users u ON u.id=b.owner_id WHERE b.owner_id=? AND b.revoked_at=0 AND b.auth_version<>u.auth_version`, owner.ID).Scan(&priorRevoked)
		if priorRevoked > 0 {
			resp["relink_required"] = true
		}
	}
	if activeTokenExp > 0 {
		resp["active_token_expires_at"] = time.Unix(activeTokenExp, 0).UTC().Format(time.RFC3339)
	}
	writeJSON(w, http.StatusOK, resp)
}

func (b *telegramBridge) handleCreateLinkToken(w http.ResponseWriter, r *http.Request) {
	if len(b.activeServiceKey()) < 32 {
		writeError(w, http.StatusServiceUnavailable, "интеграция Telegram не настроена оператором")
		return
	}
	owner := currentUser(r)
	rawToken, err := randomURLSafeToken(24) // 192 bits of entropy, fits Telegram 64-char start payload
	if err != nil {
		writeActionError(w, err)
		return
	}
	now := b.nowTime()
	exp := now.Add(telegramLinkTokenTTL).Unix()
	tokenHash := hashToken(rawToken)

	tx, err := db.BeginTx(r.Context(), nil)
	if err != nil {
		writeActionError(w, err)
		return
	}
	defer tx.Rollback()
	var authVersion int64
	if err := tx.QueryRowContext(r.Context(), `SELECT auth_version FROM users WHERE id=?`, owner.ID).Scan(&authVersion); err != nil {
		writeActionError(w, err)
		return
	}
	if _, err := tx.ExecContext(r.Context(), `UPDATE telegram_link_tokens SET revoked_at=? WHERE owner_id=? AND redeemed_at=0 AND revoked_at=0`, now.Unix(), owner.ID); err != nil {
		writeActionError(w, err)
		return
	}
	if _, err := tx.ExecContext(r.Context(), `INSERT INTO telegram_link_tokens(token_hash, owner_id, auth_version, created_at, expires_at) VALUES(?, ?, ?, ?, ?)`,
		tokenHash, owner.ID, authVersion, now.Unix(), exp); err != nil {
		writeActionError(w, err)
		return
	}
	if err := tx.Commit(); err != nil {
		writeActionError(w, err)
		return
	}
	botUser := b.activeBotUsername()
	deepLink := ""
	if botUser != "" {
		deepLink = "https://t.me/" + botUser + "?start=" + rawToken
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"code":         rawToken,
		"deep_link":    deepLink,
		"bot_username": botUser,
		"expires_at":   time.Unix(exp, 0).UTC().Format(time.RFC3339),
		"ttl_seconds":  int(telegramLinkTokenTTL.Seconds()),
	})
}

func (b *telegramBridge) revokeOwnerBinding(ctx context.Context, ownerID int64) (string, error) {
	now := b.nowTime().Unix()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var oldBinding string
	_ = tx.QueryRowContext(ctx, `SELECT binding_id FROM telegram_bindings WHERE owner_id=? AND revoked_at=0`, ownerID).Scan(&oldBinding)
	if _, err := tx.ExecContext(ctx, `UPDATE telegram_bindings SET revoked_at=? WHERE owner_id=? AND revoked_at=0`, now, ownerID); err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE telegram_link_tokens SET revoked_at=? WHERE owner_id=? AND redeemed_at=0 AND revoked_at=0`, now, ownerID); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	if oldBinding != "" {
		activeSessions.revokeSession("tg:" + oldBinding)
	}
	return oldBinding, nil
}

func (b *telegramBridge) handleUserUnlink(w http.ResponseWriter, r *http.Request) {
	owner := currentUser(r)
	if _, err := b.revokeOwnerBinding(r.Context(), owner.ID); err != nil {
		writeActionError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"unlinked": true})
}

// --- Internal Signed Telegram Adapter API (/api/internal/telegram/*) ---

func (b *telegramBridge) handleInternalRedeem(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Token          string `json:"token"`
		TelegramUserID int64  `json:"telegram_user_id"`
		TelegramChatID int64  `json:"telegram_chat_id"`
		ChatType       string `json:"chat_type"`
		BotUsername    string `json:"bot_username"`
	}
	if !decodeMailInput(w, r, &in) {
		return
	}
	if strings.ToLower(strings.TrimSpace(in.ChatType)) != "private" || in.TelegramUserID <= 0 || in.TelegramChatID <= 0 || in.TelegramUserID != in.TelegramChatID {
		writeError(w, http.StatusForbidden, "telegram linking is allowed only in a private chat")
		return
	}
	now := b.nowTime()
	if !b.redeemLimiter.allow(in.TelegramUserID, now) {
		writeError(w, http.StatusTooManyRequests, "too many link attempts")
		return
	}
	tok := strings.TrimSpace(in.Token)
	if len(tok) < 16 || len(tok) > 128 {
		b.redeemLimiter.fail(in.TelegramUserID, now)
		writeError(w, http.StatusUnauthorized, "invalid link token")
		return
	}
	tokHash := hashToken(tok)
	newBindingID, err := randomHexToken(16)
	if err != nil {
		writeActionError(w, err)
		return
	}

	tx, err := db.BeginTx(r.Context(), nil)
	if err != nil {
		writeActionError(w, err)
		return
	}
	defer tx.Rollback()

	var ownerID, tokenAuthVer, expiresAt, redeemedAt, revokedAt, userAuthVer int64
	var ownerLogin string
	err = tx.QueryRowContext(r.Context(), `SELECT t.owner_id, u.login, t.auth_version, t.expires_at, t.redeemed_at, t.revoked_at, u.auth_version
		FROM telegram_link_tokens t JOIN users u ON u.id = t.owner_id
		WHERE t.token_hash=?`, tokHash).Scan(&ownerID, &ownerLogin, &tokenAuthVer, &expiresAt, &redeemedAt, &revokedAt, &userAuthVer)
	if errors.Is(err, sql.ErrNoRows) {
		b.redeemLimiter.fail(in.TelegramUserID, now)
		writeError(w, http.StatusUnauthorized, "invalid link token")
		return
	}
	if err != nil {
		writeActionError(w, err)
		return
	}
	if redeemedAt != 0 || revokedAt != 0 || expiresAt <= now.Unix() || tokenAuthVer != userAuthVer {
		b.redeemLimiter.fail(in.TelegramUserID, now)
		writeError(w, http.StatusUnauthorized, "link token expired or already used")
		return
	}

	// Atomically claim the one-time token.
	res, err := tx.ExecContext(r.Context(), `UPDATE telegram_link_tokens SET redeemed_at=? WHERE token_hash=? AND redeemed_at=0 AND revoked_at=0 AND expires_at>?`,
		now.Unix(), tokHash, now.Unix())
	if err != nil {
		writeActionError(w, err)
		return
	}
	if n, _ := res.RowsAffected(); n != 1 {
		b.redeemLimiter.fail(in.TelegramUserID, now)
		writeError(w, http.StatusUnauthorized, "link token already used")
		return
	}

	// Prevent hijacking a Telegram user/chat that is actively bound to a DIFFERENT owner!
	var conflictOwner int64
	err = tx.QueryRowContext(r.Context(), `SELECT b.owner_id FROM telegram_bindings b JOIN users u ON u.id=b.owner_id
		WHERE (b.telegram_user_id=? OR b.telegram_chat_id=?) AND b.owner_id<>? AND b.revoked_at=0 AND b.auth_version=u.auth_version`,
		in.TelegramUserID, in.TelegramChatID, ownerID).Scan(&conflictOwner)
	if err == nil && conflictOwner > 0 {
		writeError(w, http.StatusConflict, "this Telegram account is already linked to another user; unlink it first")
		return
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		writeActionError(w, err)
		return
	}

	// Clear any stale/revoked rows holding the same tg user/chat so unique constraints permit clean re-link.
	if _, err := tx.ExecContext(r.Context(), `DELETE FROM telegram_bindings WHERE (telegram_user_id=? OR telegram_chat_id=?) AND owner_id<>?`,
		in.TelegramUserID, in.TelegramChatID, ownerID); err != nil {
		writeActionError(w, err)
		return
	}

	var oldBinding string
	_ = tx.QueryRowContext(r.Context(), `SELECT binding_id FROM telegram_bindings WHERE owner_id=?`, ownerID).Scan(&oldBinding)
	botUser := strings.TrimPrefix(strings.TrimSpace(in.BotUsername), "@")
	if botUser == "" {
		botUser = b.activeBotUsername()
	}
	if _, err := tx.ExecContext(r.Context(), `INSERT INTO telegram_bindings(owner_id, telegram_user_id, telegram_chat_id, binding_id, auth_version, bot_username, linked_at, revoked_at, last_seen_at)
		VALUES(?, ?, ?, ?, ?, ?, ?, 0, ?)
		ON CONFLICT(owner_id) DO UPDATE SET
			telegram_user_id=excluded.telegram_user_id,
			telegram_chat_id=excluded.telegram_chat_id,
			binding_id=excluded.binding_id,
			auth_version=excluded.auth_version,
			bot_username=excluded.bot_username,
			linked_at=excluded.linked_at,
			revoked_at=0,
			last_seen_at=excluded.last_seen_at`,
		ownerID, in.TelegramUserID, in.TelegramChatID, newBindingID, userAuthVer, botUser, now.Unix(), now.Unix()); err != nil {
		writeActionError(w, err)
		return
	}

	if err := tx.Commit(); err != nil {
		writeActionError(w, err)
		return
	}
	if oldBinding != "" {
		activeSessions.revokeSession("tg:" + oldBinding)
	}
	b.redeemLimiter.reset(in.TelegramUserID)

	settings, err := (mailStore{db: db, ownerID: ownerID}).getSettings(r.Context())
	if err != nil {
		settings = defaultUserSettings()
	}
	var head int64
	if b.mail.app.outboxStore != nil {
		head, _ = b.mail.app.outboxStore.head(r.Context(), ownerID)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"binding_id":       newBindingID,
		"owner_login":      ownerLogin,
		"language":         settings.Language,
		"timezone":         settings.Timezone,
		"telegram_user_id": in.TelegramUserID,
		"telegram_chat_id": in.TelegramChatID,
		"outbox_head":      head,
		"web_app_url":      publicOrigin(),
	})
}

func (b *telegramBridge) handleInternalActiveBindings(w http.ResponseWriter, r *http.Request) {
	rows, err := db.QueryContext(r.Context(), `SELECT b.binding_id, b.telegram_user_id, b.telegram_chat_id, u.login,
		COALESCE(s.language, 'ru'), COALESCE(s.timezone, 'Europe/Moscow')
		FROM telegram_bindings b
		JOIN users u ON u.id = b.owner_id
		LEFT JOIN user_settings s ON s.owner_id = b.owner_id
		WHERE b.revoked_at=0 AND b.auth_version=u.auth_version
		ORDER BY b.linked_at ASC`)
	if err != nil {
		writeActionError(w, err)
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var bindingID, login, lang, tz string
		var tgUser, tgChat int64
		if err := rows.Scan(&bindingID, &tgUser, &tgChat, &login, &lang, &tz); err != nil {
			writeActionError(w, err)
			return
		}
		out = append(out, map[string]any{
			"binding_id":       bindingID,
			"telegram_user_id": tgUser,
			"telegram_chat_id": tgChat,
			"owner_login":      login,
			"language":         lang,
			"timezone":         tz,
		})
	}
	if err := rows.Err(); err != nil {
		writeActionError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"bindings": out})
}

func (b *telegramBridge) handleInternalContext(w http.ResponseWriter, r *http.Request) {
	auth, _ := telegramAuthFrom(r)
	tb := auth.Binding
	store := mailStore{db: db, ownerID: tb.OwnerID}
	settings, err := store.getSettings(r.Context())
	if err != nil {
		settings = defaultUserSettings()
	}
	counts, err := store.counts(r.Context(), 0)
	if err != nil {
		writeActionError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"binding_id":       tb.BindingID,
		"owner_login":      tb.OwnerLogin,
		"language":         settings.Language,
		"timezone":         settings.Timezone,
		"settings_version": settings.Version,
		"notifications":    settings.Notifications,
		"counts":           counts,
		"accounts_summary": settings.AccountsSummary,
		"web_app_url":      publicOrigin(),
		"core_version":     appVersion,
	})
}

func truncateRunes(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	r := []rune(s)
	return string(r[:maxRunes]) + "…"
}

func compactSnippet(s string, maxRunes int) string {
	s = strings.Join(strings.Fields(s), " ")
	return truncateRunes(s, maxRunes)
}

func telegramEmailSummary(m scopedMessage, includeDetails bool) map[string]any {
	out := map[string]any{
		"id":               m.ID,
		"revision":         m.Revision,
		"account_id":       m.AccountID,
		"from":             truncateRunes(m.From, 120),
		"subject":          truncateRunes(m.Subject, 160),
		"received_at":      m.ReceivedAt,
		"urgency":          m.Urgency,
		"status":           m.Status,
		"analysis_status":  m.AnalysisStatus,
		"suggested_action": truncateRunes(m.SuggestedAction, 200),
		"suspicious":       m.Suspicious,
		"suspicion_reason": truncateRunes(m.SuspicionReason, 160),
		"has_draft":        strings.TrimSpace(m.Draft) != "",
		"calendar_status":  m.CalendarStatus,
		"meeting_title":    truncateRunes(m.MeetingTitle, 120),
		"meeting_start":    m.MeetingStart,
		"meeting_end":      m.MeetingEnd,
		"attachment_count": m.AttachmentCount,
	}
	if includeDetails {
		// Minimize unencrypted email text sent to Telegram: short sanitized snippet only.
		out["body_preview"] = compactSnippet(m.Body, 240)
		out["draft"] = truncateRunes(m.Draft, 1500)
		out["calendar_note"] = truncateRunes(m.CalendarNote, 200)
	}
	return out
}

func (b *telegramBridge) handleInternalEmails(w http.ResponseWriter, r *http.Request) {
	auth, _ := telegramAuthFrom(r)
	store := mailStore{db: db, ownerID: auth.Binding.OwnerID}
	category := strings.TrimSpace(r.URL.Query().Get("category"))
	if category == "" {
		category = "waiting"
	}
	limit := 5
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 1 && n <= 10 {
			limit = n
		}
	}
	cursor := strings.TrimSpace(r.URL.Query().Get("cursor"))
	if cursor != "" {
		if _, _, ok := parsePageCursor(cursor); !ok {
			writeError(w, http.StatusBadRequest, "invalid cursor")
			return
		}
	}
	pageItems, nextCursor, hasMore, totalMatching, err := store.listPaginated(r.Context(), 0, "", category, "", false, cursor, limit)
	if err != nil {
		writeActionError(w, err)
		return
	}
	items := make([]map[string]any, 0, len(pageItems))
	for _, m := range pageItems {
		items = append(items, telegramEmailSummary(m, false))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":          items,
		"next_cursor":    nextCursor,
		"has_more":       hasMore,
		"total_matching": totalMatching,
	})
}

func (b *telegramBridge) handleInternalGetEmail(w http.ResponseWriter, r *http.Request) {
	auth, _ := telegramAuthFrom(r)
	id, ok := parseID(w, r.PathValue("id"))
	if !ok {
		return
	}
	store := mailStore{db: db, ownerID: auth.Binding.OwnerID}
	m, err := store.get(r.Context(), id)
	if err != nil {
		writeActionError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, telegramEmailSummary(m, true))
}

func (b *telegramBridge) checkIdempotency(ctx context.Context, ownerID int64, bindingID, key string) (int, []byte, bool, error) {
	if key == "" {
		return 0, nil, false, nil
	}
	var status int
	var raw string
	err := db.QueryRowContext(ctx, `SELECT response_status, response_json FROM telegram_command_idempotency WHERE owner_id=? AND binding_id=? AND command_key=?`,
		ownerID, bindingID, key).Scan(&status, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil, false, nil
	}
	if err != nil {
		return 0, nil, false, err
	}
	return status, []byte(raw), true, nil
}

func (b *telegramBridge) saveIdempotency(ctx context.Context, ownerID int64, bindingID, key string, status int, payload any) {
	if key == "" {
		return
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	_, _ = db.ExecContext(ctx, `INSERT OR IGNORE INTO telegram_command_idempotency(owner_id, binding_id, command_key, response_status, response_json, created_at) VALUES(?, ?, ?, ?, ?, ?)`,
		ownerID, bindingID, key, status, string(raw), b.nowTime().Unix())
}

func (b *telegramBridge) handleInternalRequestDraft(w http.ResponseWriter, r *http.Request) {
	auth, _ := telegramAuthFrom(r)
	tb := auth.Binding
	id, ok := parseID(w, r.PathValue("id"))
	if !ok {
		return
	}
	idemKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if status, raw, hit, err := b.checkIdempotency(r.Context(), tb.OwnerID, tb.BindingID, idemKey); err == nil && hit {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(status)
		_, _ = w.Write(raw)
		return
	}
	if b.mail.app.AgentURL == "" || b.mail.app.AgentKey == "" {
		writeActionError(w, ErrNotConfigured{"изолированный агент черновиков"})
		return
	}
	store := mailStore{db: db, ownerID: tb.OwnerID}
	m, err := store.get(r.Context(), id)
	if err != nil {
		writeActionError(w, err)
		return
	}
	if b.mail.app.Jobs == nil {
		writeError(w, http.StatusServiceUnavailable, "durable job queue unavailable")
		return
	}
	claimed, err := b.mail.app.Jobs.claimMessage(r.Context(), m, tb.OwnerID, "draft", "tg:"+tb.BindingID, 0, "pending", "draft_ready", "draft_failed")
	if err != nil {
		queueError(w, err)
		return
	}
	resp := telegramEmailSummary(claimed, true)
	b.saveIdempotency(r.Context(), tb.OwnerID, tb.BindingID, idemKey, http.StatusAccepted, resp)
	writeJSON(w, http.StatusAccepted, resp)
}

func (b *telegramBridge) buildTelegramPreview(ctx context.Context, tb telegramBinding, store mailStore, m scopedMessage, expiresAt int64) (mailAccount, mailPreview, error) {
	if m.Status != "draft_ready" {
		return mailAccount{}, mailPreview{}, ErrWrongStatus{m.Status}
	}
	if strings.TrimSpace(m.Draft) == "" {
		return mailAccount{}, mailPreview{}, ErrBadDraft
	}
	account, err := store.account(ctx, m.AccountID)
	if err != nil {
		return account, mailPreview{}, err
	}
	if account.Archived || !account.Enabled {
		return account, mailPreview{}, fmt.Errorf("%w: почтовый аккаунт отключён или архивирован", errAccountConflict)
	}
	recipient, err := mail.ParseAddress(m.From)
	if err != nil {
		return account, mailPreview{}, errors.New("invalid stored recipient")
	}
	subject := m.Subject
	if !strings.HasPrefix(strings.ToLower(subject), "re:") {
		subject = "Re: " + subject
	}
	preview := mailPreview{
		MessageID: m.ID,
		AccountID: m.AccountID,
		Revision:  m.Revision,
		From:      account.Sender,
		To:        recipient.Address,
		Subject:   subject,
		Draft:     m.Draft,
		ExpiresAt: expiresAt,
	}
	payload, err := json.Marshal(preview)
	if err != nil {
		return account, mailPreview{}, err
	}
	mac := hmac.New(sha256.New, b.mail.previewKey[:])
	mac.Write([]byte("tg-preview:"))
	mac.Write([]byte(tb.BindingID))
	mac.Write([]byte(fmt.Sprintf(":%d:%d:%d:%d:", tb.TelegramUserID, tb.OwnerID, tb.AuthVersion, account.ConfigRevision)))
	mac.Write(payload)
	preview.Token = strconv.FormatInt(expiresAt, 10) + ":" + hex.EncodeToString(mac.Sum(nil))
	return account, preview, nil
}

func (b *telegramBridge) handleInternalPreview(w http.ResponseWriter, r *http.Request) {
	auth, _ := telegramAuthFrom(r)
	tb := auth.Binding
	id, ok := parseID(w, r.PathValue("id"))
	if !ok {
		return
	}
	store := mailStore{db: db, ownerID: tb.OwnerID}
	m, err := store.get(r.Context(), id)
	if err != nil {
		writeActionError(w, err)
		return
	}
	_, preview, err := b.buildTelegramPreview(r.Context(), *tb, store, m, b.nowTime().Add(5*time.Minute).Unix())
	if err != nil {
		writeActionError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, preview)
}

func (b *telegramBridge) handleInternalSend(w http.ResponseWriter, r *http.Request) {
	auth, _ := telegramAuthFrom(r)
	tb := auth.Binding
	id, ok := parseID(w, r.PathValue("id"))
	if !ok {
		return
	}
	if b.mail.app.SendOwnedMail == nil {
		writeActionError(w, ErrNotConfigured{"отправка для почтового аккаунта"})
		return
	}
	idemKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if status, raw, hit, err := b.checkIdempotency(r.Context(), tb.OwnerID, tb.BindingID, idemKey); err == nil && hit {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(status)
		_, _ = w.Write(raw)
		return
	}
	var in struct {
		PreviewToken string `json:"preview_token"`
	}
	if !decodeMailInput(w, r, &in) {
		return
	}
	expires, _, ok := strings.Cut(in.PreviewToken, ":")
	expiry, parseErr := strconv.ParseInt(expires, 10, 64)
	if !ok || parseErr != nil || expiry <= b.nowTime().Unix() {
		writeActionError(w, errStalePreview)
		return
	}
	store := mailStore{db: db, ownerID: tb.OwnerID}
	m, err := store.get(r.Context(), id)
	if err != nil {
		writeActionError(w, err)
		return
	}
	_, release, err := b.mail.app.accountOperations().acquire(r.Context(), accountGuardKey{tb.OwnerID, m.AccountID}, false, false)
	if err != nil {
		writeActionError(w, err)
		return
	}
	handedOff := false
	defer func() {
		if !handedOff {
			release()
		}
	}()
	// Re-verify active binding & auth_version right before enqueueing send!
	freshBinding, err := lookupActiveTelegramBinding(r.Context(), tb.BindingID, tb.TelegramUserID, tb.TelegramChatID)
	if err != nil || freshBinding.OwnerID != tb.OwnerID {
		writeError(w, http.StatusUnauthorized, "telegram binding revoked")
		return
	}
	// Reload latest message state inside gate so concurrent Flutter draft edit invalidates preview_token!
	m, err = store.get(r.Context(), id)
	if err != nil {
		writeActionError(w, err)
		return
	}
	account, preview, err := b.buildTelegramPreview(r.Context(), freshBinding, store, m, expiry)
	if err != nil {
		writeActionError(w, err)
		return
	}
	if !hmac.Equal([]byte(in.PreviewToken), []byte(preview.Token)) {
		writeActionError(w, errStalePreview)
		return
	}
	if _, err = mail.ParseAddress(account.Sender); err != nil {
		writeActionError(w, ErrNotConfigured{"адрес отправителя почтового аккаунта"})
		return
	}
	if b.mail.app.Jobs == nil {
		writeError(w, http.StatusServiceUnavailable, "durable job queue unavailable")
		return
	}
	release()
	handedOff = true
	claimed, err := b.mail.app.Jobs.claimMessage(r.Context(), m, tb.OwnerID, "send", "tg:"+freshBinding.BindingID, account.ConfigRevision, "draft_ready")
	if err != nil {
		queueError(w, err)
		return
	}
	resp := telegramEmailSummary(claimed, true)
	b.saveIdempotency(r.Context(), tb.OwnerID, freshBinding.BindingID, idemKey, http.StatusAccepted, resp)
	writeJSON(w, http.StatusAccepted, resp)
}

func (b *telegramBridge) handleInternalCalendar(w http.ResponseWriter, r *http.Request) {
	auth, _ := telegramAuthFrom(r)
	tb := auth.Binding
	svc := b.mail.calendarService()
	if svc == nil {
		writeError(w, http.StatusServiceUnavailable, "calendar service unavailable")
		return
	}
	store := mailStore{db: db, ownerID: tb.OwnerID}
	settings, err := store.getSettings(r.Context())
	if err != nil {
		settings = defaultUserSettings()
	}
	days := 7
	if raw := strings.TrimSpace(r.URL.Query().Get("days")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 1 && n <= 14 {
			days = n
		}
	}
	loc, err := time.LoadLocation(settings.Timezone)
	if err != nil {
		loc = time.UTC
	}
	nowLocal := b.nowTime().In(loc)
	from := time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), 0, 0, 0, 0, loc)
	to := from.AddDate(0, 0, days)
	list, err := svc.ListScopedEvents(r.Context(), calendarCaller{
		OwnerID:    tb.OwnerID,
		SessionRef: "tg:" + tb.BindingID,
		Timezone:   settings.Timezone,
		Language:   settings.Language,
	}, from.Format(time.RFC3339), to.Format(time.RFC3339), settings.Timezone)
	if err != nil {
		writeCalendarError(w, settings.Language, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"timezone": list.Timezone,
		"events":   list.Events,
	})
}

func (b *telegramBridge) handleInternalNotificationsPatch(w http.ResponseWriter, r *http.Request) {
	auth, _ := telegramAuthFrom(r)
	tb := auth.Binding
	var in struct {
		ExpectedVersion   *int64 `json:"expected_version"`
		Enabled           *bool  `json:"enabled"`
		UrgentOnly        *bool  `json:"urgent_only"`
		QuietHoursEnabled *bool  `json:"quiet_hours_enabled"`
	}
	if !decodeMailInput(w, r, &in) {
		return
	}
	if in.ExpectedVersion == nil {
		writeError(w, http.StatusBadRequest, "expected_version is required")
		return
	}
	store := mailStore{db: db, ownerID: tb.OwnerID}
	patch := settingsPatch{
		ExpectedVersion: in.ExpectedVersion,
		Notifications: &struct {
			Enabled           *bool   `json:"enabled"`
			UrgentOnly        *bool   `json:"urgent_only"`
			QuietHoursEnabled *bool   `json:"quiet_hours_enabled"`
			QuietHoursStart   *string `json:"quiet_hours_start"`
			QuietHoursEnd     *string `json:"quiet_hours_end"`
		}{
			Enabled:           in.Enabled,
			UrgentOnly:        in.UrgentOnly,
			QuietHoursEnabled: in.QuietHoursEnabled,
		},
	}
	updated, err := store.updateSettings(r.Context(), patch)
	if err != nil {
		writeActionError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"settings_version": updated.Version,
		"notifications":    updated.Notifications,
	})
}

func (b *telegramBridge) handleInternalRevokeBinding(w http.ResponseWriter, r *http.Request) {
	auth, _ := telegramAuthFrom(r)
	if _, err := b.revokeOwnerBinding(r.Context(), auth.Binding.OwnerID); err != nil {
		writeActionError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"unlinked": true})
}

// handleInternalEvents reads Core's existing durable outbox for this binding's owner
// using consumer "tg:<binding_id>" and enriches events with minimal privacy-safe
// metadata (no full email body, no credentials, no secrets).
func (b *telegramBridge) handleInternalEvents(w http.ResponseWriter, r *http.Request) {
	auth, _ := telegramAuthFrom(r)
	tb := auth.Binding
	if b.mail.app.outboxStore == nil {
		writeError(w, http.StatusServiceUnavailable, "durable outbox unavailable")
		return
	}
	afterStr := strings.TrimSpace(r.URL.Query().Get("after"))
	if afterStr == "" {
		head, err := b.mail.app.outboxStore.head(r.Context(), tb.OwnerID)
		if err != nil {
			writeActionError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"events":          []any{},
			"last_id":         head,
			"resync_required": false,
		})
		return
	}
	after, err := strconv.ParseInt(afterStr, 10, 64)
	if err != nil || after < 0 {
		writeError(w, http.StatusBadRequest, "invalid cursor")
		return
	}
	limit := 50
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 1 && n <= 100 {
			limit = n
		}
	}
	events, last, resync, err := b.mail.app.outboxStore.read(r.Context(), tb.OwnerID, after, limit)
	if err != nil {
		writeActionError(w, err)
		return
	}
	dead := false
	if len(events) > 0 {
		events, dead, err = b.mail.app.outboxStore.attempt(r.Context(), tb.OwnerID, "tg:"+tb.BindingID, events)
		if err != nil {
			writeActionError(w, err)
			return
		}
	}
	// Minimal privacy-safe notification items: never include full body or secrets.
	out := make([]map[string]any, 0, len(events))
	for _, ev := range events {
		item := map[string]any{
			"id":             ev.ID,
			"event_id":       ev.EventID,
			"type":           ev.Type,
			"aggregate_type": ev.AggregateType,
			"aggregate_id":   ev.AggregateID,
			"uid":            ev.UID,
			"revision":       ev.Revision,
			"status":         ev.Status,
			"text":           ev.Text,
			"important":      ev.Important,
			"occurred_at":    ev.OccurredAt.Format(time.RFC3339),
		}
		if ev.AggregateType == "message" && ev.UID > 0 {
			var urgency, from, subject string
			var suspicious int
			if err := db.QueryRowContext(r.Context(), `SELECT urgency, from_addr, subject, suspicious FROM messages WHERE owner_id=? AND id=? AND deleted_at IS NULL`,
				tb.OwnerID, ev.UID).Scan(&urgency, &from, &subject, &suspicious); err == nil {
				item["urgency"] = urgency
				item["from"] = truncateRunes(from, 80)
				item["subject"] = truncateRunes(subject, 100)
				item["suspicious"] = suspicious != 0
			}
		}
		out = append(out, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"events":          out,
		"last_id":         last,
		"resync_required": resync || dead,
	})
}

func (b *telegramBridge) handleInternalEventsAck(w http.ResponseWriter, r *http.Request) {
	auth, _ := telegramAuthFrom(r)
	tb := auth.Binding
	if b.mail.app.outboxStore == nil {
		writeError(w, http.StatusServiceUnavailable, "durable outbox unavailable")
		return
	}
	var in struct {
		After int64 `json:"after"`
	}
	if !decodeMailInput(w, r, &in) {
		return
	}
	if in.After < 0 {
		writeError(w, http.StatusBadRequest, "invalid cursor")
		return
	}
	if err := b.mail.app.outboxStore.ack(r.Context(), tb.OwnerID, "tg:"+tb.BindingID, in.After); err != nil {
		writeActionError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (b *telegramBridge) registerRoutes(mux *http.ServeMux) {
	// User-facing Flutter routes (require normal owner session)
	mux.Handle("GET /api/telegram/status", requireSession(b.handleUserStatus))
	mux.Handle("POST /api/telegram/link-token", requireSession(b.handleCreateLinkToken))
	mux.Handle("POST /api/telegram/unlink", requireSession(b.handleUserUnlink))

	// Internal Telegram Adapter signed routes (AISec-Telegram-V1 HMAC + nonce + scopes)
	mux.Handle("POST /api/internal/telegram/bindings/redeem", b.requireTelegramService(tgScopeLink, false, b.handleInternalRedeem))
	mux.Handle("GET /api/internal/telegram/bindings/active", b.requireTelegramService(tgScopeRead, false, b.handleInternalActiveBindings))
	mux.Handle("GET /api/internal/telegram/context", b.requireTelegramService(tgScopeRead, true, b.handleInternalContext))
	mux.Handle("GET /api/internal/telegram/emails", b.requireTelegramService(tgScopeRead, true, b.handleInternalEmails))
	mux.Handle("GET /api/internal/telegram/emails/{id}", b.requireTelegramService(tgScopeRead, true, b.handleInternalGetEmail))
	mux.Handle("POST /api/internal/telegram/emails/{id}/draft", b.requireTelegramService(tgScopeDraft, true, b.handleInternalRequestDraft))
	mux.Handle("GET /api/internal/telegram/emails/{id}/preview", b.requireTelegramService(tgScopeSend, true, b.handleInternalPreview))
	mux.Handle("POST /api/internal/telegram/emails/{id}/send", b.requireTelegramService(tgScopeSend, true, b.handleInternalSend))
	mux.Handle("GET /api/internal/telegram/calendar", b.requireTelegramService(tgScopeRead, true, b.handleInternalCalendar))
	mux.Handle("PATCH /api/internal/telegram/notifications", b.requireTelegramService(tgScopeSettings, true, b.handleInternalNotificationsPatch))
	mux.Handle("POST /api/internal/telegram/bindings/revoke", b.requireTelegramService(tgScopeUnlink, true, b.handleInternalRevokeBinding))
	mux.Handle("GET /api/internal/telegram/events", b.requireTelegramService(tgScopeEvents, true, b.handleInternalEvents))
	mux.Handle("POST /api/internal/telegram/events/ack", b.requireTelegramService(tgScopeEvents, true, b.handleInternalEventsAck))
}
