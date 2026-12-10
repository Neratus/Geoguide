# TEST.06 — Contact second-factor login

Requires F03.6, TEST.01–05 and the generated SQLC/OpenAPI/GraphQL files.
Only new test code; no production changes. Run on disposable PostgreSQL and Redis,
never a shared/production Redis: the existing TestMain/setupTest flushes its test DB.

`go test -mod=readonly -tags 'postgres go_tarantool_ssl_disable' -p 1 -count=1 -v -run '^TestContactFactorLogin' ./internal/usecase/auth`

Coverage:
- Email and SMS login: no session at password stage, wrong OTP persists both counters,
  valid OTP issues an authenticated session, consumed OTP cannot replay, pending payload wiped.
- Password change: independent purpose, originating session binding, successful completion and session revocation.
- Email five attempts per challenge, ten failures across two challenges, issue blocked after aggregate limit.
- Email five issues per 15 minutes; SMS three per destination per hour; superseded OTP rejected,
  failed issue preserves last committed challenge; immediate reissue during cooldown denied.
- SMS delivery unavailable: no challenge or session committed.
- Expired and stale-version email challenges rejected.

Fixture directly inserts existing verified factor enrollment, using database constraints;
TEST.05 covers enrollment itself. SMS uses a reserved fictional number. OTP is read from
specific pending outbox entry and decrypted with test-only key, no external delivery.
Cooldown is simulated by aging parent creation time 61 seconds, within aggregate window.
Expiry is simulated by aging the parent and child timestamps. No Redis budgets reset within a test.
No live email/SMS delivery, wall-clock cooldown wait, global SMS budget exhaustion, or concurrent
contact OTP completion are claimed by this patch. Go formatting checked; compilation and execution
require the user's Go 1.26 isolated test environment.
