# ТИОПО.7.2.03 — доступ к S3-конфигурации на Linux runner

В первом PR-прогоне Integration, Auth BDD и Auth Journey завершились до тестов: SeaweedFS 4.47 вышел с кодом 255. В предоставленных логах отсутствует собственный stderr/stdout SeaweedFS, поэтому точная причина пока не подтверждена.

Вероятный дефект: файл s3.json создавался с 0600 и принадлежал host UID. SeaweedFS запускает рабочий процесс под UID 1000; на GitHub runner UID владельца файла может отличаться. Docker Desktop и Linux различаются в реализации bind mounts. См. https://github.com/seaweedfs/seaweedfs/issues/8381 и https://github.com/seaweedfs/seaweedfs/wiki/Getting-Started.

Оба оркестратора используют общий write_s3_config: проверка владельца и режима 0700 родительского каталога, эксклюзивное создание 0600, запись JSON и fchmod 0644 перед запуском Docker. Только s3.json монтируется read-only в выделенный SeaweedFS; остальные runtime-конфиги сохраняют 0600. Каталог остаётся 0700, за пределами репозитория, удаляется после teardown. Это не защищает от root/Docker-администратора и не предназначено для рабочих S3-ключей. Не использовать chmod на рабочей конфигурации и не запускать SeaweedFS привилегированным.

При исключении оба оркестратора перед cleanup запрашивают последние строки логов только своего seaweedfs, но печатают лишь фиксированные диагностические маркеры. Не публикуются raw logs, конфигурации, environment или значения credentials. Ошибка диагностики не отменяет cleanup и не превращает FAIL в PASS.

Проверки: test-check-bdd.py (7), test-run-ci-integration.py (3), test-auth-ci.py (10), test-go-test-report.py (5). Все 25 прошли локально с mock/synthetic data. Реальный GitHub runner и Docker не проверены в среде подготовки патча. Повторить PR pipeline; если проблема сохранится, передать новые строки SeaweedFS diagnostic и статусы jobs. При неизвестном маркере потребуется отдельный диагностический прогон с синтетическими данными.
