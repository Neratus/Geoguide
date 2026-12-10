# ТИОПО.5.5 — смена/восстановление пароля и сквозной auth journey

Инкрементальный патч поверх 5.1–5.4. Прикладной код, миграции, frontend и исходные шесть Gherkin-файлов не меняются. Всего 34 определения / 35 случаев; дополнительно один отдельный Go integration/E2E test с 24 упорядоченными подшагами.

## Password change (7 случаев)

- Просроченный пароль + Email 2FA: сначала пароль, затем OTP, только затем ограниченный proof. Proof не является bearer token: GET profile и GET trips должны вернуть 401. Смена — 204, cookie удалена, новый access/refresh не выдан. Повтор proof — 400 INVALID_PASSWORD_CHANGE_PROOF. Старый пароль отвергнут, новый требует свежего OTP.
- Возраст пароля в существующих сессиях: сохранить access/refresh, состарить пароль, отклонить оба, заново предъявить пароль и получить proof.
- Две независимые сессии: две cookie jars, добровольная смена с текущим паролем, 204, проверка обоих старых access/refresh и вход с новым паролем.
- Неверный текущий пароль: 401 INVALID_CREDENTIALS, без нового proof/сессии; исходная сессия и пароль работают.
- Короткий пароль и повтор текущего: 400 INVALID_INPUT и PASSWORD_REUSE. Затем тот же proof успешно меняет пароль, т.е. ошибки не погашают proof.
- Другой разрешённый password recovery между выдачей и использованием proof: прежний proof недействителен, старый пароль отвергнут, восстановленный работает. Это последовательная проверка stale version, не тест одновременных запросов.
- Отключённый max age: отдельный `api-no-expiry` с `GEOGUIDE_AUTH_PASSWORD_MAX_AGE=0`, без опубликованных портов, запускается только для `password_change`. Оба процесса используют одну *одноразовую* БД и Redis и одинаковые ключи; отключение политики не затрагивает основной процесс `api` (2160h). Сценарий обращается к нему по внутреннему DNS, ждёт `/ready`, подтверждает доступ с состаренным паролем. Никаких переключений переменной окружения в клиенте.

Fixture `agePassword`: существующий `withFixture` проверяет имя проекта, БД, роль и идентичность технического аккаунта. UPDATE изменяет только password_changed_at одного verified USER на 91 день назад, SELECT подтверждает возраст более 90 дней. Хеш, auth_version, Redis и системные часы не меняются. Это подготовка состояния, не доказательство реального ожидания 90 дней. Политика применяется настоящим API.

## Password recovery (4 случая)

Восстановление на настоящем SMTP/MailHog, проверка предыдущего access/refresh, старого/нового пароля, сохранения Email 2FA, общего формата 202 для существующего и несуществующего email (без анализа timing), повторного кода с другим паролем. Recovery выполняется анонимным клиентом; ранее выданные credentials сохранены и предъявляются серверу явно, чтобы проверка не сводилась к удалению cookie. При проверке replay также отвергается пароль, который пытались установить повторным кодом.

## Отдельная интеграционная история

`internal/e2e/auth/auth_journey_test.go`, `TestAuthJourney`: один технический пользователь, общая state machine, 24 именованных `t.Run` без parallel; каждый следующий этап зависит от предыдущего, первый FAIL прерывает дальнейшие действия. `t.Cleanup` завершает сессии, launcher удаляет одноразовый стенд и аккаунт. Все основные операции — реальные HTTP + SMTP; read-only SQL проверяет отсутствие queued login OTP после неверного пароля. Секреты не печатаются. Journey не заменяет 35 независимых BDD-случаев и не входит в их счётчик.

1. register_pending
2. deny_login_before_activation
3. receive_registration_email
4. activate_account
5. login_and_read_profile
6. rotate_refresh_and_use_access
7. enable_email_second_factor
8. reject_session_before_enrollment
9. reject_wrong_password_without_otp
10. issue_email_login_challenge_without_session
11. receive_login_email
12. reject_wrong_second_factor
13. complete_second_factor_and_access_profile
14. authorize_voluntary_password_change_with_fresh_factor (fresh Email OTP для password_change, proof нельзя использовать для доступа)
15. change_password_without_session
16. reject_session_before_password_change
17. reject_old_password_and_challenge_new_password
18. login_with_new_password_and_second_factor
19. recover_password_via_email_without_session
20. reject_session_before_recovery
21. reject_old_password_and_require_factor_after_recovery
22. login_with_recovered_password_and_second_factor
23. logout_and_clear_cookie
24. reject_logged_out_access_and_refresh

Journey использует максимум 4 login/password-change challenge, не сбрасывает лимиты, ждёт установленный cooldown при новых факторах. Плановая просрочка и lockout проверяются отдельными BDD, не искусственно включены в эту обычную историю. Браузер/HTTPS, SMS, TOTP lifecycle и гонка запросов не входят в этот тест.

## Команды на итоговом этапе (не запускать до завершения основной кодовой базы)

Из корня GeoGuide:

```sh
python3 -u scripts/tiopo/check-bdd.py --godog password_change --report /tmp/geoguide-password-change.xml
python3 -u scripts/tiopo/check-bdd.py --godog password_recovery --report /tmp/geoguide-password-recovery.xml
python3 -u scripts/tiopo/check-bdd.py --journey
```

Каждая команда создаёт новый Compose project и удаляет его в finally. Отчёт JUnit сохраняется для Godog, journey пока имеет стандартный именованный вывод Go test и ненулевой exit code на сбое. Режимы взаимоисключающие. Не запускать одновременно: localhost-порты общие. `go.sum` отдельного модуля и CI-интеграция будут сформированы на следующих этапах. Сквозной тест добавим в обязательный pipeline отдельно от 35 случаев.

## Проверка патча

Статическое соответствие 175 шагов 113 регулярным выражениям (Outline проверен отдельно); без undefined/ambiguous на уровне текста. 12 локальных Go-тестовых функций вспомогательного кода, включая проверку формата proof и отказа при выдаче session, прошли с локальным Go 1.23 и явным набором файлов без внешних зависимостей. 3 Python unit-теста прошли; YAML разобран, профиль и изоляция портов проверены. Не проведены компиляция всего bdd-tagged пакета с Godog/pgx/Go 1.26, Docker/SMTP/SQL интеграция, фактическое исполнение 35 случаев и 24 действий. Для финальной приёмки нужны фактические результаты; никаких утверждений PASS для этих прогонов заранее.
