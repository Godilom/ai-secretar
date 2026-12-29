# AI Secretary v0.6.0 — Архитектура изолированного Telegram-микросервиса

## 1. Целевая топология и границы доверия

```mermaid
flowchart LR
  UI["Flutter Web / Desktop / Android"] -->|"HTTPS / Loopback HTTP"| Core
  TGAPI["Telegram Bot API\n(api.telegram.org)"] <-->|"Direct или fail-closed Proxy\n(HTTP / HTTPS / SOCKS5)"| TG["telegram-adapter (Go :8096)\nSQLite v1 (telegram.db)"]
  TG -->|"AISec-Telegram-V1\nHMAC-SHA256 + nonce + body SHA-256 + scopes\n(/api/internal/telegram/*)"| Core["go-gateway (Core Go :8080)\nSQLite v12 (secretary.db)"]
  Core -->|"POST /draft/scoped"| Agent["agent (FastAPI :8090)"]
  Core -->|"AISec-Service-V1"| Cal["calendar-mcp (Go :8095)\nSQLite v2 (calendar.db)"]
  Agent --> Ollama["Ollama :11434"]
```

### Ключевые инварианты изоляции

1. **Core — единственный владелец бизнес-состояния:** только `go-gateway` имеет доступ к `secretary.db`, почтовым секретам (`MAIL_CREDENTIALS_KEY` / `MAIL_KEYRING_FILE`), пользовательским сессиям, подписанным `preview_token` и очереди отправки SMTP.
2. **Полная изоляция `telegram-adapter`:**
   - Отдельный Go-модуль (`telegram-adapter/`), отдельный процесс и отдельный Docker-контейнер (`profiles: [telegram]`).
   - Собственная SQLite-база (`telegram.db`, `PRAGMA application_id = 0x41495354`, `user_version = 1`, WAL, `foreign_keys = ON`).
   - Отдельный том `telegram_data` (без доступа к `core_data` и `calendar_data`).
   - Отдельная внутренняя сеть `telegram_internal` к Core и `telegram_egress` к Telegram Bot API/прокси (без доступа к `private`, `calendar_internal` и без публикации портов на хост).
   - Никаких `AGENT_API_KEY`, `CALENDAR_API_KEY`, `MAIL_CREDENTIALS_KEY` или пользовательских Bearer-токенов в окружении `telegram-adapter`.
   - Core, Agent и Calendar не получают `TELEGRAM_BOT_TOKEN` и `TELEGRAM_PROXY_URL`.
3. **Защита от внешнего доступа к внутреннему API:**
   - TLS Reverse Proxy (`go-gateway/secure_transport.go`) явно отклоняет любые запросы к `/api/internal` и `/api/internal/*` кодом `403`.
   - Внутренние маршруты `/api/internal/telegram/*` требуют схему `AISec-Telegram-V1` с отдельным ключом `TELEGRAM_SERVICE_KEY` (минимум 32 символа).

---

## 2. Межсервисный контракт Core ↔ Telegram Adapter (`AISec-Telegram-V1`)

Каждый запрос от `telegram-adapter` к Core подписывается заголовком:

`Authorization: AISec-Telegram-V1 <base64url(claims)>.<hex(HMAC-SHA256("aisec-telegram-v1:" + payload))>`

Проверяемые поля claims:
- `v = 1`, `iss = "telegram-adapter"`;
- `iat`, `exp` (TTL ≤ 120 с, допустимый clock skew ≤ 30 с);
- `jti` — одноразовый nonce (16–128 символов), сохраняемый в `telegram_service_nonces` в Core SQLite для персистентной защиты от replay;
- `method`, `path` (канонический путь + отсортированные query-параметры), `body_sha256` (лимит тела 64 КиБ);
- `scopes` — минимальные права на конкретный маршрут: `tg:link`, `tg:read`, `tg:draft`, `tg:send`, `tg:settings`, `tg:unlink`, `tg:events`;
- `binding_id`, `tg_user_id`, `tg_chat_id` — Core **никогда не доверяет** клиентскому `owner_id` (параметр `owner_id` и заголовок `X-Owner-ID` отклоняются с `400`). Вместо этого Core сам вычисляет `owner_id` по таблице `telegram_bindings`.

---

## 3. Политика привязки, смены пароля и отзыва

1. **Создание одноразового токена (`POST /api/telegram/link-token`):**
   - Генерируется 192-битный криптографически случайный URL-safe токен (TTL 10 минут).
   - В БД Core (`telegram_link_tokens`) сохраняется **только SHA-256 хеш** токена и текущий `users.auth_version`. Предыдущие неиспользованные токены владельца отзываются.
2. **Погашение (`POST /api/internal/telegram/bindings/redeem`):**
   - Разрешено **только в приватном чате** (`chat.type == "private"` и `telegram_user_id == telegram_chat_id`). Группы, супергруппы и каналы отклоняются с `403`.
   - Идентификация по `@username` запрещена.
   - Действует защита от перебора (10 неудачных попыток за 15 минут на `telegram_user_id` → `429`).
   - Атомарное однократное погашение; при попытке привязать Telegram-аккаунт, уже привязанный к другому владельцу, возвращается `409 Conflict` (сначала требуется явный `/unlink`).
   - Каждой привязке выдаётся новый случайный `binding_id`.
3. **Влияние смены пароля, `logout-all` и отзыва (`POST /api/telegram/unlink` / `/unlink`):**
   - **Политика безопасности:** каждая строка `telegram_bindings` и `telegram_link_tokens` привязана к `users.auth_version`. При смене пароля (`changePassword` / `reset-password`) или выходе со всех устройств (`POST /api/logout-all`) Core увеличивает `users.auth_version`, что **мгновенно делает недействительными** все активные Telegram-привязки, незавершённые коды привязки, подписанные `preview_token`, `callback_tokens` и поставленные из Telegram фоновые задачи (`sessionHashOperationContext` + `activeSessions`).
   - Для восстановления работы владелец явно выполняет перепривязку в настройках Flutter (в интерфейсе отображается предупреждение «Требуется перепривязка Telegram»).

---

## 4. Подтверждение отправки писем и надёжность событий

1. **Подтверждение отправки:**
   - Telegram Adapter не отправляет письма и не имеет доступа к SMTP.
   - При нажатии «Предпросмотр и отправка» Core вычисляет HMAC-подписанный `preview_token`, привязанный к `(binding_id, telegram_user_id, owner_id, auth_version, account.ConfigRevision, message.Revision, TTL=5 мин)`.
   - Токен сохраняется в одноразовой таблице `callback_tokens` адаптера.
   - При нажатии «Подтвердить отправку» `callback_tokens` атомарно помечается использованным (`consumed_at`), а Core проверяет актуальность привязки, ревизии письма и `Idempotency-Key` и ставит стандартную `durable_jobs` задачу отправки.
   - Любая правка черновика в Flutter увеличивает `messages.revision` и мгновенно инвалидирует старую кнопку подтверждения (`409`).
   - При неопределённом исходе SMTP письмо остаётся в `send_unknown` без автоматического повтора; сверка выполняется в Flutter.
2. **Единый источник событий (Core Durable Outbox):**
   - Telegram Adapter читает существующую таблицу `outbox_events` через потребителя `tg:<binding_id>`, сохраняет уведомления в свою `notification_deliveries` в SQLite-транзакции и **только после commit** отправляет `POST /api/internal/telegram/events/ack` в Core.
   - Учитываются серверные настройки `notifications.enabled`, `urgent_only`, `quiet_hours`, IANA timezone и язык, включая срочность, вычисленную после асинхронного ИИ-анализа (`message.analyzed`).
   - В уведомлениях передаются только минимальные метаданные (отправитель, тема, статус) — без полного текста писем и без секретов, с учётом отсутствия сквозного шифрования в ботах Telegram.
   - При сетевом обрыве после записи запроса `sendMessage` доставка переводится в статус `unknown` (без слепого дублирования), а при исчерпании попыток или блокировке бота пользователем — в `dead`.


## Границы локального запуска

В Compose Telegram имеет отдельную сеть выхода telegram_egress. На Windows процессы работают от одного пользователя. Разделение переменных окружения и каталогов не запрещает другому процессу того же пользователя чтение файлов. Для строгой изоляции используйте разные OS identities или проверенный контейнерный контур. Доставка резервируется как unknown до записи в сеть. Перед ней проверяется текущая привязка через Core. Ограничения входящих команд описаны в [приёмке](REVIEW_V0.6.0.md).
