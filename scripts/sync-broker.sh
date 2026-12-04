#!/bin/sh
# Brings the running broker up to date with deploy/rabbitmq/ and checks that it is
# (issue #190). `make up` runs it after starting the stack.
#
# The broker imports its definitions and creates its accounts when it starts, but
# `make up` does not restart a broker whose Compose settings did not change: after a
# pull that only changes definitions.json or accounts.tsv, the new exchanges, queues
# and permissions would never reach it. Both steps are repeatable, so this runs them
# again on the running broker, with no restart and no consumer disconnected.
#
# The files are sent from this checkout rather than read from the broker's mounts:
# a mount of a single file can keep showing the old file once git replaces it.
#
# An import only adds, and says nothing when it cannot apply something: a queue that
# already exists with other arguments keeps them. So the broker is then compared with
# the definitions (deploy/rabbitmq/check-topology.erl), and any difference fails the
# run with how to fix it, instead of leaving, say, a queue without its dead-letter
# exchange.
set -eu

compose=${COMPOSE:-docker compose}
dir=deploy/rabbitmq
ctl() { $compose exec -T rabbitmq timeout 60 rabbitmqctl "$@"; }

end=$(($(date +%s) + 180))
until ctl -q await_startup >/dev/null 2>&1; do
	if [ "$(date +%s)" -ge "$end" ]; then
		echo "broker: not up after 3 minutes; see: $compose logs rabbitmq" >&2
		exit 1
	fi
	sleep 2
done

# Not -q: with -q, reading the definitions from standard input fails.
if ! out=$(ctl import_definitions <"$dir/definitions.json" 2>&1); then
	printf 'broker: the definitions were not imported:\n%s\n' "$out" >&2
	exit 1
fi

# The account script and its table from this checkout; the passwords from the broker's
# own secrets, as at start.
if ! out=$($compose exec -T rabbitmq sh -c "$(cat "$dir/create-accounts.sh")" create-accounts /dev/stdin \
	<"$dir/accounts.tsv" 2>&1); then
	printf 'broker: the accounts are not all up to date:\n%s\n' "$out" >&2
	exit 1
fi

# The import is asynchronous: give it a few seconds to land before calling a
# difference real.
check=$(sed '/^[[:space:]]*%%/d' "$dir/check-topology.erl" |
	sed "s|DEFINITIONS_BASE64|$(base64 <"$dir/definitions.json" | tr -d '\n')|")
end=$(($(date +%s) + 20))
while :; do
	diff=$(ctl -q eval "$check" 2>&1) || {
		printf 'broker: the topology could not be checked:\n%s\n' "$diff" >&2
		exit 1
	}
	[ "$diff" = "[]" ] && break
	if [ "$(date +%s)" -ge "$end" ]; then
		echo "broker: the running topology differs from $dir/definitions.json:" >&2
		printf '%s\n' "$diff" | sed -n 's/.*<<"\(.*\)">>.*/  - \1/p' >&2
		echo "A queue that exists with other arguments keeps them until it is deleted, which loses its messages:" >&2
		echo "  $compose exec rabbitmq rabbitmqctl delete_queue <name>   then: make restart" >&2
		exit 1
	fi
	sleep 2
done
echo "broker: topology and accounts match $dir"
