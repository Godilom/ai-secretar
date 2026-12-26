# AI Secretary v0.6.0 — Telegram Microservice & Proxy

- **Дата выпуска:** 2026-12-27
- **Рабочая ветка:** `feature/v0.6.0-telegram-microservice`
- **Базовая ветка / коммит:** `review/v0.5.3` (`00039b9fedbb8037dea811d643e84d029bf3b8a6`)
- **Схемы SQLite:** Core **`v12`** (новая транзакционная миграция поверх `v11`; миграции `v1`–`v11` не изменялись), Calendar MCP **`v2`**, Telegram Adapter **`v1`** (`PRAGMA application_id = 0x41495354`, `PRAGMA user_version = 1`)
- **Статус готовности:** **`READY FOR DEMO WITH LIMITATIONS`** — изолированный Go-микросервис `telegram-adapter`, fail-closed прокси (`direct`/`http`/`https`/`socks5`), безопасная привязка, двуязычный бот, подписанное подтверждение отправки, интеграция во Flutter, Docker Compose (`--profile telegram`) и зашифрованное резервирование Telegram SQLite реализованы и подтверждены целевыми тестами, Linux Go `-race` (**0 гонок**), `govulncheck` (**0 уязвимостей**) и Docker Compose проверкой границ. Живой Telegram Bot API с реальным токеном и внешние почтовые провайдеры в этом прогоне не вызывались.

---

## 1. Реализованная функциональность

1. **Отдельный изолированный Go-микросервис `telegram-adapter/`:**
   - Собственный Go-модуль (`go 1.27.0`, `toolchain go1.27.5`, только проверенные зависимости `modernc.org/sqlite v1.61.0` и `github.com/joho/godotenv v1.5.1`).
   - Собственная SQLite (`telegram.db`, WAL, `foreign_keys = ON`, `MaxOpenConns(1)`) с таблицами `adapter_state`, `adapter_bindings`, `telegram_updates`, `notification_deliveries`, `delivery_attempts`, `callback_tokens` и контролем роста (`pruneAdapterHistory`, ограничение 500 pending и 2000 записей истории на привязку).
   - Healthcheck `/livez`, `/readyz`, отделённая операторская диагностика `/diag` (без секретов), graceful shutdown (`SIGINT`/`SIGTERM` + `SECRETARY_STOP_FILE`).
2. **Ограниченный межсервисный контракт Core ↔ Telegram Adapter (`go-gateway/telegram_bridge.go`, `telegram-adapter/core_client.go`):**
   - Схема `AISec-Telegram-V1` (HMAC-SHA256 с отдельным ключом `TELEGRAM_SERVICE_KEY`, подпись метода, канонического пути+query и SHA-256 тела, лимит 64 КиБ, TTL ≤ 120 с, персистентная защита от replay в `telegram_service_nonces`, строгие scopes `tg:link`/`tg:read`/`tg:draft`/`tg:send`/`tg:settings`/`tg:unlink`/`tg:events`, запрет клиентского `owner_id`).
   - TLS Reverse Proxy (`go-gateway/secure_transport.go`) явно блокирует `/api/internal` и `/api/internal/*` кодом `403`.
3. **Безопасная привязка, политика смены пароля и отзыва (`go-gateway/v12_telegram_integration.go`, `go-gateway/telegram_bridge.go`, `go-gateway/auth.go`):**
   - Одноразовые 192-битные токены (TTL 10 мин, в БД хранится только SHA-256 хеш), атомарное погашение, защита от перебора (`429`), работа только в приватных чатах (`chat.type == "private"` и `user_id == chat_id`), запрет идентификации по `@username`, запрет перехвата чужого Telegram-аккаунта (`409`).
   - При смене пароля, `logout-all` или `/unlink` (из Flutter или Telegram) привязка, неиспользованные коды, `callback_tokens`, `preview_token` и активные фоновые задачи `tg:<binding_id>` немедленно аннулируются (`users.auth_version` + `activeSessions`).
4. **Двуязычный Telegram-бот (RU/EN) и подписанное подтверждение отправки (`telegram-adapter/bot.go`):**
   - Команды `/start`, `/help`, `/inbox`, `/urgent`, `/drafts`, `/calendar`, `/today`, `/status`, `/settings`, `/unlink`, inline-кнопки на одноразовых/привязанных `callback_tokens`, пагинация, HTML-экранирование, минимальные уведомления без текстов писем и секретов.
   - Отправка ответов проходит исключительно через Core `preview_token` (привязан к `binding_id`, `telegram_user_id`, `owner_id`, `auth_version`, `account.ConfigRevision`, `message.Revision`), с защитой от двойного нажатия (`Idempotency-Key` + одноразовый `callback_tokens`), инвалидацией при правке черновика в Flutter и сохранением `send_unknown` без авто-повтора.
5. **Fail-closed Telegram Proxy (`telegram-adapter/proxy.go`, `telegram-adapter/tg_client.go`):**
   - Поддержка режимов `direct`, `http`, `https` и `socks5` (собственная реализация RFC 1928 + RFC 1929 на стандартной библиотеке Go с удалённым DNS `ATYP=0x03`, авторизацией и строгим TLS `MinVersion: TLS 1.2`).
   - Строгий запрет прямого fallback при отказе прокси (`proxy fail-closed`), соблюдение `HTTP 429` и `retry_after`, exponential backoff с jitter, автоматическое вырезание `TELEGRAM_BOT_TOKEN` и паролей прокси из логов и `/diag`.
6. **Единый Durable Outbox Core и срочность после анализа (`go-gateway/durable_runtime.go`, `go-gateway/durable_outbox.go`, `telegram-adapter/outbox_worker.go`):**
   - В `runAnalysis` добавлено атомарное событие `message.analyzed` для срочных писем, чтобы `notifications.urgent_only` корректно уведомлял после завершения ИИ-анализа и соблюдал `quiet_hours`.
   - Адаптер сохраняет уведомления в свою SQLite **до** отправки ACK в Core; обрывы после записи `sendMessage` фиксируются как `unknown` без слепого дублирования.
7. **Flutter, Docker Compose, нативный запуск и резервное копирование:**
   - В [settings_screen.dart](file:///c:/Users/daniy/ai-secretary/app/lib/screens/settings_screen.dart) добавлен раздел **Telegram** (статус сервиса и привязки, `@bot`, генерация и копирование одноразовой ссылки/кода, отключение и перепривязка, без раскрытия секретов; полная независимость Flutter при отключённом Telegram).
   - В [compose.yaml](file:///c:/Users/daniy/ai-secretary/compose.yaml), [compose.tls.yaml](file:///c:/Users/daniy/ai-secretary/compose.tls.yaml) и [.dockerignore](file:///c:/Users/daniy/ai-secretary/.dockerignore) добавлен опциональный сервис `telegram` (`profiles: [telegram]`), том `telegram_data` и сеть `telegram_internal`.
   - В [ops/manage.py](file:///c:/Users/daniy/ai-secretary/ops/manage.py) добавлена опциональная поддержка `telegram-adapter`, строгая изоляция переменных окружения и детальное журналирование причин завершения дочерних процессов (PID, код выхода, uptime, состояние `stop_file` — ответ на P2 из `REVIEW_V0.5.3.md`).
   - В [ops/snapshot.py](file:///c:/Users/daniy/ai-secretary/ops/snapshot.py) и [ops/protected_backup.py](file:///c:/Users/daniy/ai-secretary/ops/protected_backup.py) добавлено резервирование и восстановление `telegram/telegram.db` с проверкой целостности и запретом переиспользования `TELEGRAM_SERVICE_KEY`/`TELEGRAM_BOT_TOKEN` в качестве ключа архива.

---

## 2. Фактические результаты проверок

Свободное место на `C:`: **11,76 ГБ** до начала → **10,99 ГБ** после всех проверок (порог 5 ГиБ не нарушен).

| Проверка | Команда | Результат |
|---|---|---|
| Go vet + тесты (3 модуля: **161 тест**) | `go vet ./...` и `go test -count=1 ./...` в `telegram-adapter` (2), `calendar-mcp` (19), `go-gateway` (140) | **PASS** (`2.5s`, `2.1s`, `134.2s`) |
| Linux Go Race Detector (`go1.27.5`) | `docker run ... go test -race -count=1 -v ./...` (`telegram-adapter`, `go-gateway` `TestV060*` + `TestDurableSendNeverRetries...`) | **PASS** (`3.56s`, `28.24s`, `3.43s`, **0 гонок**) |
| Flutter analyze + тесты (**41 тест**) | `flutter analyze --no-pub`, `flutter test --no-pub` | **PASS** (`0 issues`, `41/41`, вкл. 2 теста `v060_telegram_test.dart`) |
| Flutter Web build | `./secretary.ps1 build-web` | **PASS** (`121.2s`, `.local/web`) |
| Python Agent тесты (**31 тест**) | `.local\venv-v040\Scripts\python.exe -m unittest discover -s agent -v` | **PASS** (`30 ok`, `1 skip` `tzdata` на Windows) |
| Ops backup / restore (**7 тестов**) | `.local\venv-v040\Scripts\python.exe -m unittest discover -s ops -p "test_*.py" -v` | **PASS** (`7/7`, вкл. `telegram/telegram.db` и TLS-запуск восстановленного Core v12) |
| Миграции SQLite `v12` / `v2` + snapshot | `verify_migrations_and_backup_restore()` | **PASS** (`gateway schema=12`, `calendar schema=2`, `integrity_check ok`) |
| Docker Compose Telegram границы | `.local\venv-v040\Scripts\python.exe ops\telegram_compose_smoke.py` | **PASS** (`COMPOSE_TELEGRAM_BOUNDARIES_OK`, `telegram=ok`, 0 портов на хост, нет `core_data`/`calendar_data`/`calendar_internal`/`private`, нет утечки секретов) |
| Docker Compose TLS + Telegram конфиг | `docker compose -f compose.yaml -f compose.tls.yaml --profile telegram config --quiet` | **PASS** (код 0) |
| Аудит уязвимостей Go | `.local\scanbin\govulncheck.exe ./...` в `telegram-adapter`, `go-gateway`, `calendar-mcp` | **PASS** (**0 уязвимостей**) |

> [!NOTE]
> Полный `verify-durable --full` (20+ мин) в этом прогоне намеренно не повторялся, чтобы не тратить время на исторические стадии без изменений; вместо него выполнены все целевые тесты, Linux `-race`, Web build, миграции, backup/restore, `govulncheck` и Docker Compose проверка новых границ Telegram. Реальный Telegram Bot API, реальные IMAP/SMTP провайдеры, физический Android, `AC08`, `AC16` и `AC17` не выполнялись и не заявляются как пройденные.

---

## 3. Обновлённые статусы `AC01–AC18`

| AC | Статус после v0.6.0 | Основание |
|---|---|---|
| AC01 | Частично | 240 автотестов, `go vet`, `flutter analyze`, Web build, Linux `-race`, `govulncheck` пройдены; две чистые установки на отдельном хосте и внешний CI не выполнялись. |
| **AC02** | **Пройден (синтетика и восстановленные копии)** | Core `v12`, Calendar `v2`, Telegram `v1`, повторные миграции, online snapshot и зашифрованный `protected_backup.py` (включая `telegram/telegram.db`) с проверкой целостности и запуском восстановленного Core. |
| **AC03** | **Пройден (в локальном/синтетическом контуре, включая Telegram)** | 3 независимых владельца и 3 Telegram-аккаунта изолированы в Core, `telegram-adapter`, Calendar MCP, Agent, Docker-сетях (`telegram_internal`/`calendar_internal`/`private`) и хранилищах; попытки IDOR, перехвата привязки и групповых чатов отклонены. |
| AC04 | Частично | Синтетический IMAP/SMTP и multi-account пройдены; реальные почтовые провайдеры не подключались. |
| AC05 | Частично (усилен) | Смена пароля и `logout-all` немедленно отзывают Telegram-привязку и задачи, TLS proxy блокирует `/api/internal/*`, секреты вырезаны из логов и UI, 0 CVEs; production-узел и физический Android не проверялись. |
| AC06 | Частично | Durable jobs, `runAnalysis` → `message.analyzed`, рестарт адаптера; 15-минутный прогон на 100 реальных письмах не выполнялся. |
| **AC07** | **Пройден (на синтетике в двух каналах: Flutter + Telegram)** | Подписанный `preview_token`, инвалидация при правке черновика в Flutter, защита от двойного подтверждения (`Idempotency-Key` + одноразовый `callback_tokens`), `send_unknown` без авто-повтора; реальный SMTP не подключался. |
| AC08 | Не проверен | 3 прогона `evals/cases.json` не выполнялись. |
| **AC09** | **Пройден (одноузловой Core + Flutter + Telegram Adapter)** | Единый Core Outbox, ACK только после сохранения в SQLite адаптера, дедупликация `update_id`, восстановление после рестарта, `unknown` при обрыве записи. |
| AC10 | Частично | Пользовательский сценарий подключения в Flutter проверен widget-тестами; пилот с 5 пользователями без подсказок не проводился. |
| AC11 | Частично | Серверная пагинация, настройки и синхронизация уведомлений проверены; второе физическое устройство не проверялось. |
| **AC12** | **Пройден (локальный SQLite + чтение из Telegram)** | CRUD, конфликты, TZ/DST, многодневные события, сверка `unknown`, просмотр `/calendar` и `/today` из Telegram; внешние календари не подключались. |
| AC13 | Частично | Flutter Web build и 41 тест пройдены; физический Android не проверялся. |
| **AC14** | **Пройден (на локальных прокси и mock Telegram API под `-race`)** | Подтверждены HTTP и SOCKS5 (с RFC 1929 авторизацией) fail-closed прокси, 0 прямых обходов при падении прокси, восстановление, `HTTP 429` + `retry_after`, запрет просроченной/повторной привязки, отказ групповых/чужих чатов, закрытые входящие порты контейнера, 0 гонок под Linux `go test -race`. Живой 10-минутный прогон с реальным Bot API не выполнялся. |
| AC15 | Частично (усилен) | Подтверждена независимость Core/Flutter при отключённом или недоступном Telegram; живые провайдеры не включались. |
| AC16 | Не проверен | 30-минутный нагрузочный тест не проводился. |
| AC17 | Не проверен | 24-часовой soak-тест не проводился. |
| AC18 | Частично | Зашифрованный бэкап и восстановление Core+Calendar+Telegram подтверждены; reboot/RPO/RTO на Linux-сервере и Android release не проверялись. |

---

## 4. Документация и рекомендации для `v0.7.0`

- Созданы: [TELEGRAM_ARCHITECTURE.md](TELEGRAM_ARCHITECTURE.md), [TELEGRAM_SETUP.md](TELEGRAM_SETUP.md), [TELEGRAM_PROXY.md](TELEGRAM_PROXY.md), [RELEASE_V0.6.0.md](RELEASE_V0.6.0.md).
- Рекомендации для `v0.7.0` (подготовка к пилоту):
  1. Провести живой дымовой прогон с тестовым Telegram-ботом и локальным SOCKS5/HTTP-прокси по [TELEGRAM_SETUP.md](TELEGRAM_SETUP.md).
  2. Подключить выделенные тестовые ящики IMAP/SMTP (`AC04`, `AC15`) и выполнить регламентный модельный eval (`AC08`).
  3. Выполнить нагрузочный профиль (`AC16`), 24-часовой soak-тест (`AC17`), проверку на физическом Android (`AC13`) и единый `verify-durable --full` с новым журналом выходов дочерних процессов `ops/manage.py`.
