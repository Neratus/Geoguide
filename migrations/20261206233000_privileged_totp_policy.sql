-- +goose Up
-- Existing privileged accounts without TOTP remain stored but cannot authenticate.
-- New promotions require TOTP before role assignment. Bootstrap is separate.
-- +goose StatementBegin
CREATE FUNCTION geoguide_privileged_totp_guard() RETURNS trigger AS $$
BEGIN
    IF COALESCE(NEW.two_factor_enabled,false) AND NULLIF(NEW.two_factor_secret,'') IS NULL THEN
        RAISE EXCEPTION 'enabled TOTP requires a secret';
    END IF;
    IF NEW.role IN ('MODERATOR','ANALYST') AND NOT COALESCE(NEW.two_factor_enabled,false)
       AND (NEW.role IS DISTINCT FROM OLD.role OR COALESCE(OLD.two_factor_enabled,false)) THEN
        RAISE EXCEPTION 'privileged accounts require TOTP';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
-- +goose StatementEnd
CREATE TRIGGER user_privileged_totp_guard BEFORE UPDATE OF role,two_factor_enabled,two_factor_secret ON "User"
FOR EACH ROW EXECUTE FUNCTION geoguide_privileged_totp_guard();

-- Preserve the first verified enrollment step instead of resetting it to -1.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION geoguide_reset_totp_step() RETURNS trigger AS $$
BEGIN
    IF NEW.two_factor_secret IS DISTINCT FROM OLD.two_factor_secret THEN
        IF NOT (NOT COALESCE(OLD.two_factor_enabled,false) AND COALESCE(NEW.two_factor_enabled,false)
                AND NEW.last_totp_step >= 0 AND NEW.last_totp_step IS DISTINCT FROM OLD.last_totp_step) THEN
            NEW.last_totp_step := -1;
        END IF;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER user_privileged_totp_guard ON "User";
DROP FUNCTION geoguide_privileged_totp_guard();
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION geoguide_reset_totp_step() RETURNS trigger AS $$
BEGIN
    IF NEW.two_factor_secret IS DISTINCT FROM OLD.two_factor_secret THEN
        NEW.last_totp_step := -1;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
-- +goose StatementEnd
