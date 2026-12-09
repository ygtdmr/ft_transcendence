-- User Service no longer offers blocking or reports.
--
-- A friendship that a block suspended is deleted rather than restored: the user
-- who blocked never becomes friends again by this change. Requests a block
-- cancelled stay cancelled. With no blocks left, a friendship row is always an
-- active friendship, so the active flag goes away.

DROP TABLE users.blocks;
DROP FUNCTION users.blocks_apply();
DROP FUNCTION users.blocks_release();

DELETE FROM users.friendships WHERE NOT active;

CREATE OR REPLACE FUNCTION users.friend_requests_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    PERFORM users.lock_user_pair(NEW.requester_id, NEW.addressee_id);
    IF NEW.state = 'pending' AND EXISTS (
        SELECT 1 FROM users.friendships f
        WHERE f.user_low = LEAST(NEW.requester_id, NEW.addressee_id)
          AND f.user_high = GREATEST(NEW.requester_id, NEW.addressee_id)
    ) THEN
        RAISE EXCEPTION 'users % and % are already friends', NEW.requester_id, NEW.addressee_id
            USING ERRCODE = 'check_violation', CONSTRAINT = 'friend_requests_no_active_friendship';
    END IF;
    RETURN NEW;
END;
$$;

-- The pair lock is taken when a friendship appears; it never changes after.
DROP TRIGGER friendships_lock_pair ON users.friendships;
CREATE TRIGGER friendships_lock_pair
    BEFORE INSERT ON users.friendships
    FOR EACH ROW EXECUTE FUNCTION users.friendships_lock_pair();

ALTER TABLE users.friendships DROP COLUMN active;

DROP FUNCTION users.file_report(BIGINT, BIGINT, TEXT, TEXT, BIGINT, INTERVAL);
DROP TABLE users.reports;
