BEGIN;

-- citext extension is used to make the email column case-insensitive
CREATE EXTENSION IF NOT EXISTS citext;

-- users table to store user information
CREATE TABLE users
(
    id            uuid PRIMARY KEY     DEFAULT gen_random_uuid(),
    email         citext      NOT NULL UNIQUE CHECK ( length(email) <= 254 ),
    password_hash text        NOT NULL,
    created_at    timestamptz NOT NULL DEFAULT now()
);

COMMIT;