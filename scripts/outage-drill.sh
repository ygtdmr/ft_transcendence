#!/bin/sh
# Proves, on the running stack, that the services survive their dependencies going away
# and shut down gracefully (issues #199, #85):
#
#   1. PostgreSQL stops: the services that need it report not ready, a logged-in request
#      answers 503 SERVICE_UNAVAILABLE, the others stay ready; when it is back everything
#      is ready again and the same session works, with no service restarted.
#   2. RabbitMQ stops: every service stays ready (the event consumers do not gate
#      readiness); when it is back every consumer reconnects by itself, with no service
#      restarted.
#   3. Every service is stopped and started, one at a time: each one exits 0 (it handled
#      SIGTERM within the grace period, not killed), and the session and the profile are
#      still there afterwards.
#
# It registers one user (one of Auth's per-address registrations). PostgreSQL and RabbitMQ
# are started again on exit whatever happens, and the probe container is removed.
set -eu

compose=${COMPOSE:-docker compose}
project=${PROJECT:-ft-transcendence}
base=${BASE:-https://localhost:${INGRESS_PORT:-8443}}
image=curlimages/curl:8.12.1
probe=${project}-outage-probe
apps="auth-service web-bff user-service stats-service game-session game-gateway notification-gateway"
needs_db="auth-service user-service stats-service game-session"
no_db="web-bff game-gateway notification-gateway"

passed=0
failed=0
ok() { echo "  ok    $1"; passed=$((passed + 1)); }
bad() { echo "  FAIL  $1"; failed=$((failed + 1)); }
check() { # check <description> <got> <want>
	if [ "$2" = "$3" ]; then ok "$1"; else bad "$1 (got $2, want $3)"; fi
}

cleanup() {
	$compose start postgres rabbitmq >/dev/null 2>&1 || true
	docker rm -f "$probe" >/dev/null 2>&1 || true
}
trap cleanup EXIT

# One container on every network a public listener is on, so each /readyz can be asked
# directly (Stats and Game Session are not on the edge network).
docker rm -f "$probe" >/dev/null 2>&1 || true
docker run -d --name "$probe" --network "${project}_edge" "$image" sleep 3600 >/dev/null
docker network connect "${project}_private" "$probe"
docker network connect "${project}_game-rest" "$probe"

host_of() { # the name a service's public listener answers on, from the probe container
	case $1 in
	stats-service) echo stats-service.private ;;
	game-session) echo game-session.rest ;;
	*) echo "$1" ;;
	esac
}
ready() { # ready <service>: the HTTP status of its /readyz
	docker exec "$probe" curl -s -o /dev/null -w '%{http_code}' --max-time 3 "http://$(host_of "$1"):8080/readyz" || true
}
wait_ready() { # wait_ready <service> <want status> <seconds>: the last status seen
	end=$(($(date +%s) + $3))
	while :; do
		got=$(ready "$1")
		if [ "$got" = "$2" ] || [ "$(date +%s)" -ge "$end" ]; then echo "$got"; return; fi
		sleep 1
	done
}
started_at() { # the start time of every service container, one line
	for s in $apps; do printf '%s=%s ' "$s" "$(docker inspect -f '{{.State.StartedAt}}' "${project}-$s-1")"; done
}
session() { # the HTTP status and error code of GET /api/v1/auth/session with the drill's cookie
	body=$(curl -sk --max-time 10 -w '\n%{http_code}' -H "Cookie: ft_session=$cookie" "$base/api/v1/auth/session" || true)
	code=$(printf '%s' "$body" | sed -n 's/.*"code":"\([A-Z_]*\)".*/\1/p' | head -1)
	echo "$(printf '%s' "$body" | tail -1)${code:+ $code}"
}
consumers() { # the broker's consumers: "<named queue>... <n> server-named", sorted
	$compose exec -T rabbitmq timeout 30 rabbitmqctl -q list_consumers queue_name 2>/dev/null |
		awk 'NR > 1 { if ($1 ~ /^amq\.gen-/) gen++; else print $1 } END { print gen + 0 " server-named" }' | sort | tr '\n' ' '
}

# --- A user whose session must outlive everything below -------------------------------------
name=outage_$(date +%s | tail -c 7)$$
cookie=$(curl -sk --max-time 15 -D - -o /dev/null -X POST "$base/api/v1/auth/register" \
	-H 'Content-Type: application/json' \
	-d "{\"username\":\"$name\",\"email\":\"$name@example.com\",\"password\":\"CorrectHorse9!Battery\"}" |
	tr -d '\r' | sed -n 's/^[Ss]et-[Cc]ookie: ft_session=\([^;]*\).*/\1/p')
if [ -z "$cookie" ]; then
	echo "could not register the drill's user (is the stack up, and Auth's registration limit not spent?)"
	exit 1
fi
profile() { curl -sk --max-time 10 -H "Cookie: ft_session=$cookie" "$base/api/v1/users/me" | sed -n 's/.*"username":"\([^"]*\)".*/\1/p'; }

echo "Before:"
for s in $apps; do check "$s is ready" "$(ready "$s")" 200; done
check "the drill's session works" "$(session)" 200

# --- 1. PostgreSQL ---------------------------------------------------------------------------
echo "1. PostgreSQL stops:"
before=$(started_at)
$compose stop postgres >/dev/null 2>&1
for s in $needs_db; do check "$s reports not ready" "$(wait_ready "$s" 503 15)" 503; done
for s in $no_db; do check "$s, which does not use it, stays ready" "$(ready "$s")" 200; done
check "a logged-in request answers 503 SERVICE_UNAVAILABLE, not a 500" "$(session)" "503 SERVICE_UNAVAILABLE"
$compose start postgres >/dev/null 2>&1
echo "   PostgreSQL is back:"
for s in $needs_db; do check "$s is ready again" "$(wait_ready "$s" 200 60)" 200; done
check "the same session works again" "$(session)" 200
check "no service was restarted" "$(started_at)" "$before"

# --- 2. RabbitMQ -----------------------------------------------------------------------------
echo "2. RabbitMQ stops:"
# The consumers connect with backoff after the stack starts: wait until they are all there.
end=$(($(date +%s) + 90))
prev=
while :; do
	want=$(consumers)
	case $want in *stats.game-events*) [ "$want" = "$prev" ] && break ;; esac
	[ "$(date +%s)" -ge "$end" ] && break
	prev=$want
	sleep 3
done
echo "   consumers on the broker: $want"
before=$(started_at)
$compose stop rabbitmq >/dev/null 2>&1
sleep 5
for s in $apps; do check "$s stays ready" "$(ready "$s")" 200; done
check "a logged-in request still works" "$(session)" 200
$compose start rabbitmq >/dev/null 2>&1
echo "   RabbitMQ is back:"
# The consumers back off up to 30 s between attempts, and the broker imports its
# definitions and accounts after it starts.
end=$(($(date +%s) + 120))
while [ "$(consumers)" != "$want" ] && [ "$(date +%s)" -lt "$end" ]; do sleep 3; done
check "every consumer reconnected by itself" "$(consumers)" "$want"
check "no service was restarted" "$(started_at)" "$before"

# --- 3. Graceful shutdown --------------------------------------------------------------------
echo "3. Every service stops and starts, one at a time:"
for s in $apps; do
	$compose stop "$s" >/dev/null 2>&1
	check "$s exits 0 when stopped (it shut down by itself, it was not killed)" \
		"$(docker inspect -f '{{.State.ExitCode}}' "${project}-$s-1")" 0
	$compose start "$s" >/dev/null 2>&1
done
COMPOSE="$compose" sh scripts/wait-ready.sh >/dev/null
check "the session survives every service restarting" "$(session)" 200
check "the profile is still there" "$(profile)" "$name"

echo "$passed passed, $failed failed"
[ "$failed" -eq 0 ] && echo "outage drill passed" || { echo "outage drill FAILED"; exit 1; }
