# Как устроен ИИ-секретарь сегодня (v0.6.0)

Срез `feature/v0.6.0-telegram-microservice` от `review/v0.5.3` (`00039b9`). Ниже показаны фактические границы доверия, контуры выполнения и схемы хранения.

```mermaid
flowchart LR
  UI["Flutter Web / Desktop / Android\n(WorkspaceShell + Pagination + Attachments + Reconcile + Telegram Settings)"] -->|HTTPS same-origin Web / native Bearer| Proxy["TLS reverse proxy (Compose HTTPS, blocks /api/internal/*) / Core TLS (native)"]
  Proxy -->|REST + Outbox cursor/ACK| Core
  TGAPI["Telegram Bot API"] <-->|"Direct or fail-closed Proxy (HTTP/HTTPS/SOCKS5)"| TG["telegram-adapter (Go :8096, optional)\nSQLite v1 (telegram.db)"]
  TG -->|"AISec-Telegram-V1 HMAC + nonce + scopes"| Core
  subgraph Core["go-gateway (Core Go :8080, SQLite v12 WAL)"]
    API["Owner-scoped REST API + /api/internal/telegram/*"] --> DB[("secretary.db (v12)\ndurable_jobs / outbox / messages / accounts / sessions / telegram_bindings")]
    Sched["Multi-User Scheduler"] --> DB
    Workers["Durable Workers\n(atomic lease + fencing + heartbeat + DLQ archive)"] <--> DB
  end
  Workers -->|HMAC + nonce + owner scope| Cal["calendar-mcp (Go :8095)\ninternal network only"]
  Cal --> CalDB[("calendar.db (v2)\nowner-scoped events")]
  Workers -->|"POST /draft/scoped (no secrets)"| Agent["agent (FastAPI :8090)\ndirect Ollama SDK, no orjson"]
  Agent --> Ollama["Ollama :11434 (host)"]
  Workers -.->|"opt-in SSRF-guarded"| Mail["IMAP / SMTP"]
```

## Границы доверия и микросервисы

- **`go-gateway` (Core, единый владелец бизнес-состояния и сессий):**
  - Управляет пользователями, сессиями с `device_label` и отзывом (`GET /api/sessions` и `DELETE /api/sessions/{id}`, `POST /api/security/change-password`, `POST /api/logout-all`), первичным созданием владельца в локальном однопользовательском экземпляре по одноразовому коду с TTL 15 минут. `session_id` и `device_id` хранятся явно; `server_identity` определяет экземпляр.
  - Владеет транзакционной схемой SQLite `v12` (`PRAGMA user_version = 12`, WAL, `MaxOpenConns(1)`, `foreign_keys = ON`).
  - Выполняет фоновые операции через `durable_jobs` и `job_attempts` с атомарным захватом lease, heartbeat, fencing старых воркеров, backoff с jitter, отменой и DLQ.
  - Публикует owner-scoped события в `outbox_events` / `outbox_deliveries` в тех же транзакциях, а при чтении применяет к флагу important настройки `notifications.enabled`, `urgent_only` и `quiet_hours` в IANA часовом поясе владельца.
  - Шифрует учётные данные почтовых аккаунтов (AES-256-GCM с `MAIL_CREDENTIALS_KEY`), применяет SSRF-защиту и никогда не передаёт почтовые секреты в Agent, Calendar MCP или UI.
  - Требует подписанный `preview_token` с ограниченным сроком действия для каждой отправки письма (`require_send_confirmation` неизменяемо `true`); при неопределённом исходе (`send_unknown`) блокирует повтор до ручной сверки владельцем (`POST /api/emails/{id}/reconcile`, обязательны `resolution` и `expected_revision`).
- **`calendar-mcp` (изолированный Go-микросервис календаря, SQLite `v2`):**
  - Нативно слушает loopback. В Compose доступен из внутренней Docker-сети (`calendar_internal`, без публикации портов на хост) и принимает запросы от Core с HMAC-подписью, TTL, replay-защитой (nonce) и проверкой межсервисных scopes.
  - Изолирует все операции (`list`, `create`, `update`, `delete`, `conflicts`, `free_slots`) по доверенному `owner_id`; исторические записи без владельца не присваиваются автоматически и переводятся только операторским `adopt-legacy` с подтверждённым манифестом.
- **`agent` (Python FastAPI :8090):**
  - Не имеет БД, почтовых секретов и в Compose не имеет сетевого доступа к Calendar MCP; принимает только `POST /draft/scoped` с `extra="forbid"`, проверяет IANA timezone, нормализует язык, применяет известные значения `reply_tone` и флаг `extract_meetings`. Список тонов ограничивает Core.
  - Работает напрямую через `ollama==0.6.3` без `LangGraph`/`LangChain`/`orjson`.
- **`app` (Flutter Web / Desktop / Android):**
  - `SecretaryApp` загружает серверные `UserSettings` до монтирования `WorkspaceShell`, управляя живой темой (`light`/`dark`/`system`) и локалью (`ru`/`en`), различая `401` и сетевые сбои.
  - `WorkspaceShell` обеспечивает адаптивную навигацию (боковая панель `>= 840px` / нижняя панель `< 840px`), 5-шаговый мастер настройки `OnboardingScreen`, разделы `EmailsScreen`/`EmailScreen` (с персистентным `DraftStore`), `CalendarScreen` (CRUD + конфликты/слоты), `AccountsScreen`, `JobsScreen` (монитор Durable Jobs/Outbox) и `SettingsScreen` (14 категорий).

## Схемы данных

| Хранилище | Версия | Основные таблицы и гарантии |
|---|---|---|
| Core SQLite (`secretary.db`) | **v12** | Все таблицы `v11` + `telegram_link_tokens` (SHA-256 хеш), `telegram_bindings` (привязка к `auth_version` и `binding_id`), `telegram_service_nonces`, `telegram_command_idempotency`. |
| Telegram SQLite (`telegram.db`) | **v1** | Изолированное хранилище `telegram-adapter`: `adapter_state`, `adapter_bindings`, `telegram_updates`, `notification_deliveries`, `delivery_attempts`, `callback_tokens`. Без доступа к Core/Calendar БД и почтовым секретам. |
| Calendar SQLite (`calendar.db`) | **v2** | `events` (с `owner_id`, IANA timezone, revision, source/source_ref, идемпотентностью), `calendar_legacy_adoptions`, `calendar_service_nonces`, `calendar_idempotency`. |
| Клиент | — | Windows DPAPI и Android Keystore через flutter_secure_storage для токенов и черновиков. Web токен и ключ черновика только в памяти, AES-GCM шифротекст в localStorage. Ключи черновиков в Core привязаны к owner_id. Локальные записи и курсоры имеют область (instance_id, owner_id), черновики дополнительно привязаны к login, message ID, account ID и revision. Исторические черновики изолируются до явного восстановления. |

[Выпуск v0.5.0](RELEASE_V0.5.0.md) · [Архитектура очередей](ARCHITECTURE_DURABLE_JOBS.md) · [Эксплуатация](OPERATIONS_QUEUE.md) · [Целевая схема](ARCHITECTURE_TARGET.md)

## Контур безопасности v0.5.1

- `setup.pending` отмечает незавершённый локальный старт. Каждый операторский запуск создаёт новый `setup.code` с ограниченными правами доступа. Supervisor передаёт Core хеш и срок действия. После регистрации подтверждение становится недействительным, а временные файлы удаляются. CLI остаётся доступен для нового экземпляра.
- `GET /api/me` возвращает login, owner_id, instance_id. Только запрос `?draft_key=1` с проверенной сессией получает 256-битный ключ своего владельца. Ключ и токен не входят в экспорт конфигурации. Снимки Core должны защищаться как секретные данные.
- PATCH/PUT /api/settings требуют expected_version. Конфликт 409 сохраняет несохранённый ввод, интерфейс обновляет версию для осознанной повторной попытки.
- После выхода сессия и ключ Web удаляются из активного контекста. Зашифрованные несохранённые правки сохраняются для того же владельца и экземпляра. При восстановлении резервной копии сохраняются instance_id и ключи, при независимой установке создаётся новый instance_id.

[Выпуск v0.5.1](RELEASE_V0.5.1.md)


## Контур v0.5.2

TLS reverse proxy — отдельный процесс из образа Core, доступный при compose.tls.yaml. Он не владеет бизнес-данными и не имеет доступа к SQLite или ключам почтовых аккаунтов. Core доступен proxy через выделенную сеть со статическим доверенным IP. Нативный TLS завершается внутри Core. HTTP loopback остаётся доступным в базовом режиме. HTTPS Web получает HttpOnly Secure cookie и несекретный контекст вкладки; нативные клиенты используют Bearer.

Шифрование секретов аккаунтов использует версионированный MAIL_KEYRING_FILE поверх существующего поля key_version. Core schema v10 сохранена. Ротация офлайн, одной SQLite-транзакцией. Защищённый снимок содержит обе базы, конфигурацию, keyring и заданные TLS-файлы, шифруется отдельным ключом.

[Развёртывание TLS](SECURITY_DEPLOYMENT.md) · [Управление ключами](KEY_MANAGEMENT.md) · [Выпуск v0.5.2](RELEASE_V0.5.2.md)

## Контур надёжности почты и календаря v0.5.3

- Core SQLite `v11` добавляет управляемый backfill + инкрементальный UID-курсор (`sync_mode='all'`, `initial_backfill_days`), обработку смены `UIDVALIDITY` и `remote_deleted`, ограниченное извлечение вложений (`message_attachments`, `GET /api/emails/{id}/attachments/{att_id}` с `sandbox` CSP), разбор неподтверждённых `Authentication-Results` (`trusted_auth_hosts`, `cryptographically_verified: false`), сверку `send_unknown` через «Отправленные» (`action: "check_sent"` без авто-повтора), серверную сверку `calendar_status='unknown'` и `calendar_operations` с историей `calendar_reconciliations`, keyset-пагинацию `GET /api/emails` + `GET /api/emails/counts` и редактируемую архивацию DLQ (`durable_jobs_archive`, `GET/POST /api/jobs/dlq/archive`).

Почтовый API возвращает внутренний `messages.id` в полях `id` и `uid`. IMAP UID находится в `source_uid` и имеет смысл только вместе с владельцем, аккаунтом, папкой и эпохой. Flutter выбирает `id` и запрашивает страницы с `envelope=1`. Счётчики относятся ко всему выбранному аккаунту.

В режиме `all` по умолчанию загружаются 30 дней истории. Смена режима, папки или глубины перезапускает отбор с сохранением квитанций. Для `unseen` повторно просматриваются непрочитанные UID, включая UID ниже курсора. Максимум 8 тел за цикл, до 6 МиБ на каждое, при количестве сообщений в папке до 250000. В режиме `all` перед сверкой удалений проверяется полный набор UID и стабильность STATUS. При изменении выборки запланирована следующая попытка.

Совпадение `authserv-id` с `trusted_auth_hosts` разрешает разбор данных для отображения. Core не устанавливает подлинность заголовка, включая сохранённые ранее записи. Для сверки отправки нужен единственный точный Message-ID, сохранённый до SMTP. При неопределённом исходе календаря проверяется намерение операции, включая источник, время и ревизию. Для обоих вариантов сверки обязателен `expected_revision`.

[Приёмка v0.5.3](REVIEW_V0.5.3.md) · [Выпуск v0.5.3](RELEASE_V0.5.3.md)

## Изолированный Telegram-микросервис и прокси v0.6.0

- Опциональный Go-микросервис `telegram-adapter` (`telegram.db` v1, отдельный том `telegram_data`, сеть `telegram_internal`, без публикации портов) общается с Core исключительно через `AISec-Telegram-V1` (HMAC-SHA256 + replay nonce + scopes).
- Поддерживает `direct`, `http`, `https` и `socks5` прокси без прямого fallback (`fail-closed`), соблюдает `HTTP 429` / `retry_after`, читает единый Core Durable Outbox (`message.analyzed` для срочности после анализа) и сохраняет обязательное подтверждение отправки (`preview_token`).

[Выпуск v0.6.0](RELEASE_V0.6.0.md) · [Архитектура Telegram](TELEGRAM_ARCHITECTURE.md) · [Настройка](TELEGRAM_SETUP.md) · [Прокси](TELEGRAM_PROXY.md)
