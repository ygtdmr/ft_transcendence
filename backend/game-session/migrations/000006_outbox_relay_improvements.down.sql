BEGIN;

ALTER TABLE outbox_events
    DROP COLUMN last_error,
    DROP COLUMN attempts,
    DROP COLUMN claimed_at;

COMMIT;
