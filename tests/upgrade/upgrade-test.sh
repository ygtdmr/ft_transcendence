#!/usr/bin/env bash
# Upgrade test (issue #190, "repeat startup and upgrade preserve data").
#
# For each service that owns a database it brings a database to an OLD migration version, writes
# real rows with that version's schema, applies every newer migration with the same engine and
# files the stack uses (golang-migrate), and checks that the rows are still there, that the
# migrations' documented effects happened to them, that the final version is the newest file and
# not dirty, and that a second `up` changes nothing.
#
#   Auth, Game Session   migrate/migrate:v4.19.1, as the compose auth-migrate and game-migrate do
#   User, Stats          the same SQL files and engine; the services apply them from their embedded
#                        copy at start (MIGRATE_ON_START)
#
# It runs against its own throwaway PostgreSQL on a private Docker network, so it never touches the
# stack's data. Run with `make upgrade-test`; it needs Docker and nothing else.
#
# Not covered: a database created by an older BUILD of a service (only the migration files at this
# commit are used), and data written by the services' own code at the old version (the seed rows are
# written by hand, to the schema that version defines).
set -u

cd "$(dirname "$0")/../.."
PG_IMAGE=postgres:17.11-alpine
MIGRATE_IMAGE=migrate/migrate:v4.19.1
NET=upg-net-$$
PG=upg-pg-$$
PASS=0
FAIL=0

ok() { PASS=$((PASS + 1)); printf '  ok    %s\n' "$1"; }
bad() { FAIL=$((FAIL + 1)); printf '  FAIL  %s\n' "$1"; [ -n "${2:-}" ] && printf '        %s\n' "$2"; }
check() { if [ "$2" = "$3" ]; then ok "$1"; else bad "$1" "want [$2], got [$3]"; fi; }
section() { printf '\n%s\n' "$1"; }

# within <seconds> <command...>: a docker call that hangs must fail the run, not stall it.
within() {
	secs=$1
	shift
	if command -v timeout >/dev/null 2>&1; then
		timeout "$secs" "$@"
	elif command -v perl >/dev/null 2>&1; then
		perl -e 'alarm shift; exec @ARGV' "$secs" "$@"
	else
		"$@"
	fi
}

cleanup() {
	docker rm -f "$PG" >/dev/null 2>&1
	docker network rm "$NET" >/dev/null 2>&1
}
trap cleanup EXIT

# sql <database> <statement>: prints the result as bare values; a statement that fails is an empty result.
sql() { within 60 docker exec -i "$PG" psql -qtAX -v ON_ERROR_STOP=1 -U svc -d "$1" -c "$2" 2>/dev/null; }
# seed <database>: reads SQL from stdin and fails loudly.
seed() { within 60 docker exec -i "$PG" psql -q -v ON_ERROR_STOP=1 -U svc -d "$1" >/dev/null; }
# migrate <service directory> <database> <migrate arguments...>
migrate() {
	dir=$1
	db=$2
	shift 2
	within 120 docker run --rm --network "$NET" -v "$PWD/backend/$dir/migrations:/migrations:ro" "$MIGRATE_IMAGE" \
		-path /migrations -database "postgres://svc:itest-pass@$PG:5432/$db?sslmode=disable" "$@" 2>&1
}
latest() { # the newest migration version in a service's directory
	ls "backend/$1/migrations/"*.up.sql | sed -E 's#.*/0*([0-9]+)_.*#\1#' | sort -n | tail -1
}
version() { sql "$1" "SELECT version || ':' || dirty FROM schema_migrations"; }

# phase <label> <dir> <db> <old version> <newest>: go to an old version and report that it is there.
at_version() { # at_version <dir> <db> <version>
	out=$(migrate "$1" "$2" goto "$3") || { bad "$1: could not migrate to version $3" "$out"; return 1; }
	check "$1: the database is at version $3, clean" "$3:false" "$(version "$2")"
}
upgrade() { # upgrade <dir> <db>: apply everything newer, then prove a repeat is a no-op
	newest=$(latest "$1")
	out=$(migrate "$1" "$2" up) || { bad "$1: upgrading to version $newest failed" "$out"; return 1; }
	check "$1: upgraded to the newest version $newest, clean" "$newest:false" "$(version "$2")"
	again=$(migrate "$1" "$2" up)
	case "$again" in *"no change"*) ok "$1: a second up changes nothing" ;; *) bad "$1: a second up changes nothing" "$again" ;; esac
}

# --- Throwaway database --------------------------------------------------------------------------
section "Starting a throwaway PostgreSQL 17.11 on a private network"
docker network create "$NET" >/dev/null || { echo "cannot create a Docker network"; exit 2; }
docker run -d --name "$PG" --network "$NET" -e POSTGRES_USER=svc -e POSTGRES_PASSWORD=itest-pass \
	-e POSTGRES_DB=postgres "$PG_IMAGE" >/dev/null || { echo "cannot start PostgreSQL"; exit 2; }
i=0
# The image starts a temporary server to initialise itself, stops it, then starts the real one, and
# pg_isready already answers during the temporary one: wait for the second "ready" line.
until [ "$(docker logs "$PG" 2>&1 | grep -c 'database system is ready to accept connections')" -ge 2 ] &&
	within 10 docker exec "$PG" pg_isready -U svc -d postgres -q 2>/dev/null; do
	i=$((i + 1))
	[ "$i" -lt 60 ] || { echo "PostgreSQL did not become ready"; exit 2; }
	sleep 1
done
for db in auth user stats game; do sql postgres "CREATE DATABASE \"$db\"" >/dev/null || { echo "cannot create $db"; exit 2; }; done
sql user "CREATE SCHEMA users" >/dev/null
sql stats "CREATE SCHEMA stats" >/dev/null
ok "PostgreSQL is up with one database per service"

# ==================================================================================================
section "Auth Service (first release schema, version 1, to the newest)"
at_version auth-service auth 1 && {
	seed auth <<'SQL'
INSERT INTO users (email, username, password_hash) VALUES
  ('upg1@example.com', 'upg_one', '$argon2id$v=19$m=65536,t=3,p=2$c2FsdHNhbHQ$aGFzaGhhc2g'),
  ('upg2@example.com', 'upg_two', '$argon2id$v=19$m=65536,t=3,p=2$c2FsdHNhbHQ$aGFzaGhhc2gy');
INSERT INTO sessions (id, user_id)
  SELECT '11111111-1111-4111-8111-111111111111', id FROM users WHERE username = 'upg_one';
INSERT INTO refresh_tokens (id, session_id, token_hash, expires_at)
  VALUES ('22222222-2222-4222-8222-222222222222', '11111111-1111-4111-8111-111111111111',
          'upg-token-hash', now() + interval '1 day');
SQL
	upgrade auth-service auth
	check "accounts keep their e-mail and username, in order" "upg1@example.com:upg_one,upg2@example.com:upg_two" \
		"$(sql auth "SELECT string_agg(email || ':' || username, ',' ORDER BY id) FROM users")"
	check "password hashes are untouched" "2" "$(sql auth "SELECT count(*) FROM users WHERE password_hash LIKE '\$argon2id\$%'")"
	check "every existing account became ACTIVE (the status column's default)" "ACTIVE" \
		"$(sql auth "SELECT string_agg(DISTINCT status, ',') FROM users")"
	check "the session survives, not revoked" "1" "$(sql auth "SELECT count(*) FROM sessions WHERE revoked_at IS NULL")"
	check "the refresh token survives and is still usable" "upg-token-hash" \
		"$(sql auth "SELECT token_hash FROM refresh_tokens WHERE rotated_at IS NULL AND revoked_at IS NULL")"
	sql auth "INSERT INTO users (email, username, password_hash) VALUES ('upg3@example.com', 'UPG_ONE', 'x')" >/dev/null
	check "migration 8's effect holds: the same username is no longer unique in Auth" "3" "$(sql auth "SELECT count(*) FROM users")"
}

# ==================================================================================================
section "User Service (profiles at version 2, operations and outbox at version 5, to the newest)"
at_version user-service user 2 && {
	seed user <<'SQL'
INSERT INTO users.profiles (user_id, username) VALUES (1, 'upg_one'), (2, 'upg_two');
SQL
	at_version user-service user 5 && {
		seed user <<'SQL'
INSERT INTO users.provisioning_operations (operation_id, user_id) VALUES ('33333333-3333-4333-8333-333333333333', 1);
INSERT INTO users.deletion_operations (operation_id, user_id, state, attempts)
  VALUES ('44444444-4444-4444-8444-444444444444', 2, 'in_progress', 1);
INSERT INTO users.outbox (aggregate_type, aggregate_id, event_type, payload) VALUES
  ('profile', '1', 'user.profile.updated', '{"user_id": 1}'),
  ('friendship', '1:2', 'friend.removed', '{"user_low": 1, "user_high": 2}');
SQL
		upgrade user-service user
		check "profiles keep their ids and usernames" "1:upg_one,2:upg_two" \
			"$(sql user "SELECT string_agg(user_id || ':' || username, ',' ORDER BY user_id) FROM users.profiles")"
		check "migration 6 backfilled the fingerprint of the existing provisioning operation" "t" \
			"$(sql user "SELECT payload_fingerprint = repeat('0', 64) FROM users.provisioning_operations")"
		check "the deletion operation keeps its state and attempts, and has a next attempt (migration 8)" "in_progress:1:true" \
			"$(sql user "SELECT state || ':' || attempts || ':' || (next_attempt_at IS NOT NULL) FROM users.deletion_operations")"
		check "outbox rows keep their order and are still unpublished" "user.profile.updated,friend.removed:2" \
			"$(sql user "SELECT string_agg(event_type, ',' ORDER BY id) || ':' || count(*) FILTER (WHERE published_at IS NULL) FROM users.outbox")"
		check "each outbox row got its own event_id (migration 7)" "2" "$(sql user "SELECT count(DISTINCT event_id) FROM users.outbox")"
	}
}

# ==================================================================================================
section "Stats Service (first release schema, version 1, to the newest)"
at_version stats-service stats 1 && {
	seed stats <<'SQL'
INSERT INTO stats.matches (game_id, room_id, winner, loser, end_reason, score_red, score_blue, started_at, finished_at)
  VALUES (1, 10, 'RED', 'BLUE', 'ALL_TEAM_CARDS_REVEALED', 9, 4, now() - interval '1 hour', now());
INSERT INTO stats.match_participants (game_id, user_id, username, team, role)
  VALUES (1, 100, 'upg_one', 'RED', 'SPYMASTER'), (1, 101, 'upg_two', 'BLUE', 'OPERATIVE');
INSERT INTO stats.user_stats (user_id, wins, losses) VALUES (100, 1, 0), (101, 0, 1);
SQL
	upgrade stats-service stats
	check "the match keeps its result" "RED:9:4" "$(sql stats "SELECT winner || ':' || score_red || ':' || score_blue FROM stats.matches WHERE game_id = 1")"
	check "both participants keep their user ids, team and role (migration 3 changed the key)" "100:RED:SPYMASTER,101:BLUE:OPERATIVE" \
		"$(sql stats "SELECT string_agg(user_id || ':' || team || ':' || role, ',' ORDER BY user_id) FROM stats.match_participants")"
	check "counters keep their values and gained a zero penalty column (migration 2)" "100:1:0:0,101:0:1:0" \
		"$(sql stats "SELECT string_agg(user_id || ':' || wins || ':' || losses || ':' || penalty_points, ',' ORDER BY user_id) FROM stats.user_stats")"
	sql stats "INSERT INTO stats.match_participants (game_id, user_id, username, team, role) VALUES (1, NULL, 'deleted', 'RED', 'OPERATIVE')" >/dev/null
	check "migration 3's effect holds: a participant can be anonymised (user id NULL)" "3" "$(sql stats "SELECT count(*) FROM stats.match_participants")"
	check "the account-cleanup table exists (migration 3)" "t" "$(sql stats "SELECT to_regclass('stats.deleted_users') IS NOT NULL")"
}

# ==================================================================================================
section "Game Session (first release schema, version 3, to the newest)"
at_version game-session game 3 && {
	seed game <<'SQL'
INSERT INTO rooms (room_code, status, max_players, host_user_id) VALUES ('UPG001', 'WAITING', 8, 1);
INSERT INTO room_members (room_id, user_id, username)
  SELECT room_id, 1, 'upg_one' FROM rooms WHERE room_code = 'UPG001';
SQL
	upgrade game-session game
	check "the room keeps its code, status, capacity and host" "UPG001:WAITING:8:1" \
		"$(sql game "SELECT room_code || ':' || status || ':' || max_players || ':' || host_user_id FROM rooms")"
	check "the room has no last game yet (the column migration 4 added)" "t" "$(sql game "SELECT last_game_id IS NULL FROM rooms")"
	check "the member keeps their seat" "1:upg_one:IN_LOBBY" "$(sql game "SELECT user_id || ':' || username || ':' || state FROM room_members")"
	check "the games, outbox, ledger and cleanup tables exist" "true:true:true:true" \
		"$(sql game "SELECT (to_regclass('games') IS NOT NULL) || ':' || (to_regclass('outbox_events') IS NOT NULL) || ':' || (to_regclass('command_ledger') IS NOT NULL) || ':' || (to_regclass('account_cleanups') IS NOT NULL)")"
}

printf '\n%d passed, %d failed\n' "$PASS" "$FAIL"
[ "$FAIL" = 0 ]
