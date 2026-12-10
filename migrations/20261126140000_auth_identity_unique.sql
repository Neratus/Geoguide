-- +goose Up

CREATE UNIQUE INDEX IF NOT EXISTS user_auth_normalized_email_uq
    ON "User" (lower(btrim("email")));

CREATE UNIQUE INDEX user_auth_username_uq
    ON "User" ("username");

-- +goose Down

DROP INDEX IF EXISTS user_auth_username_uq;
DROP INDEX IF EXISTS user_auth_normalized_email_uq;
