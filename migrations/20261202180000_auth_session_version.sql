-- +goose Up
ALTER TABLE "User" ADD COLUMN auth_version BIGINT NOT NULL DEFAULT 1 CHECK (auth_version > 0);

-- +goose StatementBegin
CREATE FUNCTION geoguide_bump_auth_version() RETURNS trigger AS $$
BEGIN
    IF ROW(NEW.password_hash, NEW.email, NEW.email_verified, NEW.is_blocked,
           NEW.role, NEW.two_factor_enabled, NEW.two_factor_secret)
       IS DISTINCT FROM
       ROW(OLD.password_hash, OLD.email, OLD.email_verified, OLD.is_blocked,
           OLD.role, OLD.two_factor_enabled, OLD.two_factor_secret) THEN
        NEW.auth_version := GREATEST(NEW.auth_version, OLD.auth_version + 1);
    ELSIF NEW.auth_version < OLD.auth_version THEN
        RAISE EXCEPTION 'auth_version cannot decrease';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
-- +goose StatementEnd

CREATE TRIGGER user_auth_version_change
BEFORE UPDATE ON "User"
FOR EACH ROW EXECUTE FUNCTION geoguide_bump_auth_version();

-- +goose Down
DROP TRIGGER IF EXISTS user_auth_version_change ON "User";
DROP FUNCTION IF EXISTS geoguide_bump_auth_version();
ALTER TABLE "User" DROP COLUMN auth_version;
