# F03.3 — Secure factor management

Incremental implementation on F03.2.2. Tests, generators, builds and migration execution are deferred to the agreed combined verification stage.

## Policy and flow

* USER: initial enrollment, email/SMS/TOTP replacement or disabling; SMS requires a verified canonical phone. Same contact method cannot be re-enrolled. TOTP-to-TOTP rotation is supported.
* MODERATOR/ANALYST: TOTP required, only TOTP rotation permitted in an authenticated session. Privileged bootstrap remains the trusted CLI flow.
* All management starts require the live originating session and the current password (shared login rate budget). Existing factor must be freshly verified; TOTP backup codes do not authorize management. The purpose `factor_management` is not accepted by login or password-change verification. Target, user, session and version are bound to the challenge. Contact OTPs use independent `email_factor_management` and `sms_factor_management` purposes and existing delivery/limits.
* Current factor is consumed under User lock with `management_verified_at`. Merely superseded challenges cannot be applied. `management_applied` is marked transactionally when creating a replacement enrollment or disabling. If continuation fails after current-factor verification, restart; no reusable authorization is returned to the client.
* Replacement creates a new 5-minute enrollment only after current-factor verification. Existing factor stays active until the new factor is proven; final transaction removes old factor and installs new factor, consumes enrollment, wipes temporary ciphertext and advances auth_version. For privileged TOTP rotation, update the existing TOTP without disabling it; explicitly persist the verified new step after the secret-change trigger. New backup codes replace old codes. Disable clears old factor and pending enrollment, only for USER. At commit all prior sessions fail version checks; REST/GraphQL clear refresh cookie and React broadcasts sign-out.
* Both current-factor and new-factor challenges use existing independent 5-minute TTLs and attempt/issue budgets; current-factor challenge shares aggregate limits with login and password change. SMS budgets are shared with F02. Existing factor enrollment cooldown and rate limits also apply.

## Contract

GET `/api/v1/auth/2fa/status`: method, totpRequired, phoneVerified. Bearer required, no-store. GraphQL `factorStatus` query.
POST `/api/v1/auth/2fa/enrollment/start`: currentPassword, method (none/email/sms/totp). If an active factor exists, response contains `currentFactorMethod`, challengeId, target `method`, expiresAt; no new secret. For first enrollment returns the existing enrollment payload.
POST `/api/v1/auth/2fa/enrollment/verify-current`: challengeId, method (bound target), code; response `{completed:true}` for disable, otherwise `{completed:false,enrollment:{challengeId,method,expiresAt,setupUri?}}`. GraphQL `verifyCurrentFactor` mutation.
POST `/api/v1/auth/2fa/enrollment/complete`: challengeId, code; response backupCodes (TOTP only), clear refresh cookie. GraphQL `completeFactorEnrollment` unchanged.

## Limits and follow-up

No generated code or new dependencies. No execution of tests or migrations. Go 1.26 and Docker are needed for final build/integration. Static checks do not prove transaction or migration correctness. The Redis session check precedes the PostgreSQL transaction; concurrent logout cannot guarantee cancellation of a mutation already in progress. A lost response after successful TOTP rotation can lose the backup-code receipt; F03.4 will implement secure reissue and recovery. No fallback to email/SMS for privileged roles. Permanent TOTP secret encryption remains F03.5, contact replacement F03.6, CLI management UI not included (legacy unsafe commands remain closed). Real SMS availability and rate-limit UX remain to be verified. No changes to the earlier migration files. Rollback removes unfinished replacement/management challenges; it does not restore prior factors after committed changes.
