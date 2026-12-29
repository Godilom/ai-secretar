package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	telegramMaxHTMLRunes = 3900
	emailPageSize        = 5
	calendarPageSize     = 8
	maxStoredNavPages    = 50
)

type BotHandler struct {
	DB          *sql.DB
	Core        *CoreClient
	Telegram    *TelegramClient
	BotUsername string
	WebAppURL   string
	Now         func() time.Time
}

type navState struct {
	Category    string   `json:"category"`
	PageCursors []string `json:"page_cursors"`
	Page        int      `json:"page"`
	CalDays     int      `json:"cal_days"`
	CalPage     int      `json:"cal_page"`
}

func (b *BotHandler) now() time.Time {
	if b.Now != nil {
		return b.Now()
	}
	return time.Now()
}

func issueCallbackTokenTx(ctx context.Context, tx *sql.Tx, bind BindingRef, action string, payload map[string]any, ttl time.Duration, nowUnix int64) (string, error) {
	tok, err := randomHex(12) // 24 chars, well within Telegram's 64-byte callback_data limit
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO callback_tokens(token, binding_id, telegram_user_id, telegram_chat_id, action, payload_json, expires_at, consumed_at)
		VALUES(?, ?, ?, ?, ?, ?, ?, 0)`,
		tok, bind.BindingID, bind.TelegramUserID, bind.TelegramChatID, action, string(raw), nowUnix+int64(ttl.Seconds()))
	return tok, err
}

func (b *BotHandler) issueToken(ctx context.Context, bind BindingRef, action string, payload map[string]any, ttl time.Duration) string {
	tx, err := b.DB.BeginTx(ctx, nil)
	if err != nil {
		return ""
	}
	defer tx.Rollback()
	tok, err := issueCallbackTokenTx(ctx, tx, bind, action, payload, ttl, b.now().Unix())
	if err != nil {
		return ""
	}
	if err := tx.Commit(); err != nil {
		return ""
	}
	return tok
}

// btn creates a valid inline button only when a non-empty callback token was persisted.
func (b *BotHandler) btn(ctx context.Context, bind BindingRef, label, action string, payload map[string]any, ttl time.Duration) (TGInlineButton, bool) {
	tok := b.issueToken(ctx, bind, action, payload, ttl)
	if tok == "" {
		return TGInlineButton{}, false
	}
	return TGInlineButton{Text: label, CallbackData: tok}, true
}

func (b *BotHandler) addBtn(ctx context.Context, row []TGInlineButton, bind BindingRef, label, action string, payload map[string]any, ttl time.Duration) []TGInlineButton {
	if btn, ok := b.btn(ctx, bind, label, action, payload, ttl); ok {
		return append(row, btn)
	}
	return row
}

func (b *BotHandler) navRow(ctx context.Context, bind BindingRef, backAction string, backPayload map[string]any) []TGInlineButton {
	var row []TGInlineButton
	if backAction != "" {
		row = b.addBtn(ctx, row, bind, locText(bind.Language, "⬅️ Назад", "⬅️ Back"), backAction, backPayload, 2*time.Hour)
	}
	row = b.addBtn(ctx, row, bind, locText(bind.Language, "🏠 Главное меню", "🏠 Main menu"), "menu", map[string]any{}, 2*time.Hour)
	return row
}

func (b *BotHandler) homeOnlyKeyboard(ctx context.Context, bind BindingRef) *TGInlineKeyboard {
	row := b.navRow(ctx, bind, "", nil)
	if len(row) == 0 {
		return nil
	}
	return &TGInlineKeyboard{InlineKeyboard: [][]TGInlineButton{row}}
}

func (b *BotHandler) loadNavState(ctx context.Context, bindingID string) navState {
	st := navState{Category: "waiting", PageCursors: []string{""}, Page: 0, CalDays: 7, CalPage: 0}
	var raw string
	if err := b.DB.QueryRowContext(ctx, `SELECT value FROM adapter_state WHERE key=?`, "nav:"+bindingID).Scan(&raw); err != nil {
		return st
	}
	_ = json.Unmarshal([]byte(raw), &st)
	if st.Category == "" {
		st.Category = "waiting"
	}
	if len(st.PageCursors) == 0 {
		st.PageCursors = []string{""}
	}
	if st.Page < 0 {
		st.Page = 0
	}
	if st.Page >= len(st.PageCursors) {
		st.Page = len(st.PageCursors) - 1
	}
	if st.CalDays <= 0 {
		st.CalDays = 7
	}
	if st.CalPage < 0 {
		st.CalPage = 0
	}
	return st
}

func (b *BotHandler) saveNavState(ctx context.Context, bindingID string, st navState) {
	if len(st.PageCursors) == 0 {
		st.PageCursors = []string{""}
	}
	if len(st.PageCursors) > maxStoredNavPages {
		st.PageCursors = st.PageCursors[:maxStoredNavPages]
	}
	if st.Page < 0 {
		st.Page = 0
	}
	if st.Page >= len(st.PageCursors) {
		st.Page = len(st.PageCursors) - 1
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return
	}
	_, _ = b.DB.ExecContext(ctx, `INSERT INTO adapter_state(key, value, updated_at) VALUES(?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`,
		"nav:"+bindingID, string(raw), b.now().Unix())
}

func (b *BotHandler) lookupBinding(ctx context.Context, tgUserID, tgChatID int64) (BindingRef, bool, error) {
	var bind BindingRef
	err := b.DB.QueryRowContext(ctx, `SELECT binding_id, telegram_user_id, telegram_chat_id, owner_login, language, timezone
		FROM adapter_bindings WHERE telegram_user_id=? AND telegram_chat_id=? AND active=1`, tgUserID, tgChatID).Scan(
		&bind.BindingID, &bind.TelegramUserID, &bind.TelegramChatID, &bind.OwnerLogin, &bind.Language, &bind.Timezone,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return BindingRef{}, false, nil
	}
	if err != nil {
		return BindingRef{}, false, err
	}
	return bind, true, nil
}

func (b *BotHandler) deactivateLocalBinding(ctx context.Context, bindingID string) {
	nowUnix := b.now().Unix()
	tx, err := b.DB.BeginTx(ctx, nil)
	if err != nil {
		return
	}
	defer tx.Rollback()
	_, _ = tx.ExecContext(ctx, `UPDATE adapter_bindings SET active=0, updated_at=? WHERE binding_id=?`, nowUnix, bindingID)
	_, _ = tx.ExecContext(ctx, `DELETE FROM callback_tokens WHERE binding_id=?`, bindingID)
	_, _ = tx.ExecContext(ctx, `DELETE FROM adapter_state WHERE key IN (?, ?)`, "nav:"+bindingID, "acked_cursor:"+bindingID)
	_, _ = tx.ExecContext(ctx, `UPDATE notification_deliveries SET status='dead', last_error='binding_revoked', updated_at=? WHERE binding_id=? AND status='pending'`, nowUnix, bindingID)
	_ = tx.Commit()
}

func isEnglish(lang string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), "en")
}

func locText(lang, ru, en string) string {
	if isEnglish(lang) {
		return en
	}
	return ru
}

func truncateTextRunes(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	r := []rune(s)
	if maxRunes <= 1 {
		return "…"
	}
	return string(r[:maxRunes-1]) + "…"
}

// safeHTMLMessage guarantees every Telegram HTML message stays within Telegram's 4096-rune limit
// without ever splitting inside an HTML tag (<...>) or HTML entity (&...;).
func safeHTMLMessage(s, lang string) string {
	if utf8.RuneCountInString(s) <= telegramMaxHTMLRunes {
		return s
	}
	footer := locText(lang,
		"\n\n… <i>Сообщение сокращено. Откройте AI Secretary для полного просмотра.</i>",
		"\n\n… <i>Message truncated. Open AI Secretary to view in full.</i>",
	)
	budget := telegramMaxHTMLRunes - utf8.RuneCountInString(footer)
	if budget < 100 {
		budget = 100
	}
	lines := strings.Split(s, "\n")
	var out strings.Builder
	used := 0
	for i, line := range lines {
		lineRunes := utf8.RuneCountInString(line)
		sep := 0
		if i > 0 {
			sep = 1
		}
		if used+sep+lineRunes > budget {
			if used == 0 {
				// Single giant line: escape-free fallback keeping only safe plain prefix.
				plain := stripHTMLTags(line)
				out.WriteString(html.EscapeString(truncateTextRunes(plain, budget)))
			}
			break
		}
		if i > 0 {
			out.WriteByte('\n')
			used++
		}
		out.WriteString(line)
		used += lineRunes
	}
	out.WriteString(footer)
	return out.String()
}

func stripHTMLTags(s string) string {
	var b strings.Builder
	inTag := false
	for _, r := range s {
		if r == '<' {
			inTag = true
			continue
		}
		if r == '>' {
			inTag = false
			continue
		}
		if !inTag {
			b.WriteRune(r)
		}
	}
	return html.UnescapeString(b.String())
}

func (b *BotHandler) sendOrEdit(ctx context.Context, chatID, editMsgID int64, lang, htmlText string, kb *TGInlineKeyboard) error {
	safe := safeHTMLMessage(htmlText, lang)
	if editMsgID > 0 {
		err := b.Telegram.EditMessageText(ctx, chatID, editMsgID, safe, kb)
		if err == nil {
			return nil
		}
		// If original message is too old or cannot be edited (400), fall back to SendMessage.
		var te TGAPIError
		if errors.As(err, &te) && te.StatusCode == http.StatusBadRequest {
			_, sendErr := b.Telegram.SendMessage(ctx, chatID, safe, kb)
			return sendErr
		}
		return err
	}
	_, err := b.Telegram.SendMessage(ctx, chatID, safe, kb)
	return err
}

// HandleUpdate atomically deduplicates update_id with in_progress -> processed lifecycle
// so transient errors or crashes allow safe retry while completed updates are never replayed.
func (b *BotHandler) HandleUpdate(ctx context.Context, u TGUpdate) error {
	if u.UpdateID <= 0 {
		return nil
	}
	var chatID, userID int64
	kind := "other"
	if u.Message != nil {
		kind = "message"
		chatID = u.Message.Chat.ID
		if u.Message.From != nil {
			userID = u.Message.From.ID
		}
	} else if u.CallbackQuery != nil {
		kind = "callback"
		userID = u.CallbackQuery.From.ID
		if u.CallbackQuery.Message != nil {
			chatID = u.CallbackQuery.Message.Chat.ID
		}
	}

	nowUnix := b.now().Unix()
	tx, err := b.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	var existingStatus string
	err = tx.QueryRowContext(ctx, `SELECT status FROM telegram_updates WHERE update_id=?`, u.UpdateID).Scan(&existingStatus)
	if err == nil && existingStatus == "processed" {
		_ = tx.Rollback()
		return nil // Already completed — idempotent no-op!
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		_ = tx.Rollback()
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO telegram_updates(update_id, chat_id, user_id, kind, status, processed_at)
		VALUES(?, ?, ?, ?, 'in_progress', ?)
		ON CONFLICT(update_id) DO UPDATE SET status='in_progress', processed_at=excluded.processed_at`,
		u.UpdateID, chatID, userID, kind, nowUnix); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}

	var handleErr error
	if u.Message != nil {
		handleErr = b.handleMessage(ctx, u.Message)
	} else if u.CallbackQuery != nil {
		handleErr = b.handleCallback(ctx, u.CallbackQuery)
	}
	if handleErr != nil {
		return handleErr
	}
	_, err = b.DB.ExecContext(ctx, `UPDATE telegram_updates SET status='processed', processed_at=? WHERE update_id=?`, b.now().Unix(), u.UpdateID)
	return err
}

func (b *BotHandler) syncBindingPrefs(ctx context.Context, bind *BindingRef, cctx CoreContext) {
	if cctx.Language != "" {
		bind.Language = cctx.Language
	}
	if cctx.Timezone != "" {
		bind.Timezone = cctx.Timezone
	}
	if cctx.OwnerLogin != "" {
		bind.OwnerLogin = cctx.OwnerLogin
	}
	_, _ = b.DB.ExecContext(ctx, `UPDATE adapter_bindings SET owner_login=?, language=?, timezone=?, updated_at=? WHERE binding_id=?`,
		bind.OwnerLogin, bind.Language, bind.Timezone, b.now().Unix(), bind.BindingID)
}

// verifyLiveBinding checks binding freshness against Core before any protected operation.
func (b *BotHandler) verifyLiveBinding(ctx context.Context, bind *BindingRef) (CoreContext, bool, error) {
	cctx, err := b.Core.GetContext(ctx, *bind)
	if err != nil {
		if b.handleCoreAuthErr(ctx, *bind, err) {
			return CoreContext{}, false, nil
		}
		return CoreContext{}, false, err
	}
	b.syncBindingPrefs(ctx, bind, cctx)
	return cctx, true, nil
}

func (b *BotHandler) sendCoreUnavailable(ctx context.Context, bind BindingRef, editMsgID int64, retryAction string, retryPayload map[string]any) error {
	var rows [][]TGInlineButton
	if retryAction != "" {
		if btn, ok := b.btn(ctx, bind, locText(bind.Language, "🔄 Повторить", "🔄 Retry"), retryAction, retryPayload, 30*time.Minute); ok {
			rows = append(rows, []TGInlineButton{btn})
		}
	}
	if nav := b.navRow(ctx, bind, "", nil); len(nav) > 0 {
		rows = append(rows, nav)
	}
	kb := &TGInlineKeyboard{InlineKeyboard: rows}
	return b.sendOrEdit(ctx, bind.TelegramChatID, editMsgID, bind.Language,
		locText(bind.Language,
			"⚠️ <b>Сервер AI Secretary временно недоступен.</b>\nПривязка сохранена — повторите действие позже.",
			"⚠️ <b>AI Secretary Core is temporarily unavailable.</b>\nYour link is preserved — please try again shortly."),
		kb)
}

func (b *BotHandler) handleMessage(ctx context.Context, msg *TGMessage) error {
	if msg.From == nil || msg.From.IsBot {
		return nil
	}
	// Strict private-chat-only policy: silently ignore groups, supergroups, or channels.
	if strings.ToLower(msg.Chat.Type) != "private" || msg.Chat.ID <= 0 || msg.From.ID != msg.Chat.ID {
		return nil
	}

	text := strings.TrimSpace(msg.Text)
	if text == "" {
		return nil
	}
	parts := strings.Fields(text)
	cmd := strings.ToLower(parts[0])
	if idx := strings.Index(cmd, "@"); idx > 0 {
		cmd = cmd[:idx]
	}
	arg := ""
	if len(parts) > 1 {
		arg = strings.TrimSpace(parts[1])
	}

	// Handle /start <token> for one-time account linking.
	if cmd == "/start" && arg != "" {
		return b.handleLinkRedeem(ctx, msg.From.ID, msg.Chat.ID, arg)
	}

	bind, linked, err := b.lookupBinding(ctx, msg.From.ID, msg.Chat.ID)
	if err != nil {
		return err
	}
	if !linked {
		if cmd == "/help" {
			return b.sendUnlinkedHelp(ctx, msg.Chat.ID)
		}
		_, err := b.Telegram.SendMessage(ctx, msg.Chat.ID,
			"🔐 <b>Аккаунт не привязан.</b>\nОткройте настройки AI Secretary → <b>Telegram</b>, нажмите «Подключить» и перейдите по одноразовой ссылке (или отправьте <code>/start &lt;код&gt;</code>).\n\n"+
				"🔐 <b>Account not linked.</b>\nOpen AI Secretary Settings → <b>Telegram</b>, tap Connect, and open the one-time link (or send <code>/start &lt;code&gt;</code>).",
			b.webAppKeyboard("ru", ""))
		return err
	}

	// Support plain-text "🏠 Главное меню" / "🏠 Main menu" shortcut.
	if text == "🏠 Главное меню" || strings.EqualFold(text, "🏠 Main menu") || strings.EqualFold(text, "главное меню") || strings.EqualFold(text, "main menu") {
		return b.sendMainMenu(ctx, bind, 0)
	}

	switch cmd {
	case "/start":
		return b.sendMainMenu(ctx, bind, 0)
	case "/help":
		return b.sendHelp(ctx, bind, 0)
	case "/inbox":
		return b.sendEmailList(ctx, bind, "waiting", 0, "", 0)
	case "/urgent":
		return b.sendEmailList(ctx, bind, "urgent", 0, "", 0)
	case "/drafts":
		return b.sendEmailList(ctx, bind, "drafts", 0, "", 0)
	case "/calendar":
		return b.sendCalendar(ctx, bind, 7, 0, 0)
	case "/today":
		return b.sendTodaySummary(ctx, bind, 0)
	case "/status":
		return b.sendStatus(ctx, bind, 0)
	case "/settings":
		return b.sendSettings(ctx, bind, 0, "")
	case "/unlink":
		return b.sendUnlinkPrompt(ctx, bind, 0)
	default:
		return b.sendUnknownCommand(ctx, bind, parts[0])
	}
}

func (b *BotHandler) sendUnlinkedHelp(ctx context.Context, chatID int64) error {
	_, err := b.Telegram.SendMessage(ctx, chatID,
		"📖 <b>AI Secretary</b>\nДля начала подключите свой аккаунт в разделе <b>Настройки → Telegram</b> приложения AI Secretary и отправьте одноразовую ссылку.\n\n"+
			"Open <b>Settings → Telegram</b> in AI Secretary to generate a one-time link code.",
		b.webAppKeyboard("ru", ""))
	return err
}

func (b *BotHandler) sendUnknownCommand(ctx context.Context, bind BindingRef, rawCmd string) error {
	if _, ok, err := b.verifyLiveBinding(ctx, &bind); err != nil {
		return b.sendCoreUnavailable(ctx, bind, 0, "menu", map[string]any{})
	} else if !ok {
		return nil
	}
	safeCmd := html.EscapeString(truncateTextRunes(rawCmd, 40))
	text := locText(bind.Language,
		fmt.Sprintf("❓ Неизвестная команда <code>%s</code>.\nИспользуйте /help для списка команд или перейдите в главное меню.", safeCmd),
		fmt.Sprintf("❓ Unknown command <code>%s</code>.\nUse /help to list commands or open the main menu.", safeCmd),
	)
	var rows [][]TGInlineButton
	var row []TGInlineButton
	if btn, ok := b.btn(ctx, bind, locText(bind.Language, "📖 Справка", "📖 Help"), "help", map[string]any{}, 2*time.Hour); ok {
		row = append(row, btn)
	}
	if btn, ok := b.btn(ctx, bind, locText(bind.Language, "🏠 Главное меню", "🏠 Main menu"), "menu", map[string]any{}, 2*time.Hour); ok {
		row = append(row, btn)
	}
	if len(row) > 0 {
		rows = append(rows, row)
	}
	_, err := b.Telegram.SendMessage(ctx, bind.TelegramChatID, safeHTMLMessage(text, bind.Language), &TGInlineKeyboard{InlineKeyboard: rows})
	return err
}

func (b *BotHandler) handleLinkRedeem(ctx context.Context, tgUserID, tgChatID int64, token string) error {
	bind, err := b.Core.RedeemToken(ctx, token, tgUserID, tgChatID, "private", b.BotUsername)
	if err != nil {
		msg := "❌ Не удалось привязать аккаунт: код недействителен, истёк или уже использован.\n\n❌ Linking failed: token is invalid, expired, or already used."
		var ce CoreAPIError
		if errors.As(err, &ce) && ce.Status == http.StatusConflict {
			msg = "⚠️ Этот Telegram-аккаунт уже привязан к другому пользователю AI Secretary. Сначала выполните /unlink.\n\n⚠️ This Telegram account is already linked to another user. Run /unlink first."
		} else if errors.As(err, &ce) && ce.Status == http.StatusTooManyRequests {
			msg = "⏳ Слишком много попыток. Повторите через несколько минут.\n\n⏳ Too many attempts. Please try again later."
		} else if !errors.As(err, &ce) {
			msg = "⚠️ Сервер AI Secretary временно недоступен. Повторите попытку позже.\n\n⚠️ AI Secretary Core is temporarily unavailable. Please try again later."
		}
		_, sendErr := b.Telegram.SendMessage(ctx, tgChatID, msg, nil)
		return sendErr
	}

	nowUnix := b.now().Unix()
	tx, err := b.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	_, _ = tx.ExecContext(ctx, `DELETE FROM adapter_bindings WHERE telegram_user_id=? OR telegram_chat_id=?`, tgUserID, tgChatID)
	_, err = tx.ExecContext(ctx, `INSERT INTO adapter_bindings(binding_id, telegram_user_id, telegram_chat_id, owner_login, language, timezone, outbox_cursor, active, updated_at)
		VALUES(?, ?, ?, ?, ?, ?, ?, 1, ?)`,
		bind.BindingID, bind.TelegramUserID, bind.TelegramChatID, bind.OwnerLogin, bind.Language, bind.Timezone, bind.OutboxHead, nowUnix)
	if err != nil {
		tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}

	greeting := locText(bind.Language,
		fmt.Sprintf("✅ <b>Telegram успешно привязан</b> к аккаунту <code>%s</code>!\nИспользуйте меню ниже или /help.", html.EscapeString(bind.OwnerLogin)),
		fmt.Sprintf("✅ <b>Telegram linked</b> to <code>%s</code>!\nUse the menu below or /help.", html.EscapeString(bind.OwnerLogin)),
	)
	_, err = b.Telegram.SendMessage(ctx, tgChatID, safeHTMLMessage(greeting, bind.Language), b.mainMenuKeyboard(ctx, bind, bind.WebAppURL))
	return err
}

func (b *BotHandler) handleCoreAuthErr(ctx context.Context, bind BindingRef, err error) bool {
	if !isCoreUnauthorized(err) {
		return false
	}
	b.deactivateLocalBinding(ctx, bind.BindingID)
	_, _ = b.Telegram.SendMessage(ctx, bind.TelegramChatID,
		locText(bind.Language,
			"🔒 Привязка Telegram отозвана или пароль был изменён. Подключите Telegram заново в настройках AI Secretary.",
			"🔒 Telegram link was revoked or password changed. Please re-link in AI Secretary Settings."),
		b.webAppKeyboard(bind.Language, ""))
	return true
}

func (b *BotHandler) webAppKeyboard(lang, appURL string) *TGInlineKeyboard {
	u := strings.TrimSpace(appURL)
	if u == "" {
		u = strings.TrimSpace(b.WebAppURL)
	}
	if !strings.HasPrefix(u, "https://") {
		return nil
	}
	return &TGInlineKeyboard{
		InlineKeyboard: [][]TGInlineButton{
			{{Text: locText(lang, "🌐 Открыть AI Secretary", "🌐 Open AI Secretary"), URL: u}},
		},
	}
}

func (b *BotHandler) mainMenuKeyboard(ctx context.Context, bind BindingRef, appURL string) *TGInlineKeyboard {
	lang := bind.Language
	var rows [][]TGInlineButton
	r1 := b.addBtn(ctx, nil, bind, locText(lang, "📥 Входящие", "📥 Inbox"), "list", map[string]any{"cat": "waiting", "page": 0}, 2*time.Hour)
	r1 = b.addBtn(ctx, r1, bind, locText(lang, "🔴 Срочные", "🔴 Urgent"), "list", map[string]any{"cat": "urgent", "page": 0}, 2*time.Hour)
	if len(r1) > 0 {
		rows = append(rows, r1)
	}
	r2 := b.addBtn(ctx, nil, bind, locText(lang, "✍️ Черновики", "✍️ Drafts"), "list", map[string]any{"cat": "drafts", "page": 0}, 2*time.Hour)
	r2 = b.addBtn(ctx, r2, bind, locText(lang, "📅 Календарь", "📅 Calendar"), "calendar", map[string]any{"days": 7, "page": 0}, 2*time.Hour)
	if len(r2) > 0 {
		rows = append(rows, r2)
	}
	r3 := b.addBtn(ctx, nil, bind, locText(lang, "☀️ Сегодня", "☀️ Today"), "today", map[string]any{}, 2*time.Hour)
	r3 = b.addBtn(ctx, r3, bind, locText(lang, "🔔 Уведомления", "🔔 Notifications"), "settings", map[string]any{}, 2*time.Hour)
	if len(r3) > 0 {
		rows = append(rows, r3)
	}
	r4 := b.addBtn(ctx, nil, bind, locText(lang, "🟢 Статус", "🟢 Status"), "status", map[string]any{}, 2*time.Hour)
	r4 = b.addBtn(ctx, r4, bind, locText(lang, "📖 Справка", "📖 Help"), "help", map[string]any{}, 2*time.Hour)
	if len(r4) > 0 {
		rows = append(rows, r4)
	}
	if u := strings.TrimSpace(appURL); strings.HasPrefix(u, "https://") {
		rows = append(rows, []TGInlineButton{{Text: locText(lang, "🌐 Открыть приложение", "🌐 Open App"), URL: u}})
	} else if u := strings.TrimSpace(b.WebAppURL); strings.HasPrefix(u, "https://") {
		rows = append(rows, []TGInlineButton{{Text: locText(lang, "🌐 Открыть приложение", "🌐 Open App"), URL: u}})
	}
	return &TGInlineKeyboard{InlineKeyboard: rows}
}

func (b *BotHandler) sendMainMenu(ctx context.Context, bind BindingRef, editMsgID int64) error {
	cctx, ok, err := b.verifyLiveBinding(ctx, &bind)
	if err != nil {
		return b.sendCoreUnavailable(ctx, bind, editMsgID, "menu", map[string]any{})
	}
	if !ok {
		return nil
	}
	text := locText(cctx.Language,
		fmt.Sprintf("🤖 <b>AI Secretary</b> (%s)\nЖдут решения: <b>%d</b> · Срочные: <b>%d</b> · Черновики: <b>%d</b>",
			html.EscapeString(cctx.OwnerLogin), cctx.Counts.Waiting, cctx.Counts.Urgent, cctx.Counts.Drafts),
		fmt.Sprintf("🤖 <b>AI Secretary</b> (%s)\nWaiting: <b>%d</b> · Urgent: <b>%d</b> · Drafts: <b>%d</b>",
			html.EscapeString(cctx.OwnerLogin), cctx.Counts.Waiting, cctx.Counts.Urgent, cctx.Counts.Drafts),
	)
	return b.sendOrEdit(ctx, bind.TelegramChatID, editMsgID, cctx.Language, text, b.mainMenuKeyboard(ctx, bind, cctx.WebAppURL))
}

func (b *BotHandler) sendHelp(ctx context.Context, bind BindingRef, editMsgID int64) error {
	if _, ok, err := b.verifyLiveBinding(ctx, &bind); err != nil {
		return b.sendCoreUnavailable(ctx, bind, editMsgID, "help", map[string]any{})
	} else if !ok {
		return nil
	}
	text := locText(bind.Language,
		"📖 <b>Команды AI Secretary</b>\n"+
			"/start — главное меню\n/inbox — входящие письма\n/urgent — срочные письма\n/drafts — черновики\n"+
			"/calendar — ближайшие события\n/today — сводка на сегодня\n/status — состояние секретаря\n"+
			"/settings — настройки уведомлений\n/unlink — отключить Telegram\n\n"+
			"ℹ️ Переписка с ботом не имеет сквозного шифрования: уведомления содержат минимум данных, пароли и секреты никогда не отправляются.",
		"📖 <b>AI Secretary Commands</b>\n"+
			"/start — main menu\n/inbox — inbox messages\n/urgent — urgent messages\n/drafts — drafts\n"+
			"/calendar — upcoming events\n/today — today's briefing\n/status — assistant status\n"+
			"/settings — notification settings\n/unlink — disconnect Telegram\n\n"+
			"ℹ️ Bot chats are not end-to-end encrypted: notifications stay minimal and never include passwords or secrets.",
	)
	kb := &TGInlineKeyboard{InlineKeyboard: [][]TGInlineButton{b.navRow(ctx, bind, "menu", map[string]any{})}}
	return b.sendOrEdit(ctx, bind.TelegramChatID, editMsgID, bind.Language, text, kb)
}

func (b *BotHandler) sendEmailList(ctx context.Context, bind BindingRef, category string, pageIdx int, explicitCursor string, editMsgID int64) error {
	if category == "" {
		category = "waiting"
	}
	if pageIdx < 0 {
		pageIdx = 0
	}
	// Resolve cursor from persistent navState so Back/Prev returns to the EXACT previous page!
	st := b.loadNavState(ctx, bind.BindingID)
	if st.Category != category {
		st.Category = category
		st.PageCursors = []string{""}
		st.Page = 0
	}
	cursor := explicitCursor
	if pageIdx == 0 {
		cursor = ""
		st.PageCursors = []string{""}
		st.Page = 0
	} else if cursor != "" {
		for len(st.PageCursors) <= pageIdx {
			st.PageCursors = append(st.PageCursors, "")
		}
		st.PageCursors[pageIdx] = cursor
		st.Page = pageIdx
	} else if pageIdx < len(st.PageCursors) {
		cursor = st.PageCursors[pageIdx]
		st.Page = pageIdx
	} else {
		pageIdx = 0
		cursor = ""
		st.PageCursors = []string{""}
		st.Page = 0
	}

	page, err := b.Core.ListEmails(ctx, bind, category, cursor, emailPageSize)
	if err != nil {
		if b.handleCoreAuthErr(ctx, bind, err) {
			return nil
		}
		return b.sendCoreUnavailable(ctx, bind, editMsgID, "list", map[string]any{"cat": category, "page": pageIdx})
	}
	if page.HasMore && page.NextCursor != "" && pageIdx+1 < maxStoredNavPages {
		for len(st.PageCursors) <= pageIdx+1 {
			st.PageCursors = append(st.PageCursors, "")
		}
		st.PageCursors[pageIdx+1] = page.NextCursor
	}
	st.Page = pageIdx
	b.saveNavState(ctx, bind.BindingID, st)

	title := map[string][2]string{
		"waiting": {"📥 Входящие (ждут решения)", "📥 Inbox (waiting)"},
		"urgent":  {"🔴 Срочные письма", "🔴 Urgent emails"},
		"drafts":  {"✍️ Черновики", "✍️ Drafts"},
	}[category]
	if title[0] == "" {
		title = [2]string{"📥 Письма", "📥 Emails"}
	}
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("<b>%s</b> (%d · %s %d)\n",
		locText(bind.Language, title[0], title[1]), page.TotalMatching, locText(bind.Language, "стр.", "p."), pageIdx+1))
	var rows [][]TGInlineButton
	if len(page.Items) == 0 {
		emptyMsg := map[string][2]string{
			"waiting": {"Нет писем, ожидающих решения.", "No emails waiting for your decision."},
			"urgent":  {"Срочных писем сейчас нет.", "No urgent emails right now."},
			"drafts":  {"Черновиков пока нет.", "No drafts yet."},
		}[category]
		if emptyMsg[0] == "" {
			emptyMsg = [2]string{"Список пуст.", "No messages."}
		}
		sb.WriteString("\n" + locText(bind.Language, emptyMsg[0], emptyMsg[1]))
	}
	startNum := pageIdx * emailPageSize
	for i, m := range page.Items {
		urg := ""
		if strings.EqualFold(m.Urgency, "высокая") || strings.EqualFold(m.Urgency, "high") {
			urg = "🔴 "
		}
		if m.Suspicious {
			urg = "⚠️ "
		}
		sb.WriteString(fmt.Sprintf("\n%d. %s<b>%s</b>\n    %s · <i>%s</i>",
			startNum+i+1, urg, html.EscapeString(truncateTextRunes(m.Subject, 90)),
			html.EscapeString(truncateTextRunes(m.From, 60)), html.EscapeString(m.Status)))
		if m.SuggestedAction != "" {
			sb.WriteString("\n    💡 " + html.EscapeString(truncateTextRunes(m.SuggestedAction, 100)))
		}
		label := fmt.Sprintf("#%d: %s", startNum+i+1, truncateTextRunes(m.Subject, 30))
		if btn, ok := b.btn(ctx, bind, label, "email_view", map[string]any{"id": m.ID, "cat": category, "page": pageIdx}, 2*time.Hour); ok {
			rows = append(rows, []TGInlineButton{btn})
		}
	}

	// Pagination row (Previous + Next)
	var pageRow []TGInlineButton
	if pageIdx > 0 {
		prevLabel := locText(bind.Language, fmt.Sprintf("⬅️ Стр. %d", pageIdx), fmt.Sprintf("⬅️ Page %d", pageIdx))
		pageRow = b.addBtn(ctx, pageRow, bind, prevLabel, "list", map[string]any{"cat": category, "page": pageIdx - 1}, 2*time.Hour)
	}
	if page.HasMore && page.NextCursor != "" {
		nextLabel := locText(bind.Language, fmt.Sprintf("Стр. %d ➡️", pageIdx+2), fmt.Sprintf("Page %d ➡️", pageIdx+2))
		pageRow = b.addBtn(ctx, pageRow, bind, nextLabel, "list", map[string]any{"cat": category, "page": pageIdx + 1, "cursor": page.NextCursor}, 2*time.Hour)
	}
	if len(pageRow) > 0 {
		rows = append(rows, pageRow)
	}

	// Persistent Refresh + Back/Main Menu row
	var nav []TGInlineButton
	nav = b.addBtn(ctx, nav, bind, locText(bind.Language, "🔄 Обновить", "🔄 Refresh"), "list", map[string]any{"cat": category, "page": pageIdx}, 2*time.Hour)
	if pageIdx > 0 {
		nav = b.addBtn(ctx, nav, bind, locText(bind.Language, "⬅️ Назад", "⬅️ Back"), "list", map[string]any{"cat": category, "page": pageIdx - 1}, 2*time.Hour)
	} else {
		nav = b.addBtn(ctx, nav, bind, locText(bind.Language, "⬅️ Назад", "⬅️ Back"), "menu", map[string]any{}, 2*time.Hour)
	}
	nav = b.addBtn(ctx, nav, bind, locText(bind.Language, "🏠 Главное меню", "🏠 Main menu"), "menu", map[string]any{}, 2*time.Hour)
	if len(nav) > 0 {
		rows = append(rows, nav)
	}

	return b.sendOrEdit(ctx, bind.TelegramChatID, editMsgID, bind.Language, sb.String(), &TGInlineKeyboard{InlineKeyboard: rows})
}

func (b *BotHandler) sendEmailDetail(ctx context.Context, bind BindingRef, id int64, backCat string, backPage int, editMsgID int64) error {
	if backCat == "" {
		st := b.loadNavState(ctx, bind.BindingID)
		backCat = st.Category
		backPage = st.Page
	}
	m, err := b.Core.GetEmail(ctx, bind, id)
	if err != nil {
		if b.handleCoreAuthErr(ctx, bind, err) {
			return nil
		}
		var ce CoreAPIError
		if errors.As(err, &ce) && ce.Status == http.StatusNotFound {
			kb := &TGInlineKeyboard{InlineKeyboard: [][]TGInlineButton{b.navRow(ctx, bind, "list", map[string]any{"cat": backCat, "page": backPage})}}
			return b.sendOrEdit(ctx, bind.TelegramChatID, editMsgID, bind.Language, locText(bind.Language, "Письмо не найдено или удалено.", "Email not found or deleted."), kb)
		}
		return b.sendCoreUnavailable(ctx, bind, editMsgID, "email_view", map[string]any{"id": id, "cat": backCat, "page": backPage})
	}
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("📧 <b>%s</b>\n", html.EscapeString(m.Subject)))
	sb.WriteString(fmt.Sprintf("%s: %s\n", locText(bind.Language, "От", "From"), html.EscapeString(m.From)))
	sb.WriteString(fmt.Sprintf("%s: <code>%s</code>", locText(bind.Language, "Статус", "Status"), html.EscapeString(m.Status)))
	if m.Urgency != "" {
		sb.WriteString(fmt.Sprintf(" · %s: <b>%s</b>", locText(bind.Language, "Срочность", "Urgency"), html.EscapeString(m.Urgency)))
	}
	if m.AttachmentCount > 0 {
		sb.WriteString(fmt.Sprintf(" · 📎 %d", m.AttachmentCount))
	}
	if m.SuggestedAction != "" {
		sb.WriteString(fmt.Sprintf("\n💡 %s: %s", locText(bind.Language, "Анализ", "Analysis"), html.EscapeString(m.SuggestedAction)))
	}
	if m.Suspicious {
		sb.WriteString(fmt.Sprintf("\n⚠️ <b>%s</b>: %s", locText(bind.Language, "Подозрительное", "Suspicious"), html.EscapeString(m.SuspicionReason)))
	}
	if m.MeetingStart != "" {
		sb.WriteString(fmt.Sprintf("\n📅 %s: %s (%s)", locText(bind.Language, "Встреча", "Meeting"), html.EscapeString(m.MeetingTitle), html.EscapeString(m.MeetingStart)))
	}
	if m.BodyPreview != "" {
		sb.WriteString(fmt.Sprintf("\n\n<i>%s:</i>\n%s",
			locText(bind.Language, "Краткий фрагмент (полный текст — в приложении)", "Short snippet (full text in app)"),
			html.EscapeString(truncateTextRunes(m.BodyPreview, 240))))
	}
	if m.Draft != "" {
		sb.WriteString(fmt.Sprintf("\n\n✍️ <b>%s</b> (rev %d):\n%s", locText(bind.Language, "Черновик", "Draft"), m.Revision, html.EscapeString(truncateTextRunes(m.Draft, 1200))))
	}
	if m.Status == "send_unknown" {
		sb.WriteString("\n\n" + locText(bind.Language,
			"⚠️ Исход отправки неизвестен. Автоповтор запрещён — сверьте письмо в приложении AI Secretary.",
			"⚠️ Send outcome unknown. Auto-retry is disabled — reconcile in the AI Secretary app."))
	}

	var rows [][]TGInlineButton
	if m.Status == "pending" || m.Status == "draft_failed" || m.Status == "draft_ready" {
		if btn, ok := b.btn(ctx, bind, locText(bind.Language, "✍️ Подготовить черновик (AI)", "✍️ Generate draft (AI)"), "draft_req", map[string]any{"id": m.ID, "rev": m.Revision, "cat": backCat, "page": backPage}, 30*time.Minute); ok {
			rows = append(rows, []TGInlineButton{btn})
		}
	}
	if m.Status == "draft_ready" && strings.TrimSpace(m.Draft) != "" {
		if btn, ok := b.btn(ctx, bind, locText(bind.Language, "📤 Предпросмотр и отправка", "📤 Preview & Send"), "send_preview", map[string]any{"id": m.ID, "rev": m.Revision, "cat": backCat, "page": backPage}, 15*time.Minute); ok {
			rows = append(rows, []TGInlineButton{btn})
		}
	}
	if u := strings.TrimSpace(b.WebAppURL); strings.HasPrefix(u, "https://") {
		rows = append(rows, []TGInlineButton{{Text: locText(bind.Language, "🌐 Открыть в приложении", "🌐 Open in App"), URL: u}})
	}
	if nav := b.navRow(ctx, bind, "list", map[string]any{"cat": backCat, "page": backPage}); len(nav) > 0 {
		rows = append(rows, nav)
	}
	return b.sendOrEdit(ctx, bind.TelegramChatID, editMsgID, bind.Language, sb.String(), &TGInlineKeyboard{InlineKeyboard: rows})
}

func (b *BotHandler) sendPreviewForConfirm(ctx context.Context, bind BindingRef, id int64, backCat string, backPage int) error {
	prev, err := b.Core.PreviewSend(ctx, bind, id)
	if err != nil {
		if b.handleCoreAuthErr(ctx, bind, err) {
			return nil
		}
		kb := &TGInlineKeyboard{InlineKeyboard: [][]TGInlineButton{b.navRow(ctx, bind, "email_view", map[string]any{"id": id, "cat": backCat, "page": backPage})}}
		_, sendErr := b.Telegram.SendMessage(ctx, bind.TelegramChatID,
			locText(bind.Language, "⚠️ Не удалось подготовить предпросмотр (проверьте статус письма и аккаунт).", "⚠️ Cannot build send preview (check message status and mail account)."), kb)
		return sendErr
	}
	if len([]rune(prev.Draft+prev.Subject+prev.From+prev.To)) > 3500 {
		kb := &TGInlineKeyboard{InlineKeyboard: [][]TGInlineButton{b.navRow(ctx, bind, "email_view", map[string]any{"id": id, "cat": backCat, "page": backPage})}}
		_, err := b.Telegram.SendMessage(ctx, bind.TelegramChatID, locText(bind.Language, "Длинный ответ. Проверьте его целиком в приложении.", "Review this long reply in the app."), kb)
		return err
	}
	// Store the Core-signed preview_token in a short-lived one-time callback token bound to this binding & TG user!
	confirmTok := b.issueToken(ctx, bind, "send_confirm", map[string]any{
		"id":            prev.MessageID,
		"rev":           prev.Revision,
		"preview_token": prev.Token,
		"cat":           backCat,
		"page":          backPage,
	}, 5*time.Minute)
	if confirmTok == "" {
		_, err := b.Telegram.SendMessage(ctx, bind.TelegramChatID,
			locText(bind.Language, "⚠️ Не удалось подготовить кнопку подтверждения. Попробуйте снова.", "⚠️ Could not create confirmation button. Please try again."),
			b.homeOnlyKeyboard(ctx, bind))
		return err
	}
	cancelBtn, hasCancel := b.btn(ctx, bind, locText(bind.Language, "❌ Отмена", "❌ Cancel"), "cancel_send", map[string]any{"confirm": confirmTok, "id": prev.MessageID, "cat": backCat, "page": backPage}, 15*time.Minute)

	text := locText(bind.Language,
		fmt.Sprintf("📤 <b>Подтверждение отправки</b> (rev %d)\nОт: %s\nКому: %s\nТема: %s\n\n%s\n\nОтправить это письмо?",
			prev.Revision, html.EscapeString(prev.From), html.EscapeString(prev.To), html.EscapeString(prev.Subject), html.EscapeString(prev.Draft)),
		fmt.Sprintf("📤 <b>Confirm Reply Send</b> (rev %d)\nFrom: %s\nTo: %s\nSubject: %s\n\n%s\n\nSend this reply?",
			prev.Revision, html.EscapeString(prev.From), html.EscapeString(prev.To), html.EscapeString(prev.Subject), html.EscapeString(prev.Draft)),
	)
	actionRow := []TGInlineButton{{Text: locText(bind.Language, "✅ Подтвердить отправку", "✅ Confirm send"), CallbackData: confirmTok}}
	if hasCancel {
		actionRow = append(actionRow, cancelBtn)
	}
	rows := [][]TGInlineButton{actionRow}
	if nav := b.navRow(ctx, bind, "email_view", map[string]any{"id": prev.MessageID, "cat": backCat, "page": backPage}); len(nav) > 0 {
		rows = append(rows, nav)
	}
	_, err = b.Telegram.SendMessage(ctx, bind.TelegramChatID, safeHTMLMessage(text, bind.Language), &TGInlineKeyboard{InlineKeyboard: rows})
	return err
}

func (b *BotHandler) sendCalendar(ctx context.Context, bind BindingRef, days, pageIdx int, editMsgID int64) error {
	if days <= 0 {
		days = 7
	}
	if days > 14 {
		days = 14
	}
	if pageIdx < 0 {
		pageIdx = 0
	}
	cal, err := b.Core.ListCalendar(ctx, bind, days)
	if err != nil {
		if b.handleCoreAuthErr(ctx, bind, err) {
			return nil
		}
		return b.sendCoreUnavailable(ctx, bind, editMsgID, "calendar", map[string]any{"days": days, "page": pageIdx})
	}
	total := len(cal.Events)
	totalPages := (total + calendarPageSize - 1) / calendarPageSize
	if totalPages == 0 {
		totalPages = 1
	}
	if pageIdx >= totalPages {
		pageIdx = totalPages - 1
	}
	st := b.loadNavState(ctx, bind.BindingID)
	st.CalDays = days
	st.CalPage = pageIdx
	b.saveNavState(ctx, bind.BindingID, st)

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("📅 <b>%s</b> (%s · %s %d/%d)\n",
		locText(bind.Language, fmt.Sprintf("Ближайшие события (%d дн.)", days), fmt.Sprintf("Upcoming events (%dd)", days)),
		html.EscapeString(cal.Timezone), locText(bind.Language, "стр.", "p."), pageIdx+1, totalPages))
	if total == 0 {
		sb.WriteString(locText(bind.Language, "\nСобытий за выбранный период не запланировано.", "\nNo events scheduled for this period."))
	} else {
		start := pageIdx * calendarPageSize
		end := min(start+calendarPageSize, total)
		for _, ev := range cal.Events[start:end] {
			sb.WriteString(fmt.Sprintf("\n• <b>%s</b>\n  %s — %s",
				html.EscapeString(truncateTextRunes(ev.Title, 100)),
				html.EscapeString(ev.Start), html.EscapeString(ev.End)))
		}
	}

	var rows [][]TGInlineButton
	var rangeRow []TGInlineButton
	for _, d := range []int{1, 7, 14} {
		lbl := locText(bind.Language, fmt.Sprintf("%d дн.", d), fmt.Sprintf("%dd", d))
		if d == days {
			lbl = "• " + lbl + " •"
		}
		rangeRow = b.addBtn(ctx, rangeRow, bind, lbl, "calendar", map[string]any{"days": d, "page": 0}, 2*time.Hour)
	}
	if len(rangeRow) > 0 {
		rows = append(rows, rangeRow)
	}
	var pageRow []TGInlineButton
	if pageIdx > 0 {
		pageRow = b.addBtn(ctx, pageRow, bind, locText(bind.Language, fmt.Sprintf("⬅️ Стр. %d", pageIdx), fmt.Sprintf("⬅️ Page %d", pageIdx)), "calendar", map[string]any{"days": days, "page": pageIdx - 1}, 2*time.Hour)
	}
	if pageIdx+1 < totalPages {
		pageRow = b.addBtn(ctx, pageRow, bind, locText(bind.Language, fmt.Sprintf("Стр. %d ➡️", pageIdx+2), fmt.Sprintf("Page %d ➡️", pageIdx+2)), "calendar", map[string]any{"days": days, "page": pageIdx + 1}, 2*time.Hour)
	}
	if len(pageRow) > 0 {
		rows = append(rows, pageRow)
	}
	backAction := "menu"
	backPayload := map[string]any{}
	if pageIdx > 0 {
		backAction = "calendar"
		backPayload = map[string]any{"days": days, "page": pageIdx - 1}
	}
	if nav := b.navRow(ctx, bind, backAction, backPayload); len(nav) > 0 {
		rows = append(rows, nav)
	}
	return b.sendOrEdit(ctx, bind.TelegramChatID, editMsgID, bind.Language, sb.String(), &TGInlineKeyboard{InlineKeyboard: rows})
}

func (b *BotHandler) sendTodaySummary(ctx context.Context, bind BindingRef, editMsgID int64) error {
	cctx, ok, err := b.verifyLiveBinding(ctx, &bind)
	if err != nil {
		return b.sendCoreUnavailable(ctx, bind, editMsgID, "today", map[string]any{})
	}
	if !ok {
		return nil
	}
	cal, calErr := b.Core.ListCalendar(ctx, bind, 1)
	var sb strings.Builder
	sb.WriteString(locText(cctx.Language, "☀️ <b>Сводка на сегодня</b>\n", "☀️ <b>Today's Briefing</b>\n"))
	sb.WriteString(locText(cctx.Language,
		fmt.Sprintf("📥 Ждут решения: <b>%d</b> · 🔴 Срочные: <b>%d</b> · ✍️ Черновики: <b>%d</b>", cctx.Counts.Waiting, cctx.Counts.Urgent, cctx.Counts.Drafts),
		fmt.Sprintf("📥 Waiting: <b>%d</b> · 🔴 Urgent: <b>%d</b> · ✍️ Drafts: <b>%d</b>", cctx.Counts.Waiting, cctx.Counts.Urgent, cctx.Counts.Drafts)))
	if cctx.Counts.SendUnknown > 0 || cctx.Counts.CalendarUnknown > 0 {
		sb.WriteString(locText(cctx.Language,
			fmt.Sprintf("\n⚠️ Требуют сверки: почта=%d, календарь=%d (откройте приложение)", cctx.Counts.SendUnknown, cctx.Counts.CalendarUnknown),
			fmt.Sprintf("\n⚠️ Needs reconciliation: mail=%d, calendar=%d (open app)", cctx.Counts.SendUnknown, cctx.Counts.CalendarUnknown)))
	}
	if calErr == nil {
		sb.WriteString(fmt.Sprintf("\n\n📅 %s: %d", locText(cctx.Language, "Встреч сегодня", "Events today"), len(cal.Events)))
		for i, ev := range cal.Events {
			if i >= 10 {
				sb.WriteString(fmt.Sprintf("\n… %s (%d)", locText(cctx.Language, "ещё событий", "more events"), len(cal.Events)-i))
				break
			}
			sb.WriteString(fmt.Sprintf("\n• %s — <b>%s</b>", html.EscapeString(ev.Start), html.EscapeString(truncateTextRunes(ev.Title, 80))))
		}
	} else {
		sb.WriteString("\n\n" + locText(cctx.Language, "📅 Календарь временно недоступен.", "📅 Calendar temporarily unavailable."))
	}
	var rows [][]TGInlineButton
	r1 := b.addBtn(ctx, nil, bind, locText(cctx.Language, "📥 Входящие", "📥 Inbox"), "list", map[string]any{"cat": "waiting", "page": 0}, 2*time.Hour)
	r1 = b.addBtn(ctx, r1, bind, locText(cctx.Language, "📅 Календарь", "📅 Calendar"), "calendar", map[string]any{"days": 7, "page": 0}, 2*time.Hour)
	if len(r1) > 0 {
		rows = append(rows, r1)
	}
	if nav := b.navRow(ctx, bind, "menu", map[string]any{}); len(nav) > 0 {
		rows = append(rows, nav)
	}
	return b.sendOrEdit(ctx, bind.TelegramChatID, editMsgID, cctx.Language, sb.String(), &TGInlineKeyboard{InlineKeyboard: rows})
}

func (b *BotHandler) sendStatus(ctx context.Context, bind BindingRef, editMsgID int64) error {
	cctx, ok, err := b.verifyLiveBinding(ctx, &bind)
	if err != nil {
		return b.sendCoreUnavailable(ctx, bind, editMsgID, "status", map[string]any{})
	}
	if !ok {
		return nil
	}
	// Minimal safe status — never expose proxy URLs, keys, or internal diagnostics.
	text := locText(cctx.Language,
		fmt.Sprintf("🟢 <b>AI Secretary %s</b>\nАккаунт: <code>%s</code>\nЧасовой пояс: %s\nПочтовые ящики: %d (активных: %d)\nУведомления: %s",
			html.EscapeString(cctx.CoreVersion), html.EscapeString(cctx.OwnerLogin), html.EscapeString(cctx.Timezone),
			cctx.AccountsSummary.Total, cctx.AccountsSummary.Enabled, boolLabel(cctx.Language, cctx.Notifications.Enabled)),
		fmt.Sprintf("🟢 <b>AI Secretary %s</b>\nAccount: <code>%s</code>\nTimezone: %s\nMail accounts: %d (enabled: %d)\nNotifications: %s",
			html.EscapeString(cctx.CoreVersion), html.EscapeString(cctx.OwnerLogin), html.EscapeString(cctx.Timezone),
			cctx.AccountsSummary.Total, cctx.AccountsSummary.Enabled, boolLabel(cctx.Language, cctx.Notifications.Enabled)),
	)
	var rows [][]TGInlineButton
	if btn, ok := b.btn(ctx, bind, locText(cctx.Language, "🔄 Обновить", "🔄 Refresh"), "status", map[string]any{}, 2*time.Hour); ok {
		rows = append(rows, []TGInlineButton{btn})
	}
	if nav := b.navRow(ctx, bind, "menu", map[string]any{}); len(nav) > 0 {
		rows = append(rows, nav)
	}
	return b.sendOrEdit(ctx, bind.TelegramChatID, editMsgID, cctx.Language, text, &TGInlineKeyboard{InlineKeyboard: rows})
}

func boolLabel(lang string, v bool) string {
	if v {
		return locText(lang, "вкл", "on")
	}
	return locText(lang, "выкл", "off")
}

func (b *BotHandler) sendSettings(ctx context.Context, bind BindingRef, editMsgID int64, notice string) error {
	cctx, ok, err := b.verifyLiveBinding(ctx, &bind)
	if err != nil {
		return b.sendCoreUnavailable(ctx, bind, editMsgID, "settings", map[string]any{})
	}
	if !ok {
		return nil
	}
	n := cctx.Notifications
	text := locText(cctx.Language,
		fmt.Sprintf("🔔 <b>Настройки уведомлений</b>\n• Включены: <b>%s</b>\n• Только срочные: <b>%s</b>\n• Тихие часы (%s–%s, %s): <b>%s</b>",
			boolLabel(cctx.Language, n.Enabled), boolLabel(cctx.Language, n.UrgentOnly),
			html.EscapeString(n.QuietHoursStart), html.EscapeString(n.QuietHoursEnd), html.EscapeString(cctx.Timezone),
			boolLabel(cctx.Language, n.QuietHoursEnabled)),
		fmt.Sprintf("🔔 <b>Notification Settings</b>\n• Enabled: <b>%s</b>\n• Urgent only: <b>%s</b>\n• Quiet hours (%s–%s, %s): <b>%s</b>",
			boolLabel(cctx.Language, n.Enabled), boolLabel(cctx.Language, n.UrgentOnly),
			html.EscapeString(n.QuietHoursStart), html.EscapeString(n.QuietHoursEnd), html.EscapeString(cctx.Timezone),
			boolLabel(cctx.Language, n.QuietHoursEnabled)),
	)
	if notice != "" {
		text += "\n\nℹ️ " + html.EscapeString(notice)
	}
	var rows [][]TGInlineButton
	if btn, ok := b.btn(ctx, bind, locText(cctx.Language, "🔔 Переключить уведомления", "🔔 Toggle notifications"), "toggle_notif", map[string]any{"field": "enabled", "val": !n.Enabled, "ver": cctx.SettingsVersion}, 30*time.Minute); ok {
		rows = append(rows, []TGInlineButton{btn})
	}
	if btn, ok := b.btn(ctx, bind, locText(cctx.Language, "🔴 Переключить «Только срочные»", "🔴 Toggle Urgent Only"), "toggle_notif", map[string]any{"field": "urgent_only", "val": !n.UrgentOnly, "ver": cctx.SettingsVersion}, 30*time.Minute); ok {
		rows = append(rows, []TGInlineButton{btn})
	}
	if btn, ok := b.btn(ctx, bind, locText(cctx.Language, "🌙 Переключить «Тихие часы»", "🌙 Toggle Quiet Hours"), "toggle_notif", map[string]any{"field": "quiet_hours", "val": !n.QuietHoursEnabled, "ver": cctx.SettingsVersion}, 30*time.Minute); ok {
		rows = append(rows, []TGInlineButton{btn})
	}
	if nav := b.navRow(ctx, bind, "menu", map[string]any{}); len(nav) > 0 {
		rows = append(rows, nav)
	}
	return b.sendOrEdit(ctx, bind.TelegramChatID, editMsgID, cctx.Language, text, &TGInlineKeyboard{InlineKeyboard: rows})
}

func (b *BotHandler) sendUnlinkPrompt(ctx context.Context, bind BindingRef, editMsgID int64) error {
	if _, ok, err := b.verifyLiveBinding(ctx, &bind); err != nil {
		return b.sendCoreUnavailable(ctx, bind, editMsgID, "menu", map[string]any{})
	} else if !ok {
		return nil
	}
	var rows [][]TGInlineButton
	if btn, ok := b.btn(ctx, bind, locText(bind.Language, "🔌 Подтвердить отключение", "🔌 Confirm unlink"), "unlink_confirm", map[string]any{}, 10*time.Minute); ok {
		rows = append(rows, []TGInlineButton{btn})
	}
	if nav := b.navRow(ctx, bind, "menu", map[string]any{}); len(nav) > 0 {
		rows = append(rows, nav)
	}
	return b.sendOrEdit(ctx, bind.TelegramChatID, editMsgID, bind.Language,
		locText(bind.Language, "Отключить Telegram от вашего AI Secretary?", "Disconnect Telegram from your AI Secretary?"),
		&TGInlineKeyboard{InlineKeyboard: rows})
}

func (b *BotHandler) handleCallback(ctx context.Context, cq *TGCallbackQuery) error {
	if cq.From.IsBot || cq.From.ID <= 0 || cq.Message == nil || strings.ToLower(cq.Message.Chat.Type) != "private" || cq.From.ID != cq.Message.Chat.ID {
		_ = b.Telegram.AnswerCallbackQuery(ctx, cq.ID, "Private chat only.", true)
		return nil
	}
	bind, linked, err := b.lookupBinding(ctx, cq.From.ID, cq.Message.Chat.ID)
	if err != nil || !linked {
		_ = b.Telegram.AnswerCallbackQuery(ctx, cq.ID, "Account not linked.", true)
		return nil
	}

	// Look up callback token strictly bound to (token, binding_id, telegram_user_id, telegram_chat_id).
	var action, payloadJSON string
	var expiresAt, consumedAt int64
	err = b.DB.QueryRowContext(ctx, `SELECT action, payload_json, expires_at, consumed_at
		FROM callback_tokens WHERE token=? AND binding_id=? AND telegram_user_id=? AND telegram_chat_id=?`,
		cq.Data, bind.BindingID, bind.TelegramUserID, bind.TelegramChatID).Scan(&action, &payloadJSON, &expiresAt, &consumedAt)
	if errors.Is(err, sql.ErrNoRows) || expiresAt <= b.now().Unix() || consumedAt != 0 {
		_ = b.Telegram.AnswerCallbackQuery(ctx, cq.ID,
			locText(bind.Language, "Кнопка устарела или уже использована. Откройте /start.", "This button expired or was already used. Open /start."), true)
		return nil
	}
	if err != nil {
		return err
	}

	var payload map[string]any
	_ = json.Unmarshal([]byte(payloadJSON), &payload)
	oneTime := action == "send_confirm" || action == "unlink_confirm" || action == "draft_req" || action == "cancel_send"
	if oneTime {
		res, err := b.DB.ExecContext(ctx, `UPDATE callback_tokens SET consumed_at=? WHERE token=? AND consumed_at=0`, b.now().Unix(), cq.Data)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			_ = b.Telegram.AnswerCallbackQuery(ctx, cq.ID,
				locText(bind.Language, "Команда уже выполнена.", "Action already processed."), true)
			return nil
		}
	}

	switch action {
	case "menu":
		_ = b.Telegram.AnswerCallbackQuery(ctx, cq.ID, "", false)
		return b.sendMainMenu(ctx, bind, cq.Message.MessageID)
	case "help":
		_ = b.Telegram.AnswerCallbackQuery(ctx, cq.ID, "", false)
		return b.sendHelp(ctx, bind, cq.Message.MessageID)
	case "status":
		_ = b.Telegram.AnswerCallbackQuery(ctx, cq.ID, "", false)
		return b.sendStatus(ctx, bind, cq.Message.MessageID)
	case "cancel_send":
		if _, ok, err := b.verifyLiveBinding(ctx, &bind); err != nil {
			_ = b.Telegram.AnswerCallbackQuery(ctx, cq.ID, locText(bind.Language, "Сервер недоступен.", "Core unavailable."), true)
			return b.sendCoreUnavailable(ctx, bind, 0, "menu", map[string]any{})
		} else if !ok {
			_ = b.Telegram.AnswerCallbackQuery(ctx, cq.ID, locText(bind.Language, "Привязка отозвана.", "Binding revoked."), true)
			return nil
		}
		_ = b.Telegram.AnswerCallbackQuery(ctx, cq.ID, "", false)
		token, _ := payload["confirm"].(string)
		res, err := b.DB.ExecContext(ctx, `UPDATE callback_tokens SET consumed_at=? WHERE token=? AND binding_id=? AND action='send_confirm' AND consumed_at=0`, b.now().Unix(), token, bind.BindingID)
		if err != nil {
			return err
		}
		msg := locText(bind.Language, "Подтверждение уже использовано. Проверьте статус письма.", "Already used. Check message status.")
		if n, _ := res.RowsAffected(); n == 1 {
			msg = locText(bind.Language, "Отправка отменена.", "Send cancelled.")
		}
		backID := int64(asFloat(payload["id"]))
		backCat, _ := payload["cat"].(string)
		backPage := int(asFloat(payload["page"]))
		var kb *TGInlineKeyboard
		if backID > 0 {
			kb = &TGInlineKeyboard{InlineKeyboard: [][]TGInlineButton{b.navRow(ctx, bind, "email_view", map[string]any{"id": backID, "cat": backCat, "page": backPage})}}
		} else {
			kb = b.homeOnlyKeyboard(ctx, bind)
		}
		_, err = b.Telegram.SendMessage(ctx, bind.TelegramChatID, msg, kb)
		return err
	case "list":
		_ = b.Telegram.AnswerCallbackQuery(ctx, cq.ID, "", false)
		cat, _ := payload["cat"].(string)
		cursor, _ := payload["cursor"].(string)
		pageIdx := int(asFloat(payload["page"]))
		return b.sendEmailList(ctx, bind, cat, pageIdx, cursor, cq.Message.MessageID)
	case "email_view":
		_ = b.Telegram.AnswerCallbackQuery(ctx, cq.ID, "", false)
		id := int64(asFloat(payload["id"]))
		backCat, _ := payload["cat"].(string)
		backPage := int(asFloat(payload["page"]))
		return b.sendEmailDetail(ctx, bind, id, backCat, backPage, cq.Message.MessageID)
	case "calendar":
		_ = b.Telegram.AnswerCallbackQuery(ctx, cq.ID, "", false)
		days := int(asFloat(payload["days"]))
		if days <= 0 {
			days = 7
		}
		pageIdx := int(asFloat(payload["page"]))
		return b.sendCalendar(ctx, bind, days, pageIdx, cq.Message.MessageID)
	case "today":
		_ = b.Telegram.AnswerCallbackQuery(ctx, cq.ID, "", false)
		return b.sendTodaySummary(ctx, bind, cq.Message.MessageID)
	case "settings":
		_ = b.Telegram.AnswerCallbackQuery(ctx, cq.ID, "", false)
		return b.sendSettings(ctx, bind, cq.Message.MessageID, "")
	case "toggle_notif":
		field, _ := payload["field"].(string)
		val, _ := payload["val"].(bool)
		ver := int64(asFloat(payload["ver"]))
		var enPtr, urgPtr, qhPtr *bool
		switch field {
		case "enabled":
			enPtr = &val
		case "urgent_only":
			urgPtr = &val
		case "quiet_hours":
			qhPtr = &val
		}
		notice := ""
		if _, _, err := b.Core.PatchNotifications(ctx, bind, ver, enPtr, urgPtr, qhPtr); err != nil {
			if b.handleCoreAuthErr(ctx, bind, err) {
				_ = b.Telegram.AnswerCallbackQuery(ctx, cq.ID, locText(bind.Language, "Привязка отозвана.", "Binding revoked."), true)
				return nil
			}
			var ce CoreAPIError
			if errors.As(err, &ce) && ce.Status == http.StatusConflict {
				notice = locText(bind.Language, "Настройки изменились в другом месте — показана актуальная версия.", "Settings changed elsewhere — showing latest version.")
				_ = b.Telegram.AnswerCallbackQuery(ctx, cq.ID, notice, true)
			} else {
				_ = b.Telegram.AnswerCallbackQuery(ctx, cq.ID, locText(bind.Language, "Не удалось обновить настройки.", "Failed to update settings."), true)
				return b.sendCoreUnavailable(ctx, bind, cq.Message.MessageID, "settings", map[string]any{})
			}
		} else {
			_ = b.Telegram.AnswerCallbackQuery(ctx, cq.ID, locText(bind.Language, "Сохранено", "Saved"), false)
		}
		return b.sendSettings(ctx, bind, cq.Message.MessageID, notice)
	case "draft_req":
		_ = b.Telegram.AnswerCallbackQuery(ctx, cq.ID, "", false)
		id := int64(asFloat(payload["id"]))
		backCat, _ := payload["cat"].(string)
		backPage := int(asFloat(payload["page"]))
		_, err := b.Core.RequestDraft(ctx, bind, id, "tg-draft-"+cq.Data)
		if err != nil {
			if b.handleCoreAuthErr(ctx, bind, err) {
				return nil
			}
			kb := &TGInlineKeyboard{InlineKeyboard: [][]TGInlineButton{b.navRow(ctx, bind, "email_view", map[string]any{"id": id, "cat": backCat, "page": backPage})}}
			_, _ = b.Telegram.SendMessage(ctx, bind.TelegramChatID,
				locText(bind.Language, "⚠️ Не удалось запросить черновик.", "⚠️ Failed to request draft."), kb)
			return nil
		}
		kb := &TGInlineKeyboard{InlineKeyboard: [][]TGInlineButton{b.navRow(ctx, bind, "email_view", map[string]any{"id": id, "cat": backCat, "page": backPage})}}
		_, err = b.Telegram.SendMessage(ctx, bind.TelegramChatID,
			locText(bind.Language, "⏳ Генерация черновика поставлена в очередь. Вы получите уведомление, когда он будет готов.", "⏳ Draft generation queued. You will be notified when ready."), kb)
		return err
	case "send_preview":
		_ = b.Telegram.AnswerCallbackQuery(ctx, cq.ID, "", false)
		id := int64(asFloat(payload["id"]))
		backCat, _ := payload["cat"].(string)
		backPage := int(asFloat(payload["page"]))
		return b.sendPreviewForConfirm(ctx, bind, id, backCat, backPage)
	case "send_confirm":
		_ = b.Telegram.AnswerCallbackQuery(ctx, cq.ID, "", false)
		id := int64(asFloat(payload["id"]))
		backCat, _ := payload["cat"].(string)
		backPage := int(asFloat(payload["page"]))
		prevTok, _ := payload["preview_token"].(string)
		_, err := b.Core.ConfirmSend(ctx, bind, id, prevTok, "tg-send-"+cq.Data)
		if err != nil {
			if b.handleCoreAuthErr(ctx, bind, err) {
				return nil
			}
			kb := &TGInlineKeyboard{InlineKeyboard: [][]TGInlineButton{b.navRow(ctx, bind, "email_view", map[string]any{"id": id, "cat": backCat, "page": backPage})}}
			var ce CoreAPIError
			if errors.As(err, &ce) && ce.Status == http.StatusConflict {
				_, _ = b.Telegram.SendMessage(ctx, bind.TelegramChatID,
					locText(bind.Language, "⚠️ Черновик изменился или предпросмотр устарел. Откройте письмо заново для нового подтверждения.", "⚠️ Draft changed or preview expired. Re-open the email for a fresh confirmation."), kb)
				return nil
			}
			_, _ = b.Telegram.SendMessage(ctx, bind.TelegramChatID,
				locText(bind.Language, "⚠️ Не удалось поставить письмо в очередь отправки.", "⚠️ Failed to enqueue reply send."), kb)
			return nil
		}
		kb := &TGInlineKeyboard{InlineKeyboard: [][]TGInlineButton{b.navRow(ctx, bind, "list", map[string]any{"cat": backCat, "page": backPage})}}
		_, err = b.Telegram.SendMessage(ctx, bind.TelegramChatID,
			locText(bind.Language, "✅ Отправка подтверждена и поставлена в защищённую очередь Core.", "✅ Send confirmed and queued in Core."), kb)
		return err
	case "unlink_confirm":
		_ = b.Telegram.AnswerCallbackQuery(ctx, cq.ID, "", false)
		if err := b.Core.RevokeBinding(ctx, bind); err != nil {
			if !isCoreUnauthorized(err) {
				return b.sendCoreUnavailable(ctx, bind, cq.Message.MessageID, "menu", map[string]any{})
			}
		}
		b.deactivateLocalBinding(ctx, bind.BindingID)
		_, err := b.Telegram.SendMessage(ctx, bind.TelegramChatID,
			locText(bind.Language, "🔌 Telegram отключён от AI Secretary. Устаревшие команды заблокированы.", "🔌 Telegram disconnected from AI Secretary. Old commands are now blocked."),
			b.webAppKeyboard(bind.Language, ""))
		return err
	default:
		_ = b.Telegram.AnswerCallbackQuery(ctx, cq.ID, locText(bind.Language, "Неизвестное действие.", "Unknown action."), true)
		return nil
	}
}

func asFloat(v any) float64 {
	if f, ok := v.(float64); ok {
		return f
	}
	return 0
}
