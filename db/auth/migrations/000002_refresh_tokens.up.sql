BEGIN;

-- refresh_tokens table to store refresh token information
CREATE TABLE refresh_tokens
(
    id         uuid PRIMARY KEY     DEFAULT gen_random_uuid(),
    user_id    uuid        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    -- SHA-256 hash of the refresh token, stored as bytea for security
    token_hash bytea       NOT NULL UNIQUE,
    -- login this token is associated with, and the token it replaces (if any)
    family_id  uuid        NOT NULL,
    parent_id  uuid REFERENCES refresh_tokens (id) ON DELETE CASCADE,
    -- timestamps for token lifecycle management
    rotated_at timestamptz,
    revoked_at timestamptz,
    expires_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

-- index on user_id and family_id for efficient lookups
CREATE INDEX refresh_tokens_user_id_idx ON refresh_tokens (user_id);
CREATE INDEX refresh_tokens_family_id_idx ON refresh_tokens (family_id);

COMMIT;