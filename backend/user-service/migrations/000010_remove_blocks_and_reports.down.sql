-- Brings back the blocks and reports tables and the friendship active flag,
-- empty: blocks, reports and suspended friendships removed by the up
-- migration are not restored.

ALTER TABLE users.friendships ADD COLUMN active BOOLEAN NOT NULL DEFAULT true;

DROP TRIGGER friendships_lock_pair ON users.friendships;
CREATE TRIGGER friendships_lock_pair
    BEFORE INSERT OR UPDATE OF active ON users.friendships
    FOR EACH ROW EXECUTE FUNCTION users.friendships_lock_pair();

CREATE OR REPLACE FUNCTION users.friend_requests_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    PERFORM users.lock_user_pair(NEW.requester_id, NEW.addressee_id);
    IF NEW.state = 'pending' AND EXISTS (
        SELECT 1 FROM users.friendships f
        WHERE f.user_low = LEAST(NEW.requester_id, NEW.addressee_id)
          AND f.user_high = GREATEST(NEW.requester_id, NEW.addressee_id)
          AND f.active
    ) THEN
        RAISE EXCEPTION 'users % and % are already friends', NEW.requester_id, NEW.addressee_id
            USING ERRCODE = 'check_violation', CONSTRAINT = 'friend_requests_no_active_friendship';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TABLE users.blocks (
    blocker_id BIGINT      NOT NULL REFERENCES users.profiles (user_id) ON DELETE CASCADE,
    blocked_id BIGINT      NOT NULL REFERENCES users.profiles (user_id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),

    PRIMARY KEY (blocker_id, blocked_id),
    CONSTRAINT blocks_not_self CHECK (blocker_id <> blocked_id)
);

CREATE INDEX blocks_blocked_idx ON users.blocks (blocked_id);

-- A new block suspends the friendship (kept, inactive) and cancels pending
-- requests, in the same transaction as the block itself.
CREATE FUNCTION users.blocks_apply() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    v_low  BIGINT := LEAST(NEW.blocker_id, NEW.blocked_id);
    v_high BIGINT := GREATEST(NEW.blocker_id, NEW.blocked_id);
BEGIN
    PERFORM users.lock_user_pair(v_low, v_high);
    UPDATE users.friendships SET active = false
    WHERE user_low = v_low AND user_high = v_high AND active;
    UPDATE users.friend_requests SET state = 'cancelled', resolved_at = clock_timestamp()
    WHERE user_low = v_low AND user_high = v_high AND state = 'pending';
    RETURN NULL;
END;
$$;

CREATE TRIGGER blocks_apply
    AFTER INSERT ON users.blocks
    FOR EACH ROW EXECUTE FUNCTION users.blocks_apply();

-- Lifting a block brings the friendship back only when nobody blocks anybody
-- in that pair any more. Cancelled requests stay cancelled. No friendship is
-- created here.
CREATE FUNCTION users.blocks_release() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    v_low  BIGINT := LEAST(OLD.blocker_id, OLD.blocked_id);
    v_high BIGINT := GREATEST(OLD.blocker_id, OLD.blocked_id);
BEGIN
    PERFORM users.lock_user_pair(v_low, v_high);
    UPDATE users.friendships f SET active = true
    WHERE f.user_low = v_low AND f.user_high = v_high AND NOT f.active
      AND NOT EXISTS (
          SELECT 1 FROM users.blocks b
          WHERE (b.blocker_id = v_low AND b.blocked_id = v_high)
             OR (b.blocker_id = v_high AND b.blocked_id = v_low)
      );
    RETURN NULL;
END;
$$;

CREATE TRIGGER blocks_release
    AFTER DELETE ON users.blocks
    FOR EACH ROW EXECUTE FUNCTION users.blocks_release();

CREATE TABLE users.reports (
    id          BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    reporter_id BIGINT      NOT NULL,
    target_id   BIGINT      NOT NULL,
    reason      TEXT        NOT NULL,
    details     TEXT        NOT NULL DEFAULT '',
    -- Game room for context only. It belongs to another service, so no foreign key.
    room_id     BIGINT,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),

    CONSTRAINT reports_reporter_positive CHECK (reporter_id > 0),
    CONSTRAINT reports_target_positive CHECK (target_id > 0),
    CONSTRAINT reports_not_self CHECK (reporter_id <> target_id),
    CONSTRAINT reports_reason_valid CHECK (reason IN ('harassment', 'cheating', 'offensive_username', 'spam', 'other')),
    CONSTRAINT reports_details_length CHECK (char_length(details) <= 500),
    CONSTRAINT reports_room_positive CHECK (room_id IS NULL OR room_id > 0)
);

-- Serves the "did this reporter report this target recently" lookup.
CREATE INDEX reports_reporter_target_recent_idx
    ON users.reports (reporter_id, target_id, created_at DESC);

-- One report per reporter and target inside a window.
-- A plain unique index cannot express a sliding window, so this function does
-- the check and the insert as one step under a lock for the (reporter, target)
-- pair. Two simultaneous calls cannot both insert.
--
-- Returns one row. When the report was stored, out_report_id is set and
-- retry_after_seconds is null. When the window is still open, out_report_id is
-- null and retry_after_seconds says how long to wait.
CREATE FUNCTION users.file_report(
    p_reporter_id BIGINT,
    p_target_id   BIGINT,
    p_reason      TEXT,
    p_details     TEXT,
    p_room_id     BIGINT,
    p_window      INTERVAL
) RETURNS TABLE (out_report_id BIGINT, out_created_at TIMESTAMPTZ, retry_after_seconds BIGINT)
LANGUAGE plpgsql AS $$
DECLARE
    v_last TIMESTAMPTZ;
BEGIN
    IF p_window <= INTERVAL '0' THEN
        RAISE EXCEPTION 'report window must be positive' USING ERRCODE = 'invalid_parameter_value';
    END IF;

    PERFORM pg_advisory_xact_lock(
        hashtextextended('users.report:' || p_reporter_id || ':' || p_target_id, 0));

    SELECT max(r.created_at) INTO v_last
    FROM users.reports r
    WHERE r.reporter_id = p_reporter_id
      AND r.target_id = p_target_id
      AND r.created_at > clock_timestamp() - p_window;

    IF v_last IS NOT NULL THEN
        RETURN QUERY SELECT NULL::BIGINT, NULL::TIMESTAMPTZ,
            ceil(extract(epoch FROM (v_last + p_window - clock_timestamp())))::BIGINT;
        RETURN;
    END IF;

    RETURN QUERY
        INSERT INTO users.reports AS r (reporter_id, target_id, reason, details, room_id)
        VALUES (p_reporter_id, p_target_id, p_reason, p_details, p_room_id)
        RETURNING r.id, r.created_at, NULL::BIGINT;
END;
$$;
