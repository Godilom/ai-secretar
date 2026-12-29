# AI Secretary v0.6.0 — Пошаговая инструкция по настройке Telegram и демонстрации

Эта инструкция предназначена для владельца проекта (подготовка стенда и демонстрация преподавателю).

---

## 1. Создание Telegram-бота

1. Откройте Telegram и найдите официального бота **@BotFather**.
2. Отправьте команду `/newbot`.
3. Введите отображаемое имя (например, `AI Secretary Demo`) и username бота (должен заканчиваться на `bot`, например `my_ai_secretary_bot`).
4. Скопируйте выданный **HTTP API Token** (`123456789:AA...`).
   - **Никогда не коммитьте токен в Git** и не передавайте его другим пользователям.
   - В `@BotFather` рекомендуется выполнить `/setjoingroups` → `Disable` (дополнительно к серверному запрету групповых чатов в `telegram-adapter`).

---

## 2. Безопасное добавление токена и параметров в `.env`

1. Если `.env` ещё не создан, инициализируйте локальную конфигурацию (она автоматически создаст независимые случайные `AGENT_API_KEY`, `CALENDAR_API_KEY`, `MAIL_CREDENTIALS_KEY` и `TELEGRAM_SERVICE_KEY` с ограниченными ACL):
   ```powershell
   ./secretary.ps1 init my-owner
   ```
2. Откройте `.env` (файл игнорируется Git и защищён правами владельца) и заполните блок Telegram:
   ```dotenv
   TELEGRAM_BOT_TOKEN=123456789:ВАШ_ТОКЕН_ОТ_BOTFATHER
   TELEGRAM_BOT_USERNAME=my_ai_secretary_bot
   # TELEGRAM_SERVICE_KEY уже сгенерирован командой init (если обновляете старый .env — укажите 64 hex-символа)
   NATIVE_TELEGRAM_PORT=8096

   # Режим подключения к Telegram Bot API: direct | http | https | socks5
   TELEGRAM_PROXY_MODE=direct
   TELEGRAM_PROXY_URL=
   ```
   - Если `TELEGRAM_BOT_TOKEN` оставить пустым, AI Secretary запустится **без Telegram** — Core, Agent, Calendar и Flutter работают полностью независимо.

---

## 3. Запуск AI Secretary

### Вариант A — Нативный запуск на Windows

```powershell
./secretary.ps1 setup
./secretary.ps1 build-web
./secretary.ps1 start
./secretary.ps1 status
```

В ответе `./secretary.ps1 status` проверьте, что `"telegram": "ok"` (если токен задан) или `"telegram": "disabled"` (если токен не задан).

### Вариант B — Docker Compose (с опциональным профилем `telegram`)

1. В `.env` добавьте `TELEGRAM_ADAPTER_URL=http://telegram:8096`.
2. Соберите Web и запустите стек с профилем `telegram`:
   ```powershell
   ./secretary.ps1 build-web
   docker compose --profile telegram build
   docker compose run --rm --no-deps core create-user my-owner
   docker compose --profile telegram up -d --wait
   docker compose --profile telegram ps
   ```
   Для защищённого HTTPS-контура используйте:
   ```powershell
   docker compose -f compose.yaml -f compose.tls.yaml --profile telegram up -d --wait
   ```

---

## 4. Подключение Telegram через Flutter

1. Откройте локальное приложение AI Secretary в браузере (`http://127.0.0.1:8080` или ваш `https://...` адрес) и войдите под своим логином.
2. Перейдите в **Настройки → Telegram**.
3. Убедитесь, что отображается статус `Сервис: активен` и имя бота `@my_ai_secretary_bot`.
4. Нажмите **«Подключить Telegram»**.
5. Приложение отобразит одноразовую ссылку `https://t.me/<bot>?start=<код>` (действует **10 минут**, одноразовая).
6. Откройте ссылку в Telegram (или отправьте `/start <код>` в **личном чате** с ботом).
7. Бот подтвердит привязку и покажет главное меню. В Flutter нажмите **«Обновить статус»** — статус изменится на `Подключён`.

---

## 5. Проверка уведомлений и сценариев

- В Telegram проверьте команды: `/start`, `/help`, `/inbox`, `/urgent`, `/drafts`, `/calendar`, `/today`, `/status`, `/settings`.
- В **Настройки → Уведомления** (в Flutter или `/settings` в Telegram) переключите `Только срочные письма` и `Тихие часы` — убедитесь, что настройки синхронизируются с Core.
- Откройте письмо в боте → нажмите **«Подготовить черновик (AI)»** → после уведомления о готовности черновика нажмите **«Предпросмотр и отправка»** → проверьте получателя, тему и текст.
- **Тест защиты от устаревшего подтверждения:** не нажимая «Подтвердить» в Telegram, отредактируйте этот же черновик в Flutter и сохраните его; затем нажмите старую кнопку подтверждения в Telegram — Core отклонит отправку (`Черновик изменился или предпросмотр устарел`).
- **Тест отключения:** нажмите **«Отключить»** в Flutter (или `/unlink` в Telegram) — старые кнопки бота перестанут действовать немедленно.

---

## 6. Проверка отказа прокси и сценарий демонстрации преподавателю

1. **Настройте локальный прокси** (см. [TELEGRAM_PROXY.md](TELEGRAM_PROXY.md)), укажите `TELEGRAM_PROXY_MODE=socks5` (или `http`) и `TELEGRAM_PROXY_URL=socks5://user:pass@127.0.0.1:1080`.
2. Перезапустите стек и проверьте операторскую диагностику адаптера (без секретов):
   ```powershell
   Invoke-RestMethod http://127.0.0.1:8096/diag
   ```
   Поле `proxy_target` покажет `socks5://127.0.0.1:1080 (auth-configured)` **без пароля** и без токена бота; `telegram_reachable: true`.
3. **Остановите прокси** и убедитесь:
   - в `telegram.log` фиксируются ошибки подключения к прокси и backoff **без прямого обхода** (прямого соединения с `api.telegram.org` не возникает);
   - Flutter, Core, почта и календарь продолжают работать без перебоев!
4. **Запустите прокси снова** — polling Telegram автоматически восстановится без перезапуска Core.
5. Для демонстрации резервного копирования с привязками Telegram выполните:
   ```powershell
   # Задайте пути к отдельному ключу и новому файлу архива по инструкции ниже.
   ./secretary.ps1 stop
   ./secretary.ps1 --config .local/default/instance.env backup $archive --key-file $backupKey
   ```
   Укажите конфигурацию именно остановленного профиля. Архив включает БД Core, Calendar и существующую Telegram SQLite, манифест, конфигурацию и настроенные ключи. [Создание ключа и восстановление](KEY_MANAGEMENT.md#зашифрованная-копия). Восстановление не запускает бота. Для проверки оставьте маркеры `restore.offline` на месте.


## Если стенд уже подготовлен

См. [запуск и личную проверку](REVIEW_V0.6.0.md). Для настроенного экземпляра пропустите init и регистрацию. Скопируйте одноразовую ссылку из настроек и откройте в личном чате. Не запускайте второй polling с тем же токеном. При конфликте 409 polling останавливается. Сначала установите, где работает другой обработчик. Проверяйте telegram_reachable и время последнего запроса через локальный /diag. Состояние службы в интерфейсе показывает доступность процесса.
