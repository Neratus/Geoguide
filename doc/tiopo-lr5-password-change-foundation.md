# ТИОПО.2.1 — хранение и внутренние операции смены пароля

База: GeoGuide_F01_review(1).zip + принятый GeoGuide_F01_9_7_4_full.zip + GeoGuide_TIOPO_1_bdd_spec.zip. Патч не повторяет эти изменения.

## Реализовано

- Новая goose migration: nullable `User.password_changed_at`, backfill для ранее подтверждённых аккаунтов временем миграции (не исторической датой смены), trigger для активации и обновления hash, таблица `auth_password_change_proofs` с digest, user, version, intent, session ID, сроком и состоянием погашения. Для pending timestamp остаётся NULL до подтверждения. Новая регистрация и password reset используют тот же trigger. Существующий trigger `auth_version` не меняется.
- `PasswordPolicy`: Go duration, отсутствие/0 выключает срок, отрицательные/невалидные значения и более 3650 суток отвергаются. При положительном сроке неизвестный timestamp считается due. Точная граница включительная. `2160h` — пример 90 суток, не требование методички. Этот этап НЕ читает переменную окружения при старте приложения.
- `NewWithPasswordPolicy`: отдельно доступный конструктор, `Issue`, `Authenticate`, `Refresh` отказывают при due; logout не зависит от срока. Старый `New` используется рабочим приложением, не включает новую политику до появления полного transport flow.
- `IssuePasswordChange`: доверенная внутренняя операция, только после свежей проверки пароля и требуемого второго фактора. Случайные 32 bytes, canonical base64url, SHA-256 digest в PG, TTL 5 минут. Новый proof заменяет предыдущий того же intent/account, expired записи этого пользователя удаляются при выдаче. `voluntary` привязан к действительной исходной bearer-сессии; `due` без bearer. Проверки account/version/2FA/policy под блокировкой User. Raw proof не сериализуется автоматически.
- `CompletePasswordChange`: проверка формата, password policy, привязки и версии; сравнение с прежним bcrypt hash; consume и update в одной транзакции. При ошибке пароля proof не расходуется. Повторный/устаревший/истёкший proof не действует. User lock -> proof lock; первоначальный lookup по digest не блокирует proof. Срок проверяется повторно после bcrypt. Новая сессия не выдаётся; старые перестают работать через auth_version.

## Границы этапа и остаточные риски

Не включать `GEOGUIDE_AUTH_PASSWORD_MAX_AGE` на рабочем запуске: проводка env, новые HTTP/GraphQL контракты, лимиты операций, свежая проверка currentPassword, отдельный intent второго фактора и клиентские экраны будут в следующем патче. Текущий bool proof — доверенный внутренний аргумент, никогда не принимать его из запроса. Для voluntary проверка Redis-сессии предшествует PG transaction: одновременный logout после проверки может не отменить уже начатую операцию; PG+Redis не являются распределённой транзакцией. Смена/блокировка аккаунта проверяется под PG lock. Для удаления давно истёкших proofs неактивных аккаунтов потребуется периодическая очистка. В будущей декомпозиции Auth Service владеет этой таблицей.

## Проверка

Из корня сначала `sqlc -f sqlc.yaml generate` (не редактировать generated вручную). Go build/test с `go_tarantool_ssl_disable`. Новая миграция проверяется существующим auth integration TestMain на отдельной схеме; он очищает тестовый Redis и таблицы. Запускать только на изолированном стенде. Новые тесты: `TestPasswordPolicy`, `TestPasswordExpiryRejectsAllSessionPaths`, четыре интеграционных теста (due, voluntary, concurrency/stale, expiry/factor). Доказательства HTTP/BDD будут получены в последующих этапах. В среде подготовки выполнен только стандартнобиблиотечный TestPasswordPolicy (Go 1.23.2); проект требует Go 1.26, Docker недоступен. Полный build и PG/Redis tests не выполнены здесь.
