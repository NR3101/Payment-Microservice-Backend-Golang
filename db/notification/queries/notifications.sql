-- name: InsertNotification :execrows
-- Inserts nothing and returns 0 when the event was already delivered.
INSERT INTO notifications (event_id, user_id, recipient, subject)
VALUES ($1, $2, $3, $4)
ON CONFLICT (event_id) DO NOTHING;

-- name: InsertDeadLetter :exec
-- Inserts a dead letter into the dead_letters table.
INSERT INTO dead_letters (stream, seq, subject, payload, error, deliveries)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (stream, seq) DO NOTHING;

-- name: ListDeadLetters :many
-- Lists all dead letters that have not been replayed yet, ordered by the time they failed.
SELECT *
FROM dead_letters
WHERE replayed_at IS NULL
ORDER BY failed_at;

-- name: MarkReplayed :exec
UPDATE dead_letters
SET replayed_at = NOW()
WHERE stream = $1
  AND seq = $2;