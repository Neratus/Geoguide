-- +goose Up
-- Keep opt-in separate from legacy User projections and TOTP settings.
CREATE TABLE auth_email_second_factor (
    user_id UUID PRIMARY KEY REFERENCES "User"(id) ON DELETE CASCADE,
    enabled_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp()
);

-- +goose StatementBegin
CREATE FUNCTION geoguide_email_factor_enrollment() RETURNS trigger AS $$
BEGIN
    IF TG_OP = 'UPDATE' THEN
        RAISE EXCEPTION 'email factor enrollment is immutable; remove and re-enroll';
    ELSIF TG_OP = 'INSERT' THEN
        UPDATE "User" SET auth_version=auth_version+1
        WHERE id=NEW.user_id AND role='USER' AND COALESCE(email_verified,false)
          AND NOT COALESCE(is_blocked,false) AND NOT COALESCE(two_factor_enabled,false);
        IF NOT FOUND THEN
            RAISE EXCEPTION 'account is not eligible for email second factor';
        END IF;
        RETURN NEW;
    ELSE
        UPDATE "User" SET auth_version=auth_version+1 WHERE id=OLD.user_id;
        RETURN OLD;
    END IF;
END;
$$ LANGUAGE plpgsql;
-- +goose StatementEnd
CREATE TRIGGER auth_email_factor_enrollment_change
BEFORE INSERT OR UPDATE OR DELETE ON auth_email_second_factor
FOR EACH ROW EXECUTE FUNCTION geoguide_email_factor_enrollment();

-- +goose StatementBegin
CREATE FUNCTION geoguide_email_factor_role_guard() RETURNS trigger AS $$
BEGIN
    IF NEW.role <> 'USER' AND EXISTS (SELECT 1 FROM auth_email_second_factor WHERE user_id=NEW.id) THEN
        RAISE EXCEPTION 'remove email factor enrollment before assigning a privileged role';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
-- +goose StatementEnd
CREATE TRIGGER auth_email_factor_role_guard BEFORE UPDATE OF role ON "User"
FOR EACH ROW EXECUTE FUNCTION geoguide_email_factor_role_guard();

ALTER TABLE auth_second_factor_challenges ADD COLUMN method TEXT NOT NULL DEFAULT 'totp'
    CHECK (method IN ('totp','email')), ADD COLUMN last_failed_at TIMESTAMPTZ;
-- Conservative backfill: the old schema did not record individual failure times.
UPDATE auth_second_factor_challenges SET last_failed_at=LEAST(expires_at,clock_timestamp()) WHERE attempts>0;
ALTER TABLE verification_challenges DROP CONSTRAINT verification_purpose_check,
    DROP CONSTRAINT verification_channel_purpose_check;
ALTER TABLE verification_challenges ADD CONSTRAINT verification_purpose_check CHECK (purpose IN (
    'email_verification','phone_verification','password_reset','email_login_second_factor','email_password_change_second_factor')),
    ADD CONSTRAINT verification_channel_purpose_check CHECK (
        (channel='email' AND purpose IN ('email_verification','password_reset','email_login_second_factor','email_password_change_second_factor'))
        OR (channel='sms' AND purpose='phone_verification'));

-- +goose Down
DELETE FROM verification_challenges WHERE purpose IN ('email_login_second_factor','email_password_change_second_factor');
DELETE FROM auth_second_factor_challenges WHERE method='email';
ALTER TABLE auth_second_factor_challenges DROP COLUMN method, DROP COLUMN last_failed_at;
ALTER TABLE verification_challenges DROP CONSTRAINT verification_purpose_check,
    DROP CONSTRAINT verification_channel_purpose_check;
ALTER TABLE verification_challenges ADD CONSTRAINT verification_purpose_check CHECK (purpose IN ('email_verification','phone_verification','password_reset')),
    ADD CONSTRAINT verification_channel_purpose_check CHECK ((channel='email' AND purpose IN ('email_verification','password_reset')) OR (channel='sms' AND purpose='phone_verification'));
DELETE FROM auth_email_second_factor;
DROP TRIGGER auth_email_factor_role_guard ON "User";
DROP FUNCTION geoguide_email_factor_role_guard();
DROP TABLE auth_email_second_factor;
DROP FUNCTION geoguide_email_factor_enrollment();
