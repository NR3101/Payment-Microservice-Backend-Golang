BEGIN;

CREATE TYPE hold_status AS ENUM ('held','captured','released');

-- Money set aside for a transfer saga, until it is either captured or released back to the wallet.
CREATE TABLE holds
(
    -- chosen by the caller: the idempotency key for the hold operation.
    id            UUID PRIMARY KEY,
    wallet_id     UUID        NOT NULL REFERENCES accounts (id),
    amount        BIGINT      NOT NULL CHECK (amount > 0),
    currency      TEXT        NOT NULL,
    status        hold_status NOT NULL DEFAULT 'held',
    hold_tx_id    UUID        NOT NULL REFERENCES transactions (id),
    -- where the money goes in the end
    settled_to    UUID REFERENCES accounts (id),
    settled_tx_id UUID REFERENCES transactions (id),
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    settled_at    TIMESTAMPTZ,
    -- The status and settled_tx_id must be consistent: if the hold is still held, there should be no settled transaction yet.
    CHECK ( (status = 'held') = (settled_tx_id IS NULL) )
);

-- Held money waits in a system account, one per currency.
INSERT INTO accounts(kind, name, currency, normal_balance)
VALUES ('system', 'holds', 'USD', 'credit'),
       ('system', 'holds', 'EUR', 'credit'),
       ('system', 'holds', 'GBP', 'credit'),
       ('system', 'holds', 'JPY', 'credit'),
       ('system', 'holds', 'INR', 'credit');

-- A frozen wallet can't send or receive money. This is useful for fraud detection and prevention.
ALTER TABLE accounts
    ADD COLUMN frozen BOOLEAN NOT NULL DEFAULT FALSE;

COMMIT;