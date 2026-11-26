# Карта: Pulse — go_notification_service_document_flow

Канонический путь: `D:\projects\pulse\go_notification_service_document_flow`. Карта структуры от 2026-10-07; статус проверять перед каждой новой задачей.

Корпоративный портал и девять самостоятельных Git-репозиториев: Next.js UI, Symfony, шесть Go-сервисов и файловая инфраструктура. Соседство сервисов сохраняется для compose и контрактов.

Go notifications Pulse, RabbitMQ и cmd/main.go.

Общая карта проекта: [pulse/map.md](<../map.md>).

## Как начать

1. Проверить `git status --short`, прочитать `AGENTS.md`/`CLAUDE.md`, если присутствуют.
2. Открыть ближайший план/README и документы своей задачи; архив читать по ссылкам.
3. Использовать текущий manifest и проектные инструкции; результаты старых проверок не считать текущими.

Точки входа: [README.md](<README.md>).

## Где что хранится

| Каталог | Назначение |
|---|---|
| `.git/` | Git объекты, индекс и worktree metadata; вручную не чистить |
| `cmd/` | Дополнительные материалы этой рабочей копии; назначение и связи смотреть в локальном README/manifest |
| `docker_env/` | Дополнительные материалы этой рабочей копии; назначение и связи смотреть в локальном README/manifest |
| `internal/` | Дополнительные материалы этой рабочей копии; назначение и связи смотреть в локальном README/manifest |
| `migrations/` | Дополнительные материалы этой рабочей копии; назначение и связи смотреть в локальном README/manifest |

## Работа и связи

Compose Go сервисов использует `../symfony_documents_flow/config/jwt/public.pem`. Соседние сервисы и локальные ручные патчи HeroUI сохранены. [`document_flow_file_storage`](<../document_flow_file_storage/map.md>) — отдельный существующий Git-репозиторий с MinIO, imgproxy и Nginx; не путать с вложенным `symfony_documents_flow/file_storage`.

Go версии и команды сверять по `go.mod`/Taskfile/README; запуск требует проектного окружения.

## Аудиты, история и очистка

Распределённые внешние аудиты проекта находятся в `D:\projects\pulse\audits\grok` (если каталог присутствует). Смешанные отчёты и общий оркестратор: [общая карта аудитов](<../../_workspace/audits/grok/map.md>).
Кандидаты удаления: [cleanup-candidates.md](<../../_workspace/cleanup-candidates.md>). Ничего не удалено.
Переезды и совместимость: [план old → new](<../../_workspace/reorganization-2026-10-06/PLAN.md>) и [карта всех проектов](<../../map.md>).

Подробный индекс внешних аудитов: [audits/grok/map.md](<../audits/grok/map.md>).
