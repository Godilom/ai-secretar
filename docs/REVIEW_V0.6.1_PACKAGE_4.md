# AI Secretary v0.6.1 · Package 4 · UI/UX Stabilization

- **Дата:** 2026-12-29
- **Ветка:** `feature/v0.6.1-package-4`
- **Базовая ветка / коммит:** `feature/v0.6.1-package-3` (`6d06773899c443c8e4cd9fd8c640a0c203fa6618`)
- **Область изменений:** клиент Flutter (`app/lib/`, `app/test/`), без изменений SQLite-схем, Core API, Agent и Telegram Adapter
- **Итог локальной проверки:** **PASS** — `flutter analyze --no-pub` (**0 issues**), обязательный набор Flutter (**46/46**, `0 skipped`), Windows DPAPI (**1/1**), сборка Flutter Web (`--no-web-resources-cdn`), регрессия `telegram-adapter` (**8/8**) и Python Agent (**31/31**), рендеринг мобильных (`320×640` при `1.3×` text scale и `360×740`), планшетных (`768×1024`) и десктопных (`1280×800`) экранов с **0 RenderFlex-переполнениями**.

---

## 1. Аудит исходного состояния (`6d06773`) и реестр дефектов (P0–P3)

Перед изменениями проверены все 17 исходных файлов `app/lib/`, 5 тестовых файлов `app/test/`, отчёты `RELEASE_V0.6.1_PACKAGE_1.md`, `REVIEW_V0.6.1_PACKAGE_2.md`, `REVIEW_V0.6.1_PACKAGE_3.md`, `AUDIT_V0.6.1.md` и `REFACTOR_PLAN.md`, а также сняты эталонные скриншоты мобильной (`360×740`) и десктопной (`1280×800`) вёрстки.

Критичных дефектов **P0** (утечка данных другого владельца, повторная SMTP-отправка, раскрытие секретов, повреждение БД) в клиентском контуре не обнаружено.

| ID | Приоритет | Область | Обнаруженная проблема в `6d06773` | Исправление в Package 4 |
|---|---|---|---|---|
| **P4-01** | **P1** | `JobsScreen` (`jobs_screen.dart`, A13) | `IndexedStack` держал периодический таймер `10s` активным даже на скрытых вкладках; `_load()` не имел счётчика поколений и проверки токена сессии, позволяя задержанному ответу старого фильтра перезаписать новый. | Передан флаг `isActive` из `WorkspaceShell` — таймер паузится при скрытой вкладке и обновляется при активации; добавлен монотонный счётчик `_request`, проверка `api.token` и `_cancellingIds` / `_openingDetail` против двойных нажатий. |
| **P4-02** | **P1** | Безопасность действий (`workspace_shell.dart`, `settings_screen.dart`) | Кнопка «Выйти на всех устройствах» (`logoutAll`) немедленно отзывала все сессии и привязку Telegram без диалога подтверждения и без защиты от повторного нажатия. | Вынесен общий поток `features/auth/logout_flow.dart` с обязательным диалогом подтверждения `confirmLogoutAll()` и защитой `_loggingOut`. |
| **P4-03** | **P1** | Ложный успех и гонки (`email_screen.dart`, `calendar_screen.dart`, `accounts_screen.dart`, `settings_screen.dart`, `onboarding_screen.dart`) | `_addToCalendar()` показывал «Добавлено в календарь» даже если сервер вернул `calendar_status='unknown'`; действия на экранах не имели entry-guard (`if (_working) return;`, `if (_busyIds.contains(id)) return;`); `_load()` в Calendar/Accounts/Email/Settings не отбрасывал устаревшие ответы; `_loadAux()` в Settings выполнял 5 запросов последовательно. | `_addToCalendar()` проверяет `calendarStatus == 'unknown'` и `calendarEventId.isNotEmpty` до показа успеха; добавлены entry-guards против двойного нажатия, монотонные счётчики запросов и параллельный `Future.wait` в `SettingsScreen._loadAux()`. |
| **P4-04** | **P2** | Мобильная адаптация 320–430 px (A13) | Воспроизведено 3 `RenderFlex overflow` уже на `360×740`: IMAP/SMTP строки в `AccountsScreen` (`+54px`, `+56px`), строка задачи + `DLQ (остановлено)` в `JobsScreen` (`+96px`/`+111px`); `SegmentedButton` «Внешний вид» разрывал слова («Систе/мная», «Светла/я»); заголовок «Аккаунты» обрезался в AppBar; фиксированная ширина KPI-плиток `108px` оставляла пустую полосу справа; диалоги имели жёсткую ширину `420–460px` и не складывали парные поля. | Добавлены адаптивные примитивы `ResponsiveFieldAction`, `ResponsiveFieldPair`, `ResponsiveDialogContent`, адаптивный `SectionCard` и `InlineAlert`; `Flexible` в `_metaChip`, `Wrap` в карточках `JobsScreen`, адаптивная сетка KPI (`2/3/6` колонок), компактная кнопка `+` в AppBar `AccountsScreen`, перенос поиска и диапазона в `CalendarScreen`. Результат: **0 RenderFlex-ошибок** на `320×640` при `1.3×` text scale. |
| **P4-05** | **P2** | Навигация, «Сегодня», состояние вкладок | Отсутствовала сводка «Сегодня» и диапазон `Сегодня (1д)` в календаре; при изменении ширины окна через брейкпоинт `720px` `IndexedStack` пересоздавался и сбрасывал состояние вкладок (поиск, скролл); отсутствовал планшетный компактный `NavigationRail`; Telegram был запрятан глубоко в 14 секциях Settings без быстрых переходов и таймера срока кода; `EmailScreen` не имел заголовка в AppBar; `OnboardingScreen`, открытый из Настроек, не имел кнопки закрытия назад; версия в «О приложении» оставалась `v0.5.0`. | Реализован `AdaptiveWorkspaceScaffold` (3 брейкпоинта: `<720px` `NavigationBar`, `720–1039px` компактный `NavigationRail`, `≥1040px` расширенный `NavigationRail`) с постоянным `GlobalKey` (`_pagesKey`) — состояние вкладок сохраняется при ресайзе; добавлена карточка `TodaySummaryCard` и фильтр `Сегодня` в `CalendarScreen` с быстрыми переходами в `Ждут решения`/`Срочные`/`Черновики`; добавлены быстрые чипы перехода в `SettingsScreen`, живой обратный отсчёт кода в `TelegramSettingsSection`, кнопка возврата `onClose` в `OnboardingScreen`, заголовок в `EmailScreen` и версия `v0.6.1`. |
| **P4-06** | **P2** | Локализация RU/EN и валидация | `shortDate`, `fullDate`, `dayTitle`, `formatEpochMs`, `_OfflineSessionScreen`, статусы синхронизации/доставок и часть строк `LoginScreen`/`OnboardingScreen` были жёстко зашиты на русском; невалидный интервал синхронизации в Settings молча игнорировался. | Полная двуязычность RU/EN во всех форматтерах (`shared/i18n/formatters.dart`), `OfflineSessionScreen`, `LoginScreen`, `OnboardingScreen`, `AccountsScreen`, `JobsScreen`; добавлена явная валидация интервала синхронизации (`30–86400`) и формата тихих часов (`ЧЧ:ММ`). |
| **P4-07** | **P2** | Шум плагина уведомлений (`notifications.dart`) | Каждый запуск `flutter test` выводил 55 строк `LateInitializationError` из-за повторных вызовов `_notifications.init()` без привязки платформенного плагина. | Убран дублирующий вызов `init()` из `EmailsScreen` при общем `LiveUpdates`, добавлен флаг `_initAttempted` и корректная обработка отсутствующего headless-плагина. |
| **P4-08** | **P3** | Структура кода и дублирование (A14) | 70 строк диалога logout дублировались между `WorkspaceShell` и `EmailsScreen`; `accounts_screen.dart` и `settings_screen.dart` перекрёстно импортировали `onboarding_screen.dart` ради `mailPresets` и `commonTimezones`; `settings_screen.dart` достигал 1359 строк; токены отступов/радиусов/брейкпоинтов были разбросаны по экранам. | Начата постепенная feature-first / FSD-адаптированная структуризация (`app/`, `shared/`, `entities/`, `features/`, `widgets/`) с сохранением 100% обратной совместимости всех публичных импортов через barrel `ui.dart`. |

---

## 2. Целевая структура Flutter (адаптированный FSD) и карта переноса

Перенос выполнен постепенно без массового переписывания и без ломки существующих импортов тестов (`package:secretary_app/ui.dart`, `main.dart`, `api.dart`, `models.dart`).

```text
app/lib/
├── main.dart                                    # Тонкая точка входа и управление сессией
├── ui.dart                                      # Совместимый barrel-фасад -> re-export shared/*
├── api.dart, models.dart, l10n.dart, live.dart  # Существующий транспорт и DTO (без ломки импортов)
├── client_storage.dart, draft_store.dart, notifications.dart, attachment_save*.dart
├── app/
│   └── offline_session_screen.dart              # Двуязычный экран восстановления оффлайн-сессии (вынесен из main.dart)
├── shared/
│   ├── theme/
│   │   ├── app_tokens.dart                      # AppBreakpoints, AppSpacing, AppRadii
│   │   └── app_theme.dart                       # Единая тема buildTheme(light/dark), parseThemeMode, statusColors
│   ├── i18n/
│   │   └── formatters.dart                      # Двуязычные RU/EN даты, статусы задач/синхронизации/доставок, коды ошибок
│   └── ui/
│       ├── status_pills.dart                    # Pill, StatusPill, UrgentPill, SenderAvatar, senderName/Address
│       └── layout_primitives.dart               # Адаптивные SectionCard, InlineAlert, ResponsiveFieldAction/Pair, ResponsiveDialogContent, CenteredContent, SkeletonList, EmptyState
├── entities/
│   └── mail/
│       └── mail_presets.dart                    # MailProviderPreset, mailPresets, commonTimezones (убраны перекрёстные импорты экранов)
├── features/
│   ├── auth/
│   │   └── logout_flow.dart                     # Единый поток confirmAndLogout / performServerLogout / confirmLogoutAll
│   └── telegram/
│       └── telegram_settings_section.dart       # Секция Telegram с живым таймером срока действия одноразового кода
├── widgets/
│   └── workspace/
│       ├── adaptive_navigation.dart             # AdaptiveWorkspaceScaffold (Mobile Bar / Tablet Compact Rail / Desktop Extended Rail)
│       └── today_summary_card.dart              # Сводка «Сегодня / Today» с 1-tap переходами
└── screens/                                     # Существующие экраны (следующий шаг переноса в pages/ — по одному экрану в будущих итерациях)
```

---

## 3. Скриншоты «до / после» ключевых исправлений

Скриншоты сняты на одинаковых синтетических данных с реальными системными шрифтами и иконками (`360×740` для мобильной версии и `1280×800` для десктопа):

| Экран | До (`6d06773`, `3` RenderFlex-ошибки) | После (`Package 4`, `0` RenderFlex-ошибок) | Ключевое изменение |
|---|---|---|---|
| **Мобильный Календарь (360×740)** | ![before_mobile_calendar](screenshots/v0.6.1-package-4/before_mobile_calendar.png) | ![after_mobile_calendar](screenshots/v0.6.1-package-4/after_mobile_calendar.png) | Полноширинный поиск, переключатель `Сегодня / 7д / 14д / 30д`, карточка сводки «Сегодня» со счётчиками и переходами. |
| **Мобильные Аккаунты (360×740)** | ![before_mobile_accounts](screenshots/v0.6.1-package-4/before_mobile_accounts.png) | ![after_mobile_accounts](screenshots/v0.6.1-package-4/after_mobile_accounts.png) | Устранены `+54px` и `+56px` переполнения IMAP/SMTP, заголовок «Аккаунты» полностью читаем, компактная кнопка `+`, локализованный статус «Готов». |
| **Мобильные Задачи и Outbox (360×740)** | ![before_mobile_jobs](screenshots/v0.6.1-package-4/before_mobile_jobs.png) | ![after_mobile_jobs](screenshots/v0.6.1-package-4/after_mobile_jobs.png) | Устранено переполнение `+96px/+111px` на карточке `#51`, адаптивная KPI-сетка на всю ширину, полностью читаемый переключатель `Доставки Outbox (1)`. |
| **Мобильные Настройки (360×740)** | ![before_mobile_settings](screenshots/v0.6.1-package-4/before_mobile_settings.png) | ![after_mobile_settings](screenshots/v0.6.1-package-4/after_mobile_settings.png) | Быстрые чипы перехода (`Telegram`, `ИИ`, `Уведомления`, `Безопасность`), ровный `SegmentedButton` темы без разрыва слов, адаптивный блок поля + кнопки `Сохранить`. |
| **Десктоп Входящие (1280×800)** | ![before_desktop_inbox](screenshots/v0.6.1-package-4/before_desktop_inbox.png) | ![after_desktop_inbox](screenshots/v0.6.1-package-4/after_desktop_inbox.png) | Единая боковая панель с бейджами, версией `v0.6.1`, ровным выравниванием контента (`CenteredContent`) и профилем внизу. |

---

## 4. Изменённые и добавленные файлы

### Новые файлы
- `app/lib/shared/theme/app_tokens.dart`
- `app/lib/shared/theme/app_theme.dart`
- `app/lib/shared/i18n/formatters.dart`
- `app/lib/shared/ui/status_pills.dart`
- `app/lib/shared/ui/layout_primitives.dart`
- `app/lib/entities/mail/mail_presets.dart`
- `app/lib/features/auth/logout_flow.dart`
- `app/lib/features/telegram/telegram_settings_section.dart`
- `app/lib/widgets/workspace/adaptive_navigation.dart`
- `app/lib/widgets/workspace/today_summary_card.dart`
- `app/lib/app/offline_session_screen.dart`
- `app/test/v061_package4_ui_ux_test.dart`
- `docs/REVIEW_V0.6.1_PACKAGE_4.md`
- `docs/screenshots/v0.6.1-package-4/*.png`

### Изменённые файлы
- `app/lib/ui.dart` (переведён на barrel-реэкспорт `shared/*`)
- `app/lib/main.dart` (использует `OfflineSessionScreen`, убрана внешняя обрезка `maxWidth: 1280` вокруг `NavigationRail`)
- `app/lib/notifications.dart` (устранены повторные `init()` и 55 строк тестового шума `LateInitializationError`)
- `app/lib/screens/workspace_shell.dart` (`AdaptiveWorkspaceScaffold`, `_pagesKey`, `isActive`, `confirmLogoutAll`, передача счётчиков и переходов)
- `app/lib/screens/login_screen.dart` (компактные отступы на 320px, полный RU/EN, защита от переполнения адреса сервера, `SizedBox` перед кодом настройки)
- `app/lib/screens/emails_screen.dart` (удалён дубликат logout-диалогов, подключён `onOpenSettings`, `requestedCategory`, двуязычная дата, пауза таймера при `!isActive`)
- `app/lib/screens/email_screen.dart` (заголовок AppBar, `_loadSeq`, double-tap guards на всех операциях, устранение ложного успеха календаря при `calendar_status='unknown'`, двуязычные даты, адаптивный заголовок редактора)
- `app/lib/screens/calendar_screen.dart` (сводка «Сегодня», диапазон `1д / 7д / 14д / 30д`, адаптивная шапка поиска, адаптивный диалог событий, `_request` и `_busyOpIds`/`_busyEventIds`)
- `app/lib/screens/accounts_screen.dart` (устранено переполнение `_metaChip`, компактная шапка AppBar, локализованный `humanSyncStatus`, `_request` + `_busyIds` guard, адаптивный редактор)
- `app/lib/screens/jobs_screen.dart` (пауза таймера при `!isActive`, `_request` + проверка сессии, `_cancellingIds`, адаптивная KPI-сетка, `Wrap` в карточках без переполнения, адаптивный диалог деталей)
- `app/lib/screens/settings_screen.dart` (параллельный `_loadAux` с `_loadSeq`, чипы быстрого перехода, `TelegramSettingsSection`, `ResponsiveFieldAction`, компактный выбор темы, валидация интервала и тихих часов, `v0.6.1`)
- `app/lib/screens/onboarding_screen.dart` (реэкспорт `entities/mail/mail_presets.dart`, кнопка возврата `onClose`, double-tap guards, двуязычное название аккаунта, адаптивные поля)

---

## 5. Выполненные проверки и команды

```powershell
# 1. Статический анализ Flutter
Push-Location app; flutter --no-version-check analyze --no-pub; Pop-Location

# 2. Все обязательные Flutter-тесты (включая 6 новых наборов Package 4)
.local\venv-v040\Scripts\python.exe ops/required_tests.py flutter

# 3. Тест Windows DPAPI
.local\venv-v040\Scripts\python.exe ops/required_tests.py dpapi

# 4. Сборка Flutter Web (как в GitHub Actions)
Push-Location app
flutter --no-version-check build web --no-pub --no-web-resources-cdn --dart-define=API_URL= --output ../.local/web
Pop-Location

# 5. Регрессия Telegram Adapter и Python Agent
.local\venv-v040\Scripts\python.exe ops/required_tests.py go telegram-adapter
.local\venv-v040\Scripts\python.exe ops/required_tests.py agent
```

| Проверка | Фактический результат |
|---|---|
| `flutter analyze --no-pub` | **PASS** — `No issues found! (6.0s)` |
| `ops/required_tests.py flutter` | **PASS** — **46/46 passed, 0 skipped** (40 существующих + 6 новых Package 4) |
| `ops/required_tests.py dpapi` | **PASS** — **1/1 passed, 0 skipped** |
| `flutter build web --no-pub --no-web-resources-cdn` | **PASS** — `√ Built ..\.local\web (98.2s)`, `Wasm dry run succeeded` |
| `ops/required_tests.py go telegram-adapter` | **PASS** — **8/8 passed, 0 skipped** |
| `ops/required_tests.py agent` | **PASS** — **31/31 passed, 0 skipped** |

### Что не выполнялось локально в Package 4
- Сборка и запуск Android APK на физическом Android-устройстве (в CI сборка APK доступна по `workflow_dispatch`; адаптация `320–430px` и `1.3×` text scale проверена автоматизированными widget-тестами и визуальной съёмкой).
- Повторный полный прогон Go `go-gateway` / `calendar-mcp` / `ops` локально на Windows (исходные файлы Go и Ops в Package 4 не изменялись; полный кроссплатформенный прогон всех 6 джобов выполняется в GitHub Actions ниже).
- Живые IMAP/SMTP-подключения и реальный Telegram Bot API не использовались.

---

## 6. Результат GitHub Actions

- **Ветка:** `feature/v0.6.1-package-4`
- **Проверенный SHA:** `0c7549477babd33615ea068e6cc2fff9af242784`
- **Запуск:** [Local stack checks · #52609164305](https://github.com/daniyalvaleev-png/ai-secretary/actions/runs/52609164305) — **SUCCESS (6/6 джобов)**

| Задание CI | Статус | Ссылка |
|---|---|---|
| `client-and-compose` (Flutter analyze, 46/46 tests, Web build, Compose smoke) | **SUCCESS** | [job 162794620918](https://github.com/daniyalvaleev-png/ai-secretary/actions/runs/52609164305/job/162794620918) |
| `windows-dpapi` (Windows Server 2022 DPAPI 1/1) | **SUCCESS** | [job 162794620906](https://github.com/daniyalvaleev-png/ai-secretary/actions/runs/52609164305/job/162794620906) |
| `go (go-gateway)` (tests, Linux `-race`, vet, build, govulncheck) | **SUCCESS** | [job 162794620846](https://github.com/daniyalvaleev-png/ai-secretary/actions/runs/52609164305/job/162794620846) |
| `go (calendar-mcp)` (tests, Linux `-race`, vet, build, govulncheck) | **SUCCESS** | [job 162794620886](https://github.com/daniyalvaleev-png/ai-secretary/actions/runs/52609164305/job/162794620886) |
| `go (telegram-adapter)` (tests, Linux `-race`, vet, build, govulncheck) | **SUCCESS** | [job 162794620973](https://github.com/daniyalvaleev-png/ai-secretary/actions/runs/52609164305/job/162794620973) |
| `python` (locked deps, Ops + protected recovery, Agent, pip-audit) | **SUCCESS** | [job 162794620524](https://github.com/daniyalvaleev-png/ai-secretary/actions/runs/52609164305/job/162794620524) |

---

## 7. Известные ограничения

- Папка `app/lib/screens/` сохранена на текущем этапе ради нулевого риска ломки импортов; дальнейший постепенный перенос самих экранов в `app/lib/pages/` и разбиение `models.dart` можно выполнить отдельно без затрагивания UI-поведения.
- Проверка системных уведомлений Android/Web ОС (`flutter_local_notifications`) не входит в headless widget-тесты и проверяется отдельно при ручной установке на устройство/браузер.
- Ограничение подписи Android release APK (`build.gradle.kts`, A15) остаётся вне рамок Package 4 и решается перед внешней дистрибуцией APK.
