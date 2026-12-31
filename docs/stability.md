# Проверка стабильности Hypetrain, 26 декабря 2026

## Как повторить

Нужны отдельная пустая тестовая PostgreSQL 17 с pgvector, Go 1.24, Node с npm, Playwright Chromium и Docker Compose v2. Задайте HYPETRAIN_TEST_DB с адресом этой тестовой базы. При использовании локального Chromium укажите CHROMIUM_PATH. Для отдельного бинарного файла Compose задайте COMPOSE_CMD. Запуск из корня проекта.

```sh
set -e
: "${HYPETRAIN_TEST_DB:?Use a disposable test database}"
export HYPETRAIN_TEST_DB
export HYPETRAIN_FOLDER_TEST_DB="$HYPETRAIN_TEST_DB" HYPETRAIN_READER_TEST_DB="$HYPETRAIN_TEST_DB"
unset HYPETRAIN_TEST_REDDIT HYPETRAIN_TEST_BRIDGE
python3 tests/compose.py
(cd frontend && npm ci && npm test)
(cd backend && go vet ./... && go test -race -count=1 ./... &&
  go test -count=1 -tags readerbench -run '^TestReaderLatency$' -v)
```

## Время до появления текста

Для сравнения скопируйте только backend/reader_benchmark_test.go и frontend/tests/reader-latency.mjs в отдельную копию 5cc8b5f, пересоберите там интерфейс и повторите последний замер. Медианы трёх кликов в Chromium, мс.

| Сценарий | 5cc8b5f | После ускорения |
|---|---:|---:|
| Картинка задержана на 5 с | 5164 | 164 |
| Первое открытие без задержки картинки | 165 | 165 |
| Повторное открытие | 165 | 48 |

От клика до кадра с нужным текстом, высотой iframe больше 30 px и ненулевой непрозрачностью панели. Список и медиа подменены в браузере, запрос статьи идёт в Go API. В PostgreSQL 17.12 временная таблица на 100 000 статей, без векторных вычислений. Поиск по articles_pkey занял около 0,04 мс по EXPLAIN ANALYZE. Локальный ответ хранилища задержан на 120 мс. С учётом стартовой статьи число чтений сократилось с 10 до 7. Это малая синтетическая выборка. Первый запрос по-прежнему зависит от хранилища.

## Что проверено

- Compose 2.39.4 собрал конфигурации по умолчанию, feed-direct, feed-tor, feed-routes, всех профилей вместе и прежнюю команду feed-proxy. Проверены переопределения адресов. Образы закреплены в docker-compose.yml, PostgreSQL остался на 17, MinIO закреплён по digest. Два дополнительных адаптера proxy по умолчанию потребуют памяти.
- Локальные тесты проверяют ошибки DNS и шлюза, сохранение транспорта и общий лимит повтора для HTTP и ошибок внутри ответа RSS-Bridge. При аудите исправлены ожидание зависшего DNS, пропуск повтора для ошибки внутри Atom и повторное использование медиа между фидами.
- Go race и vet, тесты модели и Chromium прошли. Интеграционный тест с pgvector 1.0.0 проверяет получение и чтение статьи через имитацию S3, перемещение и повторную миграцию. Отдельно на схеме из 5e482b1 с 25 статьями после двух миграций совпали снимки данных. Конкурирующие переносы с одной ревизией вернули 200 и 409. Сохранились ID, связи, оценки и векторы.
- Docker недоступен. Проверен состав образа MinIO для amd64 и вызов mc ready на локальной имитации. Среда запретила netlink при запуске сервера MinIO. Запуск всего стека, настоящий S3, внешние маршруты и доступность сторонних фидов не проверены. TestLiveBridge отключён.

## Повторить регрессии фидов

- Для медленного RSSHub первая попытка может занять весь бюджет предпросмотра (23 с). Временный ранний сбой можно повторить, но не подтверждённый отказ в доступе или лимит внутри HTTP 503.
- Полный ответ MinIO с S3-кодом `XMinioStorageFull` отображается как `storage_full`. После успешного повтора очищаются и код, и сообщение; отказ отдельного сабреддита не останавливает другие подписки без признаков общего лимита.
- Чтобы проверить путь от отказа записи до кнопки повтора и журнала в браузере, соберите UI (`cd frontend && npm ci && npm run build`), затем из `backend` выполните `HYPETRAIN_TEST_DB='<URL одноразовой БД с pgvector>' HYPETRAIN_TEST_BROWSER=1 go test -race -count=1 -run TestSourceReviewRefreshIntegration -v`. Нужен Chromium для Playwright; путь можно задать через `CHROMIUM_PATH`. PostgreSQL настоящий, S3 и внешние HTTP-сервисы заменены локальными ответами.
- `python3 tests/rssbridge_php.py` из корня собирает штатный образ RSS-Bridge через Docker Compose и вызывает его PHP-клиент в контейнере без внешней сети. Сценарий проверяет успешный локальный TLS CONNECT с задержкой 1,6 с и реальные пределы 12 с на установку соединения и 20 с на весь запрос. Нужны Docker с Compose, Python 3 и OpenSSL. Для уже пропатченных исходников того же коммита есть отдельный режим `--native ПУТЬ` (PHP CLI, расширения curl, openssl, mbstring); он не проверяет сборку образа.

- Новая статья становится видима только после успешной записи тела в MinIO. Операция ограничена 45 с на статью; откат транзакции не зависит от отменённого контекста запроса. Повтор после сбоя безопасен для того же GUID. Уже существующие записи с отсутствующим телом автоматически не удаляются.
- Очередь общего OAuth-клиента Reddit не продлевает тайм-аут предпросмотра. Отказ авторизации и подтверждённый лимит имеют разные категории; настройки доступа и ограничения сервиса сохраняются.
- Поиск Radar учитывает необязательные сегменты и следующие альтернативы маршрута. Каталоги и проверка RSSHub (штатный /healthz) не выходят за адрес выбранного адаптера при перенаправлении.


## Восстановление чтения при временном сбое

Если не открылся пост, «Повторить открытие» повторяет запрос именно этой
статьи. Предыдущая открытая статья не заменяется сообщением об ошибке.
«Повторить» под неудачным поиском запрашивает только текущую подборку.
После смены запроса или перехода ко всем публикациям сообщение старого
поиска не переносится на новую ленту.

Проверка: `cd frontend && npm run build && node --test tests/reader-recovery.mjs`.
Тест открывает собранное приложение в Chromium на ширине 390 и 1440 пикселей,
подставляет локальные ответы 503 и проверяет, какие запросы ушли при повторе.


## Порядок обновлений индикатора

Общая загрузка (`/stats`) и короткий опрос (`/progress`) могут приходить в
обратном порядке. Индикатор принимает снимок от последнего из уже отвеченных
запросов, а не максимум процентов: следующий этап по-прежнему начинается с нуля.
Оба порядка проверяются на собранном интерфейсе:
`cd frontend && npm run build && node --test tests/progress-order.mjs`.


Горячие клавиши чтения работают также после клика по обычному тексту внутри
статьи: J/K листают, 1–5 ставят оценку, Escape закрывает. Кнопка «К списку»
и Escape возвращают клавиатурный фокус на соответствующую строку, либо в поиск,
если статья больше не входит в выдачу. Внутри поля ввода и у медиа сохраняются
обычные клавиши самого элемента.

Если связь обрывается уже после HTTP-заголовков, интерфейс различает
неполностью полученный ответ, истёкший тайм-аут и некорректный JSON.
Если код ошибки HTTP уже известен, он не теряется при обрыве тела ответа.
Содержимое нечитаемого JSON в уведомление не попадает. Локальные проверки:
`cd frontend && node --test tests/api-errors.mjs`.

### Interrupted reader navigation and removed posts

Returning to a search or feed after navigating away restarts its interrupted
request without waiting for the periodic sync. A detail 404 offers a targeted
list refresh rather than repeatedly opening a missing post. Transient failures
still retry the original post. Neither recovery changes the active filter or
throws away an unrelated story that is already open.

### Rapid ratings and scoped navigation

When a rated post disappears from the current list, the arrows and J/K can
continue from its last known neighbors in that same scope, even after the
server reorders the list. The displayed article is not automatically replaced.
While one rating is being saved, the next article can already be read, but
its score control is marked unavailable until that write completes. No local
or synthetic rating is recorded, and the server remains authoritative.

### Concurrent subscription removal

A confirmed feed deletion removes its cached rows and supersedes any list
response sampled before the deletion. Only pending article reads for that
feed are cancelled; unrelated article reads and the unassigned collection
are preserved. No rows are erased optimistically before the server confirms.

### Recoverable folder moves

The keyboard/touch move dialog remains open until the server confirms the
mutation. A revision conflict reloads the tree and preserves the selected
destination and order for an explicit retry. If a source, destination or
anchor disappears, no stale retry or silent move-to-root is permitted.

### Consistent feed preview validation

Every preview button (including retry and auto-detection choices) honors the
same proxy and adapter validation. A disappeared fixed proxy invalidates
saving even if its earlier preview succeeded. Structurally invalid preview
responses keep the editor recoverable; route changes are never substituted
and the server-side validation remains unchanged.

A missing adapter catalogue entry is shown without resetting its saved
parameters. Catalogue requests are cancelled on changing source mode, so
a late catalogue cannot overwrite the newer editor's draft.
