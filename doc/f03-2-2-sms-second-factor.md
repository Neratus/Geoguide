# F03.2.2 — SMS second factor

Status: functional code prepared. Full generation, compilation, integration, browser and provider delivery checks intentionally deferred to the consolidated test stage. No new test files in this patch.

## Policy and lifecycle

- USER may enroll SMS as the first second factor, using a current authenticated session, current password, verified canonical international phone number, and a new SMS OTP. The phone number is read from the locked primary account; it is not supplied in the enrollment request.
- Enrollment uses the existing `/auth/2fa/enrollment/start` and `/auth/2fa/enrollment/complete` REST operations and corresponding GraphQL mutations. Method `sms` is added to the contracts. On completion, consume the enrollment and OTP, insert `auth_sms_second_factor`, bump `auth_version` and require fresh login. No TOTP backup codes are issued for SMS.
- On login and voluntary password change, the server selects the factor from primary PostgreSQL. TOTP remains mandatory for MODERATOR and ANALYST. No weaker fallback or client-selected authentication method. Expired-password flows must pass the selected factor before receiving a restricted proof.
- With SMS enrollment active, ordinary phone replacement, removal, un-verification, and role promotion are rejected. The migration enforces this even if a legacy write bypasses the use case. Existing SMS factors cannot be overwritten by initial TOTP bootstrap or email enrollment. Secure replacement, disabling and lost-factor recovery are subsequent F03 work; until then do not enable SMS on an account whose owner cannot retain access to the number. Do not remove enrollment directly in SQL as a user recovery workflow.
- Rollback refuses to drop the SMS enrollment table while any account has an active SMS factor.

## Storage and delivery

Migration `20261206235000_sms_second_factor.sql` extends `auth_second_factor_challenges`, `auth_factor_enrollments` and the verification channel/purpose constraints, without changing `User` columns.

SMS purposes are `sms_factor_enrollment`, `sms_login_second_factor`, `sms_password_change_second_factor`; F02 `phone_verification` remains separate. All use the existing HMAC binding and AES-GCM encrypted Outbox payload. Authentication OTPs share the same ID and TTL as their parent challenge. Enrollment/login/password-change purposes are not interchangeable. Parent state, contact, auth_version, attempts, expiry, method and session binding (where applicable) are checked before accepting a code. Login and password-change use the existing common delivered-factor verifier (previously email-only).

Use the existing F02 SMS configuration (`GEOGUIDE_SMS_PROVIDER=twilio`, Twilio credentials from environment). Local CLI also configures the sender and shared budget if enabled. No provider configuration means no new SMS factor challenges can be issued; accounts with SMS remain protected and cannot log in without the factor. A previously issued valid OTP remains subject to ordinary verification rules. Production PostgreSQL outbox workers without an SMS sender claim email jobs only, leaving valid SMS jobs for configured workers. Delivery acceptance is not a handset delivery receipt; retries can lead to duplicate messages. The SMS text is intentionally generic while purpose isolation is enforced on the server.

## Limits

- OTP 6 digits; 5-minute absolute TTL; 5 attempts per challenge; up to 10 cumulative failed attempts / 15 minutes; up to 5 challenges / 15 minutes. Conservative aggregation uses last failure time. Enrollment and login/change have their existing separate PostgreSQL counters.
- Delivery cooldown 60s (the existing explicit disposable TIОПО test profile may shorten it). Shared between email/SMS within each challenge family. The existing Redis password and IP limits still apply.
- All newly issued SMS factor codes reuse F02 Redis keys `phone-start-destination` (3/hour) and `phone-start-global` (100/24h). Same Redis instance and HMAC rate key must be shared across all replicas and F02/F03. Reservations are not refunded on transaction failure. This is a conservative issuance budget, not a provider billing cap: provider retries and Redis availability/retention affect actual behavior. A fresh phone verification, factor enrollment and login can already exhaust the per-number window; later password-change SMS must wait for the budget. Revisit only after explicit policy review.

## Pending work / limitations

- No public disabling, replacement, recovery, or SMS enrollment commands for CLI yet (login/password-change already use method string; legacy browser CLI updated). Security Settings offers SMS as a first factor. The historical profile `twoFactorEnabled` field still describes TOTP, not all methods; the authoritative state is `AuthAccountState.FactorMethod()`. A public factor status/management API is needed in F03.3.
- SMS is vulnerable to SIM swap, number recycling and interception; not sufficient for privileged accounts. Provider configuration and actual SMS delivery have not been verified. No paid SMS was sent in preparing this patch.
- Existing distributed session logout/PG commit race remains. Existing OTP/outbox cleanup and historical retention limitations remain.
- New migration, SQLC/OpenAPI/GraphQL generation, full Go 1.26 build, TypeScript build and regression/E2E still need to run against an isolated environment before deployment. No credentials in this patch.
