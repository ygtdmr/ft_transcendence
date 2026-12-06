BEGIN;

ALTER TABLE outbox_events
    ADD COLUMN claimed_at  TIMESTAMPTZ,
    ADD COLUMN attempts    INT NOT NULL DEFAULT 0,
    ADD COLUMN last_error  TEXT;

COMMIT;
