# F03.1 — mandatory privileged TOTP and legacy enrollment closure

## Scope
This is the first functional patch in F03, not full factor management. PostgreSQL and Redis remain authoritative. MODERATOR and ANALYST require TOTP; USER keeps existing optional none/email/TOTP. Backup codes remain supported as a recovery second factor. No ADMIN role. Existing privileged sessions without TOTP are denied on the next authentication/refresh; due and voluntary password proofs are also denied for these accounts. Login returns TOTP_ENROLLMENT_REQUIRED only after verifying the password and email eligibility. Existing configured TOTP accounts continue to use normal login. No public privileged bootstrap token is issued.

## Deployment prerequisite
Apply all prior migrations before deploying. Inventory privileged accounts without TOTP (no secrets):

```sql
SELECT id, username, role FROM "User"
WHERE role IN ('MODERATOR','ANALYST') AND NOT COALESCE(two_factor_enabled,false);
```

A trusted operator with local DB access may run `go run -tags go_tarantool_ssl_disable ./cmd/cli` in a private interactive terminal, then `enable_2fa <user_id>`. The account owner must provide the current password and fresh code using hidden input. The password shares the account login attempt budget. Start also has its own limit of five per 15 minutes. A fresh server-generated 20-byte TOTP key is kept in memory for up to five minutes; each start has one completion attempt. There is no session issued by bootstrap. The command creates a private OS temporary file (0600) with the setup URI; after valid OTP, it writes recovery codes to the same file before attempting the database update. Do not copy this file into the repository, CI, logs, shared storage, or backups. Save recovery codes offline and delete the setup file after success. If database outcome is uncertain, retain the private file until verified. A process crash can leave the file: remove abandoned files securely. The file is intentionally plaintext for local provisioning and not encrypted at rest; a trusted local machine is required. Existing accounts with email 2FA or TOTP cannot use this bootstrap to bypass their current factor. Existing corrupted TOTP enrollment requires separate recovery; do not clear it by ad hoc SQL.

The repository atomically checks auth_version, role, eligibility, no existing TOTP/email enrollment, and accepted TOTP time step while updating. The migration preserves the enrollment step to prevent its immediate reuse for login. Existing auth_version trigger invalidates sessions on enrollment. The DB guard prevents removing enabled TOTP while remaining privileged and refuses promotion without TOTP; existing unconfigured privileged rows are not deleted or rewritten. Trusted database administrators and seed remain outside the web trust boundary. Demo seed is still explicit and requires its own privileged TOTP secrets.

## Transport compatibility
Old REST /api/v1/auth/2fa/enable and GraphQL enableTwoFactor remain recognizable but return a safe refusal; the old use cases fail closed. HTTP/legacy CLI no longer send arbitrary secrets. Ordinary self-service enrollment, verified email/SMS factor management, factor rotation and recovery, encryption of persisted TOTP secrets and contact reauthentication are F03.2+. No claim of phishing-resistant MFA.

## Validation
No new tests or executions in this phase, per requested code-first sequence. Generated OpenAPI/GraphQL code is not edited manually. Regenerate later. The x/term dependency is explicitly pinned to the version already recorded in go.sum for hidden local input; check go mod tidy/readonly during the combined build. Audit test fixtures for privileged accounts and include migration, concurrency, replay and downgrade scenarios during the later test phase.
