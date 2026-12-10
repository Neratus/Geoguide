# ТИОПО.6.1 — исправление существующего тестового контура

Статус: подготовка кода; настоящие Docker/Go 1.26/GitHub Actions прогоны отложены до приёмки. Патч накладывается поверх 5.5. BDD и Auth Journey будут добавлены в workflow на 6.2. Не меняет рабочий API, frontend, SQL migrations, Main/Mirror, WebLab5 или бенчмарки.

## AS-IS → TO-BE

| AS-IS | TO-BE |
|---|---|
| `go test | tee | golurectl` мог вернуть статус последнего процесса | `go-test-report.py` сохраняет статус `go test`, независимо формирует Allure и JUnit, возвращает ненулевой статус при ошибке теста, конвертера, пустом прогоне или невалидном JUnit. |
| `test-unit` использовал `postgres`; `test-integration` — несуществующий для этих tests тег `integration` | Unit без тегов PG/Redis, integration с `postgres,redis`, оба включают delivery/pkg/infra/cmd/domain/repository/usecase. E2E запускается отдельно. Тег `go_tarantool_ssl_disable` используется для сборки не-Tarantool тестового контура. |
| Workflow запускал рабочий compose, передавал `APP_URL`, а legacy E2E читал `E2E_APP_URL` | Unit без Docker; integration в отдельном compose; legacy E2E явно `E2E_MODE=embedded` с Testcontainers. |
| Фиксированный пароль `testuser`, пароль PostgreSQL в CI compose, вывод пароля при seed | Случайные пароли и ключи в каждом запуске; временные файлы с 0600 (кроме `s3.json`: 0644 внутри каталога 0700); E2E seed не печатает пароль. |
| Общий итог проверял только `failure` | `Required Test Gate` требует success каждого обязательного job (build/unit/integration/e2e), включая обработку skipped/cancelled. |
| Download-artifact с merge-multiple мог перезаписать одинаковые junit.xml | Отдельный каталог на каждый artifact. Allure Pages и история сохранены для push в default branch; summary и raw artifacts доступны на остальных запусках. |

## Изоляция integration

`run-ci-integration.py` создаёт уникальный `geoguide-ci-<random>` compose project, использует локальный Unix Docker socket, очищает переменные окружения рабочего GeoGuide и COMPOSE, игнорирует `.env`, генерирует случайные PostgreSQL и S3 credentials, JWT key. PostgreSQL/Redis/SeaweedFS публикуют случайные loopback порты. После readiness проверяются полученные порты, создаётся временная JSON-совместимая YAML-конфигурация и запускается `make test-integration`. Никаких внешних Gmail/Twilio credentials. Cleanup `down --volumes --remove-orphans` выполняется для уникального project в finally даже при ошибке тестов; SIGKILL/выключение Docker не гарантирует cleanup.

`LoadIsolatedTest` вызывает существующий `LoadFile` для `GEOGUIDE_TEST_CONFIG` либо исторический `LoadTest` для явно разрешённого локального прогона. Требует `GEOGUIDE_TEST_ISOLATED=1`, тестовое имя БД (`geoguide_ci`, `geoguide_e2e`, `geoguide_test` или `geoguide_tiopo_*`), PostgreSQL/Redis. Для CI дополнительно сверяет credentials, loopback endpoints и порты с переменными выделенного стенда. Это guard, не замена реальному выделению БД и Redis. Не ставить opt-in для рабочей инфраструктуры. Настоящий `internal/repository/config/config.go` отсутствовал в исходном архиве; патч добавляет отдельные файлы в этот пакет, не заменяя загрузчик. Совместимость с фактическим загрузчиком должна быть подтверждена при сборке.

## Legacy E2E

`TestE2E_DemoScenario` сохраняется. В CI embedded режим запускает собственные PostgreSQL/Redis/LocalStack и `httptest` сервер. Пароль пользователя, пароль PostgreSQL и ключи генерируются криптографическим RNG; seed является обязательным, ошибки cleanup/logout считаются ошибками теста. Сверяем эффективный конфиг с контейнерами до открытия репозиториев. Для external режима необходимо явно указать `E2E_MODE=external`, `E2E_APP_URL`, `E2E_TEST_PASSWORD` (из защищённого окружения) и, если origin отличается, `E2E_AUTH_ORIGIN`. External использует уже созданного testuser; не запускать на рабочем окружении. Для проверки реальной production wiring, SMTP, 2FA, password expiry и auth lifecycle служат BDD и Auth Journey, а не legacy embedded test с заглушками уведомлений.

## Команды (на этапе приёмки, не запускать сейчас)

```sh
python3 scripts/tiopo/test-go-test-report.py
python3 scripts/tiopo/test-run-ci-integration.py
make test-unit
python3 -u scripts/tiopo/run-ci-integration.py
E2E_MODE=embedded make test-e2e
# Последовательность всех трёх уровней:
make test-ci
```

`make test-docker` теперь alias `test-ci`, использует Go/Python на host + выделенные Docker services; больше не вызывает старый tester с ошибочным отчётом из coverage.out. `docker-compose.test.yml` оставлен без изменений для бенчмарков; его прежний tester/traffic capture, demo/benchmark fixture credentials и другие рабочие конфигурации не входят в область этого патча. `make clean-ci` намеренно не удаляет общие ресурсы Docker: нормальный cleanup выполняет runner, при аварийном завершении следует проверять именно конкретный project. `make test`, `test-shuffle`, `test-allure` для postgres-tagged tests теперь требуют opt-in через LoadIsolatedTest. Инструмент go-junit-report зафиксирован v2.1.0; прежний golurectl@latest сохранён, его версию и реальную генерацию Allure проверяем на приёмке.

## Проверки и ограничения

- 5 локальных тестов report wrapper: код теста 7 при успешных конвертерах, ошибка конвертера, пустой прогон, невалидный JUnit и успешный прогон. Проверяется редактирование известного секрета перед передачей конвертеру.
- 2 локальных теста runner с имитацией Docker/Make: временная конфигурация, права, изоляция от унаследованных production переменных, cleanup при успехе и ошибке. Это не реальный Docker run.
- YAML parse, Python AST, gofmt, make dry-run и guard без opt-in. Go tests не запускались: нет Docker и Go 1.26, загрузка toolchain блокируется сетью.
- Секреты хранятся только в runtime env/private temp files, однако администратор Docker может прочитать окружение контейнера. Редактирование известных env-секретов не является универсальной гарантией отсутствия секретов в логах зависимостей. Не публиковать реальные credentials; в финальной приёмке проверить отчёты. Историю Git не переписываем.
- Для реального запрета merge необходимо выбрать `Required Test Gate` в branch protection/rulesets GitHub. Никаких изменений удалённого репозитория не производилось. На 6.2 расширить gate на BDD и Auth Journey.
