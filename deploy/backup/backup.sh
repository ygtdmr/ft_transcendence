#!/bin/sh
# The backup job of the stack (the `backup` service in docker-compose.yml).
#
#   backup.sh            take a backup now, then one every BACKUP_INTERVAL seconds
#   backup.sh once       take one backup and exit (make backup, scripts/dr-drill.sh)
#   backup.sh list       print the complete backups, newest first
#   backup.sh verify N   check backup N: every checksum, and every dump readable
#   backup.sh restore-db N        load backup N's dumps into empty databases
#   backup.sh restore-avatars N   replace the avatar files with backup N's
# The two restore commands are steps of scripts/restore.sh, which prepares the
# empty databases and the writable avatar volume first; never run them alone.
#
# One backup is one directory in the backups volume, named after its UTC start
# time (20261209T020000Z):
#   <database>.dump      pg_dump custom-format archive of each service database
#   avatars.tar.gz       the uploaded avatar files
#   SHA256SUMS           a checksum of each file above
#   MANIFEST             written last: when, what, which PostgreSQL version
# It is written as <name>.partial and renamed once every file is written and
# checked, so a directory without a MANIFEST is never a backup. The status page
# reads the same volume (read-only) and reports the newest backup's age.
#
# Roles and their passwords are not dumped: deploy/postgres/init-databases.sh
# creates them from secrets/ on a fresh volume, which is what the restore relies
# on (docs/DISASTER-RECOVERY.md). Keep a copy of secrets/ with the backups.
set -eu
umask 077

BACKUP_DIR=${BACKUP_DIR:-/backups}
AVATAR_DIR=${AVATAR_DIR:-/avatars}
DATABASES=${BACKUP_DATABASES:-auth users stats gamesession}
INTERVAL=${BACKUP_INTERVAL:-86400}
RETENTION_DAYS=${BACKUP_RETENTION_DAYS:-7}
KEEP_MIN=${BACKUP_KEEP_MIN:-3}
export PGHOST="${PGHOST:-postgres}"
export PGUSER="${PGUSER:-postgres}"
# The password is read from the mounted secret, never passed as a variable that
# `docker inspect` would show.
if [ -n "${PGPASSWORD_FILE:-}" ]; then
	PGPASSWORD=$(cat "$PGPASSWORD_FILE")
	export PGPASSWORD
fi

log() { # log <level> <event> [key=value ...]: one JSON line, like the services
	level=$1 event=$2
	shift 2
	fields=""
	for pair in "$@"; do
		fields="$fields,\"${pair%%=*}\":\"${pair#*=}\""
	done
	printf '{"time":"%s","level":"%s","msg":"%s","service":"backup"%s}\n' \
		"$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$level" "$event" "$fields"
}

complete_backups() { # newest first
	for dir in "$BACKUP_DIR"/*; do
		name=${dir##*/}
		case "$name" in
		[0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9]T[0-9][0-9][0-9][0-9][0-9][0-9]Z)
			[ -f "$dir/MANIFEST" ] && echo "$name" ;;
		esac
	done | sort -r
}

verify() { # verify <name>: checksums, then every dump is a readable archive
	dir="$BACKUP_DIR/$1"
	[ -f "$dir/MANIFEST" ] || { log ERROR backup_not_found name="$1"; return 1; }
	(cd "$dir" && sha256sum -c -s SHA256SUMS) || { log ERROR backup_checksum_failed name="$1"; return 1; }
	for db in $DATABASES; do
		pg_restore --list "$dir/$db.dump" >/dev/null || { log ERROR backup_dump_unreadable name="$1" database="$db"; return 1; }
	done
	gzip -t "$dir/avatars.tar.gz" || { log ERROR backup_avatars_unreadable name="$1"; return 1; }
	log INFO backup_verified name="$1"
}

take_backup() {
	name=$(date -u +%Y%m%dT%H%M%SZ)
	work="$BACKUP_DIR/$name.partial"
	rm -rf "$BACKUP_DIR"/*.partial
	# The directory is listable by the status page (another user); the files are not readable by it.
	mkdir -m 0755 "$work"
	started=$(date +%s)

	for db in $DATABASES; do
		# Custom format: compressed, restorable table by table, and readable by pg_restore --list.
		if ! pg_dump --format=custom --dbname="$db" --file="$work/$db.dump"; then
			log ERROR backup_dump_failed database="$db"
			rm -rf "$work"
			return 1
		fi
		if ! pg_restore --list "$work/$db.dump" >/dev/null; then
			log ERROR backup_dump_unreadable database="$db"
			rm -rf "$work"
			return 1
		fi
	done

	# The avatar files belong to User Service's user; this job reads them as a member of its group.
	if ! tar -czf "$work/avatars.tar.gz" -C "$AVATAR_DIR" . || ! gzip -t "$work/avatars.tar.gz"; then
		log ERROR backup_avatars_failed
		rm -rf "$work"
		return 1
	fi
	# The restore extracts it as User Service's user, which reads it through the group.
	chmod 0640 "$work/avatars.tar.gz"

	(cd "$work" && sha256sum -- *.dump avatars.tar.gz >SHA256SUMS)
	{
		echo "created_at=$(date -u +%Y-%m-%dT%H:%M:%SZ)"
		echo "databases=$DATABASES"
		echo "postgres_server=$(psql -d postgres -tAc 'show server_version')"
		echo "pg_dump=$(pg_dump --version)"
	} >"$work/MANIFEST.tmp"
	mv "$work/MANIFEST.tmp" "$work/MANIFEST"
	mv "$work" "$BACKUP_DIR/$name"

	size=$(du -sk "$BACKUP_DIR/$name" | cut -f1)
	log INFO backup_written name="$name" size_kib="$size" seconds="$(($(date +%s) - started))"
	prune
}

prune() {
	# Delete what is older than the retention, but always keep the newest KEEP_MIN.
	# Compared as numbers: the name's digits, YYYYMMDDHHMMSS.
	cutoff=$(date -u -d "@$(($(date +%s) - RETENTION_DAYS * 86400))" +%Y%m%d%H%M%S)
	complete_backups | tail -n +"$((KEEP_MIN + 1))" | while read -r old; do
		if [ "$(printf '%s' "$old" | tr -d 'TZ')" -lt "$cutoff" ]; then
			rm -rf "${BACKUP_DIR:?}/$old"
			log INFO backup_pruned name="$old"
		fi
	done
}

restore_db() { # restore_db <name>: into the empty databases a fresh volume's init script created
	dir="$BACKUP_DIR/$1"
	verify "$1"
	for db in $DATABASES; do
		# One transaction per database: a failure leaves it empty, never half restored.
		if ! pg_restore --dbname="$db" --exit-on-error --single-transaction "$dir/$db.dump"; then
			log ERROR restore_failed database="$db"
			return 1
		fi
		log INFO database_restored name="$1" database="$db"
	done
}

restore_avatars() { # restore_avatars <name>: run as User Service's user, with the volume writable
	archive="$BACKUP_DIR/$1/avatars.tar.gz"
	[ -f "$archive" ] || { log ERROR backup_not_found name="$1"; return 1; }
	find "$AVATAR_DIR" -mindepth 1 -delete
	# The files come back as User Service wrote them: owner-writable, group-readable.
	umask 027
	tar -xzf "$archive" -C "$AVATAR_DIR"
	log INFO avatars_restored name="$1" files="$(find "$AVATAR_DIR" -type f | wc -l | tr -d ' ')"
}

locked() { # locked <command...>: one backup at a time, also across `docker compose exec`
	exec 9>"$BACKUP_DIR/.lock"
	# BusyBox flock has no timeout: a second run waits for the first to finish.
	flock -x 9
	"$@"
}

case "${1:-loop}" in
once)
	locked take_backup
	;;
list)
	complete_backups
	;;
verify)
	[ -n "${2:-}" ] || { echo "usage: backup.sh verify <name>" >&2; exit 2; }
	verify "$2"
	;;
restore-db)
	[ -n "${2:-}" ] || { echo "usage: backup.sh restore-db <name>" >&2; exit 2; }
	restore_db "$2"
	;;
restore-avatars)
	[ -n "${2:-}" ] || { echo "usage: backup.sh restore-avatars <name>" >&2; exit 2; }
	restore_avatars "$2"
	;;
loop)
	log INFO backup_job_started interval_seconds="$INTERVAL" retention_days="$RETENTION_DAYS" keep_min="$KEEP_MIN"
	until pg_isready -q -d postgres; do sleep 2; done
	while :; do
		# A failed run is logged and retried at the next interval; the job never stops.
		(locked take_backup) || log ERROR backup_failed
		sleep "$INTERVAL"
	done
	;;
*)
	echo "usage: backup.sh [loop|once|list|verify <name>|restore-db <name>|restore-avatars <name>]" >&2
	exit 2
	;;
esac
