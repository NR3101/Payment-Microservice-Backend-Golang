BEGIN;

-- One row per notification event. The event_id is the primary key and it makes the consumer idempotent: an event delivered twice will find its row already in the table and will not be processed again.
CREATE TABLE notifications
(
    event_id  UUID PRIMARY KEY,
    user_id   UUID        NOT NULL,
    recipient TEXT        NOT NULL,
    subject   TEXT        NOT NULL,
    sent_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Messages we gave up on delivering with why and when.
CREATE TABLE dead_letters
(
    stream      TEXT        NOT NULL,
    seq         BIGINT      NOT NULL,
    subject     TEXT        NOT NULL,
    payload     BYTEA       NOT NULL,
    error       TEXT        NOT NULL,
    deliveries  INTEGER     NOT NULL,
    failed_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    replayed_at TIMESTAMPTZ,
    PRIMARY KEY (stream, seq)
);

COMMIT;