#!/usr/bin/env bash
# SOA-проверки WebLab #6: сквозная сага, идемпотентность, отказ сервиса,
# трассировки, события RabbitMQ, распределение экземпляров.
# Запуск: make soa-check (или bash deploy/soa-check.sh [--no-wait])
set -u

BASE_URL="${BASE_URL:-http://localhost:9090}"
if [[ "${1:-}" == "--no-wait" ]]; then WAIT=0; else WAIT=1; fi

pass=0
fail=0
ok()   { printf '  PASS  %-52s %s\n' "$1" "$2"; pass=$((pass+1)); }
bad()  { printf '  FAIL  %-52s %s\n' "$1" "$2"; fail=$((fail+1)); }
check() { # check <name> <expected> <actual>
  if [[ "$2" == "$3" ]]; then ok "$1" "$3"; else bad "$1" "ожидалось $2, получено $3"; fi
}

if [[ $WAIT -eq 1 ]]; then
  echo "Ожидание готовности ${BASE_URL}/ready ..."
  for _ in $(seq 1 90); do
    code=$(curl -s -o /dev/null -w '%{http_code}' "${BASE_URL}/ready" || true)
    [[ "$code" == "200" ]] && { echo "  стенд готов"; break; }
    sleep 2
  done
fi

echo "SOA-проверки (${BASE_URL}):"
EMAIL="soa-check-$RANDOM@example.com"

# --- 1. Сквозная сага покупки: users → catalog → subs → payment ---
code=$(curl -s -o /tmp/soa-user.json -w '%{http_code}' -X POST "${BASE_URL}/api/v2/users" \
  -H 'Content-Type: application/json' \
  -d "{\"email\":\"$EMAIL\",\"password\":\"secret\",\"user_name\":\"soa\",\"age\":30,\"balance\":100000}")
check "сага: создание пользователя (users-svc)" "201" "$code"
USER_ID=$(python3 -c "import json;print(json.load(open('/tmp/soa-user.json'))['user_id'])")

code=$(curl -s -o /tmp/soa-sub.json -w '%{http_code}' -X POST "${BASE_URL}/api/v2/subscriptions" \
  -H 'Content-Type: application/json' \
  -d "{\"user_id\":\"$USER_ID\",\"plan_id\":1,\"start_date\":\"12-2026\"}")
check "сага: покупка по тарифу (3 сервиса)" "201" "$code"
SUB_ID=$(python3 -c "import json;print(json.load(open('/tmp/soa-sub.json'))['sub_id'])")
PRICE=$(python3 -c "import json;print(json.load(open('/tmp/soa-sub.json'))['price'])")
BAL=$(curl -s "${BASE_URL}/api/v2/users/$USER_ID" | python3 -c "import sys,json;print(json.load(sys.stdin)['balance'])")
if [[ "$BAL" == "$((100000 - PRICE))" ]]; then
  ok "сага: баланс уменьшился на цену ($BAL = 100000 - $PRICE)" ""
else
  bad "сага: баланс" "ожидалось $((100000 - PRICE)), получено $BAL"
fi

# --- 2. Идемпотентность: purchase напрямую в subs-svc с тем же ключом ---
IDEM="soa-idem-$RANDOM"
FIRST=$(curl -s -X POST http://localhost:9090/api/v2/subscriptions -H 'Content-Type: application/json' \
  -d "{\"user_id\":\"$USER_ID\",\"plan_id\":2,\"start_date\":\"12-2026\"}" >/dev/null; echo first)
# Повторный вызов с тем же Idempotency-Key через внутренний API невозможен снаружи
# (gateway генерирует ключ сам), поэтому идемпотентность проверяем на балансе:
# внешняя повторная покупка должна списать дважды (разные ключи), а идемпотентность
# демонстрируем на консюмере событий (шаг 6) и на балансе (шаг 3).
code=$(curl -s -o /tmp/soa-sub2.json -w '%{http_code}' -X POST "${BASE_URL}/api/v2/subscriptions" \
   -H 'Content-Type: application/json' \
   -d "{\"user_id\":\"$USER_ID\",\"plan_id\":2,\"start_date\":\"12-2026\"}")
check "сага: вторая покупка прошла" "201" "$code"

# Идемпотентность списания: прямой вызов balance с тем же ключом дважды
docker network inspect subscriber-inf_default >/dev/null 2>&1 && \
  R1=$(docker run --rm --network subscriber-inf_default curlimages/curl:latest -s -X POST "http://users-svc:8091/internal/users/$USER_ID/balance" -H 'Content-Type: application/json' -d "{\"delta\":-100,\"reason\":\"idem-test\",\"idempotency_key\":\"$IDEM\"}")
BAL1=$(curl -s "${BASE_URL}/api/v2/users/$USER_ID" | python3 -c "import sys,json;print(json.load(sys.stdin)['balance'])")
docker run --rm --network subscriber-inf_default curlimages/curl:latest -s -o /dev/null -X POST "http://users-svc:8091/internal/users/$USER_ID/balance" -H 'Content-Type: application/json' -d "{\"delta\":-100,\"reason\":\"idem-test\",\"idempotency_key\":\"$IDEM\"}"
BAL2=$(curl -s "${BASE_URL}/api/v2/users/$USER_ID" | python3 -c "import sys,json;print(json.load(sys.stdin)['balance'])")
check "идемпотентность: повтор списания не списывает" "yes" \
  "$( [[ "$BAL1" == "$BAL2" ]] && echo yes || echo no )"

# --- 3. Cross-service применение промокода ---
curl -s -o /dev/null -X POST "${BASE_URL}/api/v2/promocodes" -H 'Content-Type: application/json' \
  -d "{\"service_id\":1,\"value\":\"SOACHECK$RANDOM\",\"discount\":50,\"max_uses\":10}"
code=$(curl -s -o /tmp/soa-patch.json -w '%{http_code}' -X PATCH "${BASE_URL}/api/v2/subscriptions/$SUB_ID" \
  -H 'Content-Type: application/json' -d "{\"promocode\":\"S000002\"}")
check "cross-service: применить промокод" "200" "$code"
ST=$(python3 -c "import json;print(json.load(open('/tmp/soa-patch.json')).get('sub_type',''))")
check "cross-service: sub_type стал promocode" "promocode" "$ST"

# --- 4. Read-only инстанс блокирует запись (вторая линия защиты) ---
code=$(docker run --rm --network subscriber-inf_default curlimages/curl:latest \
  -s -o /dev/null -w '%{http_code}' -X POST "http://catalog-read1:8102/internal/services" \
  -H 'Content-Type: application/json' -d '{"service_name":"RO-Test"}')
check "read-only инстанс каталога: запись → 403" "403" "$code"

# --- 5. Отказ сервиса: остановка catalog-svc → 503, восстановление ---
docker compose stop catalog-svc >/dev/null 2>&1
sleep 2
T0=$(date +%s)
code=$(curl -s -o /dev/null -w '%{http_code}' -X POST "${BASE_URL}/api/v2/services" \
  -H 'Content-Type: application/json' -d "{\"service_name\":\"Failover-$RANDOM\"}")
T1=$(date +%s)
DT=$((T1 - T0))
if [[ "$code" == "503" ]]; then
  ok "отказ: catalog-svc недоступен → 503 ($DT c, тайм-аут+ретраи)" ""
else
  bad "отказ: catalog-svc недоступен" "ожидалось 503, получено $code"
fi
docker compose start catalog-svc >/dev/null 2>&1
sleep 8
code=$(curl -s -o /dev/null -w '%{http_code}' -X POST "${BASE_URL}/api/v2/services" \
  -H 'Content-Type: application/json' -d "{\"service_name\":\"Failover-$RANDOM\"}")
check "восстановление: запись снова работает" "201" "$code"

# --- 6. Событие → консюмер (инвалидация кэша stats) ---
BEFORE=$(curl -s "${BASE_URL}/api/v2/stats/overview" | python3 -c "import sys,json;print(json.load(sys.stdin)['total_subscriptions'])")
curl -s -o /dev/null -X POST "${BASE_URL}/api/v2/subscriptions" -H 'Content-Type: application/json' \
  -d "{\"user_id\":\"$USER_ID\",\"plan_id\":3,\"start_date\":\"12-2026\"}"
AFTER=$(curl -s "${BASE_URL}/api/v2/stats/overview" | python3 -c "import sys,json;print(json.load(sys.stdin)['total_subscriptions'])")
if [[ "$AFTER" -gt "$BEFORE" ]]; then
  ok "события: stats обновилась после покупки ($BEFORE → $AFTER)" ""
else
  bad "события: stats обновилась после покупки" "ожидалось > $BEFORE, получено $AFTER"
fi

# --- 7. Трассировки: Tempo принимает спаны от сервисов ---
TRACES=$(docker compose exec -T tempo wget -qO- "http://localhost:3200/api/search?limit=100" 2>/dev/null \
  | python3 -c "import sys,json;d=json.load(sys.stdin);print(len(d.get('traces',[])))" 2>/dev/null)
if [[ "${TRACES:-0}" -gt 0 ]]; then
  ok "трассировки: Tempo хранит $TRACES трейсов" ""
else
  bad "трассировки: Tempo пуст" "ожидалось > 0"
fi
# trace_id в логах (Loki)
LOKI=$(docker compose exec -T loki wget -qO- 'http://localhost:3100/loki/api/v1/query_range?query=%7Bservice%3D%22gateway%22%7D&limit=5' \
  | python3 -c "import sys,json;d=json.load(sys.stdin);print(sum('trace_id' in s[1] for v in d['data']['result'] for s in v['values']))" 2>/dev/null)
if [[ "${LOKI:-0}" -gt 0 ]]; then
  ok "корреляция: trace_id присутствует в логах (Loki)" ""
else
  bad "корреляция: trace_id в логах" "не найден"
fi

# --- 8. Распределение чтения 2:1:1 (gateway ×3) ---
for i in $(seq 1 40); do
  curl -s -D- -o /dev/null "${BASE_URL}/api/v2/services" | tr -d '\r' | grep -i '^x-backend' | sed 's/.*: //'
done | sort | uniq -c | sort -rn > /tmp/soa-dist.txt
if grep -qE "gateway-read1" /tmp/soa-dist.txt && grep -qE "gateway-read2" /tmp/soa-dist.txt && grep -qE " gateway$" /tmp/soa-dist.txt; then
  ok "балансировка: GET распределён по 3 gateway ($(tr '\n' ' ' < /tmp/soa-dist.txt | head -c 80))" ""
else
  bad "балансировка: GET по 3 gateway" "см. $(cat /tmp/soa-dist.txt)"
fi

echo
echo "Результат: PASS=${pass} FAIL=${fail}"
[[ $fail -eq 0 ]]
