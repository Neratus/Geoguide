-- +goose Up
-- Existing plaintext rows are converted explicitly by -mode=totp-rekey.
-- NOT VALID permits those rows to exist temporarily, but forbids new plaintext writes.
ALTER TABLE "User" ADD CONSTRAINT user_totp_secret_envelope_check CHECK (
    (two_factor_secret IS NULL AND NOT COALESCE(two_factor_enabled,false))
    OR (two_factor_secret IS NOT NULL AND length(two_factor_secret) <= 512 AND two_factor_secret ~ '^totp:v1:[A-Za-z0-9_-]{1,32}:[A-Za-z0-9_-]{38,}$')
) NOT VALID;

-- +goose Down
-- An old binary cannot authenticate encrypted secrets. Do not silently downgrade.
-- +goose StatementBegin
DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM "User" WHERE two_factor_secret IS NOT NULL OR COALESCE(two_factor_enabled,false)) THEN
        RAISE EXCEPTION 'cannot downgrade TOTP storage with existing secrets';
    END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE "User" DROP CONSTRAINT user_totp_secret_envelope_check;
