package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

const (
	tgAuthScheme = "AISec-Telegram-V1 "
	tgScopeLink  = "tg:link"
	tgScopeRead  = "tg:read"
	tgScopeDraft = "tg:draft"
	tgScopeSend  = "tg:send"
	tgScopeSet   = "tg:settings"
	tgScopeUnlnk = "tg:unlink"
	tgScopeEvts  = "tg:events"
)

type coreServiceClaims struct {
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

type CoreAPIError struct {
	Status  int
	Message string
}

func (e CoreAPIError) Error() string {
	return fmt.Sprintf("core error %d: %s", e.Status, e.Message)
}

type CoreClient struct {
	BaseURL    string
	ServiceKey string
	HTTPClient *http.Client
	Now        func() time.Time
}

func NewCoreClient(baseURL, serviceKey string) *CoreClient {
	return &CoreClient{
		BaseURL:    strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		ServiceKey: strings.TrimSpace(serviceKey),
		HTTPClient: &http.Client{
			Timeout: 15 * time.Second,
			Transport: &http.Transport{
				Proxy:                 nil, // Core is always local/internal; never route Core traffic through Telegram proxy
				MaxIdleConns:          16,
				IdleConnTimeout:       60 * time.Second,
				ResponseHeaderTimeout: 15 * time.Second,
			},
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		Now: time.Now,
	}
}

func canonicalURLPath(u *url.URL) string {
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

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

type BindingRef struct {
	BindingID      string `json:"binding_id"`
	TelegramUserID int64  `json:"telegram_user_id"`
	TelegramChatID int64  `json:"telegram_chat_id"`
	OwnerLogin     string `json:"owner_login"`
	Language       string `json:"language"`
	Timezone       string `json:"timezone"`
	OutboxHead     int64  `json:"outbox_head,omitempty"`
	WebAppURL      string `json:"web_app_url,omitempty"`
}

func (c *CoreClient) doSigned(ctx context.Context, method, pathWithQuery string, scopes []string, bind *BindingRef, idemKey string, bodyObj, out any) error {
	var bodyBytes []byte
	var err error
	if bodyObj != nil {
		bodyBytes, err = json.Marshal(bodyObj)
		if err != nil {
			return err
		}
	}
	fullURL := c.BaseURL + pathWithQuery
	u, err := url.Parse(fullURL)
	if err != nil {
		return err
	}
	nonce, err := randomHex(16)
	if err != nil {
		return err
	}
	nowFn := c.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn().Unix()
	sum := sha256.Sum256(bodyBytes)
	claims := coreServiceClaims{
		Version:    1,
		Issuer:     "telegram-adapter",
		Scopes:     scopes,
		IssuedAt:   now,
		ExpiresAt:  now + 60,
		Nonce:      nonce,
		Method:     method,
		Path:       canonicalURLPath(u),
		BodySHA256: hex.EncodeToString(sum[:]),
	}
	if bind != nil {
		claims.BindingID = bind.BindingID
		claims.TGUserID = bind.TelegramUserID
		claims.TGChatID = bind.TelegramChatID
	}
	rawClaims, err := json.Marshal(claims)
	if err != nil {
		return err
	}
	payload := base64.RawURLEncoding.EncodeToString(rawClaims)
	mac := hmac.New(sha256.New, []byte(c.ServiceKey))
	mac.Write([]byte("aisec-telegram-v1:"))
	mac.Write([]byte(payload))
	authHeader := tgAuthScheme + payload + "." + hex.EncodeToString(mac.Sum(nil))

	req, err := http.NewRequestWithContext(ctx, method, fullURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", authHeader)
	if len(bodyBytes) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	if idemKey != "" {
		req.Header.Set("Idempotency-Key", idemKey)
	}

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, 512<<10))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 400 {
		var errBody struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(rawResp, &errBody)
		msg := strings.TrimSpace(errBody.Error)
		if msg == "" {
			msg = http.StatusText(resp.StatusCode)
		}
		return CoreAPIError{Status: resp.StatusCode, Message: msg}
	}
	if out != nil && len(rawResp) > 0 && resp.StatusCode != http.StatusNoContent {
		if err := json.Unmarshal(rawResp, out); err != nil {
			return err
		}
	}
	return nil
}

func (c *CoreClient) CheckReady(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/livez", nil)
	if err != nil {
		return err
	}
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("core livez returned %d", resp.StatusCode)
	}
	return nil
}

func (c *CoreClient) RedeemToken(ctx context.Context, token string, tgUserID, tgChatID int64, chatType, botUsername string) (BindingRef, error) {
	var out BindingRef
	err := c.doSigned(ctx, http.MethodPost, "/api/internal/telegram/bindings/redeem", []string{tgScopeLink}, nil, "", map[string]any{
		"token":            token,
		"telegram_user_id": tgUserID,
		"telegram_chat_id": tgChatID,
		"chat_type":        chatType,
		"bot_username":     botUsername,
	}, &out)
	return out, err
}

func (c *CoreClient) ActiveBindings(ctx context.Context) ([]BindingRef, error) {
	var out struct {
		Bindings []BindingRef `json:"bindings"`
	}
	err := c.doSigned(ctx, http.MethodGet, "/api/internal/telegram/bindings/active", []string{tgScopeRead}, nil, "", nil, &out)
	return out.Bindings, err
}

type CoreNotifSettings struct {
	Enabled           bool   `json:"enabled"`
	UrgentOnly        bool   `json:"urgent_only"`
	QuietHoursEnabled bool   `json:"quiet_hours_enabled"`
	QuietHoursStart   string `json:"quiet_hours_start"`
	QuietHoursEnd     string `json:"quiet_hours_end"`
}

type CoreCounts struct {
	Total           int `json:"total"`
	Waiting         int `json:"waiting"`
	Unread          int `json:"unread"`
	Drafts          int `json:"drafts"`
	Urgent          int `json:"urgent"`
	Sent            int `json:"sent"`
	Spam            int `json:"spam"`
	SendUnknown     int `json:"send_unknown"`
	CalendarUnknown int `json:"calendar_unknown"`
}

type CoreContext struct {
	BindingID       string            `json:"binding_id"`
	OwnerLogin      string            `json:"owner_login"`
	Language        string            `json:"language"`
	Timezone        string            `json:"timezone"`
	SettingsVersion int64             `json:"settings_version"`
	Notifications   CoreNotifSettings `json:"notifications"`
	Counts          CoreCounts        `json:"counts"`
	AccountsSummary struct {
		Total   int `json:"total"`
		Enabled int `json:"enabled"`
	} `json:"accounts_summary"`
	WebAppURL   string `json:"web_app_url"`
	CoreVersion string `json:"core_version"`
}

func (c *CoreClient) GetContext(ctx context.Context, bind BindingRef) (CoreContext, error) {
	var out CoreContext
	err := c.doSigned(ctx, http.MethodGet, "/api/internal/telegram/context", []string{tgScopeRead}, &bind, "", nil, &out)
	return out, err
}

type CoreEmail struct {
	ID              int64  `json:"id"`
	Revision        int64  `json:"revision"`
	AccountID       int64  `json:"account_id"`
	From            string `json:"from"`
	Subject         string `json:"subject"`
	ReceivedAt      string `json:"received_at"`
	Urgency         string `json:"urgency"`
	Status          string `json:"status"`
	AnalysisStatus  string `json:"analysis_status"`
	SuggestedAction string `json:"suggested_action"`
	Suspicious      bool   `json:"suspicious"`
	SuspicionReason string `json:"suspicion_reason"`
	HasDraft        bool   `json:"has_draft"`
	BodyPreview     string `json:"body_preview"`
	Draft           string `json:"draft"`
	CalendarStatus  string `json:"calendar_status"`
	CalendarNote    string `json:"calendar_note"`
	MeetingTitle    string `json:"meeting_title"`
	MeetingStart    string `json:"meeting_start"`
	MeetingEnd      string `json:"meeting_end"`
	AttachmentCount int    `json:"attachment_count"`
}

type CoreEmailPage struct {
	Items         []CoreEmail `json:"items"`
	NextCursor    string      `json:"next_cursor"`
	HasMore       bool        `json:"has_more"`
	TotalMatching int         `json:"total_matching"`
}

func (c *CoreClient) ListEmails(ctx context.Context, bind BindingRef, category, cursor string, limit int) (CoreEmailPage, error) {
	q := url.Values{}
	if category != "" {
		q.Set("category", category)
	}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	if limit > 0 {
		q.Set("limit", fmt.Sprintf("%d", limit))
	}
	var out CoreEmailPage
	err := c.doSigned(ctx, http.MethodGet, "/api/internal/telegram/emails?"+q.Encode(), []string{tgScopeRead}, &bind, "", nil, &out)
	return out, err
}

func (c *CoreClient) GetEmail(ctx context.Context, bind BindingRef, id int64) (CoreEmail, error) {
	var out CoreEmail
	err := c.doSigned(ctx, http.MethodGet, fmt.Sprintf("/api/internal/telegram/emails/%d", id), []string{tgScopeRead}, &bind, "", nil, &out)
	return out, err
}

func (c *CoreClient) RequestDraft(ctx context.Context, bind BindingRef, id int64, idemKey string) (CoreEmail, error) {
	var out CoreEmail
	err := c.doSigned(ctx, http.MethodPost, fmt.Sprintf("/api/internal/telegram/emails/%d/draft", id), []string{tgScopeDraft}, &bind, idemKey, map[string]any{}, &out)
	return out, err
}

type CoreMailPreview struct {
	MessageID int64  `json:"message_id"`
	AccountID int64  `json:"account_id"`
	Revision  int64  `json:"revision"`
	From      string `json:"from"`
	To        string `json:"to"`
	Subject   string `json:"subject"`
	Draft     string `json:"draft"`
	ExpiresAt int64  `json:"expires_at"`
	Token     string `json:"preview_token"`
}

func (c *CoreClient) PreviewSend(ctx context.Context, bind BindingRef, id int64) (CoreMailPreview, error) {
	var out CoreMailPreview
	err := c.doSigned(ctx, http.MethodGet, fmt.Sprintf("/api/internal/telegram/emails/%d/preview", id), []string{tgScopeSend}, &bind, "", nil, &out)
	return out, err
}

func (c *CoreClient) ConfirmSend(ctx context.Context, bind BindingRef, id int64, previewToken, idemKey string) (CoreEmail, error) {
	var out CoreEmail
	err := c.doSigned(ctx, http.MethodPost, fmt.Sprintf("/api/internal/telegram/emails/%d/send", id), []string{tgScopeSend}, &bind, idemKey, map[string]string{
		"preview_token": previewToken,
	}, &out)
	return out, err
}

type CoreCalendarEvent struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Start    string `json:"start"`
	End      string `json:"end"`
	Weekday  string `json:"weekday"`
	Timezone string `json:"timezone"`
}

type CoreCalendarList struct {
	Timezone string              `json:"timezone"`
	Events   []CoreCalendarEvent `json:"events"`
}

func (c *CoreClient) ListCalendar(ctx context.Context, bind BindingRef, days int) (CoreCalendarList, error) {
	var out CoreCalendarList
	err := c.doSigned(ctx, http.MethodGet, fmt.Sprintf("/api/internal/telegram/calendar?days=%d", days), []string{tgScopeRead}, &bind, "", nil, &out)
	return out, err
}

func (c *CoreClient) PatchNotifications(ctx context.Context, bind BindingRef, expectedVersion int64, enabled, urgentOnly, quietHours *bool) (int64, CoreNotifSettings, error) {
	payload := map[string]any{"expected_version": expectedVersion}
	if enabled != nil {
		payload["enabled"] = *enabled
	}
	if urgentOnly != nil {
		payload["urgent_only"] = *urgentOnly
	}
	if quietHours != nil {
		payload["quiet_hours_enabled"] = *quietHours
	}
	var out struct {
		SettingsVersion int64             `json:"settings_version"`
		Notifications   CoreNotifSettings `json:"notifications"`
	}
	err := c.doSigned(ctx, http.MethodPatch, "/api/internal/telegram/notifications", []string{tgScopeSet}, &bind, "", payload, &out)
	return out.SettingsVersion, out.Notifications, err
}

func (c *CoreClient) RevokeBinding(ctx context.Context, bind BindingRef) error {
	return c.doSigned(ctx, http.MethodPost, "/api/internal/telegram/bindings/revoke", []string{tgScopeUnlnk}, &bind, "", map[string]any{}, nil)
}

type CoreOutboxEvent struct {
	ID            int64  `json:"id"`
	EventID       string `json:"event_id"`
	Type          string `json:"type"`
	AggregateType string `json:"aggregate_type"`
	AggregateID   string `json:"aggregate_id"`
	UID           int64  `json:"uid"`
	Revision      int64  `json:"revision"`
	Status        string `json:"status"`
	Text          string `json:"text"`
	Important     bool   `json:"important"`
	OccurredAt    string `json:"occurred_at"`
	Urgency       string `json:"urgency"`
	From          string `json:"from"`
	Subject       string `json:"subject"`
	Suspicious    bool   `json:"suspicious"`
}

type CoreEventsResponse struct {
	Events         []CoreOutboxEvent `json:"events"`
	LastID         int64             `json:"last_id"`
	ResyncRequired bool              `json:"resync_required"`
}

func (c *CoreClient) PollEvents(ctx context.Context, bind BindingRef, after int64, limit int) (CoreEventsResponse, error) {
	var out CoreEventsResponse
	err := c.doSigned(ctx, http.MethodGet, fmt.Sprintf("/api/internal/telegram/events?after=%d&limit=%d", after, limit), []string{tgScopeEvts}, &bind, "", nil, &out)
	return out, err
}

func (c *CoreClient) AckEvents(ctx context.Context, bind BindingRef, after int64) error {
	return c.doSigned(ctx, http.MethodPost, "/api/internal/telegram/events/ack", []string{tgScopeEvts}, &bind, "", map[string]int64{"after": after}, nil)
}

func isCoreUnauthorized(err error) bool {
	var ce CoreAPIError
	return errors.As(err, &ce) && ce.Status == http.StatusUnauthorized
}
