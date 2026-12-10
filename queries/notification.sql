-- name: InsertVerificationNotification :exec
INSERT INTO notification_outbox (
    id,
    challenge_id,
    event_type,
    encrypted_payload,
    max_attempts,
    next_attempt_at,
    created_at,
    updated_at,
    expires_at
) VALUES (
    sqlc.arg(id),
    sqlc.arg(challenge_id),
    sqlc.arg(event_type),
    sqlc.arg(encrypted_payload),
    sqlc.arg(max_attempts),
    sqlc.arg(created_at),
    sqlc.arg(created_at),
    sqlc.arg(created_at),
    sqlc.arg(expires_at)
);


-- name: CancelVerificationNotification :exec
UPDATE notification_outbox
SET
    status = 'cancelled',
    encrypted_payload = NULL,
    lease_token = NULL,
    lease_until = NULL,
    updated_at = clock_timestamp()
WHERE challenge_id = $1
  AND status IN ('pending', 'processing');