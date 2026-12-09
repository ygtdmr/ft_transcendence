#!/bin/sh
# Disaster recovery: rebuilds PostgreSQL and the avatar files from a backup.
#
#   scripts/restore.sh            restore the newest complete backup
#   scripts/restore.sh <name>     restore that backup (make backups lists them)
#
# DESTRUCTIVE. The PostgreSQL volume is deleted and created again, so everything
# written after the backup is lost. FORCE=1 skips the question (scripts/dr-drill.sh).
# START=0 leaves the services stopped afterwards (the drill compares the data first).
#
# The procedure, and why each step is there, is in docs/DISASTER-RECOVERY.md.
set -eu

cd "$(dirname "$0")/.."
compose=${COMPOSE:-docker compose}
project=${PROJECT:-ft-transcendence}
writers="auth-service user-service stats-service game-session"

say() { printf '\n== %s\n' "$*"; }
in_backup() { $compose run --rm --no-deps -T backup "$@"; }

started=$(date +%s)

# --- 1. Choose and check the backup before anything is destroyed -------------------
name=${1:-$(in_backup list | head -n 1)}
if [ -z "$name" ]; then
	echo "restore: no complete backup in the backups volume (make backup takes one)" >&2
	exit 1
fi
say "checking backup $name"
in_backup verify "$name"

if [ "${FORCE:-0}" != "1" ]; then
	printf '\nThis DELETES the PostgreSQL volume and the avatar files, and loads backup %s.\n' "$name"
	printf 'Everything written after that backup is lost. Type the backup name to continue: '
	read -r answer
	[ "$answer" = "$name" ] || { echo "restore: cancelled"; exit 1; }
fi

# --- 2. Stop everything that writes, and the backup job ----------------------------
say "stopping the services that write to PostgreSQL, and the backup job"
# shellcheck disable=SC2086
$compose stop $writers backup >/dev/null

# --- 3. A fresh PostgreSQL: its init script recreates the roles and databases ------
say "replacing the PostgreSQL volume"
$compose rm -sf postgres >/dev/null
docker volume rm "${project}_postgres-data" >/dev/null
$compose up -d postgres >/dev/null 2>&1
until [ "$(docker inspect -f '{{.State.Health.Status}}' "${project}-postgres-1" 2>/dev/null)" = healthy ]; do
	sleep 1
done

# --- 4. Load the dumps (one transaction per database) -----------------------------
say "restoring the databases"
in_backup restore-db "$name"

# --- 5. Avatar files, written as User Service's own user -------------------------
say "restoring the avatar files"
image=$(docker inspect -f '{{.Config.Image}}' "${project}-backup-1")
docker run --rm --network none --read-only --cap-drop ALL --security-opt no-new-privileges:true \
	--user 65532:65532 \
	-v "${project}_backups:/backups:ro" -v "${project}_user-avatars:/avatars" \
	"$image" restore-avatars "$name"

# --- 6. Bring the stack back --------------------------------------------------------
if [ "${START:-1}" = "1" ]; then
	say "starting the stack"
	$compose up -d >/dev/null 2>&1
	COMPOSE="$compose" sh scripts/wait-ready.sh
fi
say "restored $name in $(($(date +%s) - started)) s"
