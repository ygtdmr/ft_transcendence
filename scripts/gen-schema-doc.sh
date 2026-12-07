#!/usr/bin/env bash
# Generates docs/SCHEMA.md from the migrations, so the schema document cannot drift from the schema.
#
#   scripts/gen-schema-doc.sh           rewrite docs/SCHEMA.md
#   scripts/gen-schema-doc.sh --check   fail (exit 1) if docs/SCHEMA.md is not what the migrations produce
#
# It applies every migration of Auth, User, Stats and Game Session, with the files and the engine
# (golang-migrate) the stack uses, to a throwaway PostgreSQL on a private Docker network, then reads
# the catalog: tables, columns, primary, unique and foreign keys. The output has no dates and is
# ordered, so the same migrations always give the same bytes. Needs only Docker.
set -u

cd "$(dirname "$0")/.."
PG_IMAGE=postgres:17.12-alpine
MIGRATE_IMAGE=migrate/migrate:v4.19.1
NET=schema-net-$$
PG=schema-pg-$$
OUT=$(mktemp)
SEP=$(printf '\037')
MODE=write
[ "${1:-}" = "--check" ] && MODE=check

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
	rm -f "$OUT"
}
trap cleanup EXIT

die() { echo "gen-schema-doc: $*" >&2; exit 2; }
sql() { within 60 docker exec -i "$PG" psql -qtAX -F "$SEP" -v ON_ERROR_STOP=1 -U svc -d "$1" -c "$2"; } # sql <db> <statement>
migrate_up() { # migrate_up <service directory> <database>
	within 120 docker run --rm --network "$NET" -v "$PWD/backend/$1/migrations:/migrations:ro" "$MIGRATE_IMAGE" \
		-path /migrations -database "postgres://svc:itest-pass@$PG:5432/$2?sslmode=disable" up 2>&1
}

docker network create "$NET" >/dev/null || die "cannot create a Docker network"
docker run -d --name "$PG" --network "$NET" -e POSTGRES_USER=svc -e POSTGRES_PASSWORD=itest-pass \
	-e POSTGRES_DB=postgres "$PG_IMAGE" >/dev/null || die "cannot start PostgreSQL"
i=0
# The image starts a temporary server to initialise itself, stops it, then starts the real one, and
# pg_isready already answers during the temporary one: wait for the second "ready" line.
until [ "$(docker logs "$PG" 2>&1 | grep -c 'database system is ready to accept connections')" -ge 2 ] &&
	within 10 docker exec "$PG" pg_isready -U svc -d postgres -q 2>/dev/null; do
	i=$((i + 1))
	[ "$i" -lt 60 ] || die "PostgreSQL did not become ready"
	sleep 1
done

for db in auth userdb statsdb gamedb; do sql postgres "CREATE DATABASE \"$db\"" >/dev/null || die "cannot create $db"; done

# describe <title> <service directory> <role and database as the stack names them> <database used here> <schema>
describe() {
	title=$1 dir=$2 role=$3 db=$4 schema=$5
	[ "$schema" = public ] || sql "$db" "CREATE SCHEMA $schema" >/dev/null
	out=$(migrate_up "$dir" "$db") || die "migrating $dir failed: $out"
	count=$(ls "backend/$dir/migrations/"*.up.sql | wc -l | tr -d ' ')
	newest=$(ls "backend/$dir/migrations/"*.up.sql | sed -E 's#.*/([0-9]+)_.*#\1#' | sort | tail -1)
	outside=$(sql "$db" "SELECT count(*) FROM pg_constraint k JOIN pg_class t ON t.oid = k.confrelid JOIN pg_namespace n ON n.oid = t.relnamespace WHERE k.contype = 'f' AND k.connamespace = '$schema'::regnamespace AND n.nspname <> '$schema'")
	{
		printf '\n## %s\n\n' "$title"
		printf 'Database `%s`, owned by the login role `%s`; schema `%s`; %s migrations in `backend/%s/migrations` (newest %s). Foreign keys that leave this service'"'"'s schema: **%s**.\n' \
			"$role" "$role" "$schema" "$count" "$dir" "$newest" "$outside"
	} >>"$OUT"
	for table in $(sql "$db" "SELECT c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = '$schema' AND c.relkind IN ('r', 'p') AND c.relname <> 'schema_migrations' ORDER BY 1"); do
		{
			printf '\n### `%s`\n\n| Column | Type | Null | Default |\n| --- | --- | --- | --- |\n' "$table"
			sql "$db" "SELECT a.attname, format_type(a.atttypid, a.atttypmod), CASE WHEN a.attnotnull THEN 'no' ELSE 'yes' END, CASE a.attidentity WHEN 'a' THEN 'identity (always)' WHEN 'd' THEN 'identity (by default)' ELSE COALESCE(pg_get_expr(d.adbin, d.adrelid), '') END FROM pg_attribute a JOIN pg_class c ON c.oid = a.attrelid JOIN pg_namespace n ON n.oid = c.relnamespace LEFT JOIN pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum WHERE n.nspname = '$schema' AND c.relname = '$table' AND a.attnum > 0 AND NOT a.attisdropped ORDER BY a.attnum" |
				awk -F "$SEP" '{ d = $4; gsub(/\|/, "\\|", d); printf "| `%s` | %s | %s | %s |\n", $1, $2, $3, (d == "" ? "" : "`" d "`") }'
			keys=$(sql "$db" "SELECT pg_get_constraintdef(k.oid) FROM pg_constraint k WHERE k.conrelid = '$schema.$table'::regclass AND k.contype IN ('p', 'u', 'f') ORDER BY CASE k.contype WHEN 'p' THEN 1 WHEN 'u' THEN 2 ELSE 3 END, k.conname")
			uniq=$(sql "$db" "SELECT indexdef FROM pg_indexes WHERE schemaname = '$schema' AND tablename = '$table' AND indexdef LIKE 'CREATE UNIQUE INDEX%' AND indexname NOT IN (SELECT conname FROM pg_constraint WHERE conrelid = '$schema.$table'::regclass AND contype IN ('p', 'u')) ORDER BY indexname")
			if [ -n "$keys$uniq" ]; then
				printf '\nKeys and relations:\n\n'
				printf '%s\n' "$keys" | sed '/^$/d; s/^/- `/; s/$/`/'
				printf '%s\n' "$uniq" | sed '/^$/d; s/^/- `/; s/$/`/'
			fi
		} >>"$OUT"
	done
}

{
	printf '# Database schema\n\n'
	printf 'Generated by `scripts/gen-schema-doc.sh` from the migrations; do not edit it by hand. `make schema-doc` rewrites it and\n'
	printf '`make schema-doc-check` fails when it is stale. It describes the schema as the migrations leave it.\n\n'
	printf 'Every service owns one database and one login role (`deploy/postgres/init-databases.sh`), and the role is refused on every\n'
	printf 'other database, so no foreign key can span services; each section below counts the foreign keys that leave its own schema.\n'
	printf 'Services refer to other services'"'"' data by id only (a user id, a room id), never by key.\n'
} >"$OUT"

describe "Auth Service" auth-service auth auth public
describe "User Service" user-service users userdb users
describe "Stats Service" stats-service stats statsdb stats
describe "Game Session" game-session gamesession gamedb public

if [ "$MODE" = check ]; then
	if diff -u docs/SCHEMA.md "$OUT" >/dev/null 2>&1; then
		echo "docs/SCHEMA.md is current"
		exit 0
	fi
	diff -u docs/SCHEMA.md "$OUT" | head -40
	echo "docs/SCHEMA.md is stale: run make schema-doc" >&2
	exit 1
fi
cp "$OUT" docs/SCHEMA.md
echo "wrote docs/SCHEMA.md ($(wc -l <docs/SCHEMA.md | tr -d ' ') lines)"
