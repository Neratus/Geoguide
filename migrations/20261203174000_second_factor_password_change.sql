-- +goose Up
ALTER TABLE auth_second_factor_challenges ADD COLUMN purpose TEXT NOT NULL DEFAULT 'login', ADD COLUMN session_id TEXT;
ALTER TABLE auth_second_factor_challenges ADD CONSTRAINT auth_second_factor_purpose_check CHECK (
    (purpose='login' AND session_id IS NULL) OR
    (purpose='password_change' AND session_id IS NOT NULL AND length(session_id)>0)
);

-- +goose Down
DELETE FROM auth_second_factor_challenges WHERE purpose='password_change';
ALTER TABLE auth_second_factor_challenges DROP CONSTRAINT auth_second_factor_purpose_check, DROP COLUMN session_id, DROP COLUMN purpose;
