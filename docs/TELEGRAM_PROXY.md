# AI Secretary v0.6.0 — Настройка прокси для Telegram Adapter

## 1. Важное архитектурное разграничение

Следует чётко различать два независимых сетевых участка:

1. **Блокировка доступа сервера к Telegram Bot API (`api.telegram.org`):**
   Решается серверной настройкой прокси в `telegram-adapter` (`TELEGRAM_PROXY_MODE` + `TELEGRAM_PROXY_URL`).
2. **Блокировка Telegram на устройстве пользователя (смартфон/ПК):**
   Серверный прокси `telegram-adapter` **не** проксирует клиентское приложение Telegram на телефоне пользователя — для этого пользователю требуется собственный доступ к Telegram. При этом **Flutter Web, Desktop и Android остаются полностью независимыми от доступности Telegram**.

---

## 2. Поддерживаемые режимы (`TELEGRAM_PROXY_MODE`)

Настройки прокси являются **операторскими** (задаются в `.env` и передаются только процессу/контейнеру `telegram-adapter`). Пользователи из Flutter/Telegram не могут изменять адрес прокси.

| Режим | Значение `TELEGRAM_PROXY_MODE` | Пример `TELEGRAM_PROXY_URL` | Особенности |
|---|---|---|---|
| Прямой | `direct` (по умолчанию) | *(пусто)* | Прямое TLS-подключение к `api.telegram.org`; системные переменные `HTTP_PROXY`/`HTTPS_PROXY` игнорируются. |
| HTTP-прокси | `http` | `http://user:pass@127.0.0.1:8888` | HTTP CONNECT; проверка TLS целевого `api.telegram.org` всегда активна. |
| HTTPS-прокси | `https` | `https://user:pass@proxy.internal:8443` | TLS до прокси + TLS до `api.telegram.org`; при собственном CA укажите `TELEGRAM_PROXY_CA_FILE`. |
| SOCKS5-прокси | `socks5` | `socks5://user:pass@127.0.0.1:1080` | Реализация RFC 1928 + RFC 1929 на стандартной библиотеке Go; домен передаётся на прокси (`ATYP=0x03`, без локальной утечки DNS). |

---

## 3. Гарантии безопасности прокси

1. **Строгий запрет прямого fallback (`fail-closed`):**
   - При `TELEGRAM_PROXY_MODE` = `http` / `https` / `socks5` транспорт `http.Transport` физически допускает TCP-соединение **только** с адресом самого прокси (`proxyHost`).
   - При падении прокси запросы к Telegram API возвращают ошибку и переходят на exponential backoff с jitter. Прямое подключение к `api.telegram.org` невозможно.
   - Автоматически подтверждено тестом `TestProxyHTTPAndSOCKS5FailClosedNoDirectFallbackAndRedaction` (0 прямых обращений при остановке как HTTP, так и SOCKS5 прокси).
2. **Проверка TLS никогда не отключается:**
   - `MinVersion: tls.VersionTLS12`, `InsecureSkipVerify: false`.
   - При необходимости доверия корпоративному/тестовому CA используется явный `TELEGRAM_PROXY_CA_FILE`.
3. **Защита секретов в логах и диагностике:**
   - `TELEGRAM_BOT_TOKEN` и учётные данные из `TELEGRAM_PROXY_URL` автоматически вырезаются (`Redact` / `RedactedURL`) из всех сообщений журнала, ошибок и ответа `/diag`.
4. **Обработка ограничений Telegram API:**
   - При `HTTP 429` соблюдается `parameters.retry_after` (+ небольшой jitter).
   - Отказ прокси или остановка `telegram-adapter` не влияет на Core, Agent, Calendar MCP и Flutter.

---

## 4. Операторская диагностика

Операторская диагностика отделена от пользовательского интерфейса Flutter и доступна локально в контуре адаптера:

```powershell
# Нативный запуск
Invoke-RestMethod http://127.0.0.1:8096/diag
```

Ответ содержит `proxy_mode`, `proxy_target` (без логина/пароля), `telegram_reachable`, `bot_username`, счётчики `active_bindings`, `pending_notifications`, `unknown_notifications`, `dead_notifications` и обезличенную `last_telegram_error`. Пользовательский эндпоинт Core `GET /api/telegram/status` возвращает только безопасное состояние (`ok`/`unavailable`/`disabled`) и статус привязки владельца.


## Проверки v0.6.0

Приватный CA для HTTPS-прокси используется только для соединения с прокси. Конечная TLS-сессия использует системные корни. При настройке SOCKS5 с паролем анонимный режим отклоняется. Для действующего стенда используется явный HTTP CONNECT через настроенный системный прокси на loopback, без автоматического переключения на direct.
