#!/usr/bin/env bash
# ЛР №7: статический анализ метрик сложности.
#
# lizard (анализатор для Go) считает ОБА требуемых набора метрик:
#   - цикломатическая сложность (CCN): гейт — максимум 10, нарушение = ошибка;
#   - сложность по Холстеду (-Ehalstead: Volume, Difficulty, Effort — сводка
#     и по-функционально); гейт по длине Холстеда: N (токенов) > 1000 = ошибка.
#
# Исключения (стандартная практика — сгенерированный код не анализируют):
#   - *.gen.go, generated/ — кодогенерация из OpenAPI (oapi-codegen);
#   - *_test.go — тестовый код проверяется самими тестами;
#   - scripts/, tools/ — dev-утилиты (генератор данных, конвертер отчётов).
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"

exec python3 -m lizard -l go -C 10 -T token_count=1000 -Ehalstead \
  --exclude '*openapi_api.gen.go' \
  --exclude '*openapi_client_gen.go' \
  --exclude '*_test.go' \
  --exclude '*generated/*' \
  --exclude '*scripts/*' \
  --exclude '*tools/*' \
  internal pkg cmd "$@"
