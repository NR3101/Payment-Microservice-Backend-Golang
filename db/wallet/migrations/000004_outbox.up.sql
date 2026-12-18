BEGIN;

-- Events waiting to be published. A service writes them in the same transaction as the business operation that generated them. A separate process reads them and publishes them to the message broker(NATS).
CREATE TABLE outbox
(
    -- The order events were written in, same as the order they should be published in.
    seq          BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    -- The event's own id, sent as its Nats-Msg-Id
    event_id     UUID        NOT NULL UNIQUE,
    subject      TEXT        NOT NULL,
    -- json preserves the bytes as we wrote them; jsnob would reorder the keys and change the formatting.
    payload      JSON        NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    published_at TIMESTAMPTZ
);

-- Index to find unpublished events in the order they were written. Once an event is published, its row leaves this index.
CREATE INDEX outbox_unpublished_idx ON outbox (seq) WHERE published_at IS NULL;

-- Trigger to notify the outbox listener when a new event is written.
CREATE FUNCTION outbox_notify() RETURNS TRIGGER
    LANGUAGE plpgsql AS
$$
BEGIN
    PERFORM pg_notify('outbox', '');
    RETURN NULL;
END;
$$;

CREATE TRIGGER outbox_notify
    AFTER INSERT
    ON outbox
    FOR EACH STATEMENT
EXECUTE FUNCTION outbox_notify();

COMMIT;