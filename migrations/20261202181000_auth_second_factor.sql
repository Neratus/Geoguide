-- +goose Up
ALTER TABLE "User" ADD COLUMN last_totp_step BIGINT NOT NULL DEFAULT -1;

CREATE TABLE auth_second_factor_challenges (
    id UUID PRIMARY KEY,
    user_id UUID NOT NULL REFERENCES "User"(id) ON DELETE CASCADE,
    auth_version BIGINT NOT NULL CHECK (auth_version > 0),
    attempts INTEGER NOT NULL DEFAULT 0 CHECK (attempts BETWEEN 0 AND 5),
    consumed BOOLEAN NOT NULL DEFAULT false,
    created_at TIMESTAMPTZ NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL CHECK (expires_at > created_at)
);
CREATE INDEX auth_second_factor_user_idx ON auth_second_factor_challenges (user_id, created_at DESC);
CREATE INDEX auth_second_factor_expiry_idx ON auth_second_factor_challenges (expires_at);

-- +goose StatementBegin
CREATE FUNCTION geoguide_reset_totp_step() RETURNS trigger AS $$
BEGIN
    IF NEW.two_factor_secret IS DISTINCT FROM OLD.two_factor_secret THEN
        NEW.last_totp_step := -1;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
-- +goose StatementEnd
CREATE TRIGGER user_totp_step_reset BEFORE UPDATE ON "User"
FOR EACH ROW EXECUTE FUNCTION geoguide_reset_totp_step();

-- +goose Down
DROP TRIGGER user_totp_step_reset ON "User";
DROP FUNCTION geoguide_reset_totp_step();
DROP TABLE auth_second_factor_challenges;
ALTER TABLE "User" DROP COLUMN last_totp_step;
