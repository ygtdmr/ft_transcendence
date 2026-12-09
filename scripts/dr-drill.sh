#!/bin/sh
# Disaster-recovery drill on the running stack: proves that a backup brings every
# row and every avatar file back after the database volume is lost.
#
#   1. stop the services that write, so nothing changes during the drill
#   2. take a backup and record a fingerprint: a hash of every table's rows in
#      every service database, and a hash of every avatar file
#   3. delete the PostgreSQL volume and restore the backup (scripts/restore.sh)
#   4. fingerprint again and compare, then start the stack and wait until ready
#
# It exits non-zero on any difference. The status page shows the outage while
# the drill runs and the stack as operational at the end.
set -eu

cd "$(dirname "$0")/.."
compose=${COMPOSE:-docker compose}
project=${PROJECT:-ft-transcendence}
writers="auth-service user-service stats-service game-session"
databases="auth users stats gamesession"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

say() { printf '\n== %s\n' "$*"; }

# Every base table of each database, with its row count and an order-independent
# hash of its rows. Read over the container's local socket as the superuser.
fingerprint_db() {
	for db in $databases; do
		$compose exec -T postgres psql -U postgres -d "$db" -tA -F ' ' -c "
			SELECT '$db.' || table_name,
			       (xpath('/row/n/text()', query_to_xml(format('SELECT count(*) AS n FROM %I.%I', table_schema, table_name), false, true, '')))[1]::text,
			       (xpath('/row/h/text()', query_to_xml(format('SELECT md5(coalesce(string_agg(t::text, %L ORDER BY t::text), %L)) AS h FROM %I.%I t', '|', '', table_schema, table_name), false, true, '')))[1]::text
			FROM information_schema.tables
			WHERE table_schema = 'public' AND table_type = 'BASE TABLE'
			ORDER BY table_name"
	done
}

fingerprint_avatars() {
	image=$(docker inspect -f '{{.Config.Image}}' "${project}-backup-1")
	docker run --rm --network none --read-only --cap-drop ALL --user 65532:65532 --entrypoint sh \
		-v "${project}_user-avatars:/avatars:ro" "$image" \
		-c 'cd /avatars && find . -type f | sort | while read -r f; do sha256sum "$f"; done'
}

fingerprint() {
	fingerprint_db
	echo "--- avatars"
	fingerprint_avatars
}

say "checking that the stack is up"
COMPOSE="$compose" READY_TIMEOUT=30 sh scripts/wait-ready.sh

say "stopping the services that write"
# shellcheck disable=SC2086
$compose stop $writers >/dev/null

say "taking a backup"
$compose exec -T backup backup.sh once
name=$($compose exec -T backup backup.sh list | head -n 1 | tr -d '\r')
echo "backup: $name"

fingerprint >"$work/before"
tables=$(grep -c '^[a-z]*\.' "$work/before" || true)
rows=$(awk '/^[a-z]+\./ {n += $2} END {print n + 0}' "$work/before")
files=$(sed -n '/^--- avatars$/,$p' "$work/before" | grep -c '  ' || true)
echo "fingerprint: $tables tables, $rows rows, $files avatar files"

say "disaster: deleting the PostgreSQL volume and the avatar files, then restoring $name"
restore_started=$(date +%s)
FORCE=1 START=0 COMPOSE="$compose" PROJECT="$project" sh scripts/restore.sh "$name"

say "comparing the restored data with the fingerprint"
fingerprint >"$work/after"
if ! diff -u "$work/before" "$work/after"; then
	echo "DRILL FAILED: the restored data differs from the backup" >&2
	exit 1
fi
echo "identical: $tables tables, $rows rows, $files avatar files"

say "starting the stack"
$compose up -d >/dev/null 2>&1
COMPOSE="$compose" sh scripts/wait-ready.sh
recovery=$(($(date +%s) - restore_started))

say "drill passed"
echo "backup restored:      $name"
echo "data compared:        $tables tables, $rows rows, $files avatar files"
echo "recovery time (RTO):  ${recovery} s from deleting the volume to a ready stack"
