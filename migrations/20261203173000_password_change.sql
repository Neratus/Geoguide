-- +goose Up
ALTER TABLE "User" ADD COLUMN password_changed_at TIMESTAMPTZ;
UPDATE "User" SET password_changed_at = clock_timestamp() WHERE COALESCE(email_verified,false);

-- +goose StatementBegin
CREATE FUNCTION geoguide_password_changed_at() RETURNS trigger AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        IF COALESCE(NEW.email_verified,false) THEN
            NEW.password_changed_at := clock_timestamp();
        ELSE
            NEW.password_changed_at := NULL;
        END IF;
    ELSIF NEW.password_hash IS DISTINCT FROM OLD.password_hash THEN
        NEW.password_changed_at := CASE WHEN COALESCE(NEW.email_verified,false) THEN clock_timestamp() ELSE NULL END;
    ELSIF COALESCE(NEW.email_verified,false) AND OLD.password_changed_at IS NULL THEN
        NEW.password_changed_at := clock_timestamp();
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
-- +goose StatementEnd
CREATE TRIGGER user_password_changed_at BEFORE INSERT OR UPDATE ON "User"
FOR EACH ROW EXECUTE FUNCTION geoguide_password_changed_at();

CREATE TABLE auth_password_change_proofs (
    digest BYTEA PRIMARY KEY CHECK (octet_length(digest)=32),
    user_id UUID NOT NULL REFERENCES "User"(id) ON DELETE CASCADE,
    auth_version BIGINT NOT NULL CHECK (auth_version > 0),
    intent TEXT NOT NULL CHECK (intent IN ('due','voluntary')),
    session_id TEXT,
    created_at TIMESTAMPTZ NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL CHECK (expires_at > created_at),
    consumed BOOLEAN NOT NULL DEFAULT false,
    CHECK ((intent='due' AND session_id IS NULL) OR
           (intent='voluntary' AND session_id IS NOT NULL AND length(session_id)>0))
);
CREATE UNIQUE INDEX auth_password_change_active_idx ON auth_password_change_proofs(user_id,intent) WHERE NOT consumed;
CREATE INDEX auth_password_change_user_idx ON auth_password_change_proofs(user_id,created_at);

-- +goose Down
DROP TABLE auth_password_change_proofs;
DROP TRIGGER user_password_changed_at ON "User";
DROP FUNCTION geoguide_password_changed_at();
ALTER TABLE "User" DROP COLUMN password_changed_at;
