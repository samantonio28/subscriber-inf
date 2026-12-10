#!/usr/bin/env bash
# Демонстрация межсервисного взаимодействия (WebLab #6).
# Один сквозной запрос «покупка подписки» показывается по шагам:
#   gateway → users-svc → catalog-svc → subs-svc → RabbitMQ → stats-svc,
# а затем трейс этого запроса выгружается из Tempo со списком сервисов-участников.
# Запуск: make demo-saga  (или bash deploy/demo-saga.sh)
set -u

BASE_URL="${BASE_URL:-http://localhost:9090}"
EMAIL="saga-demo-$RANDOM@example.com"

line() { echo; echo "── $1 " ; echo "   $(printf '%.0s─' {1..70})"; }

# ---------- Шаг 1. Создание пользователя (gateway → users-svc) ----------
line "Шаг 1/5. POST /api/v2/users — gateway вызывает users-svc (users_db)"
CODE=$(curl -s -o /tmp/saga-user.json -w '%{http_code}' -X POST "$BASE_URL/api/v2/users" \
  -H 'Content-Type: application/json' \
  -d "{\"email\":\"$EMAIL\",\"password\":\"secret\",\"user_name\":\"SagaDemo\",\"age\":30,\"balance\":50000}")
cat /tmp/saga-user.json
echo ""
echo "   [HTTP $CODE]"
USER_ID=$(python3 -c "import json;print(json.load(open('/tmp/saga-user.json')).get('user_id',''))")
if [[ -z "$USER_ID" ]]; then echo "   !! пользователь не создан — стенд готов? (make web-check)"; exit 1; fi

# ---------- Шаг 2. Покупка по тарифу (сага: users → catalog → subs) ----------
line "Шаг 2/5. POST /api/v2/subscriptions — сага: subs-svc вызывает users-svc (списание) и catalog-svc (план)"
CODE=$(curl -s -o /tmp/saga-sub.json -w '%{http_code}' -X POST "$BASE_URL/api/v2/subscriptions" \
  -H 'Content-Type: application/json' \
  -d "{\"user_id\":\"$USER_ID\",\"plan_id\":1,\"start_date\":\"12-2026\"}")
cat /tmp/saga-sub.json
echo ""
echo "   [HTTP $CODE]"
SUB_ID=$(python3 -c "import json;print(json.load(open('/tmp/saga-sub.json')).get('sub_id',''))")

# ---------- Шаг 3. Баланс уменьшился ровно на цену плана ----------
line "Шаг 3/5. GET /api/v2/users/<id> — доказательство списания через users-svc"
BAL=$(curl -s "$BASE_URL/api/v2/users/$USER_ID" | python3 -c "import sys,json;print(json.load(sys.stdin)['balance'])")
PRICE=$(python3 -c "import json;print(json.load(open('/tmp/saga-sub.json')).get('price',0))")
echo "   баланс: $BAL  (было 50000, цена плана $PRICE → ожидалось $((50000 - PRICE)))"

# ---------- Шаг 4. Применение промокода (subs-svc ↔ catalog-svc) ----------
line "Шаг 4/5. PATCH /api/v2/subscriptions/<id> — cross-service: subs-svc проверяет промокод в catalog-svc"
CODE=$(curl -s -o /tmp/saga-patch.json -w '%{http_code}' -X PATCH "$BASE_URL/api/v2/subscriptions/$SUB_ID" \
  -H 'Content-Type: application/json' -d '{"promocode":"S000001"}')
cat /tmp/saga-patch.json
echo ""
echo "   [HTTP $CODE]"

# ---------- Шаг 5. Трейс запроса из Tempo: все участники цепочки ----------
line "Шаг 5/5. Трейс покупки в Tempo — сервисы, через которые прошёл запрос"
# Экспортёр OTel батчит спаны (~5с) + Tempo индексирует — ждём до 20с.
TRACE=""
for _ in $(seq 1 10); do
  TRACE=$(docker exec subscriber-inf-tempo-1 wget -qO- \
    "http://localhost:3200/api/search?limit=100" 2>/dev/null \
    | python3 -c "
import sys, json
d = json.load(sys.stdin)
# трейсы покупки: корень gateway, метод POST; берём самый свежий
best = None
for t in d.get('traces', []):
    if t.get('rootServiceName') == 'gateway' and t.get('rootTraceName') == 'POST':
        ts = int(t.get('startTimeUnixNano', 0))
        if best is None or ts > best[0]:
            best = (ts, t['traceID'])
if best:
    print(best[1])
" 2>/dev/null)
  [[ -n "$TRACE" ]] && break
  sleep 2
done
if [[ -n "${TRACE:-}" ]]; then
  sleep 2  # даём Tempo дописать трейс в хранилище
  docker exec subscriber-inf-tempo-1 wget -qO- "http://localhost:3200/api/traces/$TRACE" 2>/dev/null \
    | python3 -c "
import sys, json

def svc_of(attrs):
    for a in attrs or []:
        if a.get('key') == 'service.name':
            v = a.get('value') or {}
            return v.get('stringValue') or ''
    return ''

d = json.load(sys.stdin)
# Tempo отдаёт OTLP-JSON: batches[{resource.attributes, scopeSpans[].spans[]}]
all_spans = []
for b in d.get('batches', []):
    bs = svc_of((b.get('resource') or {}).get('attributes'))
    for ss in b.get('scopeSpans', []):
        for sp in ss.get('spans', []):
            all_spans.append((int(sp.get('startTimeUnixNano', 0)), sp.get('name', ''), bs or svc_of(sp.get('attributes'))))
all_spans.sort()
seen, ops = [], []
for _, op, svc in all_spans:
    if svc and svc not in seen:
        seen.append(svc)
    if op not in ops:
        ops.append(op)
print('trace_id: $TRACE')
print('участники цепочки (по порядку спанов):')
for i, svc in enumerate(seen, 1):
    print(f'   {i}. {svc}')
print('операции:', ' -> '.join(ops[:6]) + (' -> ...' if len(ops) > 6 else ''))
"
  echo "   (полный трейс: Grafana → Explore → Tempo → trace_id $TRACE)"
else
  echo "   Tempo ещё не получил трейс (экспортер батчит спаны ~5 сек) — повторите шаг позже,"
  echo "   либо смотрите Grafana: $BASE_URL/monitoring/ → Explore → Tempo"
fi

line "Готово"
echo "Создано: пользователь $USER_ID, подписка $SUB_ID."
echo "Микросервисы, задействованные в этих шагах: gateway, users-svc, catalog-svc, subs-svc (+stats-svc через RabbitMQ)."
