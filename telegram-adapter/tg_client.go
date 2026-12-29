package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"strings"
	"sync"
	"time"
)

type TGAPIError struct {
	StatusCode  int
	Description string
	RetryAfter  int
	Uncertain   bool
}

func (e TGAPIError) Error() string {
	if e.RetryAfter > 0 {
		return fmt.Sprintf("telegram api %d (retry_after=%ds): %s", e.StatusCode, e.RetryAfter, e.Description)
	}
	return fmt.Sprintf("telegram api %d: %s", e.StatusCode, e.Description)
}

type TGInlineButton struct {
	Text         string `json:"text"`
	CallbackData string `json:"callback_data,omitempty"`
	URL          string `json:"url,omitempty"`
}

type TGInlineKeyboard struct {
	InlineKeyboard [][]TGInlineButton `json:"inline_keyboard"`
}

type TGUser struct {
	ID       int64  `json:"id"`
	IsBot    bool   `json:"is_bot"`
	Username string `json:"username"`
}

type TGChat struct {
	ID   int64  `json:"id"`
	Type string `json:"type"`
}

type TGMessage struct {
	MessageID int64   `json:"message_id"`
	From      *TGUser `json:"from"`
	Chat      TGChat  `json:"chat"`
	Text      string  `json:"text"`
}

type TGCallbackQuery struct {
	ID      string     `json:"id"`
	From    TGUser     `json:"from"`
	Message *TGMessage `json:"message"`
	Data    string     `json:"data"`
}

type TGUpdate struct {
	UpdateID      int64            `json:"update_id"`
	Message       *TGMessage       `json:"message"`
	CallbackQuery *TGCallbackQuery `json:"callback_query"`
}

type TelegramClient struct {
	BaseURL    string
	BotToken   string
	Proxy      ProxyConfig
	HTTPClient *http.Client

	mu           sync.RWMutex
	proxyHealthy bool
	lastCheck    time.Time
	lastErr      string
	botUsername  string
}

func NewTelegramClient(baseURL, botToken string, proxy ProxyConfig, timeout time.Duration) (*TelegramClient, error) {
	if strings.TrimSpace(botToken) == "" {
		return nil, errors.New("TELEGRAM_BOT_TOKEN is required")
	}
	if baseURL == "" {
		baseURL = "https://api.telegram.org"
	}
	if timeout <= 0 {
		timeout = 35 * time.Second
	}
	httpClient, err := proxy.NewHTTPClient(timeout)
	if err != nil {
		return nil, err
	}
	return &TelegramClient{
		BaseURL:    strings.TrimRight(baseURL, "/"),
		BotToken:   strings.TrimSpace(botToken),
		Proxy:      proxy,
		HTTPClient: httpClient,
	}, nil
}

// Redact strips bot token and proxy credentials from any error text before logging.
func (c *TelegramClient) Redact(s string) string {
	if c.BotToken != "" {
		s = strings.ReplaceAll(s, c.BotToken, "[REDACTED_BOT_TOKEN]")
	}
	if c.Proxy.ParsedURL != nil && c.Proxy.ParsedURL.User != nil {
		if pass, ok := c.Proxy.ParsedURL.User.Password(); ok && pass != "" {
			s = strings.ReplaceAll(s, pass, "[REDACTED_PROXY_PASS]")
		}
		if user := c.Proxy.ParsedURL.User.Username(); user != "" {
			s = strings.ReplaceAll(s, user+":[REDACTED_PROXY_PASS]", "[REDACTED_PROXY_AUTH]")
		}
	}
	return s
}

func (c *TelegramClient) setHealth(ok bool, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.proxyHealthy = ok
	c.lastCheck = time.Now().UTC()
	if err != nil {
		c.lastErr = "telegram request failed"
		var te TGAPIError
		if errors.As(err, &te) {
			c.lastErr = fmt.Sprintf("telegram api %d", te.StatusCode)
		}
	} else {
		c.lastErr = ""
	}
}

func (c *TelegramClient) HealthSnapshot() (healthy bool, botUsername string, lastErr string, lastCheck time.Time) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.proxyHealthy, c.botUsername, c.lastErr, c.lastCheck
}

func (c *TelegramClient) callOnce(ctx context.Context, method string, payload any, out any, sideEffect bool) error {
	var bodyBytes []byte
	var err error
	if payload != nil {
		bodyBytes, err = json.Marshal(payload)
		if err != nil {
			return err
		}
	}
	endpoint := fmt.Sprintf("%s/bot%s/%s", c.BaseURL, c.BotToken, method)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return errors.New(c.Redact(err.Error()))
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		redacted := c.Redact(err.Error())
		c.setHealth(false, errors.New(redacted))
		// For side-effecting SendMessage, transport error after request write could mean Telegram received it!
		uncertain := sideEffect && !strings.Contains(redacted, "proxy unreachable") && !strings.Contains(redacted, "connectex") && !strings.Contains(redacted, "connection refused") && !strings.Contains(redacted, "proxy fail-closed")
		return TGAPIError{StatusCode: 0, Description: redacted, Uncertain: uncertain}
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		redacted := c.Redact(err.Error())
		c.setHealth(false, errors.New(redacted))
		return TGAPIError{StatusCode: resp.StatusCode, Description: redacted, Uncertain: sideEffect}
	}

	var envelope struct {
		OK          bool            `json:"ok"`
		Result      json.RawMessage `json:"result"`
		Description string          `json:"description"`
		ErrorCode   int             `json:"error_code"`
		Parameters  *struct {
			RetryAfter int `json:"retry_after"`
		} `json:"parameters"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		c.setHealth(false, errors.New("invalid telegram json response"))
		return TGAPIError{StatusCode: resp.StatusCode, Description: "invalid response", Uncertain: sideEffect}
	}
	if !envelope.OK || resp.StatusCode >= 300 {
		retryAfter := 0
		if envelope.Parameters != nil && envelope.Parameters.RetryAfter > 0 {
			retryAfter = envelope.Parameters.RetryAfter
		}
		code := resp.StatusCode
		if envelope.ErrorCode > 0 {
			code = envelope.ErrorCode
		}
		// Telegram returns 400 "Bad Request: message is not modified" on idempotent repeat taps.
		if method == "editMessageText" && code == http.StatusBadRequest &&
			strings.Contains(strings.ToLower(envelope.Description), "message is not modified") {
			c.setHealth(true, nil)
			return nil
		}
		apiErr := TGAPIError{
			StatusCode:  code,
			Description: "request rejected",
			RetryAfter:  retryAfter,
			Uncertain:   sideEffect && code >= 500,
		}
		if code == 0 || code == 401 || code == 409 || code == 429 || code >= 500 {
			c.setHealth(false, apiErr)
		} else {
			c.setHealth(true, nil)
		}
		return apiErr
	}
	c.setHealth(true, nil)
	if out != nil && len(envelope.Result) > 0 {
		if err := json.Unmarshal(envelope.Result, out); err != nil {
			return TGAPIError{StatusCode: resp.StatusCode, Description: "invalid result", Uncertain: sideEffect}
		}
	}
	return nil
}

func backoffWithJitter(attempt int, retryAfterSec int) time.Duration {
	if retryAfterSec > 0 {
		if retryAfterSec > 2147483647 {
			retryAfterSec = 2147483647
		}
		return time.Duration(retryAfterSec)*time.Second + time.Duration(rand.IntN(250))*time.Millisecond
	}
	base := time.Duration(1<<min(attempt, 5)) * 300 * time.Millisecond
	if base > 15*time.Second {
		base = 15 * time.Second
	}
	jitter := time.Duration(rand.IntN(250)) * time.Millisecond
	return base + jitter
}

func waitCtx(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// GetMe checks connectivity (through proxy when configured) with bounded retries.
func (c *TelegramClient) GetMe(ctx context.Context) (TGUser, error) {
	var me TGUser
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		lastErr = c.callOnce(ctx, "getMe", map[string]any{}, &me, false)
		if lastErr == nil {
			c.mu.Lock()
			c.botUsername = me.Username
			c.mu.Unlock()
			return me, nil
		}
		var te TGAPIError
		if errors.As(lastErr, &te) && te.StatusCode >= 400 && te.StatusCode < 500 && te.StatusCode != 429 {
			return me, lastErr
		}
		retryAfter := 0
		if errors.As(lastErr, &te) {
			retryAfter = te.RetryAfter
		}
		if attempt < 2 && !waitCtx(ctx, backoffWithJitter(attempt, retryAfter)) {
			return me, ctx.Err()
		}
	}
	return me, lastErr
}

func (c *TelegramClient) GetUpdates(ctx context.Context, offset int64, timeoutSec int) ([]TGUpdate, error) {
	var updates []TGUpdate
	err := c.callOnce(ctx, "getUpdates", map[string]any{
		"offset":          offset,
		"timeout":         timeoutSec,
		"limit":           50,
		"allowed_updates": []string{"message", "callback_query"},
	}, &updates, false)
	return updates, err
}

func (c *TelegramClient) SendMessage(ctx context.Context, chatID int64, htmlText string, kb *TGInlineKeyboard) (TGMessage, error) {
	payload := map[string]any{
		"chat_id":                  chatID,
		"text":                     htmlText,
		"parse_mode":               "HTML",
		"disable_web_page_preview": true,
	}
	if kb != nil && len(kb.InlineKeyboard) > 0 {
		payload["reply_markup"] = kb
	}
	var msg TGMessage
	err := c.callOnce(ctx, "sendMessage", payload, &msg, true)
	return msg, err
}

func (c *TelegramClient) EditMessageText(ctx context.Context, chatID, messageID int64, htmlText string, kb *TGInlineKeyboard) error {
	payload := map[string]any{
		"chat_id":                  chatID,
		"message_id":               messageID,
		"text":                     htmlText,
		"parse_mode":               "HTML",
		"disable_web_page_preview": true,
	}
	if kb != nil && len(kb.InlineKeyboard) > 0 {
		payload["reply_markup"] = kb
	}
	return c.callOnce(ctx, "editMessageText", payload, nil, false)
}

func (c *TelegramClient) AnswerCallbackQuery(ctx context.Context, queryID, text string, alert bool) error {
	payload := map[string]any{
		"callback_query_id": queryID,
	}
	if text != "" {
		payload["text"] = text
		payload["show_alert"] = alert
	}
	return c.callOnce(ctx, "answerCallbackQuery", payload, nil, false)
}
