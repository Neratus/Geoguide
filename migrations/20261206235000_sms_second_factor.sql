-- +goose Up
CREATE TABLE auth_sms_second_factor (
    user_id UUID PRIMARY KEY REFERENCES "User"(id) ON DELETE CASCADE,
    enabled_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp()
);

-- +goose StatementBegin
CREATE FUNCTION geoguide_sms_factor_enrollment() RETURNS trigger AS $$
BEGIN
    IF TG_OP='UPDATE' THEN
        RAISE EXCEPTION 'SMS enrollment is immutable';
    ELSIF TG_OP='INSERT' THEN
        PERFORM 1 FROM "User" WHERE id=NEW.user_id FOR UPDATE;
        UPDATE "User" SET auth_version=auth_version+1
        WHERE id=NEW.user_id AND role='USER' AND COALESCE(email_verified,false)
          AND NOT COALESCE(is_blocked,false) AND NOT COALESCE(two_factor_enabled,false)
          AND COALESCE(phone_verified,false) AND phone ~ '^\+[1-9][0-9]{6,14}$'
          AND NOT EXISTS (SELECT 1 FROM auth_email_second_factor e WHERE e.user_id=NEW.user_id);
        IF NOT FOUND THEN RAISE EXCEPTION 'account is not eligible for SMS factor'; END IF;
        RETURN NEW;
    ELSE
        UPDATE "User" SET auth_version=auth_version+1 WHERE id=OLD.user_id;
        RETURN OLD;
    END IF;
END;
$$ LANGUAGE plpgsql;
-- +goose StatementEnd
CREATE TRIGGER auth_sms_factor_enrollment_change BEFORE INSERT OR UPDATE OR DELETE ON auth_sms_second_factor
FOR EACH ROW EXECUTE FUNCTION geoguide_sms_factor_enrollment();

-- +goose StatementBegin
CREATE FUNCTION geoguide_sms_factor_guard() RETURNS trigger AS $$
BEGIN
    IF EXISTS (SELECT 1 FROM auth_sms_second_factor f WHERE f.user_id=OLD.id)
       AND (NEW.phone IS DISTINCT FROM OLD.phone OR NEW.phone_verified IS DISTINCT FROM OLD.phone_verified
            OR NEW.role <> 'USER' OR COALESCE(NEW.two_factor_enabled,false)) THEN
        RAISE EXCEPTION 'active SMS factor requires secure replacement before changing phone or role';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
-- +goose StatementEnd
CREATE TRIGGER user_sms_factor_guard BEFORE UPDATE OF phone,phone_verified,role,two_factor_enabled ON "User"
FOR EACH ROW EXECUTE FUNCTION geoguide_sms_factor_guard();

-- Serialize enrollment via User lock, including direct insert through the existing email table.
-- +goose StatementBegin
CREATE FUNCTION geoguide_email_sms_exclusion() RETURNS trigger AS $$
BEGIN
    PERFORM 1 FROM "User" WHERE id=NEW.user_id FOR UPDATE;
    IF EXISTS (SELECT 1 FROM auth_sms_second_factor f WHERE f.user_id=NEW.user_id) THEN
        RAISE EXCEPTION 'SMS factor already enabled';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
-- +goose StatementEnd
CREATE TRIGGER auth_email_sms_exclusion BEFORE INSERT ON auth_email_second_factor
FOR EACH ROW EXECUTE FUNCTION geoguide_email_sms_exclusion();

ALTER TABLE auth_second_factor_challenges DROP CONSTRAINT auth_second_factor_challenges_method_check;
ALTER TABLE auth_second_factor_challenges ADD CONSTRAINT auth_second_factor_challenges_method_check CHECK (method IN ('totp','email','sms'));
ALTER TABLE auth_factor_enrollments DROP CONSTRAINT auth_factor_enrollments_method_check;
-- +goose StatementBegin
DO $$ DECLARE constraint_name text;
BEGIN
    SELECT conname INTO STRICT constraint_name FROM pg_constraint
    WHERE conrelid='auth_factor_enrollments'::regclass AND contype='c'
      AND pg_get_constraintdef(oid) LIKE '%encrypted_secret%' AND pg_get_constraintdef(oid) LIKE '%method%';
    EXECUTE format('ALTER TABLE auth_factor_enrollments DROP CONSTRAINT %I',constraint_name);
END; $$;
-- +goose StatementEnd
ALTER TABLE auth_factor_enrollments ADD CONSTRAINT auth_factor_enrollments_method_check CHECK (method IN ('email','totp','sms')),
    ADD CONSTRAINT auth_factor_enrollments_secret_check CHECK ((method IN ('email','sms') AND encrypted_secret IS NULL) OR (method='totp' AND (consumed OR encrypted_secret IS NOT NULL)));
ALTER TABLE verification_challenges DROP CONSTRAINT verification_purpose_check, DROP CONSTRAINT verification_channel_purpose_check;
ALTER TABLE verification_challenges ADD CONSTRAINT verification_purpose_check CHECK (purpose IN (
 'email_verification','phone_verification','password_reset','email_login_second_factor','email_password_change_second_factor','email_factor_enrollment',
 'sms_login_second_factor','sms_password_change_second_factor','sms_factor_enrollment')),
 ADD CONSTRAINT verification_channel_purpose_check CHECK ((channel='email' AND purpose IN ('email_verification','password_reset','email_login_second_factor','email_password_change_second_factor','email_factor_enrollment'))
 OR (channel='sms' AND purpose IN ('phone_verification','sms_login_second_factor','sms_password_change_second_factor','sms_factor_enrollment')));

-- +goose Down
-- Refuse silent removal of a factor required by a live account.
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM auth_sms_second_factor) THEN
   RAISE EXCEPTION 'securely replace SMS factors before rolling back';
 END IF;
END; $$;
-- +goose StatementEnd
DELETE FROM verification_challenges WHERE purpose IN ('sms_login_second_factor','sms_password_change_second_factor','sms_factor_enrollment');
DELETE FROM auth_second_factor_challenges WHERE method='sms';
DELETE FROM auth_factor_enrollments WHERE method='sms';
ALTER TABLE verification_challenges DROP CONSTRAINT verification_purpose_check, DROP CONSTRAINT verification_channel_purpose_check;
ALTER TABLE verification_challenges ADD CONSTRAINT verification_purpose_check CHECK (purpose IN (
 'email_verification','phone_verification','password_reset','email_login_second_factor','email_password_change_second_factor','email_factor_enrollment')),
 ADD CONSTRAINT verification_channel_purpose_check CHECK ((channel='email' AND purpose IN ('email_verification','password_reset','email_login_second_factor','email_password_change_second_factor','email_factor_enrollment')) OR (channel='sms' AND purpose='phone_verification'));
ALTER TABLE auth_second_factor_challenges DROP CONSTRAINT auth_second_factor_challenges_method_check;
ALTER TABLE auth_second_factor_challenges ADD CONSTRAINT auth_second_factor_challenges_method_check CHECK (method IN ('totp','email'));
ALTER TABLE auth_factor_enrollments DROP CONSTRAINT auth_factor_enrollments_method_check, DROP CONSTRAINT auth_factor_enrollments_secret_check;
ALTER TABLE auth_factor_enrollments ADD CONSTRAINT auth_factor_enrollments_method_check CHECK (method IN ('email','totp')),
 ADD CONSTRAINT auth_factor_enrollments_secret_check CHECK ((method='email' AND encrypted_secret IS NULL) OR (method='totp' AND (consumed OR encrypted_secret IS NOT NULL)));
DROP TRIGGER auth_email_sms_exclusion ON auth_email_second_factor;
DROP FUNCTION geoguide_email_sms_exclusion();
DROP TRIGGER user_sms_factor_guard ON "User";
DROP FUNCTION geoguide_sms_factor_guard();
DROP TABLE auth_sms_second_factor;
DROP FUNCTION geoguide_sms_factor_enrollment();
