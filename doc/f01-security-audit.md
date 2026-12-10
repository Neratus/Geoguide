# GeoGuide — F01.9.7.4: targeted security regression patch

Baseline: `GeoGuide_F01_review(1).zip`. Cumulative patch includes the previous visibility and CLI-secret patches. No database migration, module/lockfile update, generated model edit, or working database cleanup. `schema.resolvers.go` contains hand-maintained resolver implementations, not generated model code.

## Findings and changes

| Area | Finding / action | Validation |
|---|---|---|
| F01.9.7.4.1 | Place detail disclosed pending/rejected reviews; static page by ID disclosed drafts. Filter at use-case level; tolerate missing publication date. | New catalog/content unit tests, pending execution in Go 1.26. |
| F01.9.7.4.2 | CLI and E2E could print access tokens or authentication response bodies. Remove token output, hold it in process memory, redact auth error bodies. Remove Axios error objects and raw report logging from React. | HTTP CLI standalone tests passed under Go 1.23.2; full build and frontend regression pending. |
| F01.9.7.4.2 | Legacy Web CLI persisted JWT, echoed credentials/commands, and used outdated auth DTOs. Clear old localStorage keys; memory-only access token and challenge IDs; omit cookies on all requests (do not interfere with SPA refresh session), redact command/output, mask sensitive input, serialize command handling. Update register/verify/resend/login/2FA/recovery/logout. | 3 Node VM tests passed, real browser smoke pending. |
| F01.9.7.4.3 | RemovePlaceFromTrip failed to enforce ownership; DeleteTrip relied on separate delivery-layer precheck. Pass the authenticated actor to the use case, constrain PostgreSQL mutations by owner, preserve check in legacy adapters. Return 404 for absent/foreign trip. Fix nil dereference for omitted durationMin (0 as in GraphQL). | New mock and isolated PostgreSQL integration tests pending. |
| F01.9.7.4.3 | Avatar trusted the client MIME and filename extension. Bound multipart body to 6 MiB, individual image to 5 MiB, sniff actual content, use canonical extension, redact backend failure. | New unit test pending. Content sniffing is not full image decoding or malware scanning. Existing uploaded objects are not deleted. |
| F01.9.7.4.4 | TOTP enrollment could overwrite an existing factor. PostgreSQL conditional update now rejects unverified, blocked, or already enrolled accounts. Backup codes generated uniformly with crypto/rand; no ignored RNG or bcrypt errors; hash codes separately from password policy. | New code-generation and isolated PostgreSQL integration tests pending. Full enrollment/recovery/re-authentication policy remains F03/TIOPO. |
| F01.9.7.4.4 | Static review of OTP activation/reset, challenge consumption, JWT claims, primary account state and Redis refresh rotation/replay. Existing mechanisms retained; prior Redis/auth integration PASS applies to previous snapshot. | No claim of comprehensive security proof. Targeted rerun after patch required. |
| F01.9.7.4.5 | API cache policy covers all `/api/` paths; SMTP YAML passwords are empty in baseline; short JWT placeholder requires runtime secret, existing signer rejects keys shorter than 32 bytes. Legacy OTP/JWT adapters are not removed blindly; modern HTTP auth uses authsession. | Cache header test pending; live deployment/Git history/secret rotation not verified. |

## Compatibility and residual risks

- Local direct-DB CLI remains a trusted operator tool, not a sandboxed user-facing service. `delete_trip <trip_id> <user_id>` now requires explicit owner ID, consistent with the existing local planner commands. Local/HTTP CLI password typing may still be visible in the terminal or shell history. Use the SPA for normal interactive authentication.
- Legacy Web CLI now uses bearer-only access (15-minute lifetime, no refresh; reload requires sign-in). Use `logout` to revoke server session; `clear_session` only discards local state. Backup codes are displayed intentionally only on setup. Do not copy secrets into screenshots or logs. An existing SPA session is not shared with the legacy page.
- Atomic ownership operations are implemented for the active PostgreSQL backend. Other existing adapters use an ownership precheck; they are not claimed to have equivalent concurrent guarantees. No ownership transfer API exists. Revisit all object-level mutations when splitting services and improving trips/reviews (F10/F13).
- Initial TOTP enrollment still requires full password re-authentication/verified server-issued setup secret, mandatory privileged-role policy, secure recovery/disable/rotation, setup rate limit and secret-at-rest design in the authorization phase. This patch only prevents replacing an existing factor and improves backup code generation. It does not claim F03 completion. No ADMIN role invented; existing roles USER/MODERATOR/ANALYST preserved.
- Pending-user reservation, password-reset enumeration timing, aggregate OTP window semantics, in-flight requests after auth_version changes, key rotation, old migration drift, media ACLs and existing uploaded objects remain documented risks. No role, password expiry, Google OAuth, phone verification, or BDD contract changes in this patch.
- Config/runtime secrets are not printed. Old Git history/images/logs cannot be audited from the source snapshot; revoke exposed credentials, verify actual deployment. Do not use real Gmail in CI; existing confirmed Gmail delivery remains valid for the earlier test.
- The full project requires Go 1.26. Local audit host Go 1.23.2 cannot parse the `tool` directive; Docker is unavailable. Only standalone HTTP CLI and legacy JavaScript VM tests were actually executed here. The full project, React build, PostgreSQL and end-to-end HTTP must be verified by the developer on an isolated stand.

## Verification

From the repository root, after checking that no unrelated edits to these files would be overwritten:

```bash
unzip -o ~/Downloads/GeoGuide_F01_9_7_4_full.zip
git diff --check
go build -mod=readonly -tags go_tarantool_ssl_disable ./...
go test -mod=readonly -tags go_tarantool_ssl_disable -count=1 \
  ./cmd/cli ./cmd/http_cli ./internal/delivery/... \
  ./internal/usecase/auth/... ./internal/usecase/authsession/... \
  ./internal/usecase/catalog ./internal/usecase/content \
  ./internal/usecase/planner ./internal/usecase/review
```

Run the PostgreSQL-tagged tests **only** on the existing dedicated F01 test network, database and Redis (tests use TRUNCATE/FlushDB). The previous successful Docker command can be reused with packages `./internal/repository/user ./internal/usecase/auth ./internal/usecase/planner`. Verify the isolated test credentials and containers first. Use `-p 1 -count=1`; do not run against production.

Frontend and legacy tests on the Mac through Docker:

```bash
docker run --rm -v "$PWD:/src:ro" -w /src node:24-bookworm-slim \
  node --test scripts/tests/legacy-session.test.cjs
docker run --rm -v "$PWD/frontend:/src:ro" -w /app node:24-bookworm-slim sh -ec '
  cp -R /src/. /app/
  npm ci
  npm run build
  node --test tests/auth-session.test.cjs
  npm audit --omit=dev
  npm audit
'
```

Browser smoke: two isolated users; verify that user B cannot remove a place or delete user A's trip via either REST or GraphQL, while A can. Guest detail shows only approved reviews and published pages. Verify existing register/verify/password recovery and username/email login, profile and role restrictions, TOTP first enrollment and rejection of second enrollment, avatar validation, logout. Inspect headers `Cache-Control: no-store` on API, logs without JWT/OTP/password, no legacy persistent token; verify original SPA refresh remains separate. These are acceptance steps, not completed executions. Do not commit until final agreed review.
