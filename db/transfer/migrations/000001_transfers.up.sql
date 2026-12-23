BEGIN;

-- A transfer is a saga that moves money from one wallet to another. It is a long-running process that can be retried and compensated if it fails. The transfer table stores the state of the transfer and the details of the transfer.
CREATE TABLE transfers
(
    id              UUID PRIMARY KEY     DEFAULT gen_random_uuid(),
    user_id         UUID        NOT NULL,
    idempotency_key TEXT        NOT NULL,
    from_wallet_id  UUID        NOT NULL,
    to_wallet_id    UUID        NOT NULL CHECK ( from_wallet_id <> to_wallet_id),
    amount          BIGINT      NOT NULL CHECK (amount > 0),
    currency        TEXT        NOT NULL CHECK ( currency ~ '^[A-Z]{3}$' ),
    -- TEXT with a CHECK instead of ENUM bcz new states come and go as the saga grows and in Postgres, adding new values to an ENUM is a pain
    state           TEXT        NOT NULL DEFAULT 'pending' CHECK ( state IN
                                                                   ('pending', 'funds_held', 'completed',
                                                                    'compensating',
                                                                    'failed', 'reversed') ),
    failure_reason  TEXT        NOT NULL DEFAULT '',
    -- tries of current step and when next step is due
    attempts        INTEGER     NOT NULL DEFAULT 0,
    next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    -- version of the saga, bumped by every write for optimistic concurrency control
    version         INTEGER     NOT NULL DEFAULT 1,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    -- unique idempotency key per user
    UNIQUE (user_id, idempotency_key),
    -- if state is compensating, failed or reversed, failure_reason must be non-empty and vice versa
    CHECK ( (state IN ('compensating', 'failed', 'reversed')) = (failure_reason <> '') )
);

-- Indexes to speed up queries for transfers that are due for processing
CREATE INDEX transfers_due_idx ON transfers (next_attempt_at) WHERE state IN ('pending', 'funds_held', 'compensating');

-- Every try of every step of the transfer is recorded in this table. This allows us to track the progress and history of the transfer's saga and retry failed steps.
CREATE TABLE transfer_steps
(
    id          BIGINT PRIMARY KEY GENERATED ALWAYS AS IDENTITY,
    transfer_id UUID        NOT NULL REFERENCES transfers (id),
    step        TEXT        NOT NULL,
    outcome     TEXT        NOT NULL CHECK (outcome IN ('succeeded', 'rejected', 'failed')),
    detail      TEXT        NOT NULL DEFAULT '',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Index to speed up queries for steps of a transfer
CREATE INDEX transfer_steps_transfer_id_idx ON transfer_steps (transfer_id, id);

COMMIT;