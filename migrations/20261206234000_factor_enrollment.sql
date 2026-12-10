-- +goose Up
CREATE TABLE auth_factor_enrollments (
    id UUID PRIMARY KEY,
    user_id UUID NOT NULL REFERENCES "User"(id) ON DELETE CASCADE,
    auth_version BIGINT NOT NULL CHECK (auth_version > 0),
    session_id TEXT NOT NULL CHECK (length(session_id)>0),
    method TEXT NOT NULL CHECK (method IN ('email','totp')),
    encrypted_secret BYTEA,
    created_at TIMESTAMPTZ NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    attempts INTEGER NOT NULL DEFAULT 0 CHECK (attempts BETWEEN 0 AND 5),
    last_failed_at TIMESTAMPTZ,
    consumed BOOLEAN NOT NULL DEFAULT false,
    CHECK (expires_at > created_at),
    CHECK ((method='email' AND encrypted_secret IS NULL) OR
           (method='totp' AND (consumed OR encrypted_secret IS NOT NULL)))
);
CREATE INDEX auth_factor_enrollments_user_time ON auth_factor_enrollments(user_id,created_at);
CREATE INDEX auth_factor_enrollments_expiry ON auth_factor_enrollments(expires_at) WHERE NOT consumed;
CREATE UNIQUE INDEX auth_factor_enrollments_active ON auth_factor_enrollments(user_id) WHERE NOT consumed;
ALTER TABLE verification_challenges DROP CONSTRAINT verification_purpose_check, DROP CONSTRAINT verification_channel_purpose_check;
ALTER TABLE verification_challenges ADD CONSTRAINT verification_purpose_check CHECK (purpose IN (
 'email_verification','phone_verification','password_reset','email_login_second_factor','email_password_change_second_factor','email_factor_enrollment')),
 ADD CONSTRAINT verification_channel_purpose_check CHECK ((channel='email' AND purpose IN ('email_verification','password_reset','email_login_second_factor','email_password_change_second_factor','email_factor_enrollment')) OR (channel='sms' AND purpose='phone_verification'));

-- +goose Down
DELETE FROM verification_challenges WHERE purpose='email_factor_enrollment';
ALTER TABLE verification_challenges DROP CONSTRAINT verification_purpose_check, DROP CONSTRAINT verification_channel_purpose_check;
ALTER TABLE verification_challenges ADD CONSTRAINT verification_purpose_check CHECK (purpose IN (
 'email_verification','phone_verification','password_reset','email_login_second_factor','email_password_change_second_factor')),
 ADD CONSTRAINT verification_channel_purpose_check CHECK ((channel='email' AND purpose IN ('email_verification','password_reset','email_login_second_factor','email_password_change_second_factor')) OR (channel='sms' AND purpose='phone_verification'));
DROP TABLE auth_factor_enrollments;
