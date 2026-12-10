-- +goose Up

CREATE TABLE verification_challenges (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id UUID NOT NULL REFERENCES "User"(id) ON DELETE CASCADE,

    channel VARCHAR(20) NOT NULL,
    contact VARCHAR(255) NOT NULL,
    purpose VARCHAR(50) NOT NULL,

    code_mac BYTEA NOT NULL,

    attempt_count INTEGER NOT NULL DEFAULT 0,
    max_attempts INTEGER NOT NULL DEFAULT 5,

    status VARCHAR(20) NOT NULL DEFAULT 'active',

    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    expires_at TIMESTAMPTZ NOT NULL,
    consumed_at TIMESTAMPTZ,

    CONSTRAINT verification_channel_check
        CHECK (channel IN ('email', 'sms')),

    CONSTRAINT verification_purpose_check
        CHECK (
            purpose IN (
                'email_verification',
                'phone_verification',
                'password_reset'
            )
        ),

    CONSTRAINT verification_channel_purpose_check
        CHECK (
            (
                channel = 'email'
                AND purpose IN (
                    'email_verification',
                    'password_reset'
                )
            )
            OR
            (
                channel = 'sms'
                AND purpose = 'phone_verification'
            )
        ),

    CONSTRAINT verification_status_check
        CHECK (
            status IN (
                'active',
                'consumed',
                'expired',
                'locked',
                'superseded'
            )
        ),

    CONSTRAINT verification_attempts_check
        CHECK (
            max_attempts > 0
            AND attempt_count >= 0
            AND attempt_count <= max_attempts
        ),

    CONSTRAINT verification_mac_length_check
        CHECK (octet_length(code_mac) = 32),

    CONSTRAINT verification_expiration_check
        CHECK (expires_at > created_at),

    CONSTRAINT verification_consumed_check
        CHECK (
            (status = 'consumed')
            =
            (consumed_at IS NOT NULL)
        )
);


CREATE UNIQUE INDEX verification_active_user_purpose_uq
    ON verification_challenges (user_id, purpose)
    WHERE status = 'active';


CREATE INDEX verification_user_history_idx
    ON verification_challenges (
        user_id,
        purpose,
        created_at DESC
    );


CREATE INDEX verification_active_expiration_idx
    ON verification_challenges (expires_at)
    WHERE status = 'active';


CREATE TABLE notification_outbox (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),

    challenge_id UUID NOT NULL
        REFERENCES verification_challenges(id)
        ON DELETE CASCADE,

    event_type VARCHAR(100) NOT NULL,

    encrypted_payload BYTEA,

    status VARCHAR(20) NOT NULL DEFAULT 'pending',

    attempt_count INTEGER NOT NULL DEFAULT 0,
    max_attempts INTEGER NOT NULL DEFAULT 5,

    next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    lease_token UUID,
    lease_until TIMESTAMPTZ,

    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    expires_at TIMESTAMPTZ NOT NULL,

    sent_at TIMESTAMPTZ,

    last_error_code VARCHAR(100),

    CONSTRAINT notification_challenge_uq
        UNIQUE (challenge_id),

    CONSTRAINT notification_status_check
        CHECK (
            status IN (
                'pending',
                'processing',
                'sent',
                'failed',
                'cancelled'
            )
        ),

    CONSTRAINT notification_attempts_check
        CHECK (
            max_attempts > 0
            AND attempt_count >= 0
            AND attempt_count <= max_attempts
        ),

    CONSTRAINT notification_expiration_check
        CHECK (expires_at > created_at),

    CONSTRAINT notification_lease_check
        CHECK (
            (
                status = 'processing'
                AND lease_token IS NOT NULL
                AND lease_until IS NOT NULL
            )
            OR
            (
                status <> 'processing'
                AND lease_token IS NULL
                AND lease_until IS NULL
            )
        ),

    CONSTRAINT notification_payload_check
        CHECK (
            (
                status IN ('pending', 'processing')
                AND encrypted_payload IS NOT NULL
            )
            OR
            (
                status IN ('sent', 'failed', 'cancelled')
                AND encrypted_payload IS NULL
            )
        ),

    CONSTRAINT notification_sent_check
        CHECK (
            (status = 'sent')
            =
            (sent_at IS NOT NULL)
        )
);

CREATE INDEX notification_pending_idx
    ON notification_outbox (next_attempt_at, created_at)
    WHERE status = 'pending';


CREATE INDEX notification_processing_lease_idx
    ON notification_outbox (lease_until)
    WHERE status = 'processing';


CREATE INDEX notification_expiration_idx
    ON notification_outbox (expires_at)
    WHERE status IN ('pending', 'processing');


-- +goose Down

DROP TABLE IF EXISTS notification_outbox;

DROP TABLE IF EXISTS verification_challenges;