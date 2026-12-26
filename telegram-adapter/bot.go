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
)

type BotHandler struct {
	DB          *sql.DB
	Core        *CoreClient
	Telegram    *TelegramClient
	BotUsername string
	WebAppURL   string
	Now         func() time.Time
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

// HandleUpdate atomically deduplicates update_id and enforces strict private-chat boundaries.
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

	// Persistent update_id deduplication.
	res, err := b.DB.ExecContext(ctx, `INSERT OR IGNORE INTO telegram_updates(update_id, chat_id, user_id, kind, status, processed_at) VALUES(?, ?, ?, ?, 'processed', ?)`,
		u.UpdateID, chatID, userID, kind, b.now().Unix())
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil // Duplicate update_id — ignore safely!
	}

	if u.Message != nil {
		return b.handleMessage(ctx, u.Message)
	}
	if u.CallbackQuery != nil {
		return b.handleCallback(ctx, u.CallbackQuery)
	}
	return nil
}

func (b *BotHandler) handleMessage(ctx context.Context, msg *TGMessage) error {
	if msg.From == nil || msg.From.IsBot {
		return nil
	}
	// Strict private-chat-only policy: never allow group, supergroup, or channel control!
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

	// Validate binding live against Core for commands.
	switch cmd {
	case "/start":
		return b.sendMainMenu(ctx, bind)
	case "/help":
		return b.sendHelp(ctx, bind)
	case "/inbox":
		return b.sendEmailList(ctx, bind, "waiting", "", 0)
	case "/urgent":
		return b.sendEmailList(ctx, bind, "urgent", "", 0)
	case "/drafts":
		return b.sendEmailList(ctx, bind, "drafts", "", 0)
	case "/calendar":
		return b.sendCalendar(ctx, bind, 7)
	case "/today":
		return b.sendTodaySummary(ctx, bind)
	case "/status":
		return b.sendStatus(ctx, bind)
	case "/settings":
		return b.sendSettings(ctx, bind, 0)
	case "/unlink":
		return b.sendUnlinkPrompt(ctx, bind)
	default:
		return b.sendMainMenu(ctx, bind)
	}
}

func (b *BotHandler) sendUnlinkedHelp(ctx context.Context, chatID int64) error {
	_, err := b.Telegram.SendMessage(ctx, chatID,
		"📖 <b>AI Secretary</b>\nДля начала подключите свой аккаунт в разделе <b>Настройки → Telegram</b> приложения AI Secretary и отправьте одноразовую ссылку.\n\n"+
			"Open <b>Settings → Telegram</b> in AI Secretary to generate a one-time link code.",
		b.webAppKeyboard("ru", ""))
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
	_, err = b.Telegram.SendMessage(ctx, tgChatID, greeting, b.mainMenuKeyboard(ctx, bind, bind.WebAppURL))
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
		nil)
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
	rows := [][]TGInlineButton{
		{
			{Text: locText(lang, "📥 Входящие", "📥 Inbox"), CallbackData: b.issueToken(ctx, bind, "list", map[string]any{"cat": "waiting"}, 2*time.Hour)},
			{Text: locText(lang, "🔴 Срочные", "🔴 Urgent"), CallbackData: b.issueToken(ctx, bind, "list", map[string]any{"cat": "urgent"}, 2*time.Hour)},
		},
		{
			{Text: locText(lang, "✍️ Черновики", "✍️ Drafts"), CallbackData: b.issueToken(ctx, bind, "list", map[string]any{"cat": "drafts"}, 2*time.Hour)},
			{Text: locText(lang, "📅 Календарь", "📅 Calendar"), CallbackData: b.issueToken(ctx, bind, "calendar", map[string]any{"days": 7}, 2*time.Hour)},
		},
		{
			{Text: locText(lang, "☀️ Сегодня", "☀️ Today"), CallbackData: b.issueToken(ctx, bind, "today", map[string]any{}, 2*time.Hour)},
			{Text: locText(lang, "🔔 Уведомления", "🔔 Notifications"), CallbackData: b.issueToken(ctx, bind, "settings", map[string]any{}, 2*time.Hour)},
		},
	}
	if u := strings.TrimSpace(appURL); strings.HasPrefix(u, "https://") {
		rows = append(rows, []TGInlineButton{{Text: locText(lang, "🌐 Открыть приложение", "🌐 Open App"), URL: u}})
	} else if u := strings.TrimSpace(b.WebAppURL); strings.HasPrefix(u, "https://") {
		rows = append(rows, []TGInlineButton{{Text: locText(lang, "🌐 Открыть приложение", "🌐 Open App"), URL: u}})
	}
	return &TGInlineKeyboard{InlineKeyboard: rows}
}

func (b *BotHandler) sendMainMenu(ctx context.Context, bind BindingRef) error {
	cctx, err := b.Core.GetContext(ctx, bind)
	if err != nil {
		if b.handleCoreAuthErr(ctx, bind, err) {
			return nil
		}
		_, sendErr := b.Telegram.SendMessage(ctx, bind.TelegramChatID, locText(bind.Language, "⚠️ Core временно недоступен.", "⚠️ Core is temporarily unavailable."), nil)
		return sendErr
	}
	bind.Language = cctx.Language
	bind.Timezone = cctx.Timezone
	text := locText(cctx.Language,
		fmt.Sprintf("🤖 <b>AI Secretary</b> (%s)\nЖдут решения: <b>%d</b> · Срочные: <b>%d</b> · Черновики: <b>%d</b>",
			html.EscapeString(cctx.OwnerLogin), cctx.Counts.Waiting, cctx.Counts.Urgent, cctx.Counts.Drafts),
		fmt.Sprintf("🤖 <b>AI Secretary</b> (%s)\nWaiting: <b>%d</b> · Urgent: <b>%d</b> · Drafts: <b>%d</b>",
			html.EscapeString(cctx.OwnerLogin), cctx.Counts.Waiting, cctx.Counts.Urgent, cctx.Counts.Drafts),
	)
	_, err = b.Telegram.SendMessage(ctx, bind.TelegramChatID, text, b.mainMenuKeyboard(ctx, bind, cctx.WebAppURL))
	return err
}

func (b *BotHandler) sendHelp(ctx context.Context, bind BindingRef) error {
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
	_, err := b.Telegram.SendMessage(ctx, bind.TelegramChatID, text, nil)
	return err
}

func (b *BotHandler) sendEmailList(ctx context.Context, bind BindingRef, category, cursor string, editMsgID int64) error {
	page, err := b.Core.ListEmails(ctx, bind, category, cursor, 5)
	if err != nil {
		if b.handleCoreAuthErr(ctx, bind, err) {
			return nil
		}
		_, sendErr := b.Telegram.SendMessage(ctx, bind.TelegramChatID, locText(bind.Language, "⚠️ Не удалось загрузить письма.", "⚠️ Failed to load emails."), nil)
		return sendErr
	}
	title := map[string][2]string{
		"waiting": {"📥 Входящие (ждут решения)", "📥 Inbox (waiting)"},
		"urgent":  {"🔴 Срочные письма", "🔴 Urgent emails"},
		"drafts":  {"✍️ Черновики", "✍️ Drafts"},
	}[category]
	if title[0] == "" {
		title = [2]string{"📥 Письма", "📥 Emails"}
	}
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("<b>%s</b> (%d)\n", locText(bind.Language, title[0], title[1]), page.TotalMatching))
	var rows [][]TGInlineButton
	if len(page.Items) == 0 {
		sb.WriteString(locText(bind.Language, "\nСписок пуст.", "\nNo messages."))
	}
	for i, m := range page.Items {
		urg := ""
		if strings.EqualFold(m.Urgency, "высокая") || strings.EqualFold(m.Urgency, "high") {
			urg = "🔴 "
		}
		if m.Suspicious {
			urg = "⚠️ "
		}
		sb.WriteString(fmt.Sprintf("\n%d. %s<b>%s</b>\n    %s · <i>%s</i>",
			i+1, urg, html.EscapeString(m.Subject), html.EscapeString(m.From), html.EscapeString(m.Status)))
		if m.SuggestedAction != "" {
			sb.WriteString("\n    💡 " + html.EscapeString(m.SuggestedAction))
		}
		tok := b.issueToken(ctx, bind, "email_view", map[string]any{"id": m.ID}, 2*time.Hour)
		label := fmt.Sprintf("#%d: %s", i+1, m.Subject)
		if len([]rune(label)) > 36 {
			label = string([]rune(label)[:35]) + "…"
		}
		rows = append(rows, []TGInlineButton{{Text: label, CallbackData: tok}})
	}
	if page.HasMore && page.NextCursor != "" {
		nextTok := b.issueToken(ctx, bind, "list", map[string]any{"cat": category, "cursor": page.NextCursor}, 2*time.Hour)
		rows = append(rows, []TGInlineButton{{Text: locText(bind.Language, "➡️ Следующая страница", "➡️ Next page"), CallbackData: nextTok}})
	}
	kb := &TGInlineKeyboard{InlineKeyboard: rows}
	if editMsgID > 0 {
		return b.Telegram.EditMessageText(ctx, bind.TelegramChatID, editMsgID, sb.String(), kb)
	}
	_, err = b.Telegram.SendMessage(ctx, bind.TelegramChatID, sb.String(), kb)
	return err
}

func (b *BotHandler) sendEmailDetail(ctx context.Context, bind BindingRef, id int64, editMsgID int64) error {
	m, err := b.Core.GetEmail(ctx, bind, id)
	if err != nil {
		if b.handleCoreAuthErr(ctx, bind, err) {
			return nil
		}
		_, sendErr := b.Telegram.SendMessage(ctx, bind.TelegramChatID, locText(bind.Language, "Письмо не найдено.", "Email not found."), nil)
		return sendErr
	}
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("📧 <b>%s</b>\n", html.EscapeString(m.Subject)))
	sb.WriteString(fmt.Sprintf("%s: %s\n", locText(bind.Language, "От", "From"), html.EscapeString(m.From)))
	sb.WriteString(fmt.Sprintf("%s: <code>%s</code>", locText(bind.Language, "Статус", "Status"), html.EscapeString(m.Status)))
	if m.Urgency != "" {
		sb.WriteString(fmt.Sprintf(" · %s: <b>%s</b>", locText(bind.Language, "Срочность", "Urgency"), html.EscapeString(m.Urgency)))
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
		sb.WriteString("\n\n" + html.EscapeString(m.BodyPreview))
	}
	if m.Draft != "" {
		sb.WriteString(fmt.Sprintf("\n\n✍️ <b>%s</b> (rev %d):\n%s", locText(bind.Language, "Черновик", "Draft"), m.Revision, html.EscapeString(m.Draft)))
	}
	if m.Status == "send_unknown" {
		sb.WriteString("\n\n" + locText(bind.Language,
			"⚠️ Исход отправки неизвестен. Автоповтор запрещён — сверьте письмо в приложении AI Secretary.",
			"⚠️ Send outcome unknown. Auto-retry is disabled — reconcile in the AI Secretary app."))
	}

	var rows [][]TGInlineButton
	if m.Status == "pending" || m.Status == "draft_failed" || m.Status == "draft_ready" {
		draftTok := b.issueToken(ctx, bind, "draft_req", map[string]any{"id": m.ID, "rev": m.Revision}, 30*time.Minute)
		rows = append(rows, []TGInlineButton{{
			Text:         locText(bind.Language, "✍️ Подготовить черновик (AI)", "✍️ Generate draft (AI)"),
			CallbackData: draftTok,
		}})
	}
	if m.Status == "draft_ready" && strings.TrimSpace(m.Draft) != "" {
		prevTok := b.issueToken(ctx, bind, "send_preview", map[string]any{"id": m.ID, "rev": m.Revision}, 15*time.Minute)
		rows = append(rows, []TGInlineButton{{
			Text:         locText(bind.Language, "📤 Предпросмотр и отправка", "📤 Preview & Send"),
			CallbackData: prevTok,
		}})
	}
	if u := strings.TrimSpace(b.WebAppURL); strings.HasPrefix(u, "https://") {
		rows = append(rows, []TGInlineButton{{Text: locText(bind.Language, "🌐 Редактировать в приложении", "🌐 Edit in App"), URL: u}})
	}
	kb := &TGInlineKeyboard{InlineKeyboard: rows}
	if editMsgID > 0 {
		return b.Telegram.EditMessageText(ctx, bind.TelegramChatID, editMsgID, sb.String(), kb)
	}
	_, err = b.Telegram.SendMessage(ctx, bind.TelegramChatID, sb.String(), kb)
	return err
}

func (b *BotHandler) sendPreviewForConfirm(ctx context.Context, bind BindingRef, id int64) error {
	prev, err := b.Core.PreviewSend(ctx, bind, id)
	if err != nil {
		if b.handleCoreAuthErr(ctx, bind, err) {
			return nil
		}
		_, sendErr := b.Telegram.SendMessage(ctx, bind.TelegramChatID,
			locText(bind.Language, "⚠️ Не удалось подготовить предпросмотр (проверьте статус письма и аккаунт).", "⚠️ Cannot build send preview (check message status and mail account)."), nil)
		return sendErr
	}
	if len([]rune(prev.Draft+prev.Subject+prev.From+prev.To)) > 3500 {
		_, err := b.Telegram.SendMessage(ctx, bind.TelegramChatID, locText(bind.Language, "Длинный ответ. Проверьте его целиком в приложении.", "Review this long reply in the app."), nil)
		return err
	}
	// Store the Core-signed preview_token in a short-lived one-time callback token bound to this binding & TG user!
	confirmTok := b.issueToken(ctx, bind, "send_confirm", map[string]any{
		"id":            prev.MessageID,
		"rev":           prev.Revision,
		"preview_token": prev.Token,
	}, 5*time.Minute)
	cancelTok := b.issueToken(ctx, bind, "cancel_send", map[string]any{"confirm": confirmTok}, 15*time.Minute)

	text := locText(bind.Language,
		fmt.Sprintf("📤 <b>Подтверждение отправки</b> (rev %d)\nОт: %s\nКому: %s\nТема: %s\n\n%s\n\nОтправить это письмо?",
			prev.Revision, html.EscapeString(prev.From), html.EscapeString(prev.To), html.EscapeString(prev.Subject), html.EscapeString(prev.Draft)),
		fmt.Sprintf("📤 <b>Confirm Reply Send</b> (rev %d)\nFrom: %s\nTo: %s\nSubject: %s\n\n%s\n\nSend this reply?",
			prev.Revision, html.EscapeString(prev.From), html.EscapeString(prev.To), html.EscapeString(prev.Subject), html.EscapeString(prev.Draft)),
	)
	kb := &TGInlineKeyboard{
		InlineKeyboard: [][]TGInlineButton{
			{
				{Text: locText(bind.Language, "✅ Подтвердить отправку", "✅ Confirm send"), CallbackData: confirmTok},
				{Text: locText(bind.Language, "❌ Отмена", "❌ Cancel"), CallbackData: cancelTok},
			},
		},
	}
	_, err = b.Telegram.SendMessage(ctx, bind.TelegramChatID, text, kb)
	return err
}

func (b *BotHandler) sendCalendar(ctx context.Context, bind BindingRef, days int) error {
	cal, err := b.Core.ListCalendar(ctx, bind, days)
	if err != nil {
		if b.handleCoreAuthErr(ctx, bind, err) {
			return nil
		}
		_, sendErr := b.Telegram.SendMessage(ctx, bind.TelegramChatID, locText(bind.Language, "⚠️ Календарь временно недоступен.", "⚠️ Calendar is temporarily unavailable."), nil)
		return sendErr
	}
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("📅 <b>%s</b> (%s)\n", locText(bind.Language, fmt.Sprintf("Ближайшие события (%d дн.)", days), fmt.Sprintf("Upcoming events (%dd)", days)), html.EscapeString(cal.Timezone)))
	if len(cal.Events) == 0 {
		sb.WriteString(locText(bind.Language, "\nСобытий не запланировано.", "\nNo events scheduled."))
	}
	for _, ev := range cal.Events {
		sb.WriteString(fmt.Sprintf("\n• <b>%s</b>\n  %s — %s", html.EscapeString(ev.Title), html.EscapeString(ev.Start), html.EscapeString(ev.End)))
	}
	_, err = b.Telegram.SendMessage(ctx, bind.TelegramChatID, sb.String(), nil)
	return err
}

func (b *BotHandler) sendTodaySummary(ctx context.Context, bind BindingRef) error {
	cctx, err := b.Core.GetContext(ctx, bind)
	if err != nil {
		if b.handleCoreAuthErr(ctx, bind, err) {
			return nil
		}
		_, sendErr := b.Telegram.SendMessage(ctx, bind.TelegramChatID, locText(bind.Language, "⚠️ Core временно недоступен.", "⚠️ Core temporarily unavailable."), nil)
		return sendErr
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
		for _, ev := range cal.Events {
			sb.WriteString(fmt.Sprintf("\n• %s — <b>%s</b>", html.EscapeString(ev.Start), html.EscapeString(ev.Title)))
		}
	}
	_, err = b.Telegram.SendMessage(ctx, bind.TelegramChatID, sb.String(), b.mainMenuKeyboard(ctx, bind, cctx.WebAppURL))
	return err
}

func (b *BotHandler) sendStatus(ctx context.Context, bind BindingRef) error {
	cctx, err := b.Core.GetContext(ctx, bind)
	if err != nil {
		if b.handleCoreAuthErr(ctx, bind, err) {
			return nil
		}
		_, sendErr := b.Telegram.SendMessage(ctx, bind.TelegramChatID, locText(bind.Language, "⚠️ Core недоступен.", "⚠️ Core unavailable."), nil)
		return sendErr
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
	_, err = b.Telegram.SendMessage(ctx, bind.TelegramChatID, text, nil)
	return err
}

func boolLabel(lang string, v bool) string {
	if v {
		return locText(lang, "вкл", "on")
	}
	return locText(lang, "выкл", "off")
}

func (b *BotHandler) sendSettings(ctx context.Context, bind BindingRef, editMsgID int64) error {
	cctx, err := b.Core.GetContext(ctx, bind)
	if err != nil {
		if b.handleCoreAuthErr(ctx, bind, err) {
			return nil
		}
		_, sendErr := b.Telegram.SendMessage(ctx, bind.TelegramChatID, locText(bind.Language, "⚠️ Не удалось загрузить настройки.", "⚠️ Failed to load settings."), nil)
		return sendErr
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
	kb := &TGInlineKeyboard{
		InlineKeyboard: [][]TGInlineButton{
			{{
				Text:         locText(cctx.Language, "🔔 Переключить уведомления", "🔔 Toggle notifications"),
				CallbackData: b.issueToken(ctx, bind, "toggle_notif", map[string]any{"field": "enabled", "val": !n.Enabled, "ver": cctx.SettingsVersion}, 30*time.Minute),
			}},
			{{
				Text:         locText(cctx.Language, "🔴 Переключить «Только срочные»", "🔴 Toggle Urgent Only"),
				CallbackData: b.issueToken(ctx, bind, "toggle_notif", map[string]any{"field": "urgent_only", "val": !n.UrgentOnly, "ver": cctx.SettingsVersion}, 30*time.Minute),
			}},
			{{
				Text:         locText(cctx.Language, "🌙 Переключить «Тихие часы»", "🌙 Toggle Quiet Hours"),
				CallbackData: b.issueToken(ctx, bind, "toggle_notif", map[string]any{"field": "quiet_hours", "val": !n.QuietHoursEnabled, "ver": cctx.SettingsVersion}, 30*time.Minute),
			}},
		},
	}
	if editMsgID > 0 {
		return b.Telegram.EditMessageText(ctx, bind.TelegramChatID, editMsgID, text, kb)
	}
	_, err = b.Telegram.SendMessage(ctx, bind.TelegramChatID, text, kb)
	return err
}

func (b *BotHandler) sendUnlinkPrompt(ctx context.Context, bind BindingRef) error {
	tok := b.issueToken(ctx, bind, "unlink_confirm", map[string]any{}, 10*time.Minute)
	kb := &TGInlineKeyboard{
		InlineKeyboard: [][]TGInlineButton{
			{{Text: locText(bind.Language, "🔌 Подтвердить отключение", "🔌 Confirm unlink"), CallbackData: tok}},
		},
	}
	_, err := b.Telegram.SendMessage(ctx, bind.TelegramChatID,
		locText(bind.Language, "Отключить Telegram от вашего AI Secretary?", "Disconnect Telegram from your AI Secretary?"), kb)
	return err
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
			locText(bind.Language, "Кнопка устарела или уже использована.", "This button expired or was already used."), true)
		return nil
	}
	if err != nil {
		return err
	}

	var payload map[string]any
	_ = json.Unmarshal([]byte(payloadJSON), &payload)
	oneTime := action == "send_confirm" || action == "unlink_confirm" || action == "draft_req"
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
	_ = b.Telegram.AnswerCallbackQuery(ctx, cq.ID, "", false)

	switch action {
	case "cancel_send":
		token, _ := payload["confirm"].(string)
		res, err := b.DB.ExecContext(ctx, `UPDATE callback_tokens SET consumed_at=? WHERE token=? AND binding_id=? AND action='send_confirm' AND consumed_at=0`, b.now().Unix(), token, bind.BindingID)
		if err != nil {
			return err
		}
		msg := locText(bind.Language, "Подтверждение уже использовано. Проверьте статус письма.", "Already used. Check message status.")
		if n, _ := res.RowsAffected(); n == 1 {
			msg = locText(bind.Language, "Отправка отменена.", "Send cancelled.")
		}
		_, err = b.Telegram.SendMessage(ctx, bind.TelegramChatID, msg, nil)
		return err
	case "list":
		cat, _ := payload["cat"].(string)
		cursor, _ := payload["cursor"].(string)
		return b.sendEmailList(ctx, bind, cat, cursor, cq.Message.MessageID)
	case "email_view":
		id := int64(asFloat(payload["id"]))
		return b.sendEmailDetail(ctx, bind, id, 0)
	case "calendar":
		days := int(asFloat(payload["days"]))
		if days <= 0 {
			days = 7
		}
		return b.sendCalendar(ctx, bind, days)
	case "today":
		return b.sendTodaySummary(ctx, bind)
	case "settings":
		return b.sendSettings(ctx, bind, cq.Message.MessageID)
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
		if _, _, err := b.Core.PatchNotifications(ctx, bind, ver, enPtr, urgPtr, qhPtr); err != nil {
			if b.handleCoreAuthErr(ctx, bind, err) {
				return nil
			}
		}
		return b.sendSettings(ctx, bind, cq.Message.MessageID)
	case "draft_req":
		id := int64(asFloat(payload["id"]))
		_, err := b.Core.RequestDraft(ctx, bind, id, "tg-draft-"+cq.Data)
		if err != nil {
			if b.handleCoreAuthErr(ctx, bind, err) {
				return nil
			}
			_, _ = b.Telegram.SendMessage(ctx, bind.TelegramChatID,
				locText(bind.Language, "⚠️ Не удалось запросить черновик.", "⚠️ Failed to request draft."), nil)
			return nil
		}
		_, err = b.Telegram.SendMessage(ctx, bind.TelegramChatID,
			locText(bind.Language, "⏳ Генерация черновика поставлена в очередь. Вы получите уведомление, когда он будет готов.", "⏳ Draft generation queued. You will be notified when ready."), nil)
		return err
	case "send_preview":
		id := int64(asFloat(payload["id"]))
		return b.sendPreviewForConfirm(ctx, bind, id)
	case "send_confirm":
		id := int64(asFloat(payload["id"]))
		prevTok, _ := payload["preview_token"].(string)
		_, err := b.Core.ConfirmSend(ctx, bind, id, prevTok, "tg-send-"+cq.Data)
		if err != nil {
			if b.handleCoreAuthErr(ctx, bind, err) {
				return nil
			}
			var ce CoreAPIError
			if errors.As(err, &ce) && ce.Status == http.StatusConflict {
				_, _ = b.Telegram.SendMessage(ctx, bind.TelegramChatID,
					locText(bind.Language, "⚠️ Черновик изменился или предпросмотр устарел. Откройте письмо заново для нового подтверждения.", "⚠️ Draft changed or preview expired. Re-open the email for a fresh confirmation."), nil)
				return nil
			}
			_, _ = b.Telegram.SendMessage(ctx, bind.TelegramChatID,
				locText(bind.Language, "⚠️ Не удалось поставить письмо в очередь отправки.", "⚠️ Failed to enqueue reply send."), nil)
			return nil
		}
		_, err = b.Telegram.SendMessage(ctx, bind.TelegramChatID,
			locText(bind.Language, "✅ Отправка подтверждена и поставлена в защищённую очередь Core.", "✅ Send confirmed and queued in Core."), nil)
		return err
	case "unlink_confirm":
		_ = b.Core.RevokeBinding(ctx, bind)
		b.deactivateLocalBinding(ctx, bind.BindingID)
		_, err := b.Telegram.SendMessage(ctx, bind.TelegramChatID,
			locText(bind.Language, "🔌 Telegram отключён от AI Secretary. Устаревшие команды заблокированы.", "🔌 Telegram disconnected from AI Secretary. Old commands are now blocked."), nil)
		return err
	}
	return nil
}

func asFloat(v any) float64 {
	if f, ok := v.(float64); ok {
		return f
	}
	return 0
}
