-- User Service stores usernames in lowercase. Uniqueness already ignored
-- letter case, so lowering the existing names cannot make two of them equal.
UPDATE users.profiles SET username = lower(username) WHERE username <> lower(username);
