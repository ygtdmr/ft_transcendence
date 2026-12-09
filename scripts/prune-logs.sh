#!/bin/sh
# Keeps the operational logs of the stack inside the approved age limit: at most 14 days.
#
# Docker's json-file driver rotates a log by size, never by age, and a log belongs to its container.
# The services keep no state in the container (data lives in volumes), so a service container that
# has lived longer than LOG_MAX_AGE_DAYS is recreated, and its log goes with it. Run daily, that keeps
# every log under LOG_MAX_AGE_DAYS + one day, so the default of 13 days holds the 14-day limit.
#
#   scripts/prune-logs.sh --dry-run   say which containers are too old, change nothing
#   scripts/prune-logs.sh             recreate them, then wait until the stack is ready
#
# Nothing schedules it: run it from cron or a systemd timer (docs/LOGGING.md has an example).
# It covers the ingress and the seven services, whose stdout is the operational log. PostgreSQL and
# RabbitMQ are infrastructure; their logs stay bounded by size only.
set -eu

cd "$(dirname "$0")/.."
compose=${COMPOSE:-docker compose}
max_days=${LOG_MAX_AGE_DAYS:-13}
services="ingress web-bff auth-service user-service stats-service game-session game-gateway notification-gateway status-service backup"
dry_run=0
[ "${1:-}" = "--dry-run" ] && dry_run=1

# epoch <timestamp as docker prints it, UTC>: seconds since 1970, on GNU and BSD date alike.
epoch() {
	ts=${1%%.*}
	ts=${ts%Z}
	date -u -d "${ts}Z" +%s 2>/dev/null || TZ=UTC date -j -f '%Y-%m-%dT%H:%M:%S' "$ts" +%s
}

now=$(date +%s)
limit=$((max_days * 86400))
stale=""
printf '%-22s %-12s %s\n' service "age" "(limit ${max_days} days)"
for service in $services; do
	id=$($compose ps -q "$service" 2>/dev/null || true)
	[ -n "$id" ] || continue
	age=$((now - $(epoch "$(docker inspect -f '{{.Created}}' "$id")")))
	verdict=ok
	if [ "$age" -ge "$limit" ]; then
		verdict="TOO OLD"
		stale="$stale $service"
	fi
	printf '%-22s %3dd %2dh     %s\n' "$service" $((age / 86400)) $((age % 86400 / 3600)) "$verdict"
done

if [ -z "$stale" ]; then
	echo "every log is inside the limit"
	exit 0
fi
if [ "$dry_run" = 1 ]; then
	echo "would recreate:$stale"
	exit 0
fi

echo "recreating:$stale"
# --no-deps: only these containers; their data is in volumes and each answers /readyz again within seconds.
# shellcheck disable=SC2086
$compose up -d --force-recreate --no-deps $stale
COMPOSE="$compose" sh scripts/wait-ready.sh
echo "done: the old logs of$stale are gone with their containers"
