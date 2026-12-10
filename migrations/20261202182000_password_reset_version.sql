-- +goose Up
ALTER TABLE verification_challenges ADD COLUMN reset_auth_version BIGINT;
ALTER TABLE verification_challenges ADD CONSTRAINT verification_reset_version_check
    CHECK (reset_auth_version IS NULL OR (purpose = 'password_reset' AND reset_auth_version > 0));

-- +goose Down
ALTER TABLE verification_challenges DROP COLUMN reset_auth_version;
