# AGENTS.md — контекст для кодирующего агента

## Цель проекта

**Сервис подписок (Subscriber Inf)** — web-приложение для управления онлайн-подписками: пользователь отслеживает подписки, пополняет баланс, применяет промокоды, покупает подписки по тарифам и анализирует расходы; администратор управляет пользователями, тарифами и промокодами.

## Словарь предметной области

| Термин | Сущность/значение |
|--------|-------------------|
| Пользователь | `User` — владелец подписок и баланса |
| Подписка | `Subscription` — запись об оформленной подписке (`sub_type`: usual/promocode/family) |
| Сервис | `Service` — онлайн-сервис, на который оформляется подписка |
| Тариф (план) | `SubscriptionPlan` — шаблон подписки (сервис + длительность + цена) |
| Промокод | `Promocode` — код на скидку (дискаунт, лимит, срок) |
| Платёж | `Payment` — пополнение/списание средств |
| Реферал | `UserReferral` — реферальная связь между пользователями |

## Границы системы

**Входит в scope:** CRUD подписок, применение промокодов, покупка по тарифу, расчёт затрат, промокоды, тарифы, пользователи, сводная статистика.

**Вне scope (на текущий этап):**
- полноценный UI/UX — WebLab #7–#9.

**SOA (WebLab #6):** бэкенд декомпозирован — gateway (BFF) + users-svc + catalog-svc + subs-svc + stats-svc,
3 БД (users_db/catalog_db/subs_db), REST между сервисами, RabbitMQ для событий, OTel-трейсы в Tempo.

## Ссылки на требования и ADR

- `WebLab1.md` — цель, требования (функц./нефункц.), сценарии, диаграммы.
- ADR — раздел 11 в `WebLab1.md` (ADR-1: PostgreSQL+Redis; ADR-2: модульный монолит).
- `doc.yaml` — OpenAPI 3.0 (v1) — источник кодогенерации (`go generate`).
- `openapi.yaml` — REST OpenAPI 3.1 (`/api/v2`), внешний контракт (WebLab #2/#3, не менялся с тех пор).
- `internal/gateway/` — реализация обоих контрактов поверх клиентов сервисов; `cmd/cli` — CLI поверх HTTP-клиента.
- `documentation/project.md`, `documentation/diagrams/` — материалы из ППО.
- `WebLab5.md` — итоговый документ WebLab #5 (балансировка 2:1:1, `/mirror`, репликация, кэш/gzip, `/monitoring`, k6).
- `WebLab6.md` — итоговый документ WebLab #6 (SOA: сервисы, контракты, трассировки).
- `documentation/adr/ADR-3-decomposition.md` — ADR декомпозиции (варианты, решения).
- `documentation/contracts/internal-api.md`, `documentation/contracts/events.md` — внутренние REST-контракты и схема событий RabbitMQ.
- `cmd/{gateway,usersvc,catalogsvc,subsvc,statssvc}` + `internal/{httpx,tracing,svcclient,events,...svc}` — SOA-архитектура (монолит удалён).

## Структура репозитория

```
subscriber-inf/                   # бэкенд (Go, SOA)
  cmd/gateway|usersvc|catalogsvc|subsvc|statssvc|cli   # точки входа сервисов
  internal/gateway/               # BFF: реализация v1+v2 ServerInterface поверх клиентов
  internal/{usersvc,catalogsvc,subsvc,statssvc}/       # доменные сервисы (+ handlers)
  internal/{httpx,tracing,svcclient,events}/           # общая обвязка: сервер, OTel, клиент, брокер
  internal/service/               # репозитории Postgres (user/service/plan/promocode/user_service) + redis-кэши
  internal/domain/                # сущности и интерфейсы
  internal/api/                   # сгенерированный код (gitignored, go generate)
  migrations/                     # 3 БД: 001_roles, 002_databases, 010_users_db, 011_catalog_db, 012_subs_db
  configs/                        # конфиги (database.yaml — postgres)
  scripts/seed/                   # сидирование 3 БД
  deploy/                         # nginx.conf, static/, http-check.sh, soa-check.sh, k6/, prometheus/, promtail/, loki/, grafana/, tempo/, postgres-replica/
  documentation/                  # диаграммы, contracts/ (внутренние API и события), adr/
  WebLab1.md … WebLab6.md         # итоговые документы лабораторных
subscriber-inf-frontend/          # Vue 3 SPA (отдельный репозиторий)
```

## Команды запуска и проверки

```bash
# Стенд WebLab #6 (SOA): nginx/openresty :9090 → gateway (BFF) → 4 доменных сервиса
# gateway ×4 (write/read1/read2/mirror), users|catalog|subs ×4 (w/read1/read2/mirror), stats ×3
# + postgres(primary)+replica, redis, rabbitmq, tempo, prometheus, loki, promtail, grafana, swagger, adminer
cd ~/study/web/subscriber-inf && docker compose up -d --build

# Сидирование 3 БД (users_db/catalog_db/subs_db)
cd ~/study/web/subscriber-inf && make seed

# Проверки
cd ~/study/web/subscriber-inf && make web-check    # 40 HTTP-проверок внешнего контракта
cd ~/study/web/subscriber-inf && make soa-check    # 14 SOA-проверок (сага, идемпотентность, отказ, трейсы)
cd ~/study/web/subscriber-inf && make load-test    # k6

# Наблюдаемость: http://localhost:9090/monitoring/ (admin/admin) — Grafana + Tempo (трейсы) + Loki
# Полный стек dev (из папки web/): backend 8080, frontend 3000, postgres 8001, redis 6380
cd ~/study/web && docker compose up -d --build

# Генерация кода из OpenAPI (internal/api, pkg/clients, generated)
cd ~/study/web/subscriber-inf && go generate

# OpenAPI-линтер (WebLab #2)
cd ~/study/web/subscriber-inf && make lint-api

# Mock-сервер (Prism) на :4010 — 1-й терминал, оставить висеть
cd ~/study/web/subscriber-inf && make mock-api

# Демонстрация сценария — 2-й терминал (mock уже поднят)
cd ~/study/web/subscriber-inf && make demo     # все 5 шагов подряд
cd ~/study/web/subscriber-inf && make demo-1   # ...или пошагово: demo-1 .. demo-5
```

## Границы изменений / правила

- `internal/api/`, `pkg/clients/`, `generated/` — сгенерированный код, руками не править (перегенерировать `go generate`).
- Источник истины по внешнему API — `openapi.yaml` (v2) и `doc.yaml` (v1); внутренние контракты — `documentation/contracts/`.
- Секреты и реальные персональные данные в задания агенту не включать.
- **WebLab #6 (SOA):** внешние запросы всегда через gateway; сервисы общаются только по внутренним контрактам
  (`/internal/...`) и событиям RabbitMQ; БД сервиса доступна только ему (users_db/catalog_db/subs_db).
- **Env сервисов:** `PORT`, `INSTANCE`, `READ_ONLY`, `DB_HOST/DB_USER/DB_PASSWORD/DB_NAME`, `REDIS_URL`,
  `RABBITMQ_URL`, `TEMPO_URL`, `USERS_URL`/`CATALOG_URL`/`SUBS_URL`/`STATS_URL` (адреса соседей по режиму),
  `GATEWAY_MODE=write|read|mirror` (gateway).
- **Роли БД:** `postgres` (владелец, write-инстансы), `reader` (read-инстансы), `replicator` (стриминг).
- **Грабли:** nginx кэширует IP upstream — после пересоздания контейнеров `docker compose restart nginx`;
  `/internal/subs/purchase` и `/total-costs` регистрируются ДО `/internal/subs/{id}` (mux); поля логов —
  Info на Entry, не на Logger; golang:1.26-alpine (go.mod 1.26).
