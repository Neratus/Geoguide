-- name: LockVerificationUser :one
SELECT
    email,
    password_hash,
    COALESCE(email_verified, false)::boolean AS email_verified,
    COALESCE(is_blocked, false)::boolean AS is_blocked
FROM "User"
WHERE id = sqlc.arg(user_id)
FOR UPDATE;


-- name: InsertVerificationChallenge :exec
INSERT INTO verification_challenges (
    id,
    user_id,
    channel,
    contact,
    purpose,
    code_mac,
    max_attempts,
    created_at,
    expires_at
) VALUES (
    sqlc.arg(id),
    sqlc.arg(user_id),
    sqlc.arg(channel),
    sqlc.arg(contact),
    sqlc.arg(purpose),
    sqlc.arg(code_mac),
    sqlc.arg(max_attempts),
    sqlc.arg(created_at),
    sqlc.arg(expires_at)
);


-- name: GetVerificationChallenge :one
SELECT *
FROM verification_challenges
WHERE id = $1;


-- name: GetLatestEmailChallenge :one
SELECT *
FROM verification_challenges
WHERE user_id = $1
  AND purpose = 'email_verification'
ORDER BY created_at DESC, id DESC
LIMIT 1;


-- name: GetEmailVerificationStats :one
SELECT
    COUNT(*)::bigint AS issued,
    COALESCE(SUM(attempt_count), 0)::bigint AS attempts,
    COALESCE(
        BOOL_OR(
            created_at >
            sqlc.arg(cooldown_since)::timestamptz
        ),
        false
    )::boolean AS cooling_down
FROM verification_challenges
WHERE user_id = sqlc.arg(user_id)
  AND purpose = 'email_verification'
  AND created_at >=
      sqlc.arg(window_since)::timestamptz;


-- name: RecordVerificationFailure :execrows
UPDATE verification_challenges
SET
    attempt_count = attempt_count + 1,
    status = CASE
        WHEN attempt_count + 1 >= max_attempts
        THEN 'locked'
        ELSE 'active'
    END
WHERE id = $1
  AND status = 'active'
  AND attempt_count < max_attempts;


-- name: FinishVerificationChallenge :execrows
UPDATE verification_challenges
SET
    status = sqlc.arg(new_status)::varchar,
    consumed_at = CASE
        WHEN sqlc.arg(new_status)::varchar = 'consumed'
        THEN clock_timestamp()
        ELSE NULL
    END
WHERE id = sqlc.arg(challenge_id)
  AND status = 'active';


-- name: MarkUserEmailVerified :execrows
UPDATE "User"
SET email_verified = true
WHERE id = sqlc.arg(user_id)
  AND email = sqlc.arg(contact)
  AND COALESCE(email_verified, false) = false
  AND COALESCE(is_blocked, false) = false;