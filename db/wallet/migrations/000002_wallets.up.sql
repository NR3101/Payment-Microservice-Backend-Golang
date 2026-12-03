BEGIN;

-- Create a new enum type for account kinds(wallet or system)
CREATE TYPE account_kind AS ENUM ('wallet','system');

-- Add a new column 'kind' to the accounts table with default value 'wallet'.
ALTER TABLE accounts
    ADD COLUMN kind account_kind NOT NULL DEFAULT 'wallet';
-- Update existing rows to set the kind to 'system' for accounts with NULL owner_id.
UPDATE accounts
SET kind = 'system'
WHERE owner_id IS NULL;
-- Remove the default value for the 'kind' column.
ALTER TABLE accounts
    ALTER COLUMN kind DROP DEFAULT;

-- Add a check constraint to ensure that if the kind is 'wallet', then owner_id must not be NULL, and if the kind is 'system', then owner_id must be NULL.
ALTER TABLE accounts
    ADD CONSTRAINT accounts_kind_owner_check CHECK ((kind = 'wallet') = (owner_id IS NOT NULL));

-- Create unique indexes to enforce uniqueness of (owner_id, currency) for wallets and (name, currency) for system accounts.
CREATE UNIQUE INDEX accounts_wallet_owner_currency_idx
    ON accounts (owner_id, currency) WHERE kind = 'wallet';
CREATE UNIQUE INDEX accounts_system_name_currency_idx
    ON accounts (name, currency) WHERE kind = 'system';

-- Insert system accounts for settlement in different currencies(Seed data).The ON CONFLICT clause will prevent duplicate entries in case the migration is run multiple times.
INSERT INTO accounts (kind, name, currency, normal_balance)
VALUES ('system', 'settlement', 'USD', 'debit'),
       ('system', 'settlement', 'EUR', 'debit'),
       ('system', 'settlement', 'GBP', 'debit'),
       ('system', 'settlement', 'JPY', 'debit'),
       ('system', 'settlement', 'INR', 'debit')
ON CONFLICT (name, currency)
WHERE kind = 'system' DO NOTHING;

-- Create a new index on the entries table for (account_id, id) to optimize queries that filter by account_id and order by id.Remove the old index on account_id as it is no longer needed.
CREATE INDEX entries_account_id_id_idx
    ON entries (account_id, id);
DROP INDEX entries_account_id_idx;

COMMIT;