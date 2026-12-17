TEST_DIR=.
TEST_USECASE_DIR=./internal/usecase
TEST_SERVICE_DIR=./internal/service
ALLURE_OUTPUT_FOLDER=$(CURDIR)/allure-results

# unit-тесты не требуют запущенной БД: интеграционный тест
# (internal/service/sub_repo_integration_test.go) пропускается через testing.Short().
test: unit

unit:
	go clean -testcache
	@echo "Запуск unit-тестов (интеграционные пропускаются через -short)"
	go test -short ./...
	@echo "Unit-тесты завершены"

usecase:
	go clean -testcache
	@echo "Начало тестирования use case"
	go test -v $(TEST_USECASE_DIR)/...
	@echo "Конец тестирования use case"

# Allure-тесты: 10 юзкейсов (лондонские + классические), файл
# internal/usecase/allure_test.go собран с тегом allure; результаты пишутся
# в $(ALLURE_OUTPUT_FOLDER).
allure-test:
	go clean -testcache
	@echo "Запуск Allure-тестов (результаты: $(ALLURE_OUTPUT_FOLDER))"
	ALLURE_OUTPUT_FOLDER="$(ALLURE_OUTPUT_FOLDER)" go test -tags allure -v ./internal/usecase/...
	@echo "Allure-тесты завершены"

allure-report:
	allure generate "$(ALLURE_OUTPUT_FOLDER)" -o reports/allure-report --clean
	@echo "Отчёт: reports/allure-report/index.html"

allure-serve:
	allure serve "$(ALLURE_OUTPUT_FOLDER)"

cover:
	go clean -testcache
	@echo "Покрытие"
	go test -tags allure -cover -run 'TestAllure' -coverprofile=coverage.out ./internal/usecase/...
	go tool cover -func=coverage.out 

cover-html:
	go clean -testcache
	@echo "Покрытие html"
	go test -tags allure -run 'TestAllure' -coverprofile=coverage.out ./internal/usecase/...
	go tool cover -html=coverage.out

integration:
	go clean -testcache
	@echo "Запуск integration-тестов (требуется тестовый стенд: make test-up)"
	go test -p 1 -tags integration -run Integration ./...
	@echo "Integration-тесты завершены"

# E2E-тест демонстрационного сценария (требуется тестовый стенд + Redis).
e2e:
	go clean -testcache
	@echo "Запуск E2E-теста (требуется тестовый стенд: make test-up)"
	go test -p 1 -tags e2e ./test/e2e
	@echo "E2E-тест завершён"

# --- Тестовый стенд (ЛР №2): отдельные инстансы PostgreSQL и Redis ---
# Используется docker-compose.test.yml (не трогает дев-стенд из docker-compose.yml).
TEST_COMPOSE = docker-compose.test.yml

test-up:
	docker compose -f $(TEST_COMPOSE) up -d
	@echo "Тестовый стенд поднят: postgres_test -> localhost:8002 (БД test), redis_test -> localhost:6380"

test-down:
	docker compose -f $(TEST_COMPOSE) down

# Сброс тестового хранилища и кэша к чистому состоянию (локальная утилита;
# сами тесты тоже сбрасывают БД через testdb.Reset). Полезно для отката после
# аварийного прерывания прогона.
test-reset:
	@docker exec subscriber-inf-postgres-test psql -U postgres -d test -c \
		"TRUNCATE TABLE user_referrals, payments, cards, subscriptions, promocodes, subscription_plans, user_services, services, users RESTART IDENTITY CASCADE" || true
	@docker exec subscriber-inf-redis-test redis-cli FLUSHALL || true
	@echo "Тестовая БД и Redis очищены"

# Полный прогон в порядке unit → integration → e2e.
# Make останавливается на первой упавшей цели, поэтому если unit упал —
# integration и e2e не запустятся (требование ЛР №2).
test-all: unit integration e2e
	@echo "Все этапы тестирования (unit → integration → e2e) завершены"

# --- SonarQube: анализ качества кода + покрытия (Community Build) ---
# Одноразовая настройка:
#   1) brew install sonar-scanner
#   2) make sonar-up → http://localhost:9000 (admin/admin)
#   3) My Account → Security → Generate Token → export SONAR_TOKEN=<токен>
SONAR_URL=http://localhost:9000

sonar-up:
	docker compose up -d sonarqube
	@echo "Жду готовности SonarQube (до ~3 мин)…"
	@for i in $$(seq 1 36); do \
		if curl -sf http://localhost:9000/api/system/status 2>/dev/null | grep -q '"UP"'; then \
			echo "SonarQube готов."; break; \
		fi; \
		sleep 5; \
	done

sonar-down:
	docker compose down

sonar-scan:
	@echo "Сбор покрытия + запуск sonar-scanner"
	go test -short -tags allure -coverprofile=coverage.out -coverpkg=./... ./...
	sonar-scanner -Dsonar.login=$(SONAR_TOKEN)
	@echo "Готово. Результат: $(SONAR_URL)/dashboard?id=subscriber-inf"

# Одна команда: поднять сервер → покрытие → анализ → открыть дашборд в браузере.
sonar: sonar-up sonar-scan
	open $(SONAR_URL)/dashboard?id=subscriber-inf
	@echo "Дашборд открыт в браузере: $(SONAR_URL)/dashboard?id=subscriber-inf"

# ============================================================================
# ЛР №5: аутентификация + BDD e2e (godog)
# ============================================================================

# Юнит-тесты auth-юзкейсов (моки, БД не нужна).
auth-unit:
	go clean -testcache
	@echo "Запуск юнит-тестов auth-юзкейсов (ЛР №5)"
	go test -count=1 -v ./internal/usecase/ -run 'TestHashAndCheckSecret|TestRegisterAuthUC|TestLoginUC|TestVerifyAuthCodeUC|TestChangePasswordUC|TestRecoverAuthUC'
	@echo "Юнит-тесты auth завершены"

# Секреты e2e подхватываются из .env.e2e (в .gitignore, см. .env.e2e.example).
# В CI значение приходит из GitHub secret E2E_TECH_USER_PASSWORD.
-include .env.e2e
export E2E_TECH_USER_PASSWORD

E2E_SERVICE_BIN = /tmp/subscriber-inf-e2e-bin
E2E_SERVICE_PID  = /tmp/subscriber-inf-e2e.pid
E2E_SERVICE_LOG  = /tmp/subscriber-inf-e2e.log

# Локальный запуск сервиса против тестового стенда (postgres_test:8002, redis_test:6380).
service-up:
	@if [ -f $(E2E_SERVICE_PID) ] && kill -0 $$(cat $(E2E_SERVICE_PID)) 2>/dev/null; then \
		echo "Сервис уже запущен (PID $$(cat $(E2E_SERVICE_PID)))"; \
	else \
		go build -o $(E2E_SERVICE_BIN) ./cmd/; \
		CONFIG_PATH=configs/postgres_test.yaml REDIS_URL=localhost:6380 $(E2E_SERVICE_BIN) > $(E2E_SERVICE_LOG) 2>&1 & \
		echo $$! > $(E2E_SERVICE_PID); \
	fi
	@for i in $$(seq 1 30); do \
		code=$$(curl -s -o /dev/null -w "%{http_code}" "http://localhost:8080/subscriptions?uuid=00000000-0000-0000-0000-000000000000" || true); \
		if [ "$$code" != "000" ]; then echo "Сервис готов (HTTP $$code)"; exit 0; fi; \
		sleep 1; \
	done; \
	echo "Сервис не поднялся, см. $(E2E_SERVICE_LOG)"; exit 1

service-down:
	@if [ -f $(E2E_SERVICE_PID) ]; then \
		kill $$(cat $(E2E_SERVICE_PID)) 2>/dev/null || true; rm -f $(E2E_SERVICE_PID); \
		echo "Сервис остановлен"; \
	else echo "Сервис не был запущен"; fi

# BDD e2e-тесты (godog): техстенд + локальный сервис → прогон сценариев →
# конвертация Cucumber JSON в allure-results.
# Требование ЛР №5: пароль берётся из .env.e2e (НЕ хранится в репозитории).
e2e-bdd: test-up service-up
	@: $${E2E_TECH_USER_PASSWORD:?секрет E2E_TECH_USER_PASSWORD не задан: скопируйте .env.e2e.example в .env.e2e и укажите свой пароль}
	go clean -testcache
	@echo "Запуск BDD e2e-тестов (godog) против http://localhost:8080"
	go test -p 1 -tags e2e ./test/e2e/bdd/...
	go run ./tools/cucumber2allure -in test/e2e/bdd/cucumber.json -out allure-results
	@echo "BDD e2e завершён. Отчёт: make allure-serve (результаты в allure-results/)"

# Прогон BDD + открыть Allure-отчёт в браузере.
bdd-report: e2e-bdd
	allure generate allure-results -o reports/allure-bdd --clean
	open reports/allure-bdd/index.html

# ============================================================================
# ЛР №7: статический анализ (code style, цикломатическая сложность, Холстед)
# ============================================================================

# golangci-lint: линтеры (errcheck, govet, staticcheck, unused, revive) +
# гейт цикломатической сложности cyclop max-complexity=10 (.golangci.yml)
lint:
	golangci-lint run

# проверка форматирования (gofmt — стандарт Go)
fmt-check:
	@out=$$(gofmt -l internal pkg cmd tools scripts); \
	if [ -n "$$out" ]; then echo "gofmt: не отформатированы:"; echo "$$out"; exit 1; \
	else echo "gofmt: OK"; fi

# go vet — встроенный статический анализатор
vet:
	go vet ./...

# цикломатическая сложность: gocyclo, порог 10 (вне гейта: тесты, сгенерированный код)
complexity:
	@out=$$(gocyclo -over 10 internal pkg cmd | grep -vE '_test\.go|\.gen\.go|openapi_client_gen|generated/' || true); \
	if [ -n "$$out" ]; then echo "цикломатическая сложность > 10:"; echo "$$out"; exit 1; \
	else echo "цикломатическая сложность: OK (макс 10)"; fi

# метрики Холстеда + CCN-гейт через lizard (scripts/halstead.sh)
halstead:
	./scripts/halstead.sh

# все проверки статического анализа разом (используется в pre-commit и CI)
static: fmt-check vet lint complexity halstead

# установка pre-commit хука: git не даст коммитить, пока static не зелёный
# (обход — git commit --no-verify, как и требует задание)
install-hooks:
	cp scripts/pre-commit .git/hooks/pre-commit
	chmod +x .git/hooks/pre-commit
	@echo "pre-commit hook установлен (.git/hooks/pre-commit)"
