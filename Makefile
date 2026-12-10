TEST_PATHS      = ./internal/repository/... ./internal/usecase/...
CONFIG_FILE     = ./config/config.yaml
ALL_PATHS       = $(TEST_PATHS)
GO_TEST_TAGS ?= go_tarantool_ssl_disable
CI_TEST_PATHS = ./cmd/... ./internal/delivery/... ./internal/domain/... ./internal/infra/... ./internal/pkg/... $(TEST_PATHS)

COVER_OUT       = coverage.out
COVER_HTML      = coverage.html
ALLURE_RESULTS  = allure-results
ALLURE_REPORT   = allure-report
JUNIT_REPORT    = junit-report.xml

SONAR_PROJECT_PROPS = sonar-project.properties
SONAR_SCANNER       = sonar-scanner
SONAR_HOST_URL      ?= http://localhost:9100

BENCH_TIME    ?= 1x
BENCH_COUNT   ?= 1000
BENCH_RAW_DIR = bench-results/raw
BENCH_OUT_DIR = bench-results/reports

BENCH_WARMUP           ?= 20
BENCH_TEARDOWN         ?= 20
BENCH_COUNTRY_COUNT    ?= 200
BENCH_CITY_COUNT       ?= 200
BENCH_PLACE_COUNT      ?= 200
BENCH_TRIP_PLACE_COUNT ?= 2000

BENCH_COMPOSE        = docker-compose.bench.yml
INFLUX_URL           ?= http://localhost:8086
INFLUX_TOKEN         ?= geoguide-super-secret-token
INFLUX_ORG           ?= geoguide
INFLUX_BUCKET        ?= benchmarks
GRAFANA_URL          ?= http://localhost:3000

UNAME_S := $(shell uname -s)
ifeq ($(UNAME_S),Darwin)
	SED_I = sed -i ''
else
	SED_I = sed -i
endif

GREEN  = \033[0;32m
CYAN   = \033[0;36m
YELLOW = \033[1;33m
RED    = \033[0;31m
RESET  = \033[0m


.PHONY: help \
        test-unit test-integration test-e2e test-auth test-auth-bdd test-auth-journey test-auth-unit auth-deps \
        test test-full test-shuffle test-docker test-ci \
        coverage-cli coverage-html coverage-dashboard coverage-dashboard-open \
        test-allure allure-open \
        sonar sonar-setup sonar-check \
        prism yaml-lint test-restore \
        clean clean-allure clean-docker clean-ci \
        bench-city bench-country bench-place bench-trip bench-all bench-analyze bench-report bench-clean


define ensure-tools
	@which go-junit-report > /dev/null 2>&1 || \
	  (echo "$(YELLOW)Устанавливаю go-junit-report...$(RESET)" && \
	   go install github.com/jstemmer/go-junit-report/v2@v2.1.0)
endef

define ensure-golurectl
	@which golurectl > /dev/null 2>&1 || \
	  (echo "$(YELLOW)Устанавливаю golurectl...$(RESET)" && \
	   go install github.com/robotomize/go-allure/cmd/golurectl@latest)
endef

define prepare-allure-dir
	@mkdir -p $(1) coverage
	@echo "Go.Version=$(shell go version | awk '{print $$3}')" > $(1)/environment.properties
	@echo "OS=$(shell uname -s) $(shell uname -m)" >> $(1)/environment.properties
	@echo "CI=$(CI)" >> $(1)/environment.properties
	@printf '{\n  "name": "GitHub Actions",\n  "type": "github",\n  "url": "%s/%s/actions/runs/%s"\n}\n' \
	  "$(GITHUB_SERVER_URL)" "$(GITHUB_REPOSITORY)" "$(GITHUB_RUN_ID)" > $(1)/executor.json
endef

define prepare-allure-history
	@mkdir -p $(1)/history
	@if [ -d "allure-history" ] && [ -n "$$(ls -A allure-history 2>/dev/null)" ]; then \
	  cp -r allure-history/. $(1)/history/; \
	  echo "$(GREEN)История Allure скопирована в $(1)/history$(RESET)"; \
	else \
	  echo "$(YELLOW)История Allure не найдена — первый запуск, начнём с чистого листа.$(RESET)"; \
	fi
endef

# One run_id for all four entities. Override BENCH_RUN_ID to rerun one entity.
BENCH_RUN_ID := $(or $(BENCH_RUN_ID),$(shell date -u +%Y%m%dT%H%M%SZ))
export BENCH_RUN_ID

define run_isolated_bench
	@set -eu; \
	mkdir -p "$(BENCH_RAW_DIR)/$(BENCH_RUN_ID)/traces"; \
	docker compose -f docker-compose.test.yml down -v >/dev/null 2>&1 || true; \
	docker compose -f docker-compose.test.yml up -d --wait postgres-test; \
	trap 'docker compose -f docker-compose.test.yml down -v >/dev/null 2>&1 || true' EXIT; \
	BENCH_WARMUP=$(BENCH_WARMUP) BENCH_TEARDOWN=$(BENCH_TEARDOWN) \
	BENCH_COUNTRY_COUNT=$(BENCH_COUNTRY_COUNT) BENCH_CITY_COUNT=$(BENCH_CITY_COUNT) BENCH_PLACE_COUNT=$(BENCH_PLACE_COUNT) \
	BENCH_TRIP_PLACE_COUNT=$(BENCH_TRIP_PLACE_COUNT) \
	BENCH_TRACE_PATH="$(abspath $(BENCH_RAW_DIR)/$(BENCH_RUN_ID)/traces/$(1).jsonl)" \
	GOMAXPROCS=1 python3 scripts/bench_progress.py \
	--package "$(1)" --count "$(BENCH_COUNT)" \
	--trace "$(abspath $(BENCH_RAW_DIR)/$(BENCH_RUN_ID)/traces/$(1).jsonl)" \
	--log "$(abspath $(BENCH_RAW_DIR)/$(BENCH_RUN_ID)/$(1).txt)" -- \
	go test -run '^$$$$' -bench '^Benchmark' -benchmem \
	-benchtime=$(BENCH_TIME) -count=$(BENCH_COUNT) -timeout=0 \
	./benchmarks/$(1)/...; \
	echo "Completed $(1): $(BENCH_RAW_DIR)/$(BENCH_RUN_ID)"
endef

test-unit:
	@echo "$(CYAN)Запуск Unit-тестов...$(RESET)"
	$(call prepare-allure-dir,allure-results-unit)
	$(call prepare-allure-history,allure-results-unit)
	$(call ensure-golurectl)
	$(call ensure-tools)
	@GEOGUIDE_TEST_REDIS_ADDR= python3 scripts/tiopo/go-test-report.py allure-results-unit go test -p 1 -v -count=1 -tags=$(GO_TEST_TAGS) -json \
		-coverprofile=coverage/coverage-unit.out -covermode=count $(CI_TEST_PATHS)
	@echo "$(GREEN)Unit-тесты завершены. Allure JSON + JUnit XML сгенерированы.$(RESET)"


test-integration:
	@test "$(GEOGUIDE_TEST_ISOLATED)" = "1" || (echo "Use scripts/tiopo/run-ci-integration.py for isolated test infrastructure"; exit 1)
	@echo "$(CYAN)Запуск Integration-тестов...$(RESET)"
	$(call prepare-allure-dir,allure-results-integration)
	$(call prepare-allure-history,allure-results-integration)
	$(call ensure-golurectl)
	$(call ensure-tools)
	@python3 scripts/tiopo/go-test-report.py allure-results-integration go test -p 1 -v -count=1 -tags=$(GO_TEST_TAGS),postgres,redis -json \
		-coverprofile=coverage/coverage-integration.out -covermode=count $(CI_TEST_PATHS)
	@echo "$(GREEN)Integration-тесты завершены. Allure JSON + JUnit XML сгенерированы.$(RESET)"


test-e2e:
	@echo "$(CYAN)Запуск E2E-тестов...$(RESET)"
	$(call prepare-allure-dir,allure-results-e2e)
	$(call prepare-allure-history,allure-results-e2e)
	$(call ensure-golurectl)
	$(call ensure-tools)
	@python3 scripts/tiopo/go-test-report.py allure-results-e2e go test -p 1 -v -count=1 -tags=$(GO_TEST_TAGS),e2e -timeout 10m -json \
		-coverprofile=coverage/coverage-e2e.out -covermode=count ./internal/e2e/...
	@echo "$(GREEN)E2E-тесты завершены. Allure JSON + JUnit XML сгенерированы.$(RESET)"


test:
	@echo "$(CYAN)Запуск тестов с расчетом покрытия...$(RESET)"
	@go test -p 1 -v -tags=postgres -coverprofile=$(COVER_OUT) -covermode=count $(ALL_PATHS)
	@echo "\n$(GREEN)Итоговое покрытие по функциям (CLI):$(RESET)"
	@go tool cover -func=$(COVER_OUT) | tail -n 1
	@echo "$(GREEN)Полный отчет сохранен в $(COVER_OUT).$(RESET)"

test-full:
	@test "$(GEOGUIDE_TEST_ISOLATED)" = "1" || (echo "Refusing to run: use isolated PostgreSQL/Redis and set GEOGUIDE_TEST_ISOLATED=1"; exit 1)
	@$(MAKE) test

test-shuffle:
	@echo "$(CYAN)Запуск тестов в случайном порядке...$(RESET)"
	@go test -p 1 -v -tags=postgres -shuffle=on -count=1 -coverprofile=$(COVER_OUT) -covermode=count $(ALL_PATHS)
	@echo "\n$(GREEN)Итоговое покрытие (CLI):$(RESET)"
	@go tool cover -func=$(COVER_OUT) | tail -n 1

# Historical test compose remains available for benchmarks; use the isolated CI runner for tests.
test-docker: test-ci


test-ci:
	@$(MAKE) test-unit
	@python3 scripts/tiopo/run-ci-integration.py
	@E2E_MODE=embedded $(MAKE) test-e2e
	@$(MAKE) test-auth-unit
	@$(MAKE) test-auth


# Explicit dependency preparation; normal test execution never changes the lock.
auth-deps: ## Prepare and verify BDD module dependency lock
	@cd internal/e2e/auth && GOWORK=off go mod tidy && GOWORK=off go mod verify

AUTH_REPORT_DIR ?= allure-results-auth-$(shell date -u +%Y%m%dT%H%M%SZ)-$(shell python3 -c 'import secrets; print(secrets.token_hex(4))')

test-auth-unit: ## Run auth harness unit tests without Docker
	@cd internal/e2e/auth && GOWORK=off go test -mod=readonly -count=1 .

test-auth: ## Run all 35 BDD cases and 24-step auth journey
	@python3 -u scripts/tiopo/run-auth-ci.py --mode all --output "$(AUTH_REPORT_DIR)"

test-auth-bdd: ## Run the six isolated Godog features
	@python3 -u scripts/tiopo/run-auth-ci.py --mode bdd --output "$(AUTH_REPORT_DIR)"

test-auth-journey: ## Run ordered authentication journey
	@python3 -u scripts/tiopo/run-auth-ci.py --mode journey --output "$(AUTH_REPORT_DIR)"


coverage-cli: $(COVER_OUT)
	@echo "$(CYAN)Детальный отчет по покрытию (CLI):$(RESET)"
	@go tool cover -func=$(COVER_OUT)

coverage-html: $(COVER_OUT)
	@echo "$(CYAN)Генерация HTML отчета...$(RESET)"
	@go tool cover -html=$(COVER_OUT) -o $(COVER_HTML)
	@echo "$(GREEN)Отчет успешно сохранен в $(COVER_HTML)$(RESET)"
	@open $(COVER_HTML) || xdg-open $(COVER_HTML) || start $(COVER_HTML)

coverage-dashboard: $(COVER_OUT)
	@echo "$(CYAN)Генерация веб-дашборда покрытия по модулям (gocov)...$(RESET)"
	@gocov convert $(COVER_OUT) | gocov-html > coverage-dashboard.html
	@echo "$(GREEN)Дашборд успешно сохранен в coverage-dashboard.html$(RESET)"

coverage-dashboard-open:
	@echo "$(CYAN)Открытие дашборда покрытия в браузере...$(RESET)"
	@open coverage-dashboard.html || xdg-open coverage-dashboard.html || start coverage-dashboard.html

$(COVER_OUT):
	@go test -coverprofile=$(COVER_OUT) -covermode=count $(ALL_PATHS)


test-allure: clean-allure
	$(call ensure-golurectl)
	$(call ensure-tools)
	@echo "$(CYAN)Запуск тестов с генерацией Allure отчёта...$(RESET)"
	@mkdir -p $(ALLURE_RESULTS)
	@echo "Go.Version=$(shell go version | awk '{print $$3}')" > $(ALLURE_RESULTS)/environment.properties
	@echo "Coverage=$(shell go tool cover -func=$(COVER_OUT) 2>/dev/null | tail -n 1 | awk '{print $$NF}')" >> $(ALLURE_RESULTS)/environment.properties

	@python3 scripts/tiopo/go-test-report.py $(ALLURE_RESULTS) go test -p 1 -v -tags=$(GO_TEST_TAGS),postgres -shuffle=on -count=1 -json \
		-coverprofile=$(COVER_OUT) -covermode=count $(ALL_PATHS)
	@go tool cover -html=$(COVER_OUT) -o coverage.html

	@allure generate $(ALLURE_RESULTS) -o $(ALLURE_REPORT) --clean
	@echo "$(GREEN)Allure отчёт сгенерирован в $(ALLURE_REPORT)/$(RESET)"
	@echo "$(GREEN)HTML отчет покрытия сгенерирован в coverage.html$(RESET)"

allure-open:
	@echo "$(CYAN)Открытие Allure отчёта...$(RESET)"
	@allure open $(ALLURE_REPORT)


sonar-check:
	@which $(SONAR_SCANNER) > /dev/null || \
	  (echo "$(RED)sonar-scanner не найден. Установите его:$(RESET)" && \
	   echo "  brew install sonar-scanner           # macOS" && \
	   echo "  или скачайте с https://docs.sonarqube.org/..." && \
	   exit 1)
	@test -f $(SONAR_PROJECT_PROPS) || \
	  (echo "$(RED)$(SONAR_PROJECT_PROPS) не найден в корне проекта$(RESET)" && exit 1)

sonar-setup:
	@echo "$(CYAN)Установка sonar-scanner...$(RESET)"
	@which brew > /dev/null || (echo "$(RED)Homebrew не найден$(RESET)" && exit 1)
	@brew install sonar-scanner
	@echo "$(GREEN)sonar-scanner установлен$(RESET)"

sonar: sonar-check
	@echo "$(CYAN)[1/2] Прогон тестов с покрытием...$(RESET)"
	@go test -p 1 -tags=postgres -count=1 -coverprofile=$(COVER_OUT) -covermode=count $(ALL_PATHS)
	@echo "\n$(GREEN)Покрытие:$(RESET)"
	@go tool cover -func=$(COVER_OUT) | tail -n 1

	@echo "$(CYAN)[2/2] Отправка в SonarQube ($(SONAR_HOST_URL))...$(RESET)"
	@$(SONAR_SCANNER) -Dsonar.host.url=$(SONAR_HOST_URL) -Dsonar.projectBaseDir=. -Dsonar.go.coverage.reportPaths=$(COVER_OUT)
	@echo "$(GREEN)Анализ завершён. Отчёт: $(SONAR_HOST_URL)/dashboard?id=Neratus_geoguide$(RESET)"

bench-city:
	$(call run_isolated_bench,city)

bench-country:
	$(call run_isolated_bench,country)

bench-place:
	$(call run_isolated_bench,place)

bench-trip:
	$(call run_isolated_bench,trip)

bench-all: bench-city bench-country bench-place bench-trip
	@echo "$(GREEN) Все изолированные бенчмарки успешно завершены!$(RESET)"

bench-analyze:
	@python3 scripts/analyze_bench.py "$(BENCH_RAW_DIR)/$(BENCH_RUN_ID)" "$(BENCH_OUT_DIR)" $(BENCH_COUNT)

bench-report: bench-all bench-analyze
	@echo "$(GREEN) Полный отчёт готов. См. $(BENCH_OUT_DIR)/latest/report.md$(RESET)"

bench-grafana-up:
	@echo "$(CYAN)Запуск InfluxDB + Grafana...$(RESET)"
	@docker compose -f $(BENCH_COMPOSE) up -d --wait
	@echo "$(GREEN)InfluxDB:  http://localhost:8086$(RESET)"
	@echo "$(GREEN)Grafana:   http://localhost:3000  (admin/admin)$(RESET)"

bench-grafana-down:
	@docker compose -f $(BENCH_COMPOSE) down

bench-grafana-clean:
	@docker compose -f $(BENCH_COMPOSE) down -v

bench-grafana-push:
	@INFLUX_URL=$(INFLUX_URL) INFLUX_TOKEN=$(INFLUX_TOKEN) INFLUX_ORG=$(INFLUX_ORG) INFLUX_BUCKET=$(INFLUX_BUCKET) \
	 python3 scripts/push_to_influx.py "$(BENCH_RAW_DIR)/$(BENCH_RUN_ID)" $(BENCH_COUNT)

bench-grafana-open:
	@open $(GRAFANA_URL)/d/geoguide-bench 2>/dev/null || \
	 xdg-open $(GRAFANA_URL)/d/geoguide-bench 2>/dev/null || \
	 start $(GRAFANA_URL)/d/geoguide-bench

bench-grafana: bench-all bench-grafana-push
	@echo "$(GREEN)Данные загружены в InfluxDB. Открывайте $(GRAFANA_URL)/d/geoguide-bench$(RESET)"

prism:
	docker run --rm -v ${PWD}:/tmp -p 4010:4010 stoplight/prism:4 mock -h 0.0.0.0 /tmp/api/openapi/openapi.yaml

yaml-lint:
	docker run --rm --platform linux/amd64 -v ${PWD}:/tmp stoplight/spectral lint /tmp/api/openapi/openapi.yaml --ruleset /tmp/api/openapi/.spectral.yaml

test-restore:
	@$(SED_I) 's/primary_type: "cassandra"/primary_type: "postgres"/' $(CONFIG_FILE)
	@$(SED_I) 's/cache_type: "tarantool"/cache_type: "redis"/' $(CONFIG_FILE)
	@echo "$(GREEN)Конфиг восстановлен на Postgres + Redis.$(RESET)"

clean: clean-allure bench-clean
	@rm -f $(COVER_OUT) $(COVER_HTML) cover-postgres.out cover-cassandra.out \
	  coverage-unit.out coverage-integration.out coverage-e2e.out
	@rm -rf .scannerwork
	@echo "$(GREEN)Файлы покрытия и артефакты Sonar удалены.$(RESET)"

clean-allure:
	@rm -rf $(ALLURE_RESULTS) $(ALLURE_REPORT) $(JUNIT_REPORT) \
	  allure-results-unit allure-results-integration allure-results-e2e \
	  allure-history
	@echo "$(GREEN)Allure результаты очищены$(RESET)"

clean-docker:
	@echo "$(YELLOW)Очистка тестового Docker-окружения...$(RESET)"
	@docker compose -f docker-compose.test.yml down -v
	@rm -rf ./allure-results ./coverage
	@echo "$(GREEN)Окружение очищено$(RESET)"

clean-ci:
	@echo "CI infrastructure is removed by run-ci-integration.py; no shared Docker resources will be deleted."


bench-clean:
	@rm -rf $(BENCH_RAW_DIR) $(BENCH_OUT_DIR)
	@docker compose -f docker-compose.test.yml down -v > /dev/null 2>&1 || true
	@echo "$(GREEN) Результаты бенчмарков и тестовое окружение очищены$(RESET)"


help:
	@echo "$(CYAN)Доступные команды Makefile:$(RESET)"
	@grep -E '^[a-zA-Z0-9_-]+:.*?## .*$$' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  $(CYAN)%-25s$(RESET) %s\n", $$1, $$2}'


.PHONY: app-up app-down app-restart app-migrate \
        app-seed-demo app-logs app-status app-build

app-build:
	docker compose build api migrate

app-up:
	docker compose up -d --build

app-down:
	docker compose down

app-restart:
	docker compose restart api

app-migrate:
	docker compose run --rm --build migrate

app-seed-demo:
	@set -eu; \
	running="$$(docker compose ps --status running -q api)"; \
	if [ -n "$$running" ]; then \
		echo "Stop GeoGuide API before running demo seed"; \
		exit 1; \
	fi
	docker compose run --rm --no-deps \
		-e GEOGUIDE_ALLOW_DEMO_SEED=1 \
		-e GEOGUIDE_DEMO_USER_PASSWORD \
		-e GEOGUIDE_DEMO_USER1_PASSWORD \
		-e GEOGUIDE_DEMO_MODERATOR_PASSWORD \
		-e GEOGUIDE_DEMO_ANALYST_PASSWORD \
		-e GEOGUIDE_DEMO_MODERATOR_TOTP \
		-e GEOGUIDE_DEMO_ANALYST_TOTP \
		api -mode=seed

app-logs:
	docker compose logs -f api

app-status:
	docker compose ps -a

-include loadtest/Makefile
