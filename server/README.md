# Сервер личной библиотеки

Каталог книг лежит в PostgreSQL. Байты файла — объект в бакете. Клиенты (NeoLibrary и веб) ходят только в HTTP API этого процесса и не подключаются к базе и к хранилищу напрямую.

Публичный идентификатор произведения — UUID, который сервер назначает при создании.

Ключ объекта относительный, без хоста и без имени бакета: два первых символа SHA-256, слеш, весь хеш (`ab/ab12…`). Поэтому бакет можно скопировать `mc mirror`, а строки в базе не менять.

Сервер читает настройки только из переменных окружения. При старте сам применяет SQL-миграции из `migrations/`.

## Локальный запуск

Из каталога `server/`:

```bash
docker compose up -d
```

Поднимутся:

- Postgres 16, база `library`, пользователь `library`, пароль `library`. В контейнере порт `5432`, на хост он опубликован как `5433`, чтобы не столкнуться с уже установленным локальным Postgres.
- S3-хранилище на порту `9000` (консоль `http://localhost:9001`)
- контейнер `minio-init`, который один раз создаёт бакет `library-books`

Официальные образы `minio/minio` и `minio/mc` с Docker Hub сняты, а `dl.min.io` отдаёт 410. Compose использует `pgsty/silo` и `pgsty/mc`: это совместимый сервер с тем же S3 API, path-style и клиентом `mc`. Для приложения это по-прежнему свой endpoint, регион `us-east-1` и `S3_USE_PATH_STYLE=true`.

Пароль MinIO — `librarysecret`: у MinIO секрет короче 8 символов не принимается. Логин — `library`.

HTTP-сервер в compose не входит, его запускают на хосте, чтобы процесс был виден отладчику.

Переменные для MinIO:

```bash
export DATABASE_URL=postgres://library:library@127.0.0.1:5433/library?sslmode=disable
export HTTP_ADDR=:8080
export TOKEN=dev-library-token
export S3_ENDPOINT=http://localhost:9000
export S3_REGION=us-east-1
export S3_BUCKET=library-books
export S3_ACCESS_KEY=library
export S3_SECRET_KEY=librarysecret
export S3_USE_PATH_STYLE=true
```

PowerShell:

```powershell
$env:DATABASE_URL = "postgres://library:library@127.0.0.1:5433/library?sslmode=disable"
$env:HTTP_ADDR = ":8080"
$env:TOKEN = "dev-library-token"
$env:S3_ENDPOINT = "http://localhost:9000"
$env:S3_REGION = "us-east-1"
$env:S3_BUCKET = "library-books"
$env:S3_ACCESS_KEY = "library"
$env:S3_SECRET_KEY = "librarysecret"
$env:S3_USE_PATH_STYLE = "true"
go run ./cmd/server
```

`TOKEN` — общий секрет. Каждый запрос несёт заголовок `Authorization: Bearer <TOKEN>`. Пользователей и ролей нет.

Нужен Go 1.22 или новее. Данные Postgres и MinIO лежат в томах compose и сохраняются между перезапусками.

## Яндекс Object Storage

На удалённом сервере тот же бинарь. Меняются конец S3 и строка базы:

| Переменная | Локально (MinIO) | Яндекс Object Storage |
|---|---|---|
| `S3_ENDPOINT` | `http://localhost:9000` | `https://storage.yandexcloud.net` |
| `S3_REGION` | `us-east-1` | `ru-central1` |
| `S3_USE_PATH_STYLE` | `true` | `false` |
| `S3_ACCESS_KEY` | `library` | идентификатор ключа сервисного аккаунта |
| `S3_SECRET_KEY` | `librarysecret` | секрет ключа |
| `S3_BUCKET` | `library-books` | имя бакета в Яндексе |
| `DATABASE_URL` | локальный Postgres | строка удалённого Postgres |

`HTTP_ADDR` и `TOKEN` задаются так же. Path-style для Яндекса выключен: бакет идёт в имени хоста, а не в первом сегменте пути.

## Перенос

Снять каталог:

```bash
pg_dump -Fc -d "postgres://library:library@127.0.0.1:5433/library?sslmode=disable" -f library.dump
```

Если клиент `pg_dump` установлен только в контейнере:

```bash
docker compose exec -T postgres pg_dump -Fc -U library -d library -f /tmp/library.dump
docker compose cp postgres:/tmp/library.dump library.dump
```

Скопировать бакет (ключи в базе уже относительные, править их не нужно):

```bash
mc alias set local http://localhost:9000 library librarysecret
mc alias set yandex https://storage.yandexcloud.net <access-key> <secret-key>
mc mirror local/library-books yandex/<bucket>
```

Полный дамп, восстановленный поверх удалённой базы, затирает её каталог. Книги, которые появились только на удалённом сервере и которых нет в этом дампе, из каталога пропадут. Объекты в бакете сами по себе при этом могут остаться, но без строк каталога библиотека их больше не покажет.
