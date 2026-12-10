# TEST.05 — Factor lifecycle integration

Prerequisites: F03.6 and TEST.01–04, regenerated SQLC/OpenAPI/GraphQL. Use the existing disposable PostgreSQL and Redis test network, not a production database. The postgres TestMain creates/drops its test schema and flushes its selected Redis database.

Run `go test -mod=readonly -tags 'postgres go_tarantool_ssl_disable' -p 1 -count=1 -v -run '^TestFactorLifecycle' ./internal/usecase/auth` inside the Go 1.26 container with the existing isolated DB and Redis environment.

- Email enrollment: wrong password, session binding, session/refresh invalidation; replacement by TOTP: target binding, single-use management challenge, old factor remains until completion, encrypted permanent secret, replay step initialized, 10 backup codes returned, temporary encrypted secret wiped.
- Phone: SMS enrollment rejected before verification; legacy endpoint rejected; initial secure phone verification; SMS enrollment; change of verified number with active SMS factor, target/session binding, old phone remains until completion, new phone verified and SMS factor preserved, previous sessions invalidated.

Both tests use fixture sessions issued by the trusted session service, not a test of login itself. OTPs are decrypted from exact pending outbox rows using the test keys, not obtained from real email or SMS. The phone test ages the already consumed first verification row past the resend cooldown without resetting the shared Redis budget. This is test-only time setup, not an application bypass. No delivery worker is started. No functional code or migrations changed.

This patch has been formatted and inspected; it has not been compiled or run in the authoring environment (Go 1.23.2, no Docker, Go 1.26 download unavailable). Further tests still needed: login with contact factors, expiration/attempt limits, privileged role guards, disable, TOTP rotation and recovery, backup code regeneration, key migration/rekey, email contact change and HTTP/browser/E2E delivery.
