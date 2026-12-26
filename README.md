# Сервис заказов

HTTP API рассчитывает сумму заказа в копейках и хранит позиции и историю статусов в PostgreSQL. Через тот же API доступны два gRPC-сервиса. Каталог хранит актуальные цены, корзина — товары и количество для каждого пользователя. В заказе сохраняются цены на момент создания.

![Связи HTTP-шлюза, каталога, корзины и PostgreSQL](docs/architecture.svg)

## Запуск

Нужны Docker с Compose (проверено на v5.8.1), Bash или Zsh, OpenSSL, curl и jq. В контейнерах используются Go 1.27.1 и PostgreSQL 16. Для выпуска JWT и тестов установите Go 1.27.1 локально.

В корне проекта один раз создайте `.env` из [шаблона](.env.example). Команда генерирует пароль и ключ. Если файл уже есть, команда завершится с ошибкой и сохранит его содержимое.

```sh
(umask 077; set -C; sed -e "s/^POSTGRES_PASSWORD=$/POSTGRES_PASSWORD=$(openssl rand -hex 24)/" \
  -e "s/^JWT_SECRET=$/JWT_SECRET=$(openssl rand -hex 32)/" .env.example > .env)
```

| Переменные | Назначение |
| --- | --- |
| `API_PORT`, `POSTGRES_PORT` | Порты на хосте. Если 8080 или 5432 заняты, измените их до запуска. |
| `POSTGRES_DB`, `POSTGRES_USER`, `POSTGRES_PASSWORD` | База, пользователь и пароль при первом запуске PostgreSQL. |
| `DATABASE_URL`, `TEST_DATABASE_URL` | Адреса рабочей базы `orders` и отдельной тестовой `orders_test` для локальных команд. |
| `CATALOG_ADDR`, `CART_ADDR` | Адреса gRPC-сервисов для шлюза. В Compose заданы внутри сети. |
| `JWT_SECRET` | Ключ подписи JWT для шлюза и команды выпуска токенов, минимум 32 байта. |

Выполняйте команды в одном терминале. Compose сам применит [миграции](migrations) заказов, каталога и корзины перед запуском сервисов.

```sh
set -a
. ./.env
set +a
docker compose up -d --build --wait
docker compose ps -a
url="http://127.0.0.1:$API_PORT"
base="$url/api/v1"
orders="$base/orders"
curl -fsS --retry 5 --retry-connrefused "$url/health"
```

Ожидается `{"status":"ok"}`. Для трёх контейнеров миграций нормальный результат — `Exited (0)`. [Swagger UI](http://127.0.0.1:8080/swagger/index.html) доступен на порту API по пути `/swagger/index.html`. [Спецификация](docs/swagger.json) содержит маршруты и коды ответов.

## Пример заказа

Создайте заказ на две пиццы по 50 000 копеек. Из ответа возьмите ID заказа.

```sh
order=$(curl -fsS "$orders" -H 'Content-Type: application/json' \
  -d '{"items":[{"name":"Пицца","quantity":2,"price":50000}]}')
echo "$order" | jq
id=$(echo "$order" | jq -er '.id')
curl -fsS "$orders" | jq
curl -fsS "$orders/$id" | jq
```

У нового заказа `status` равен `new`, а `total_price` — `100000`. Завершите заказ и попробуйте его отменить.

```sh
for next in processing completed cancelled; do
  curl -i -X PATCH "$orders/$id/status" -H 'Content-Type: application/json' -d "{\"status\":\"$next\"}"
done
curl -fsS "$orders/$id/history" | jq
```

Первые два запроса вернут `200`, последний — `409 INVALID_STATUS_TRANSITION`. В истории останутся только `new`, `processing` и `completed`.

Остановите API и проверьте, что после запуска заказ и история сохранились.

```sh
docker compose stop api
docker compose logs --tail 2 api
docker compose start api
curl -fsS --retry 5 --retry-connrefused "$orders/$id" | jq
curl -fsS "$orders/$id/history" | jq
```

## Демонстрация через Compose

Проверьте каталог и доступ к корзине. Каталог открыт, корзина без JWT вернёт `401`. Токены действуют 15 минут.

```sh
products=$(curl -fsS "$base/catalog")
echo "$products" | jq
product=$(echo "$products" | jq -er '.[0].id')
curl -i "$base/cart"
alice=$(go run ./cmd/token alice)
bob=$(go run ./cmd/token bob)
item="$base/cart/items/$product"
curl -i -X PUT "$item" -H "Authorization: Bearer $alice" -H 'Content-Type: application/json' -d '{"quantity":2}'
basket=$(curl -fsS "$base/cart" -H "Authorization: Bearer $alice" -H 'X-Request-Id: cart-demo')
echo "$basket" | jq
curl -fsS "$base/cart" -H "Authorization: Bearer $bob" | jq
docker compose logs api cart catalog | grep cart-demo
```

На пустой базе у Алисы теперь две пиццы, у Боба корзина пуста. В логах шлюза и обоих сервисов найдите `cart-demo`. По нему видно, что один HTTP-запрос вызвал `GetCart` и `GetProducts`. См. [контракты gRPC](docs/extensions.md#внутренние-вызовы) и [генерацию из proto](docs/extensions.md#генерация).

Создайте заказ из корзины и удалите товар из неё. В заказе останутся две пиццы на 200 000 копеек. API принимает цены из тела запроса, поэтому клиент может их изменить до отправки.

```sh
saved=$(curl -fsS "$orders" -H 'Content-Type: application/json' -d "$basket" | jq -er '.id')
curl -i -X DELETE "$item" -H "Authorization: Bearer $alice"
curl -fsS "$base/cart" -H "Authorization: Bearer $alice" | jq
curl -fsS "$orders/$saved" | jq
unset alice bob
```

## Тесты и сборка

Модульные и HTTP-тесты работают без БД. Для `-race` нужен компилятор C.

```sh
go test -race ./...
go test -cover ./internal/service
go vet ./...
go build ./...
```

### Интеграционные тесты

При работающем PostgreSQL создайте `orders_test` один раз на новом томе. Установите Goose v3.24.1 и добавьте каталог с ним в `PATH`.

```sh
docker compose exec -T postgres createdb -U "$POSTGRES_USER" orders_test
go install -tags='no_clickhouse no_libsql no_mssql no_mysql no_sqlite3 no_vertica no_ydb' github.com/pressly/goose/v3/cmd/goose@v3.24.1
```

Примените миграции к тестовой БД и запустите все три уровня тестов. [Тест миграций](internal/repository/postgres/migrations_integration_test.go) проверяет `up` и `down` во временной базе, поэтому пользователю нужно право `CREATEDB`.

```sh
(
  set -e
  export GOOSE_DRIVER=postgres GOOSE_DBSTRING="$TEST_DATABASE_URL"
  goose -dir migrations up
  goose -dir migrations/catalog -table catalog_db_version up
  goose -dir migrations/cart -table cart_db_version up
  go test -tags=integration -count=1 -race ./...
)
```

Остановить проект можно командой `docker compose down`. Данные сохранятся в томе PostgreSQL.
