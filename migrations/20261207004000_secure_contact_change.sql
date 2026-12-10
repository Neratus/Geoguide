-- +goose Up
ALTER TABLE auth_second_factor_challenges DROP CONSTRAINT auth_second_factor_purpose_check;
ALTER TABLE auth_second_factor_challenges ADD CONSTRAINT auth_second_factor_purpose_check CHECK (
 (purpose='login' AND session_id IS NULL AND management_target IS NULL) OR
 (purpose='password_change' AND session_id IS NOT NULL AND length(session_id)>0 AND management_target IS NULL) OR
 (purpose='factor_management' AND session_id IS NOT NULL AND length(session_id)>0 AND management_target IS NOT NULL AND management_target IN ('none','email','sms','totp','backup_codes','contact_email','contact_phone')));
ALTER TABLE verification_challenges DROP CONSTRAINT verification_purpose_check, DROP CONSTRAINT verification_channel_purpose_check;
ALTER TABLE verification_challenges ADD CONSTRAINT verification_purpose_check CHECK (purpose IN (
 'email_verification','phone_verification','password_reset','email_login_second_factor','email_password_change_second_factor','email_factor_enrollment','email_factor_management',
 'sms_login_second_factor','sms_password_change_second_factor','sms_factor_enrollment','sms_factor_management','email_contact_change','sms_contact_change')),
 ADD CONSTRAINT verification_channel_purpose_check CHECK ((channel='email' AND purpose IN ('email_verification','password_reset','email_login_second_factor','email_password_change_second_factor','email_factor_enrollment','email_factor_management','email_contact_change'))
 OR (channel='sms' AND purpose IN ('phone_verification','sms_login_second_factor','sms_password_change_second_factor','sms_factor_enrollment','sms_factor_management','sms_contact_change')));
ALTER TABLE auth_second_factor_challenges ADD COLUMN management_contact TEXT;
ALTER TABLE auth_second_factor_challenges ADD CONSTRAINT auth_management_contact_check CHECK ((COALESCE(management_target,'') IN ('contact_email','contact_phone') AND management_contact IS NOT NULL AND length(management_contact) BETWEEN 1 AND 254) OR (COALESCE(management_target,'') NOT IN ('contact_email','contact_phone') AND management_contact IS NULL));
ALTER TABLE verification_challenges ADD COLUMN contact_auth_version BIGINT, ADD COLUMN contact_session_id TEXT;
ALTER TABLE verification_challenges ADD CONSTRAINT verification_contact_binding_check CHECK (
 (contact_auth_version IS NULL AND contact_session_id IS NULL) OR
 (purpose IN ('email_contact_change','sms_contact_change') AND contact_auth_version IS NOT NULL AND contact_auth_version>0 AND contact_session_id IS NOT NULL AND length(contact_session_id)>0));
-- Previous phone proofs were not issued after fresh authentication; retire them.
UPDATE verification_challenges SET status='superseded' WHERE purpose='phone_verification' AND status='active';
UPDATE notification_outbox o SET status='cancelled',encrypted_payload=NULL,lease_token=NULL,lease_until=NULL,updated_at=clock_timestamp(),last_error_code='challenge_inactive'
 FROM verification_challenges c WHERE o.challenge_id=c.id AND c.purpose='phone_verification' AND o.status IN ('pending','processing');

-- +goose Down
DELETE FROM verification_challenges WHERE purpose IN ('email_contact_change','sms_contact_change');
DELETE FROM auth_second_factor_challenges WHERE management_target IN ('contact_email','contact_phone');
ALTER TABLE verification_challenges DROP CONSTRAINT verification_contact_binding_check, DROP COLUMN contact_auth_version, DROP COLUMN contact_session_id;
ALTER TABLE auth_second_factor_challenges DROP CONSTRAINT auth_management_contact_check, DROP COLUMN management_contact;
ALTER TABLE auth_second_factor_challenges DROP CONSTRAINT auth_second_factor_purpose_check;
ALTER TABLE auth_second_factor_challenges ADD CONSTRAINT auth_second_factor_purpose_check CHECK (
 (purpose='login' AND session_id IS NULL AND management_target IS NULL) OR
 (purpose='password_change' AND session_id IS NOT NULL AND length(session_id)>0 AND management_target IS NULL) OR
 (purpose='factor_management' AND session_id IS NOT NULL AND length(session_id)>0 AND management_target IS NOT NULL AND management_target IN ('none','email','sms','totp','backup_codes')));
ALTER TABLE verification_challenges DROP CONSTRAINT verification_purpose_check, DROP CONSTRAINT verification_channel_purpose_check;
ALTER TABLE verification_challenges ADD CONSTRAINT verification_purpose_check CHECK (purpose IN (
 'email_verification','phone_verification','password_reset','email_login_second_factor','email_password_change_second_factor','email_factor_enrollment','email_factor_management',
 'sms_login_second_factor','sms_password_change_second_factor','sms_factor_enrollment','sms_factor_management')),
 ADD CONSTRAINT verification_channel_purpose_check CHECK ((channel='email' AND purpose IN ('email_verification','password_reset','email_login_second_factor','email_password_change_second_factor','email_factor_enrollment','email_factor_management'))
 OR (channel='sms' AND purpose IN ('phone_verification','sms_login_second_factor','sms_password_change_second_factor','sms_factor_enrollment','sms_factor_management')));
