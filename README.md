# subscriber-inf

Сервис управления онлайн-подписками: пользователь отслеживает подписки, пополняет баланс, применяет промокоды, покупает подписки по тарифам и анализирует расходы. Backend — Go (SOA: gateway/BFF + users/catalog/subs/stats сервисы), PostgreSQL (3 БД) + Redis + RabbitMQ.

## Запуск стенда (WebLab #6, SOA)

```bash
docker compose up -d --build
make seed          # сидирование 3 БД
```

Единая точка входа — nginx (openresty) на `http://localhost:9090`. Всё остальное внутреннее.

**Архитектура (SOA):** nginx → `gateway` (BFF, внешний API v1+v2) → доменные сервисы:
`users-svc` (users_db: профили, баланс, рефералы, избранное), `catalog-svc` (catalog_db: сервисы, тарифы,
промокоды), `subs-svc` (subs_db: подписки, сага покупки, платежи), `stats-svc` (read model в Redis).
Каждый сервис — в 4 экземплярах (write → primary, read1/read2 → reader, mirror → standby-реплика);
stats ×3. Взаимодействия: синхронный REST (тайм-ауты/ретраи/идемпотентность) + RabbitMQ (события).
Наблюдаемость: Prometheus (19 целей) + Loki (логи с trace_id) + Tempo (OTel-трейсы) + Grafana.

| Путь | Что |
|---|---|
| `/` | приветственная страница (эскизы WebLab #1) |
| `/api/v1/`, `/api/v2/` | REST API (v1/v2); **чтение балансируется 2:1:1**, запись на один узел |
| `/api/v2/docs/` | Swagger UI |
| `/mirror/`, `/mirror/api/...` | зеркало: чтение с standby-реплики, запись — в write-инстансы |
| `/monitoring/` | Grafana (метрики Prometheus + логи Loki со всех инстансов) |
| `/documentation` | требования WebLab #1 |
| `/legacy`, `/legacy/download` | консольная версия + бинарник CLI |
| `/status` | статус сервера |
| `/health`, `/ready` | liveness / readiness |
| `/admin/` | Adminer (basic-auth: `admin`/`secret`) |
| `/management` | список всех маршрутов |

Полные таблицы маршрутов и обоснования — в `WebLab4.md` и `WebLab5.md`.

## Проверки

```bash
make build-cli    # собрать бинарник CLI для /legacy/download
make seed         # сидирование 3 БД SOA-стенда
make web-check    # HTTP-проверки внешнего контракта (40 проверок)
make soa-check    # SOA-проверки (14: сага, идемпотентность, отказ сервиса, трассировки)
make load-test    # нагрузочный тест k6 (внутри compose-сети)
make api-test     # curl-сценарии REST API v2 (реальный бэкенд)
make lint-api     # линтер OpenAPI (Redocly)
```

## Генерация кода из OpenAPI

Спецификация `openapi.yaml` (OpenAPI 3.1) и `doc.yaml` (OpenAPI 3.0) — источники истины. Сгенерированный код (`internal/api/`, `pkg/clients/`, `generated/`) в git не хранится:

```bash
go generate
```

## Структура (кратко)

- `cmd/` — точки входа сервисов (gateway, usersvc, catalogsvc, subsvc, statssvc, cli)
- `internal/` — `gateway` (BFF), `*svc` (доменные сервисы), `httpx`/`tracing`/`svcclient`/`events` (обвязка), `service` (репозитории), `domain`, `api` (кодогенерация)
- `migrations/` — 3 БД: users_db / catalog_db / subs_db (+ репликация)
- `deploy/` — nginx.conf, статика, `http-check.sh`, `soa-check.sh`, `k6/`, `prometheus/`, `promtail/`, `loki/`, `grafana/`, `tempo/`, `postgres-replica/`
- `documentation/` — `contracts/` (внутренние API и события), `adr/`, материалы WebLab #1

Подробнее — `AGENTS.md`, `WebLab1.md` … `WebLab6.md`, `documentation/adr/ADR-3-decomposition.md`.
