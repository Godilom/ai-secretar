# AI Secretary v0.5.3 — Mail & Calendar Reliability

- **Дата выпуска:** 2026-12-24
- **Рабочая ветка:** `feature/v0.5.3-mail-calendar-reliability`
- **Базовая ветка / коммит:** `review/v0.5.2` (`a9b7c8de2559f970c5203f05b129e83a1afc210d`)
- **Схемы SQLite:** Core **`v11`** (`PRAGMA user_version = 11`, транзакционная миграция поверх `v10`), Calendar MCP **`v2`** (без изменений)
- **Статус готовности:** локальный и контейнерный контур надёжности почты, календаря и пагинации реализован и верифицирован на синтетических данных, локальных транспортах и восстановленных копиях (**215 автотестов**, Linux Go `-race` **0 гонок**, `verify-durable --full` 15/15 стадий). Промышленное развёртывание и живые внешние провайдеры остаются заблокированными до закрытия эксплуатационных критериев (`AC04`, `AC08`, `AC13–AC18`).

---

## 1. Реализованная функциональность

### 1.1. Надёжность почты (закрытие `R33-R01`, `R35-R02`, честная обработка `R33-R08`, сверка `send_unknown`)

- **Управляемый initial backfill и инкрементальная синхронизация (`go-gateway/imap_sync.go`, `go-gateway/accounts.go`, `go-gateway/v11_mail_calendar_reliability.go`):**
  - Устранено ограничение синхронизации только непрочитанными письмами (`R33-R01`): добавлен режим `sync_mode='all'` (по умолчанию) с управляемой глубиной первоначальной загрузки `initial_backfill_days` (`1..365`, по умолчанию `14`), а также сохранён опциональный режим `unseen_only`.
  - В `mail_account_sync_state` сохраняются устойчивые курсоры (`last_uid`, `last_uidvalidity`, `backfill_completed`, `backfill_before_uid`, `last_sync_removed`).
  - Курсор `last_uid` продвигается по мере сохранения каждого письма (`advanceSyncCursor`), что позволяет безопасно продолжать синхронизацию после разрыва соединения без потери писем и без дублирования (`UNIQUE(owner_id, account_id, folder, uidvalidity, uid)`).
  - При смене `UIDVALIDITY` создаётся новая эпоха `mailbox_epochs`, старые письма и пользовательские черновики/решения сохраняются без перезаписи.
  - Реализовано отслеживание удалений/перемещений на сервере (`reconcileRemoteDeletions` с флагом `messages.remote_deleted = 1`) — локальная история и решения пользователя не уничтожаются.
- **Безопасная обработка вложений (`go-gateway/mail_reliability.go`, `app/lib/screens/email_screen.dart`):**
  - Выполнено ограниченное по памяти (`6 MiB` на парсинг MIME) извлечение вложений в таблицу `message_attachments` с жёсткими лимитами: не более **10 вложений** на письмо, не более **2 MiB** на файл и **5 MiB** суммарно на письмо.
  - Имена файлов санитизируются (`sanitizeAttachmentFilename`, удаление путей/управляющих символов), потенциально опасные исполняемые расширения и MIME-типы (`.exe`, `.bat`, `.cmd`, `.ps1`, `.sh`, `.msi`, `.vbs`, `.js`, `.scr`, `application/x-msdownload` и т.д.) и превышающие лимит вложения сохраняются только как метаданные с `blocked = 1` и `block_reason` (без хранения тела).
  - Безопасные вложения получают `SHA-256` и отдаются строго владельцу по `GET /api/emails/{id}/attachments/{att_id}` с заголовками `Content-Disposition: attachment`, `X-Content-Type-Options: nosniff` и `Content-Security-Policy: sandbox`.
  - В карточке письма Flutter добавлено отображение списка вложений с именем, размером, MIME-типом и индикатором блокировки; в списке писем отображается счётчик вложений.
- **Доверенные заголовки `Authentication-Results` (`R33-R08`, `go-gateway/mail_reliability.go`):**
  - Парсинг результатов SPF/DKIM/DMARC выполняется **только** для заголовков `Authentication-Results`, чей `authserv-id` совпадает с явно настроенным списком доверенных MX-хостов аккаунта (`mail_accounts.trusted_auth_hosts`) или переменной окружения `TRUSTED_AUTH_HOSTS`.
  - Заголовки от недоверенных серверов игнорируются; в JSON и интерфейсе явно передаётся `cryptographically_verified: false` (неподтверждённый заголовок никогда не выдаётся за локальную криптографическую проверку).
- **Сверка `send_unknown` через папку «Отправленные» (`go-gateway/mail.go`, `go-gateway/durable_runtime.go`, `go-gateway/v5_user_flow_api.go`, `go-gateway/imap_sync.go`):**
  - Перед отправкой SMTP генерируется детерминированный `Message-ID` (`generateOutgoingMessageID`) и сохраняется в `messages.sent_message_id` (и привязывается к `preview_token`).
  - В `POST /api/emails/{id}/reconcile` добавлено действие `action: "check_sent"` (с обязательным `expected_revision` и настраиваемой папкой `sent_folder`), проверяющее папку «Отправленные» по `HEADER Message-ID` через `SentFolderChecker`.
  - Если письмо подтверждено в «Отправленных», статус атомарно переводится в `sent`; если папка не поддерживается или письмо не найдено, статус остаётся `send_unknown` до явного ручного решения пользователя (`sent` или `draft_ready`). **Автоматическая повторная отправка никогда не выполняется.**

### 1.2. Надёжность календаря (закрытие `R50-L3`)

- **Серверная и пользовательская сверка `calendar_status='unknown'` (`go-gateway/calendar_reconcile.go`, `app/lib/screens/email_screen.dart`):**
  - Реализованы `GET /api/emails/{id}/calendar/reconcile` (история решений) и `POST /api/emails/{id}/calendar/reconcile` с обязательной проверкой `expected_revision` и действиями `verify` (проверка в Calendar MCP по `calendar_event_id` или `source_ref = message:<id>`), `confirm_created` и `confirm_absent`.
  - Все решения фиксируются в таблице истории `calendar_reconciliations` (owner-scoped).
  - При `verify`, если встреча фактически найдена в Calendar MCP, Core привязывает `calendar_event_id`, переводит `calendar_status` в `created` и исключает повторное создание встречи при потере ответа.
- **Сверка самостоятельных неопределённых операций календаря (`create`/`update`/`delete`):**
  - В `durable_jobs.go` (`settleResourceTx`) неопределённые исходы `calendar_create`/`update`/`delete` записываются в `calendar_operations` со статусом `unknown`.
  - Добавлены `GET /api/calendar/operations/unknown` и `POST /api/calendar/operations/{id}/reconcile` (`verify` / `confirm_applied` / `confirm_absent` с обязательным `expected_revision`).
- **Защита удаления аккаунта (`purgeAccount`):**
  - `POST /api/accounts/{id}/purge` продолжает блокировать удаление, пока существуют неразрешённые `send_unknown` или `calendar_status='unknown'`, и разрешает очистку сразу после подтверждённой сверки.
- **Многодневные события и часовые пояса (`app/lib/screens/calendar_screen.dart`, `calendar-mcp/sqlite_calendar.go`):**
  - В диалоге создания/редактирования событий Flutter добавлены раздельные поля даты начала и даты окончания (`Дата начала` / `Дата окончания`) и бейдж многодневного интервала в карточке события (Calendar MCP поддерживает многодневные интервалы до 31 суток с проверкой конфликтов и IANA TZ/DST).

### 1.3. Серверная пагинация, счётчики и интерфейс (закрытие `R50-L4`)

- **Keyset-пагинация со стабильным порядком (`go-gateway/mail_repository.go`, `go-gateway/api_actions.go`):**
  - `GET /api/emails` поддерживает `cursor` (`<received_at>:<id>`), `limit`, `category` (`waiting`/`all`/`drafts`/`urgent`/`sent`/`spam`), `unread=1`, `account_id` и `q` со стабильной сортировкой `(received_at DESC, id DESC)` и индексами `idx_messages_owner_received_id`, `idx_messages_owner_account_received_id`.
  - Обратная совместимость сохранена: по умолчанию возвращается JSON-массив писем с метаданными пагинации в заголовках `X-Next-Cursor`, `X-Has-More`, `X-Total-Matching`; при `envelope=1` возвращается структурированный объект с `items`, `next_cursor`, `has_more`, `total_matching` и `counts`.
- **Серверные счётчики (`GET /api/emails/counts`):**
  - Возвращает точные серверные счётчики по владельцу (и выбранному `account_id`): `total`, `waiting`, `unread`, `drafts`, `urgent`, `sent`, `spam`, `send_unknown`, `calendar_unknown`.
- **Интерфейс Flutter (`app/lib/screens/emails_screen.dart`, `app/lib/screens/accounts_screen.dart`, `app/lib/models.dart`):**
  - Подключены серверная пагинация («Загрузить ещё»), дедупликация по UID при догрузке страниц, серверные счётчики категорий и бейджа «Ждут решения», синхронизировано определение `Email.needsDecision` с серверным `waiting` (включая `send_unknown` и `calendar_status='unknown'`).
  - В редакторе почтового аккаунта добавлены настройки `sync_mode`, `initial_backfill_days`, `sent_folder` и `trusted_auth_hosts`.
  - Сохранены адаптивность, светлая/тёмная темы и RU/EN локализация.

### 1.4. Устойчивость БД и политика архивирования DLQ (закрытие `R40-R04`, `R40-R02`)

- **Изолированная проверка `SQLITE_FULL` / `ENOSPC` (`R40-R04`):**
  - В `TestV053SQLiteFullENOSPCAndDLQArchivePolicy` воспроизведён отказ `SQLITE_FULL` на отдельной временной БД через `PRAGMA max_page_count` без заполнения системного диска; подтверждён чистый rollback транзакции, `PRAGMA integrity_check = ok` и полное восстановление записи после освобождения лимита.
- **Безопасная политика хранения и архивирования DLQ (`R40-R02`, `go-gateway/calendar_reconcile.go`, `go-gateway/durable_runtime.go`):**
  - Добавлена таблица `durable_jobs_archive` (без приватных `payload`/`result` — только метаданные и код ошибки) и маршруты `GET /api/jobs/dlq/archive`, `POST /api/jobs/dlq/archive`.
  - Автоматическая очистка `pruneDurableHistory` архивирует устаревшие `dead`-задачи (старше 14 дней), но **принудительно запрещает архивирование** любых `dead`-задач, связанных с неразрешёнными `send_unknown` или `calendar_status='unknown'`.

---

## 2. Изменения схемы SQLite

Предыдущие миграции Core (`v1`–`v10`) и Calendar MCP (`v1`–`v2`) **не изменялись**.

- **Core SQLite `v11` (`go-gateway/v11_mail_calendar_reliability.go`):**
  - `mail_accounts`: добавлены `sync_mode`, `initial_backfill_days`, `sent_folder`, `trusted_auth_hosts`.
  - `mail_account_sync_state`: добавлены `backfill_completed`, `backfill_before_uid`, `last_sync_removed`.
  - `messages`: добавлены `is_unread`, `remote_deleted`, `message_id_header`, `sent_message_id`, `auth_results_json`, `attachment_count` + составные индексы `(owner_id, received_at DESC, id DESC)` и `(owner_id, account_id, received_at DESC, id DESC)`.
  - Новые owner-scoped таблицы с составными внешними ключами: `message_attachments`, `calendar_reconciliations`, `calendar_operations`, `durable_jobs_archive`.

---

## 3. Дефекты, выявленные и устранённые в ходе разработки v0.5.3

1. **Порядок валидации в `reconcileMessage` (`go-gateway/v5_user_flow_api.go`):** при добавлении `action: "check_sent"` проверка `expected_revision` выполнялась до валидации `resolution`, возвращая `409` вместо `400` на неверный `resolution` (поймано регрессионным `TestV050AccountPurgeBackupExportAndReconcile`, исправлено).
2. **Несогласованность фильтра `waiting` в Flutter (`app/lib/models.dart`):** клиентский `Email.needsDecision` не включал `send_unknown` и `calendar_status == 'unknown'`, из-за чего такие письма скрывались во вкладке «Ждут решения» при совпадении серверных счётчиков (поймано новым тестом `app/test/v053_reliability_test.dart`, исправлено).
3. **Устаревшее ожидание `schema_version == 10` (`ops/verify_durable.py`, `ops/verify_isolation.py`, `go-gateway/v5_user_flow_test.go`):** обновлено на `11` после добавления транзакционной миграции `v11`.

---

## 4. Фактические результаты тестирования на финальном дереве

Свободное место на диске `C:` до проверок: **13,31 ГБ**; после всех сборок и полного прогона: **7,99 ГБ** (выше безопасного порога 5 GiB).

### Автоматические тесты (215 тестов — 100% PASS)

| Модуль | Кол-во | Обычный прогон | Дополнительно |
|---|---|---|---|
| `go-gateway` | **125** (117 + 8 новых `TestV053*`, вкл. 2000 писем / 3 владельцев / `SQLITE_FULL` / DLQ) | **PASS** (`68.258s`) | `go vet` PASS; Linux `-race` (`699.780s`, **0 гонок**) |
| `calendar-mcp` | **18** | **PASS** (`1.402s`) | `go vet` PASS; Linux `-race` (`3.818s`, **0 гонок**) |
| `agent` | **31** | **PASS** (`30 ok + 1 skip` `tzdata` на Windows) | **31 / 31 PASS** в Linux-контейнере с `tzdata`; `pip check` PASS |
| `ops` | **5** (`2 snapshot` + `3 protected_backup`) | **PASS** (`64.078s`, запуск восстановленного Core v11 по TLS) | `integrity_check = ok` |
| `app` (Flutter) | **36** (34 + 2 новых в `v053_reliability_test.dart`) | **PASS** (`15s`) | `flutter analyze --no-pub`: **0 issues**; Flutter Web build: **PASS** |

### Полная верификация (`secretary.ps1 verify-durable --full` — 15/15 стадий PASS)

| Стадия | Статус | Фактический результат |
|---|---|---|
| `doctor` | **PASS** | Python 3.13.0, Go 1.27.5, Flutter 3.50.0, Docker Engine 29.9.1, Ollama |
| `automated suites` | **PASS** | Все 215 тестов Go / Calendar / Agent / ops / Flutter |
| `go vet` (`go-gateway`, `calendar-mcp`) | **PASS** | 0 предупреждений |
| `migration + backup restore` | **PASS** | Core `schema=11`, Calendar `schema=2`, `legacy_emails=32`, `unassigned_events=3`, `integrity_check ok` |
| `forced Core crash + recovery` | **PASS** | Первичный прогон выявил устаревшее `schema_version == 10` в `ops/verify_durable.py`; после обновления на `11` повторный прогон завершён с кодом `0` (`37s`): lease reclaimed, 1 durable job / 2 attempts, Outbox replay/ACK, изоляция 3 владельцев, WAL/integrity OK |
| `dependency audits` (`govulncheck`, `pip-audit`) | **PASS** | **0 уязвимостей** в Go и `.local/venv-v040`; `orjson` отсутствует |
| `protected backup` | **PASS** | 3/3 теста (вкл. keyring v2, блокировку `<db>.lock` и запуск восстановленного Core v11 по TLS) |
| `Flutter Web build` | **PASS** | Сборка `.local/web` (`66.9s`) |
| `first owner setup + restart` | **PASS** | Fresh setup, onboarding, web storage, restart & login |
| `native + Edge + local Ollama` | **PASS** | Вход, карточка, signed preview, отмена, шифротекст черновика, рестарт |
| `Compose + local Ollama` | **PASS** | Сквозной прогон с пересобранным Core v11 и Ollama |
| `Compose security boundaries + Linux Agent` | **PASS** | `AGENT_ISOLATION_OK`, `CALENDAR_ISOLATION_OK`, `CORE_BOUNDARY_OK`, Linux Agent `31/31` |
| `native TLS + Edge HTTPS` | **PASS** | Реальный Edge по HTTPS (`ignore_https_errors=False`), `HttpOnly` cookie, CSRF, reload, multi-tab 401 |
| `Compose TLS` | **PASS** | Единственный порт у `proxy`, TLS 1.3, cookie, Outbox long-poll, CSRF 403 без сбросов |
| `Go race detector` (Linux container) | **PASS** | `go-gateway` (`699.780s`) + `calendar-mcp` (`3.818s`) — **0 data races** |

> [!NOTE]
> **Не выполнялись** (не заявляются как `PASS`): подключение к реальным внешним почтовым/календарным провайдерам (`AC04`, `AC12`, `AC15`), физическое Android-устройство (`AC13`, `AC18`), Telegram-микросервис (`AC14`, перенесён в `v0.6.0`), модельный eval `evals/cases.json` (`AC08`), 30-минутная нагрузка (`AC16`), 24-часовой soak (`AC17`) и эксплуатационный RPO/RTO/reboot-прогон на целевом Linux-узле (`AC18`).

---

## 5. Реестр рисков (закрытые и оставшиеся)

| Риск | Статус после v0.5.3 | Комментарий |
|---|---|---|
| **`R33-R01`** (UNSEEN-only пропуск прочитанных писем) | **Закрыт (синтетика/локальный IMAP)** | Реализованы `sync_mode='all'`, `initial_backfill_days`, инкрементальный UID-курсор, обработка `UIDVALIDITY` и `remote_deleted`. Проверка на живых провайдерах относится к `AC04`. |
| **`R35-R02`** (вложения писем) | **Закрыт** | Ограниченное извлечение (10 файлов, 2 MiB/файл, 5 MiB/письмо), санитизация имён, блокировка исполняемых типов, SHA-256, изолированное скачивание с `sandbox` CSP и отображение в Flutter. |
| **`R33-R08`** (SPF/DKIM/DMARC) | **Снижен (честная модель без ложных заявлений)** | Учитываются только `Authentication-Results` от явно заданных `trusted_auth_hosts`/`TRUSTED_AUTH_HOSTS` с явным `cryptographically_verified: false`. Локальная криптографическая проверка DKIM/ARC остаётся вне объёма. |
| **`R50-L3`** (сверка `calendar_status='unknown'` и многодневные события) | **Закрыт** | Реализованы `GET/POST /api/emails/{id}/calendar/reconcile`, `calendar_reconciliations`, `calendar_operations`, проверка в Calendar MCP по `source_ref`, разблокировка `purgeAccount` после сверки, многодневные события в Flutter. |
| **`R50-L4`** (пагинация писем и серверные счётчики) | **Закрыт** | Серверная keyset-пагинация `(received_at DESC, id DESC)`, `GET /api/emails/counts`, проверено на 2000 синтетических писем и 3 владельцах, дедупликация в Flutter. |
| **`R40-R02`** (политика архивирования DLQ) | **Закрыт** | `durable_jobs_archive` без приватных `payload`/`result`, автоматическое и ручное архивирование с блокировкой для неразрешённых `send_unknown`/`calendar_status='unknown'`. |
| **`R40-R04`** (`SQLITE_FULL`/`ENOSPC`) | **Закрыт (изолированный тест)** | Воспроизведено через `PRAGMA max_page_count` на временной БД: корректный rollback, `integrity_check = ok`, восстановление после снятия лимита. |
| `R33-R03`, `R33-R04`, `R50-L1`, `R50-L2`, `R33-R06`, `R33-R07`, `R33-R09` | **Сохранены закрытыми (без регрессий)** | Подтверждены полным `verify-durable --full` (TLS, Edge HTTPS, keyring, protected backup, 0 CVEs). |
| `R40-R01`, `R40-R03` | **Открыты** | Одноузловой SQLite (осознанное архитектурное ограничение текущего этапа), live-тесты внешних провайдеров. |

---

## 6. Обновлённые статусы `AC01–AC18`

| AC | Статус после v0.5.3 | Основание |
|---|---|---|
| AC01 | Частично | 215 тестов, `go vet`, `flutter analyze`, Web build, Linux `-race` (0 гонок), 0 CVEs; две чистые установки на отдельном хосте и удалённый CI не выполнялись. |
| **AC02** | **Пройден (синтетика и восстановленные копии)** | Core `v11`, Calendar `v2`, миграции с rollback-проверкой, online snapshot + зашифрованный `protected_backup.py` с запуском восстановленного Core v11. |
| **AC03** | **Пройден (без Telegram)** | 3 владельца изолированы во всех новых и прежних API (включая вложения, пагинацию на 2000 писем, сверку Sent/Calendar, DLQ-архив), Docker-сети проверены. |
| AC04 | Частично (усилен) | Реализованы backfill/UID-курсор/UIDVALIDITY/вложения/Sent-сверка на синтетике; живые внешние IMAP/SMTP не подключались. |
| AC05 | Частично (сохранён) | Все гарантии v0.5.2 (TLS 1.3, Edge HTTPS, cookie/CSRF, keyring, ACL, 0 CVEs) подтверждены без регрессий; физический Android и живые провайдеры не проверялись. |
| AC06 | Частично | `SIGKILL` recovery, Durable Jobs, `SQLITE_FULL` rollback и DLQ-архив подтверждены; 15-минутный прогон на 100 реальных письмах не выполнялся. |
| AC07 | Частично (усилен) | Подписанный `preview_token`, `Message-ID`, сверка `send_unknown` через «Отправленные» без авто-повтора; живой SMTP не подключался. |
| AC08 | Не проверен | 3 прогона `evals/cases.json` не выполнялись. |
| **AC09** | **Пройден (одноузловой Core + Flutter)** | Outbox long-poll (HTTP и HTTPS/Proxy), курсоры, replay, ACK и дедупликация подтверждены. |
| AC10 | Частично | `smoke_setup.py`, 5-шаговый мастер и настройки аккаунтов подтверждены; пилот с 5 пользователями не проводился. |
| **AC11** | **Пройден (Web / синтетика)** | Серверная keyset-пагинация проверена на 2000 писем, серверные счётчики, дедупликация, зашифрованный `DraftStore`, `expected_version`, рестарт. |
| **AC12** | **Пройден (локальный SQLite)** | CRUD, TZ/DST, многодневные события, конфликты, сверка `calendar_status='unknown'` и `calendar_operations`; внешние календари не подключались. |
| AC13 | Частично | Flutter Web (Edge HTTP/HTTPS) и 36 тестов пройдены; физический Android не проверялся. |
| AC14 | Не проверен | Telegram-микросервис перенесён в `v0.6.0`. |
| AC15 | Частично | Native/Compose отказы и восстановление проверены; живые почтовые/календарные провайдеры не подключались. |
| AC16 | Не проверен | 30-минутный нагрузочный тест не проводился. |
| AC17 | Не проверен | 24-часовой soak-тест не проводился. |
| AC18 | Частично | Зашифрованное резервирование и запуск восстановленного Core v11 подтверждены; автозапуск после reboot, production RPO/RTO и Android release не проверялись. |

---

## 7. Рекомендации для `v0.6.0` — Telegram Microservice

1. **Изолированная граница сервиса:** реализовать Telegram-адаптер отдельным микросервисом (`telegram-adapter`), без прямого доступа к `secretary.db`, `calendar.db`, `MAIL_KEYRING_FILE` и почтовым секретам. Вся работа с Core — только через подписанный межсервисный контракт (аналогично `AISec-Service-V1` с явными scopes и replay-защитой).
2. **Собственное локальное хранилище адаптера:** отдельные таблицы `telegram_bindings` (привязка `(owner_id, chat_id)` с одноразовым кодом подтверждения из UI Core), `telegram_inbox` (идемпотентность `update_id`) и `telegram_deliveries` (доставка уведомлений из Core Outbox с курсором и ACK).
3. **Сетевая безопасность и прокси:** явная настройка `TELEGRAM_PROXY_URL` без негласного прямого fallback; в Compose адаптер помещается в выделенную сеть без доступа к `calendar_internal` и `core_data`.
4. **Защита от утечек и злоупотреблений:** жёсткий запрет групповых, канальных и непривязанных чатов; обязательное подтверждение отправки письма и изменений календаря через Core (никогда не обходить `preview_token` и `require_send_confirmation`); корректная обработка `429 retry_after` и длинных сообщений.
5. **Верификация:** обязательные конкурентные тесты под Linux `go test -race`, 3-owner изоляция чатов, проверка отзыва привязки/сессии и запрет утечек чужих писем/календарей в уведомлениях.
