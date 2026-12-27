# v0.6.1 Stability & Reliability · пакет 1

28.12.2026 · Windows · ветка `feature/v0.6.1-package-1` от `review/v0.6.0` на `edf7dd9b809552814e11ee37838602a8a9e2a231`.

**Результат.** Локальные функциональные критерии A08 и A09 проверены на синтетике. В обязательном наборе 204 теста, пропусков нет. Приёмка CI остаётся открытой до выполнения Linux race и удалённого workflow. Пакет 2 не начат. Это отчёт по рабочему дереву, не релизный тег.

## Изменения

- **A09.** В `.github/workflows/checks.yml` матрица из go-gateway, calendar-mcp и telegram-adapter без досрочной отмены соседних заданий. Для каждого запланированы обычные и race-тесты, vet, сборка и сканирование. Задание Python устанавливает Go для проверки восстановления с настоящими бинарниками. Сохранены Go 1.27.5 и Python 3.13.0.
- `ops/required_tests.py` проверяет JSON Go и результат unittest, отклоняет пустой набор и пропуски. Для ops отдельно проверяется наличие как минимум пяти тестов ProtectedBackupTests. В Windows при отсутствии системной IANA-базы тестовый процесс Agent использует zoneinfo.zip из Go SDK. Поведение рабочего Agent не менялось.
- `ops/manage.py` и `ops/verify_isolation.py` используют единый venv. `ops/verify_durable.py` выполняет ops в составе обязательного test без повторного отдельного прогона. Убран условный пропуск при отсутствии cryptography. Тесты проверяют режим без пропусков в `ops/test_package1.py`.
- **A08.** Команды backup и restore в manage требуют `--key-file`, используют существующий формат AES-256-GCM через `ops/protected_backup.py`. Keyring определяется по конфигу. Без ключа нет перехода к открытому снимку. Старый `backup --legacy` исключён из обычного CLI. Для старых открытых снимков остаётся низкоуровневый `ops/snapshot.py` без гарантий защищённого восстановления.
- Временные файлы создаются на проверяемом томе. При восстановлении применяются проверка подлинности до распаковки, ограничения размера, контроль хешей и integrity_check. Новый каталог публикуется после размещения конфига, файлов и двух маркеров. Конфигурация из архива сохраняется внутри него. В активной копии пути keyring/TLS указывают на новый профиль, значения TELEGRAM_* исключены, IMAP и SMTP выключены. Для запуска требуется конфигурация копии.
- `go-gateway/main.go` при наличии `core/restore.offline` не создаёт реальные почтовые транспорты и не запускает исполнителей очереди. `telegram-adapter/main.go` проверяет `telegram/restore.offline` до открытия БД и сетевого обмена. Это ограничения запуска, а не режим read-only. Не снимайте маркеры для проверки. Для дальнейшей активации отдельно сверить незавершённые операции и отключить оригинал.
- Обновлены [правила работы с ключами](KEY_MANAGEMENT.md) и [инструкция Telegram](TELEGRAM_SETUP.md). Схемы SQLite и формат архива не менялись.

## Регрессии до исправлений

`.local/venv-v040/Scripts/python.exe -m unittest discover -s ops -p test_package1.py -v` дал два отказа и две ошибки из пяти. В матрице отсутствовал адаптер, backup без ключа создавал открытую копию, CLI не знал --key-file и отсутствовал строгий запуск тестов. Проверка нехватки места уже проходила. Из telegram-adapter команда `go test -count=1 -run TestOfflineRestoreRejectsPoller .` завершилась FAIL, конфигурация разрешала polling при наличии маркера.

| Новый или расширенный сценарий | Проверенный результат |
|---|---|
| test_ci_covers_all_modules_and_protected_tests | Все три компонента в матрице, вызовы строгих проверок присутствуют |
| test_skips_and_empty_suites_fail | Искусственный skip и пустые результаты отвергаются в обоих форматах. Это отрицательные входы, не пропуск теста пакета |
| test_no_plaintext_fallback | Ошибка без ключа, выходной файл не создан |
| test_cli_roundtrip_offline_and_repeat | Два разных назначения успешны, третья попытка в существующий путь отклонена, контрольный файл не изменён. Сверены ID, количество строк 1/2/3, маркеры, выключенные флаги и защита от выбора конфига оригинала |
| test_low_space_and_interrupted_publish | Подменой disk_usage смоделирован нулевой остаток, ENOSPC внедрён при fsync архива и записи конфига после копирования БД. Прежний архив цел, незавершённый результат не опубликован |
| TestOfflineRestoreRejectsPoller в telegram-adapter/restore_test.go | Синтетические полномочия принимаются без маркера, с маркером запуск отклоняется |
| test_restored_instance_boots_with_preserved_identity_and_keyring в ops/test_protected_backup.py, расширен | Реальный Core из восстановленного TLS-профиля, вход и /api/me успешны. Сохранены instance_id и ключ владельца. При прямом старте с обеими переменными почты равными 1 в /api/status оба транспорта blocked |

Сохранены проверки неверного независимого ключа, изменения байта шифротекста, запрета повторного использования сервисного ключа, блокировки БД, увеличения вложений и включения Telegram SQLite. Неверный ключ и повреждение отвергнуты без каталога назначения.

## Выполненные команды

Запуск из корня проекта. `.local/pkg061` — локальные материалы проверки, исключённые из Git. Скрипт copy.py копировал отслеживаемые исходники и три новых файла кода в отдельный src, без рабочего профиля. Для воспроизведения на чистой машине можно выполнять те же команды в отдельном checkout с подготовленным venv. Временные скрипты стенда не нужны для штатных регрессий.

```powershell
git status -sb
git rev-parse HEAD review/v0.6.0
git switch -c feature/v0.6.1-package-1 review/v0.6.0
py -3 .local/pkg061/check.py
py -3 .local/pkg061/copy.py
$v = (Resolve-Path .local/venv-v040/Scripts/python.exe).Path
& $v -m pip check
& $v ops/required_tests.py agent
& $v ops/required_tests.py go telegram-adapter
Push-Location .local/pkg061/src
$env:GOPROXY = 'off'
& $v ops/required_tests.py ops
& $v ops/required_tests.py go
foreach ($name in 'go-gateway','calendar-mcp','telegram-adapter') {
    Push-Location $name
    go vet ./...
    go build -trimpath -o "../../$name.exe" .
    go mod verify
    Pop-Location
}
Push-Location ops
$env:AISEC_VERIFY_HISTORICAL_COPIES = '0'
& $v -c 'from verify_isolation import verify_migrations_and_backup_restore; verify_migrations_and_backup_restore()'
Pop-Location
Pop-Location
& $v -m unittest discover -s ops -p test_package1.py -k RequiredTests -v
& $v .local/pkg061/fixture.py
& $v .local/pkg061/blocked.py
py -3 .local/pkg061/check.py
git diff --check
git status --short
```

| Проверка | Результат |
|---|---|
| Go test -json -count=1 ./... | Core 139, Calendar 18, Adapter 4 верхнеуровневых, 0 skip |
| vet, build -trimpath, mod verify | Все три модуля успешны |
| Python 3.13.0, pip check | Зависимости согласованы |
| Agent | 31/31, включая DST |
| Ops | 12/12 за 307,242 с, включая все 5 ProtectedBackupTests и 2 SnapshotTests |
| Повтор двух проверок RequiredTests после правки вывода и фиксации версии Go в YAML | 2/2, в общий итог повторно не включены |
| Повторные миграции и перенос исторических синтетических данных, восстановление снимка | PASS, реальные исторические копии отключены |

## Контроль отдельного профиля

Локальный fixture.py создал владельца через create-user, применил migrate-db Calendar и Telegram, вставил тестовое событие и синтетическую привязку. Первый запуск подготовки остановился на Calendar с кодом SQLite 14 из-за отсутствия файла. Во втором новом профиле перед миграцией созданы пустые файлы. Незавершённая первая проба не использовалась. Вспомогательный скрипт вызывал следующие операции с абсолютными путями, здесь они сокращены относительно корня.

```powershell
$d = '.local/pkg061'
& $v ops/protected_backup.py generate-key --output "$d/separate.key"
& $v ops/manage.py --instance "$d/profile2" --config "$d/profile2/instance.env" backup "$d/profile.aisec-backup" --key-file "$d/separate.key"
& $v ops/manage.py --instance "$d/recovered" restore "$d/profile.aisec-backup" --key-file "$d/separate.key"
```

Для повторения выберите новые пути. Ключ и профиль на этом стенде только синтетические. Для ценных данных хранить ключ отдельно от архива.

- Схемы Core 12, Calendar 2, Telegram 1. Совпали полные SQL-дампы, версии и количества строк по 31 + 4 + 7 таблицам, включая по одному пользователю, событию и привязке. integrity_check успешен, foreign_key_check пуст. Совпали хеши исходных трёх SQLite, конфига и keyring до и после, а также keyring копии.
- При прямом запуске восстановленного адаптера с фиктивными полномочиями и локальным TCP-приёмником на месте Core и Bot API получен отказ offline recovery, соединений 0. Восстановление не запускает сервисы. Внешние провайдеры не вызывались в сценариях восстановления. Системный захват всего трафика машины не проводился.

## Границы проверки

На Windows `go test -race -count=1 ./...` в изолированном go-gateway остановлен до тестов, cgo выключен и нет MinGW GCC. Docker Desktop недоступен, Linux race локально не подтверждён. GitHub Actions, сканеры CVE, Flutter, Compose и полный verify-durable не запускались в этом пакете. Защищённый архив ограничен 128 МиБ. Межфайловая согласованность требует остановки всех писателей, включая вручную запущенные процессы. Проверка места имитировала отказ без заполнения пользовательского диска.

Рабочий профиль не использовался для запуска тестов, резервирования или восстановления. До начала уже работали Core, Calendar и Telegram из .local/default. Их не останавливали и не заменяли. Сравнение контрольных сумм показало изменения рабочих SQLite и WAL Core и Telegram в течение работы служб. Побайтовое равенство этих активных файлов подтвердить нельзя. Проверенные конфиг и файлы Calendar остались без изменений. Файлы предшествующего аудита ARCHITECTURE_TARGET.md, AUDIT_V0.6.1.md, REFACTOR_PLAN.md и AUDIT_INVENTORY.txt остались в исходном состоянии. Нет оснований включать их в изменения пакета.
