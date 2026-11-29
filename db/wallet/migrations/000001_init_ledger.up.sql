BEGIN;

-- Debit and credit are the two directions of an entry.
CREATE TYPE entry_direction AS ENUM ('credit', 'debit');

-- Accounts table: one row for every account in the system.
CREATE TABLE accounts
(
    id             uuid PRIMARY KEY         DEFAULT gen_random_uuid(),
    -- The owner of the account from auth service. Can be null for system accounts.
    owner_id       uuid,
    name           text            NOT NULL CHECK ( name <> ''),
    currency       text            NOT NULL CHECK ( currency ~ '^[A-Z]{3}$'),
    normal_balance entry_direction NOT NULL,
    created_at     timestamptz     NOT NULL DEFAULT now(),
    UNIQUE (id, currency)
);

CREATE INDEX accounts_owner_id_idx ON accounts (owner_id);

-- Transactions table: one row for every movement of money.
CREATE TABLE transactions
(
    id          uuid PRIMARY KEY     DEFAULT gen_random_uuid(),
    description text        NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now()
);

-- Entries table: one row for every debit or credit of an account.
CREATE TABLE entries
(
    id             bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    transaction_id uuid            NOT NULL REFERENCES transactions (id),
    account_id     uuid            NOT NULL,
    direction      entry_direction NOT NULL,
    amount         bigint          NOT NULL CHECK (amount > 0 ),
    currency       text            NOT NULL,
    created_at     timestamptz     NOT NULL DEFAULT now(),
    -- An entries currency must match the account's currency.
    FOREIGN KEY (account_id, currency) REFERENCES accounts (id, currency)
);

-- Postgres doesn't auto index foreign keys, so we need to create indexes for the foreign key columns.
CREATE INDEX entries_transaction_id_idx ON entries (transaction_id);
CREATE INDEX entries_account_id_idx ON entries (account_id);

-- A transaction is balanced if the sum of all entries for each currency is zero. This function checks that a transaction is balanced and raises an exception if it is not.
CREATE FUNCTION check_transaction_balanced() RETURNS trigger
    LANGUAGE plpgsql
AS
$$
DECLARE
    tx_id uuid;
BEGIN
    IF tg_table_name = 'transactions' THEN
        tx_id := NEW.id;
    ELSE
        tx_id := NEW.transaction_id;
    END IF;

    IF NOT EXISTS(SELECT 1 FROM entries WHERE transaction_id = tx_id) THEN
        RAISE EXCEPTION 'transaction % has no entries', tx_id
            USING ERRCODE = 'check_violation';
    END IF;

    IF EXISTS(SELECT 1
              FROM entries
              WHERE transaction_id = tx_id
              GROUP BY currency
              HAVING SUM(CASE direction WHEN 'debit' THEN amount ELSE -amount END) <> 0)
    THEN
        RAISE EXCEPTION 'transaction % is not balanced', tx_id
            USING ERRCODE = 'check_violation';
    END IF;

    RETURN NULL;
END;
$$;

-- Constraint triggers are used to enforce the check_transaction_balanced function after inserts on transactions and entries tables. The triggers are deferrable and initially deferred, meaning they will be checked at the end of the transaction.
CREATE CONSTRAINT TRIGGER transaction_balanced
    AFTER INSERT
    ON transactions
    DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW
EXECUTE FUNCTION check_transaction_balanced();

CREATE CONSTRAINT TRIGGER entries_balanced
    AFTER INSERT
    ON entries
    DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW
EXECUTE FUNCTION check_transaction_balanced();

-- The ledger is append-only, so we create a trigger function that raises an exception if any attempt is made to update or delete rows from the  transactions or entries tables.
CREATE FUNCTION forbid_ledger_changes() RETURNS trigger
    LANGUAGE plpgsql
AS
$$
BEGIN
    RAISE EXCEPTION '% is append-only and cannot be modified', TG_TABLE_NAME
        USING ERRCODE = 'restrict_violation';
END;
$$;

-- We create triggers on the transactions and entries tables that call the forbid_ledger_changes function before any update or delete operation, effectively making these tables append-only.
CREATE TRIGGER transactions_append_only
    BEFORE UPDATE OR DELETE
    ON transactions
    FOR EACH ROW
EXECUTE FUNCTION forbid_ledger_changes();

CREATE TRIGGER entries_append_only
    BEFORE UPDATE OR DELETE
    ON entries
    FOR EACH ROW
EXECUTE FUNCTION forbid_ledger_changes();

-- View to get the current balance of each account. The balance is calculated by summing the amounts of all entries for each account, taking into account the direction of the entry (debit or credit) and the normal balance of the account.
CREATE VIEW account_balances AS
SELECT a.id                                                                                                AS account_id,
       a.name,
       a.currency,
       coalesce(sum(CASE WHEN e.direction = a.normal_balance THEN e.amount ELSE -e.amount END), 0)::bigint AS balance
FROM accounts a
         LEFT JOIN entries e ON e.account_id = a.id
GROUP BY a.id;

COMMIT;