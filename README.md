# Notification Service for Document Flow

## Основные возможности
- Синхронизация пользователей через RabbitMQ (`user.upserted`, `user.deleted`)
- Получение событий уведомлений от Kanban (`kanban.notification.*`)
- Хранение уведомлений в собственной БД
- SPA API под `/spa/api/notifications` (совместим с frontend analytics_platform)
- JWT авторизация (RS256)

## Быстрый старт

### 1. Подготовка
Скопируйте файл конфигурации:
```bash
cp .env.example .env
```

### 2. Запуск
```bash
docker compose build
docker compose up -d
```

### 3. Apply migrations
```bash
~/go/bin/goose up
```

## Разработка

### Локальная сборка (Hot Reload)
Соберите бинарный файл под Linux и перезапустите контейнер:
```bash
GOOS=linux GOARCH=amd64 go build -o main cmd/main.go
docker compose restart notification_service
```

### База данных и миграции
Проект использует [sqlc](https://sqlc.dev/). 
- SQL-запросы находятся в `internal/repository/query.sql`
- Миграции в папке `migrations/`
- Сгенерированный код БД лежит в `internal/repository/dbgen/` (не редактировать вручную!)

Установка sqlc:
```bash
go install github.com/sqlc-dev/sqlc/cmd/sqlc@latest
```

Полезные команды БД:

**Применить миграции**:
```bash
~/go/bin/goose up
```

**Генерация кода (sqlc)** (запускать после изменения структуры БД или запросов):
```bash
sqlc generate
```

**DBGate (запуск веб-клиента БД)**:
```bash
docker compose -f docker-compose.dbgate.yml up -d
```

**DBGate (остановка)**:
```bash
docker compose -f docker-compose.dbgate.yml down
```

### RabbitMQ
Сервис подписывается на exchange `events` одной привязкой:
- `*.notification.#` — уведомления от любого модуля-источника (очередь `notification.kanban_events`)

Тело события общее для всех модулей, модуль и тип берутся из routing key
`{модуль}.notification.{событие}` — в теле они не дублируются.

```json
{
  "eventId": "018f0c3e-7a11-7c9d-9f2a-4d5b6e7f8a90",
  "recipients": [187, 1745],
  "title": "Новая заявка на закупку «Ноутбуки» на рассмотрении",
  "typeLabel": "Новая заявка на закупку",
  "message": "необязательный текст",
  "link": "/purchases/42",
  "actorId": 144,
  "data": {}
}
```

Готовый текст присылает продюсер: только модуль знает формулировки своих
событий. Поэтому новый источник не требует правок в этом сервисе.

`eventId` — uuid v7, один на событие, переиспользуется при повторной отправке:
по нему отсекаются дубли (`event_id`, `user_id`). Полное описание полей —
`internal/messaging/events/notification.go`.

### Telegram

Telegram получает три типа событий: `kanban.notification.task_assigned`,
`kanban.notification.subtask_assigned` и `document.notification.incoming`.
Виджеты Bot API 10.4 показывают заголовок и ссылку на Пульс. Карточка задачи
показывает её актуальное состояние; с правами канбана можно завершить задачу
или добавить текстовый комментарий ответом боту. Для писем и подзадач доступна
отметка прочтения. Содержимое писем и вложения остаются в Пульсе.

1. Примените миграции, включая `00005_telegram.sql`.
2. Укажите в серверном `.env` токен (`TELEGRAM_BOT_TOKEN`), имя бота без `@`
   (`TELEGRAM_BOT_USERNAME`) и адрес Пульса без пути (`TELEGRAM_PORTAL_URL`).
3. Проверьте исходящий HTTPS к `api.telegram.org:443`. При необходимости задайте
   `TELEGRAM_PROXY_URL` с адресом HTTP CONNECT или SOCKS5-прокси. Этот параметр
   применяется только к запросам бота. Запустите одну реплику
   с этими переменными. Бот принимает обновления через `getUpdates`, поэтому
   у него не должно быть активного webhook. Пустые значения выключают интеграцию.
4. В Пульсе откройте «Настройки → Telegram». Получите код в личном чате с ботом
   и введите его в Пульсе в течение 10 минут. Отключение доступно в настройках и
   командой `/stop` в чате.
5. Для действий с задачами примените также миграции `00006_telegram_comment_prompt.sql`
   в уведомлениях и `00010_telegram_comment_key.sql` в канбане. Настройте
   `TELEGRAM_KANBAN_URL` на внутренний адрес канбана (например,
   `http://kanban_service:8085`) и передайте обоим сервисам один и тот же
   случайный секрет `TELEGRAM_KANBAN_SECRET`. Маршруты `/_internal/telegram/`
   не нужно публиковать в прокси портала. Действия появятся на новых карточках.

Очередь создаётся при записи нового уведомления для привязанного пользователя.
При недоступности Telegram сервис повторяет доставку до 24 часов. Разрыв соединения
после приёма сообщения Telegram и до записи ответа в БД может привести к повторной
доставке. Для каждого окружения используйте отдельного бота.

## Работа со временем

Проект хранит **фактическое московское время** (wall time) в колонках `TIMESTAMP(0)`:

- `created_at`, `read_at` в таблице `notification`
- `deleted_at`, `synced_at` в таблице `users`

### Почему именно так

- Требование: дата в базе и в API должна быть именно той, которую видят пользователи (московское гражданское время).
- Используются колонки без таймзоны (`TIMESTAMP`, а не `TIMESTAMPTZ`).
- Все операции записи проходят через `helper.Clock` (расположен в `internal/helper/clock.go`):
  - `Clock.Now()` — текущее московское время
  - `Clock.ToWall(t)` — подготовка времени перед записью в БД
  - `Clock.FromDB(t)` — правильная интерпретация чисел при чтении из БД
- `NOW()` в SQL тоже даёт московское время благодаря параметру `timezone=Europe/Moscow` в строке подключения и `TZ` в контейнере.

### Важные правила

- Никогда не используй `time.Now().UTC()` или голый `time.Now()` при записи в БД.
- При чтении из базы всегда используй хелперы из `helper.Clock`, чтобы у `time.Time` была правильная локация.
- Вся логика централизована в `internal/helper/clock.go` (там подробная документация).

См. также:
- `internal/config/config.go` (поле `Clock`)
- `internal/helper/clock.go`
- Комментарии в `notification_repository.go` и `service/notification_service.go`

## Полезные команды

**Логи сервиса**:
```bash
docker compose logs -f notification_service
```

**Статус контейнеров**:
```bash
docker compose ps
```

**Полная пересборка**:
```bash
docker compose build --no-cache
```
