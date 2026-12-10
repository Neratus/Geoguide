# TEST.07 — remaining F02/F03 integration checks

Prerequisites: patches through F03.6 and TEST.01–06; regenerated SQLC/OpenAPI/GraphQL; isolated PostgreSQL and Redis containers `geoguide-test-pg` and `geoguide-test-redis` on `geoguide-test-auth-v2`. Never run these tests against a shared or production database/Redis. The existing TestMain creates/drops a temporary schema and flushes a selected Redis logical database. Run packages sequentially. TEST.07 adds only tests and this document.

## Coverage

| Group | Test | Main assertions |
|---|---|---|
| 8.3 | Disable | USER: email, SMS, TOTP; wrong session/code rejected; state cleared and sessions invalidated |
| 8.3 | PrivilegedRotation | MODERATOR/ANALYST: promotion without TOTP rejected, downgrade denied, rotation retains role and TOTP, used setup code rejected on login |
| 8.4 | BackupRegeneration | Password + fresh TOTP; backup code rejected as management credential; same encrypted secret; 10 bcrypt hashes; old code rejected (unless randomly regenerated); one-time backup login |
| 8.4 | Recovery | Local use case bootstrap, wrong recovery code rejected, successful privileged recovery, stale second operation rejected, new encrypted secret and backup hashes, session revocation |
| 8.5 | Rekey | Historical plaintext row simulated by transactional reapplication of exact F03.5 Up SQL in temporary schema; check refuses plaintext; conversion, missing key rejection, rollback, key rotation, replay step preservation, idempotency, constraint validation |
| 8.6 | EmailChange | No factor, email, TOTP; password/old factor/new OTP, target binding, session binding, old email preserved until completion, session invalidation |
| 8.6 | EmailConflict | Existing verified destination cannot be taken over; failed transaction preserves owner and original challenge |
| 8.7 | ConcurrentEnrollment | Two concurrent submissions, exactly one commits |
| 8.7 | ConcurrentContact | Two concurrent submissions, exactly one commits |
| 8.7 | ExpiredEnrollment | Expired TOTP enrollment cannot activate a factor |

## Run

From the repository root, with the same DB_USER, DB_PASSWORD and DB_NAME exported when the isolated stand was created:

```bash
docker run --rm \
  --network geoguide-test-auth-v2 \
  -v "$PWD:/app:ro" \
  -v geoguide-f01-go-mod:/go/pkg/mod \
  -v geoguide-f01-go-cache:/root/.cache/go-build \
  -w /app \
  -e DB_HOST=geoguide-test-pg -e DB_PORT=5432 \
  -e DB_USER -e DB_PASSWORD -e DB_NAME \
  -e REDIS_HOST=geoguide-test-redis \
  -e GEOGUIDE_TEST_REDIS_ADDR=geoguide-test-redis:6379 \
  golang:1.26 \
  go test -mod=readonly -race -tags 'postgres go_tarantool_ssl_disable' \
  -p 1 -count=1 -v -run '^TestFactorRemaining' ./internal/usecase/auth
```

Then remove `-run '^TestFactorRemaining'` to run the entire auth package with the same flags and infrastructure. To isolate one failure, use its exact test name with `-run '^TestFactorRemaining..._Integration$'` (optional `/subtest`). Do not run these packages concurrently against the same Redis stand. No actual provider requests, production keys, or migration of real accounts are performed. The rekey test re-applies the specific Up SQL, not the full historical deployment sequence nor Goose history; it uses the real maintenance repository but not the CLI wrapper. The recovery tests exercise the local workflow, not terminal input or temporary-file permissions. The race detector does not establish absence of distributed logical races. The remaining HTTP/browser, actual delivery, Godog BDD/E2E, CI/CD and review are separate acceptance steps.

Prepared against the available cumulative archives. gofmt and ZIP validation only; Go 1.26 and PostgreSQL runtime unavailable in the authoring environment. Expected outcomes are assertions, not measured PASS results.
