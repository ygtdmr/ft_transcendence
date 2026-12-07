#!/bin/sh
# Creates the broker account of every row of accounts.tsv, with its permissions, and
# gives it the password in /run/secrets/rabbitmq-account-<user>. It runs inside the
# broker container once the broker is up (docker-compose.yml), on every start, and again
# on every `make up` (scripts/sync-broker.sh). It is repeatable: an existing account gets the password and the permissions again, so
# changing a password file or a pattern and restarting the broker is the whole rotation.
#
# The password is passed on standard input, not as an argument, so it never appears in
# a process list. An account that has no password file is not created, and says so.
set -u

# Every call is bounded: a command that never returns must not hold the account of a
# service back, nor the broker's start. (timeout is in the image.)
ctl() { timeout 30 rabbitmqctl -q "$@"; }

accounts=${1:-/etc/rabbitmq/accounts.tsv}
tab=$(printf '\t')
status=0

while IFS="$tab" read -r user configure write read; do
	case "$user" in '' | '#'*) continue ;; esac
	file="/run/secrets/rabbitmq-account-$user"
	if [ ! -s "$file" ]; then
		echo "rabbitmq accounts: no password file for $user; the account is not created" >&2
		status=1
		continue
	fi
	password=$(cat "$file")
	if ctl list_users 2>/dev/null | awk '{print $1}' | grep -qx -- "$user"; then
		printf '%s\n' "$password" | ctl change_password "$user" >/dev/null || status=1
	else
		# Another run (the broker's start and `make up`) may add it at the same moment.
		printf '%s\n' "$password" | ctl add_user "$user" >/dev/null 2>&1 ||
			printf '%s\n' "$password" | ctl change_password "$user" >/dev/null || status=1
	fi
	ctl set_user_tags "$user" >/dev/null || status=1
	ctl set_permissions -p / "$user" "$configure" "$write" "$read" >/dev/null || status=1
	echo "rabbitmq accounts: $user ready"
done <"$accounts"

exit $status
