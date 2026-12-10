# ТИОПО.5.4 — Email 2FA, TOTP, ограничения и восстановление

Патч устанавливается поверх 5.3. Функциональный backend, API, миграции и все Gherkin-файлы не изменяются. Реализованы шаги двух features (7 + 5 = 12 случаев); вместе с 5.3 — 24 из 35 случаев. Это статическое покрытие шагов, не результаты приёмки.

## Сценарии

| Feature / случай | Проверка |
|---|---|
| two_factor: email success | Публичный enrollment, корректный пароль, challenge без сессии, реальное письмо, 2FA, JWT/cookie, профиль |
| two_factor: wrong password | HTTP 401 INVALID_CREDENTIALS, без challenge/session; read-only проверка отсутствия login challenge, verification и outbox для нового аккаунта |
| two_factor: wrong OTP | Гарантированно другой шестизначный код, 401 INVALID_SECOND_FACTOR, затем настоящий OTP и доступ |
| two_factor: replay | Повтор завершённого challenge с тем же OTP через отдельный HTTP-клиент, 401, без новой сессии |
| two_factor: purpose | Recovery OTP и его ID получены через forgot + SMTP, отправлены в login 2FA, 401, без сессии |
| two_factor: expiry | Подготовка просроченного родительского login challenge в отдельной БД, настоящий OTP отвергается HTTP 401 |
| two_factor: TOTP | Публичный enrollment, authenticator из setupUri, свежий временной шаг, login 2FA и профиль |
| lockout: aliases | Пять неверных паролей, чередование username/email, затем правильный пароль с HTTP 429 |
| lockout: recovery | Пять неверных паролей, правильный заблокирован, реальное ожидание окна Redis, затем пароль + Email OTP |
| lockout: exhaustion | Четыре HTTP 401, пятый HTTP 429; даже правильный OTP исчерпанного challenge получает HTTP 429 |
| lockout: new challenge | После cooldown новый challenge, старый получает HTTP 401, новый OTP завершает вход |
| lockout: moderation | Блокировка как в BlockUser, HTTP 403 ACCOUNT_BLOCKED; forgot — generic 202, без recovery challenge, повторный вход остаётся запрещённым |

## Публичный enrollment

Технический пользователь создаётся и активируется обычным API (5.2–5.3). Далее обычный вход, `POST /api/v1/auth/2fa/enrollment/start` с текущим паролем, `POST /api/v1/auth/2fa/enrollment/complete` с OTP из MailHog или кодом аутентификатора. Проверяется очистка refresh-cookie и отклонение предыдущего JWT на `/profile`. Новый вход выполняется отдельным клиентом. Код TOTP вычисляется по RFC 6238, SHA1, 6 цифр, шаг 30 секунд; вход ждёт следующего шага после enrollment и не повторяет тот же код. Секрет берётся из публичного setup URI, не из БД. Резервные коды не используются и не выводятся. Отдельная проверка privileged TOTP, SMS и восстановления резервными кодами не входит в эти 12 случаев.

## Лимиты и время

Параметры стенда 5.1: пять попыток пароля, окно 10s, cooldown 2s, пять ошибок challenge. Указанные значения синхронизированы с Compose и исходным кодом. Восстановление пароля после временного lockout проверяется настоящим ожиданием 10s + 1s от отклонённого запроса. Это покрывает окно account/IP, но отдельно не исчерпывает IP-лимит 30. Восстановление 2FA после пяти ошибок проверяется после cooldown 2s + 1s от последней ошибки; пять ошибок меньше агрегатного лимита десять, а один challenge меньше пяти. Не тестируется исчерпание и естественное истечение 15-минутного агрегатного бюджета. Не вызываются Redis DEL/FLUSH, изменение TTL или системного времени. Последующий успешный вход доказывает восстановление при сохранении обязательного второго фактора.

## Fixtures

`fixtures_test.go` (build tag bdd) использует pgx v5.10.0, как основной модуль. Runner получает случайный BDD_DB_PASSWORD из Python launcher; не принимает произвольный DSN. Фиксированный host postgres, DB geoguide_tiopo_bdd, role bdd_user, проверка уникального BDD_RUN_ID и текущей DB/role. Проверка принадлежности записи точному UUID, username, email, роли USER и verified. Запросы параметризованы. Мутации только в disposable DB и только одного объекта сценария. Ошибки не включают DSN, значения параметров или SQL diagnostics.

- Expiry: перенос created_at/expires_at родительского auth_second_factor_challenges на 10 минут назад; проверка ровно одной строки и факта просрочки. OTP дочерней записи не изменяется. Проверяется запрет реальным HTTP endpoint; это подготовка времени, а не проверка фактического ожидания пяти минут.
- Moderation: установка is_blocked/blocked_at/block_reason, как в queries/user.sql. Не является тестом HTTP endpoint модератора.
- Отсутствие login OTP: read-only подсчёт записей auth_second_factor_challenges, verification_challenges и notification_outbox; не читает HMAC, секреты и payload. Проверка no queue не подменяется коротким ожиданием почты.
- После forgot blocked account: read-only проверка block и отсутствия password_reset challenge, повторный реальный вход.

Очистка technical accounts и данных на уровне feature остаётся прежней: уникальный Compose project и удаление его ресурсов в finally launcher. Никаких изменений рабочего окружения.

## Запуск (отложен до приёмки 7.1)

```sh
python3 -u scripts/tiopo/check-bdd.py --godog two_factor --report /tmp/geoguide-two-factor.xml
python3 -u scripts/tiopo/check-bdd.py --godog lockout --report /tmp/geoguide-lockout.xml
```

Отдельные стенды; не запускать параллельно на одинаковых host ports. Godog strict; следующие два features остаются незавершёнными до 5.5. `go.sum` отдельного модуля будет сформирован `go mod tidy` при финальной интеграции. Не утверждаем успешную компиляцию с Godog/pgx/Go 1.26 или прохождение интеграционных сценариев до реального прогона.

## Проверки при подготовке патча

Локальные Go-тесты standard-library helpers: 11 верхнеуровневых тестов (включая 3 новых) прошли на Go 1.23.2. Статическое сопоставление шагов 4 features (registration, authentication, two_factor, lockout). Проверка синтаксиса регулярных выражений Go, YAML и ZIP. Без Docker, реальной DB и MailHog.
