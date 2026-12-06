BEGIN;

-- One row per idempotency key.
CREATE TABLE idempotency_keys
(
    -- who sent the request (e.g. user ID, service name, etc.)
    scope         TEXT        NOT NULL,
    key           TEXT        NOT NULL,
    -- SHA-256 of the method + path + body of the request, to ensure that the same key is not used for different requests
    fingerprint   bytea       NOT NULL,
    status        TEXT        NOT NULL DEFAULT 'in_progress' CHECK (status IN ('in_progress', 'completed')),
    -- response we send replayed byte for byte
    response_code INTEGER,
    response_body bytea,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    locked_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    completed_at  TIMESTAMPTZ,
    expires_at    TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (scope, key),
    -- a completed key must have a response code and body, and an in-progress key must not have a response code or body
    CHECK ( (status = 'completed') = (response_code IS NOT NULL AND response_body IS NOT NULL) )
);

CREATE INDEX idempotency_keys_expires_at_idx ON idempotency_keys (expires_at);

COMMIT;