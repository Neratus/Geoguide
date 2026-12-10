-- +goose Up
ALTER TABLE auth_factor_enrollments ADD COLUMN previous_method TEXT NOT NULL DEFAULT 'none' CHECK (previous_method IN ('none','email','sms','totp'));
ALTER TABLE auth_second_factor_challenges ADD COLUMN management_target TEXT, ADD COLUMN management_verified_at TIMESTAMPTZ, ADD COLUMN management_applied BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE auth_second_factor_challenges ADD CONSTRAINT auth_management_verification_check CHECK ((management_verified_at IS NULL OR (purpose='factor_management' AND consumed)) AND (NOT management_applied OR management_verified_at IS NOT NULL));
ALTER TABLE auth_second_factor_challenges DROP CONSTRAINT auth_second_factor_purpose_check;
ALTER TABLE auth_second_factor_challenges ADD CONSTRAINT auth_second_factor_purpose_check CHECK (
 (purpose='login' AND session_id IS NULL AND management_target IS NULL) OR
 (purpose='password_change' AND session_id IS NOT NULL AND length(session_id)>0 AND management_target IS NULL) OR
 (purpose='factor_management' AND session_id IS NOT NULL AND length(session_id)>0 AND management_target IS NOT NULL AND management_target IN ('none','email','sms','totp')));
ALTER TABLE verification_challenges DROP CONSTRAINT verification_purpose_check, DROP CONSTRAINT verification_channel_purpose_check;
ALTER TABLE verification_challenges ADD CONSTRAINT verification_purpose_check CHECK (purpose IN (
 'email_verification','phone_verification','password_reset','email_login_second_factor','email_password_change_second_factor','email_factor_enrollment','email_factor_management',
 'sms_login_second_factor','sms_password_change_second_factor','sms_factor_enrollment','sms_factor_management')),
 ADD CONSTRAINT verification_channel_purpose_check CHECK ((channel='email' AND purpose IN ('email_verification','password_reset','email_login_second_factor','email_password_change_second_factor','email_factor_enrollment','email_factor_management'))
 OR (channel='sms' AND purpose IN ('phone_verification','sms_login_second_factor','sms_password_change_second_factor','sms_factor_enrollment','sms_factor_management')));

-- +goose Down
DELETE FROM verification_challenges WHERE purpose IN ('email_factor_management','sms_factor_management') OR id IN (SELECT id FROM auth_factor_enrollments WHERE previous_method<>'none');
DELETE FROM auth_factor_enrollments WHERE previous_method<>'none';
DELETE FROM auth_second_factor_challenges WHERE purpose='factor_management';
ALTER TABLE auth_second_factor_challenges DROP CONSTRAINT auth_second_factor_purpose_check, DROP CONSTRAINT auth_management_verification_check, DROP COLUMN management_target, DROP COLUMN management_verified_at, DROP COLUMN management_applied;
ALTER TABLE auth_second_factor_challenges ADD CONSTRAINT auth_second_factor_purpose_check CHECK ((purpose='login' AND session_id IS NULL) OR (purpose='password_change' AND session_id IS NOT NULL AND length(session_id)>0));
ALTER TABLE auth_factor_enrollments DROP COLUMN previous_method;
ALTER TABLE verification_challenges DROP CONSTRAINT verification_purpose_check, DROP CONSTRAINT verification_channel_purpose_check;
ALTER TABLE verification_challenges ADD CONSTRAINT verification_purpose_check CHECK (purpose IN ('email_verification','phone_verification','password_reset','email_login_second_factor','email_password_change_second_factor','email_factor_enrollment','sms_login_second_factor','sms_password_change_second_factor','sms_factor_enrollment')),
 ADD CONSTRAINT verification_channel_purpose_check CHECK ((channel='email' AND purpose IN ('email_verification','password_reset','email_login_second_factor','email_password_change_second_factor','email_factor_enrollment')) OR (channel='sms' AND purpose IN ('phone_verification','sms_login_second_factor','sms_password_change_second_factor','sms_factor_enrollment')));
