-- +goose Up
ALTER TABLE verification_challenges ADD COLUMN phone_auth_version BIGINT,
    ADD COLUMN phone_session_id TEXT;
ALTER TABLE verification_challenges ADD CONSTRAINT verification_phone_binding_check CHECK (
    (phone_auth_version IS NULL AND phone_session_id IS NULL)
    OR (purpose='phone_verification' AND phone_auth_version IS NOT NULL AND phone_auth_version>0
        AND phone_session_id IS NOT NULL AND length(phone_session_id)>0));
-- Canonical verified numbers must be unique. Existing duplicates require explicit reconciliation.
CREATE UNIQUE INDEX user_verified_phone_unique ON "User" (phone)
    WHERE phone_verified IS TRUE AND phone ~ '^\+[1-9][0-9]{6,14}$';
-- +goose StatementBegin
CREATE FUNCTION geoguide_phone_change_guard() RETURNS trigger AS $$
BEGIN
    IF NEW.phone IS DISTINCT FROM OLD.phone OR NEW.phone_verified IS DISTINCT FROM OLD.phone_verified THEN
        IF COALESCE(OLD.phone_verified,false) OR COALESCE(NEW.phone_verified,false) THEN
            NEW.auth_version := GREATEST(NEW.auth_version,OLD.auth_version+1);
        END IF;
        -- A profile edit, including changing away and back, invalidates any pending phone proof.
        UPDATE verification_challenges SET status='superseded'
            WHERE user_id=OLD.id AND purpose='phone_verification' AND status='active';
        UPDATE notification_outbox o SET status='cancelled', encrypted_payload=NULL,
            lease_token=NULL, lease_until=NULL, updated_at=clock_timestamp(), last_error_code='challenge_inactive'
            FROM verification_challenges c WHERE o.challenge_id=c.id AND c.user_id=OLD.id
            AND c.purpose='phone_verification' AND c.status='superseded' AND o.status IN ('pending','processing');
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
-- +goose StatementEnd
CREATE TRIGGER user_phone_change_guard BEFORE UPDATE OF phone,phone_verified ON "User"
FOR EACH ROW EXECUTE FUNCTION geoguide_phone_change_guard();

-- +goose Down
UPDATE notification_outbox o SET status='cancelled', encrypted_payload=NULL, lease_token=NULL,
    lease_until=NULL, updated_at=clock_timestamp(), last_error_code='challenge_inactive'
    FROM verification_challenges c WHERE o.challenge_id=c.id AND c.purpose='phone_verification'
    AND o.status IN ('pending','processing');
UPDATE verification_challenges SET status='superseded' WHERE purpose='phone_verification' AND status='active';
DROP TRIGGER user_phone_change_guard ON "User";
DROP FUNCTION geoguide_phone_change_guard();
DROP INDEX user_verified_phone_unique;
ALTER TABLE verification_challenges DROP CONSTRAINT verification_phone_binding_check,
    DROP COLUMN phone_auth_version, DROP COLUMN phone_session_id;
