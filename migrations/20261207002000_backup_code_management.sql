-- +goose Up
ALTER TABLE auth_second_factor_challenges DROP CONSTRAINT auth_second_factor_purpose_check;
ALTER TABLE auth_second_factor_challenges ADD CONSTRAINT auth_second_factor_purpose_check CHECK (
 (purpose='login' AND session_id IS NULL AND management_target IS NULL) OR
 (purpose='password_change' AND session_id IS NOT NULL AND length(session_id)>0 AND management_target IS NULL) OR
 (purpose='factor_management' AND session_id IS NOT NULL AND length(session_id)>0 AND management_target IS NOT NULL AND management_target IN ('none','email','sms','totp','backup_codes')));

-- +goose Down
DELETE FROM auth_second_factor_challenges WHERE purpose='factor_management' AND management_target='backup_codes';
ALTER TABLE auth_second_factor_challenges DROP CONSTRAINT auth_second_factor_purpose_check;
ALTER TABLE auth_second_factor_challenges ADD CONSTRAINT auth_second_factor_purpose_check CHECK (
 (purpose='login' AND session_id IS NULL AND management_target IS NULL) OR
 (purpose='password_change' AND session_id IS NOT NULL AND length(session_id)>0 AND management_target IS NULL) OR
 (purpose='factor_management' AND session_id IS NOT NULL AND length(session_id)>0 AND management_target IS NOT NULL AND management_target IN ('none','email','sms','totp')));
