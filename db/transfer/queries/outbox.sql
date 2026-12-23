-- name: InsertOutboxEvent :exec
-- Must run in the same transaction that made the event happen to ensure atomicity.
INSERT INTO outbox (event_id, subject, payload)
VALUES ($1, $2, $3);