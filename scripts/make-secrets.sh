#!/bin/sh
# Creates every deployment secret that does not exist yet, under secrets/ (git-ignored).
#
# It never overwrites an existing file: replacing a credential is a deliberate
# rotation (docs/DEPLOY.md), not a side effect of `make up`.
#
# Access: secrets/ is mode 0700, so only the owner can reach any file in it. The
# files that containers read (password and credential files) are mode 0444,
# because Compose mounts them as plain bind mounts and a container's unprivileged
# user must be able to read them; the 0700 directory is what keeps other users of
# the host out. The environment files, which only Compose reads, are 0600.
#
#   secrets/db/<service>.password          one PostgreSQL password per service role
#   secrets/credentials/<caller>-to-<receiver>
#                                          one service credential per caller/receiver pair
#   secrets/env/<service>.env              DATABASE_URL (and RABBITMQ_URL for Stats); the two gateways
#                                          have no database, their files hold only RABBITMQ_URL
#   secrets/jwt_secret                     Auth's signing key, mounted as JWT_SECRET_FILE
#   secrets/google_client_secret           Auth's Google client secret (empty: Google sign-in off)
#   secrets/rabbitmq/<service>.password    the service's own broker account (deploy/rabbitmq/accounts.tsv)
#   secrets/postgres_superuser, secrets/rabbitmq_password (the operator account), secrets/rabbitmq.conf
set -eu
umask 077

dir=${SECRETS_DIR:-secrets}
mkdir -p "$dir/db" "$dir/credentials" "$dir/env" "$dir/rabbitmq"
chmod 0700 "$dir"

random_hex() { openssl rand -hex 32; }
random_base64() { openssl rand -base64 32; }

create() { # create <file> <function that prints the value> [mode]
	if [ ! -s "$1" ]; then
		"$2" >"$1"
		chmod "${3:-0444}" "$1"
		echo "created $1"
	fi
}

create "$dir/postgres_superuser" random_hex
create "$dir/rabbitmq_password" random_hex 0600
# One broker account per service that connects, with its own password: the broker reads these files
# (deploy/rabbitmq/create-accounts.sh), so a container's unprivileged user must be able to read them.
for service in stats-service notification-gateway game-gateway game-session user-service; do
	create "$dir/rabbitmq/$service.password" random_hex
done
# Auth reads the signing key from this file (JWT_SECRET_FILE), so a container's
# unprivileged user must be able to read it; the 0700 directory keeps the host's
# other users out. It is set on every run so a file made with 0600 by an earlier
# version of this script is fixed too.
create "$dir/jwt_secret" random_base64 0444
chmod 0444 "$dir/jwt_secret"

# Auth's Google client secret, read through GOOGLE_CLIENT_SECRET_FILE. Empty means
# Google sign-in is off. To turn it on, put the secret in this file (no newline
# needed) and set GOOGLE_CLIENT_ID in .env; Auth refuses to start with only one of
# the two.
if [ ! -e "$dir/google_client_secret" ]; then
	: >"$dir/google_client_secret"
	chmod 0444 "$dir/google_client_secret"
	echo "created $dir/google_client_secret (empty: Google sign-in is off)"
fi

for service in auth-service user-service stats-service game-session; do
	create "$dir/db/$service.password" random_hex
done

# One credential per direction: the caller holds it as its outbound credential,
# the receiver as the inbound credential for that caller. No universal secret.
for pair in \
	auth-service-to-user-service \
	auth-service-to-game-session \
	auth-service-to-game-gateway \
	auth-service-to-notification-gateway \
	user-service-to-auth-service \
	web-bff-to-auth-service \
	web-bff-to-user-service \
	web-bff-to-game-session \
	user-service-to-game-gateway \
	user-service-to-notification-gateway \
	user-service-to-stats-service \
	user-service-to-game-session \
	game-session-to-user-service \
	stats-service-to-auth-service \
	game-gateway-to-auth-service \
	game-gateway-to-game-session \
	notification-gateway-to-auth-service; do
	create "$dir/credentials/$pair" random_hex
done

# Environment files carry the values a service reads from its environment rather
# than from a file. They are derived from the files above and only created once.
database_url() { # database_url <role/database> <password file>
	printf 'postgres://%s:%s@postgres:5432/%s?sslmode=disable' "$1" "$(cat "$2")" "$1"
}

write_env() { # write_env <service> <database> <extra lines...>
	file="$dir/env/$1.env"
	[ -s "$file" ] && return 0
	service=$1
	database=$2
	shift 2
	{
		printf 'DATABASE_URL=%s\n' "$(database_url "$database" "$dir/db/$service.password")"
		for line in "$@"; do printf '%s\n' "$line"; done
	} >"$file"
	chmod 0600 "$file"
	echo "created $file"
}

write_env auth-service auth
# An environment file made before Auth read JWT_SECRET_FILE still carries the key
# as a plain value, and Auth refuses to start with both set. The line is dropped;
# the key itself stays in secrets/jwt_secret.
if grep -q '^JWT_SECRET=' "$dir/env/auth-service.env"; then
	grep -v '^JWT_SECRET=' "$dir/env/auth-service.env" >"$dir/env/auth-service.env.new"
	mv "$dir/env/auth-service.env.new" "$dir/env/auth-service.env"
	chmod 0600 "$dir/env/auth-service.env"
	echo "updated $dir/env/auth-service.env (JWT_SECRET is a file now)"
fi
write_env user-service users "$(broker_url user-service)"
broker_url() { # broker_url <service>: the URL that logs in as the service's own account
	printf 'RABBITMQ_URL=amqp://%s:%s@rabbitmq:5672/' "$1" "$(cat "$dir/rabbitmq/$1.password")"
}
write_env stats-service stats "$(broker_url stats-service)"
write_env game-session gamesession "$(broker_url game-session)"

# The gateways have no database: their environment file is the broker URL.
for gateway in notification-gateway game-gateway; do
	if [ ! -s "$dir/env/$gateway.env" ]; then
		printf '%s\n' "$(broker_url "$gateway")" >"$dir/env/$gateway.env"
		chmod 0600 "$dir/env/$gateway.env"
		echo "created $dir/env/$gateway.env"
	fi
done

# An environment file made when every service shared the operator account (amqp://ft:...)
# moves to the service's own account. Nothing else in the file changes.
# Add RABBITMQ_URL to game-session env file if it was created before the relay (#171).
file="$dir/env/game-session.env"
if [ -s "$file" ] && ! grep -q '^RABBITMQ_URL=' "$file"; then
	printf '%s\n' "$(broker_url game-session)" >>"$file"
	echo "updated $file (added RABBITMQ_URL for game-session relay)"
fi
# Add RABBITMQ_URL to user-service env file if it was created before the relay (#141).
file="$dir/env/user-service.env"
if [ -s "$file" ] && ! grep -q '^RABBITMQ_URL=' "$file"; then
	printf '%s\n' "$(broker_url user-service)" >>"$file"
	echo "updated $file (added RABBITMQ_URL for user-service relay)"
fi

for service in stats-service notification-gateway game-gateway; do
	file="$dir/env/$service.env"
	if grep -q '^RABBITMQ_URL=amqp://ft:' "$file"; then
		# grep -v exits 1 when nothing is left (a gateway's file holds only this line).
		grep -v '^RABBITMQ_URL=' "$file" >"$file.new" || true
		printf '%s\n' "$(broker_url "$service")" >>"$file.new"
		mv "$file.new" "$file"
		chmod 0600 "$file"
		echo "updated $file (the service has its own broker account now)"
	fi
done

# RabbitMQ 4 reads its default account from a config file (the image's *_FILE
# variables are deprecated). The file is only mounted read-only into the broker.
if [ ! -s "$dir/rabbitmq.conf" ]; then
	{
		printf 'default_user = ft\n'
		printf 'default_pass = %s\n' "$(cat "$dir/rabbitmq_password")"
	} >"$dir/rabbitmq.conf"
	chmod 0444 "$dir/rabbitmq.conf"
	echo "created $dir/rabbitmq.conf"
fi
