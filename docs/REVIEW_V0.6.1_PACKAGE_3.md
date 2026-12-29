# AI Secretary v0.6.1 · Package 3 · Telegram Reliability & UX

- **Дата:** 2026-12-29
- **Ветка:** `feature/v0.6.1-package-3`
- **Базовая ветка / коммит:** `feature/v0.6.1-package-2` (`418f5a4045797c50f1fc640d1d3084eb29496cea`)
- **Схемы SQLite:** Core `v12`, Calendar MCP `v2`, Telegram Adapter `v1` (без изменения существующих пользовательских схем и миграций)
- **Итог локальной проверки:** **PASS (локальный и синтетический контур)** — 236 обязательных автотестов (Go 165, Agent 31, Flutter 40), Linux `go test -race` (**0 гонок**), `govulncheck` (**0 уязвимостей**), нативный регрессионный тест `test_proxy_reconnect`. Реальный Telegram Bot API и реальные почтовые серверы не использовались.

---

## 1. Аудит исходного состояния (`418f5a4`) и выявленные пробелы

Перед внесением изменений проверены все файлы `telegram-adapter/` (`bot.go`, `main.go`, `tg_client.go`, `outbox_worker.go`, `core_client.go`, `proxy.go`, `migrations.go`) и `go-gateway/telegram_bridge.go`.

| # | Область | Проблема в `418f5a4` | Исправление в Package 3 |
|---|---|---|---|
| **P3-01** | Навигация (`bot.go`) | Отсутствовали постоянная кнопка `🏠 Главное меню`, кнопка `⬅️ Назад` во вложенных разделах, пагинация назад (`⬅️ Стр. N`) и сохранение текущей страницы списка при открытии карточки письма или перезапуске адаптера. | Добавлено персистентное состояние навигации `nav:<binding_id>` в `adapter_state` (без миграции схемы), `⬅️ Назад` и `🏠 Главное меню` во всех вложенных экранах, возврат из карточки письма на точную страницу списка (`cat`, `page`), текстовый ярлык `"🏠 Главное меню"` и защита от пустых `callback_data` (`b.btn` / `b.addBtn`). |
| **P3-02** | Команды и лимиты (`bot.go`) | Неизвестные команды (`/foo`) молча открывали главное меню без объяснения; длинный календарь и длинные HTML-сообщения могли превысить лимит Telegram 4096 символов. | Добавлена явная обработка неизвестных команд с подсказкой и кнопкой `🏠 Главное меню`; добавлена пагинация календаря (8 событий/стр., переключение `1/7/14 дн.`) и HTML-безопасное ограничение длины `safeHTMLMessage` (≤ 3900 рун без разрыва тегов/сущностей). |
| **P3-03** | Повторные нажатия и 409 (`tg_client.go`, `bot.go`) | Telegram `400 Bad Request: message is not modified` на повторное нажатие кнопки считался ошибкой и сбрасывал `proxyHealthy=false`; конфликт `409` при одновременном переключении настроек уведомлений проглатывался молча. | `editMessageText` с `message is not modified` обрабатывается идемпотентно (`nil`, `proxyHealthy=true`); при `400` редактирования устаревшего сообщения выполнен fallback на `sendMessage`; `toggle_notif` при `409 Conflict` сообщает пользователю о конфликте и перезагружает актуальную версию настроек. |
| **P3-04** | Идемпотентность `update_id` (`bot.go`) | `HandleUpdate` записывал `status='processed'` до выполнения обработчика: при временной ошибке сети/Telegram ретрай того же `update_id` молча отбрасывался. | Введён цикл `in_progress` → `processed` по существующему столбцу `telegram_updates.status`: завершённые `update_id` идемпотентно пропускаются, прерванные на временной ошибке безопасно повторяются (побочные действия защищены атомарным `callback_tokens.consumed_at` + `Idempotency-Key`). |
| **P3-05** | Единственный poller (`main.go`) | Отсутствовала явная защита в процессе от запуска второго конкурентного цикла `getUpdates`. | Добавлен атомарный барьер `runSingleUpdatePoller` (`atomic.Bool.CompareAndSwap`); сохранена немедленная остановка polling при `409 Conflict` и восстановление после отказа прокси без прямого fallback. |
| **P3-06** | Живая проверка привязки и приватность (`bot.go`, `outbox_worker.go`, `go-gateway/telegram_bridge.go`) | Команды `/help`, `/unlink`, `cancel_send` не проверяли актуальность привязки в Core; `DeliverPending` не деактивировал локальную привязку при `401` от Core; `OutboxWorker.PollOnce` отправлял лишний ACK каждые 2 с простоя; `body_preview` передавал до 800 символов тела письма. | `verifyLiveBinding` выполняется для всех команд и действий (на `401` — немедленная деактивация привязки и очистка `callback_tokens`, на `503`/сбой Core — сохранение привязки и понятное сообщение с кнопкой «Повторить»); `DeliverPending` на `401` деактивирует привязку, а при недоступности Core остаётся fail-closed (`pending`); введён `acked_cursor:<binding_id>` в `adapter_state` (0 лишних ACK в простое, повтор только при неподтверждённом курсоре); `body_preview` сокращён до однострочного фрагмента ≤ 240 рун. |

---

## 2. Изменённые файлы

| Файл | Назначение изменений |
|---|---|
| `telegram-adapter/bot.go` | Полная навигация (`🏠 Главное меню`, `⬅️ Назад`, возврат на точную страницу списка, персистентный `navState`), неизвестные команды, пустые состояния, пагинация календаря, `safeHTMLMessage`, цикл `in_progress`→`processed` для `update_id`, `verifyLiveBinding` для всех команд/callback, обработка `409` настроек и Core outage. |
| `telegram-adapter/tg_client.go` | Идемпотентная обработка `editMessageText` `400 message is not modified`, корректное обновление `proxyHealthy` только на реальные транспортные/серверные/auth/409/429 ошибки. |
| `telegram-adapter/main.go` | Барьер единственного poller (`runSingleUpdatePoller`). |
| `telegram-adapter/outbox_worker.go` | `acked_cursor:<binding_id>` (отсутствие лишних ACK в простое и надёжный повтор отложенного ACK), немедленная деактивация привязки при `401` в `DeliverPending`, кнопка `🏠 Главное меню` в уведомлениях, `safeHTMLMessage` для уведомлений. |
| `go-gateway/telegram_bridge.go` | Минимизация передаваемого текста письма в Telegram (`compactSnippet(m.Body, 240)` вместо 800 символов). |
| `telegram-adapter/package3_ux_reliability_test.go` | Новый набор из 4 комплексных интеграционных тестов Package 3: навигация/все команды/пагинация/перезапуск, 20 конкурентных `send_confirm`/409/ретрай update, единственный poller/409/429/отказ и восстановление прокси, 3 владельца/Core outage/живой отзыв/отключение и перепривязка/idle ACK. |
| `telegram-adapter/telegram_adapter_test.go` | Адаптация вызова `sendPreviewForConfirm` к новым параметрам возврата `(backCat, backPage)`. |
| `go-gateway/v060_telegram_bridge_test.go` | Проверка лимита `body_preview <= 245` рун на детали письма для Telegram. |
| `docs/REVIEW_V0.6.1_PACKAGE_3.md` | Данный отчёт. |

---

## 3. Команды проверки и фактические результаты

Все тесты выполнялись локально на синтетических данных, mock Telegram Bot API и локальных контролируемых прокси; реальные письма, секреты и рабочие БД не использовались.

```powershell
$v = (Resolve-Path .local/venv-v040/Scripts/python.exe).Path
$env:GOPROXY = 'off'

# 1. Все обязательные Go-модули (go test, go vet, go mod verify)
& $v ops/required_tests.py go

# 2. Agent и Flutter (без пропусков)
& $v ops/required_tests.py agent
& $v ops/required_tests.py flutter

# 3. Регрессия нативного runtime proxy reconnect (Package 2 + Package 3)
& $v -m unittest discover -s ops -p test_runtime.py -k proxy_reconnect -v

# 4. Аудит уязвимостей Go
..\.local\scanbin\govulncheck.exe ./...  # в telegram-adapter, go-gateway, calendar-mcp

# 5. Linux Go Race Detector (go1.27.5 в Docker-контейнере)
#    cd /repo/telegram-adapter && go test -race -count=1 -v ./...
#    cd /repo/go-gateway && go test -race -count=1 -v -run ^TestV060 ./...
```

| Проверка | Фактический результат |
|---|---|
| `ops/required_tests.py go` | **PASS** — `go-gateway`: **139/139** (0 skip), `calendar-mcp`: **18/18** (0 skip), `telegram-adapter`: **8/8** (0 skip); во всех `go vet` и `go mod verify` = 0 |
| Linux `go1.27.5 -race` (`telegram-adapter` + Core `TestV060*`) | **PASS** — `telegram-adapter`: **8/8** (`9.889s`, **0 гонок**), `go-gateway`: **2/2** (`33.789s`, **0 гонок**) |
| `ops/required_tests.py agent` | **PASS** — **31/31** (0 skip, включая DST) |
| `ops/required_tests.py flutter` | **PASS** — **40/40** (0 skip), `flutter analyze --no-pub`: **0 issues** |
| `ops/test_runtime.py -k proxy_reconnect` | **PASS** — нативный запуск и восстановление proxy polling |
| `govulncheck` (3 Go-модуля) | **PASS** — **0 уязвимостей** |

---

## 4. Подтверждённые сценарии Package 3

1. **Навигация и UX:** все 10 команд (`/start`, `/help`, `/status`, `/inbox`, `/urgent`, `/drafts`, `/calendar`, `/today`, `/settings`, `/unlink`), неизвестные команды, текстовый ярлык `"🏠 Главное меню"`, пустые списки, многостраничные списки писем (`стр. 1 → стр. 2 → карточка #7 → перезапуск адаптера → ⬅️ Назад → стр. 2 → ⬅️ Назад → стр. 1`), пагинация длинного календаря с кириллицей (≤ 4096 символов), идемпотентные повторные нажатия (`message is not modified`).
2. **Конкурентность и надёжность:** 20 одновременных `send_confirm` по одному токену приводят ровно к **1** вызову Core `/send`; повторные `update_id` после завершения пропускаются, а прерванные на временной ошибке (`502`) безопасно повторяются; конфликт `409` настроек уведомлений обрабатывается с уведомлением и перезагрузкой; единственный poller блокирует повторный запуск; `409` от Telegram останавливает polling; `429` соблюдает `retry_after`; отказ и восстановление HTTP-прокси проходят с **0 прямых обращений** к Telegram API.
3. **Уведомления, Outbox и безопасность:** 3 независимых владельца без утечек и перехвата чужих callback; 0 лишних ACK при простое и сохранение ACK только после записи в SQLite; при недоступности Core (`503`) привязка сохраняется, а `DeliverPending` остаётся fail-closed (`pending`) и доставляет после восстановления; при отзыве привязки (`401`) `/help`, `/unlink`, `cancel_send` и `DeliverPending` немедленно деактивируют привязку; повторная привязка выдаёт новый `binding_id` и не оживляет старые `callback_tokens`; `body_preview` ограничен ≤ 240 рунами.

---

## 5. Ограничения

- Проверка выполнена против локального mock Telegram Bot API и локальных HTTP/SOCKS5 прокси; живой `api.telegram.org` с реальным токеном бота и реальные почтовые серверы не вызывались.
- Правка текста черновика и сверка `send_unknown` / `calendar_status='unknown'` намеренно остаются во Flutter (Telegram ограничивается безопасным просмотром, генерацией AI-черновика, подписанным предпросмотром и подтверждением).
- Серверный прокси `telegram-adapter` обходит блокировку Bot API со стороны сервера, но не влияет на сетевую доступность приложения Telegram на устройстве пользователя; Flutter и Core работают полностью независимо от Telegram.
- Полный прогон всех 27 тестов `ops` и `verify-durable --full` на Windows не повторялся в этом пакете (проверен целевой `test_runtime.py -k proxy_reconnect`); кроссплатформенный Linux CI проверяется в GitHub Actions после публикации ветки `feature/v0.6.1-package-3`.
