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
# the host out.
#
#   secrets/db/<service>.password          one PostgreSQL password per service role
#   secrets/credentials/<caller>-to-<receiver>
#                                          one service credential per caller/receiver pair
#   secrets/urls/<service>.database_url    the service's PostgreSQL URL, mounted as DATABASE_URL_FILE
#   secrets/urls/<service>.rabbitmq_url    the service's broker URL (its own account), as RABBITMQ_URL_FILE
#   secrets/jwt_secret                     Auth's signing key, mounted as JWT_SECRET_FILE
#   secrets/google_client_secret           Auth's Google client secret (empty: Google sign-in off)
#   secrets/rabbitmq/<service>.password    the service's own broker account (deploy/rabbitmq/accounts.tsv)
#   secrets/postgres_superuser, secrets/rabbitmq_password (the operator account), secrets/rabbitmq.conf
set -eu
umask 077

dir=${SECRETS_DIR:-secrets}
mkdir -p "$dir/db" "$dir/credentials" "$dir/urls" "$dir/rabbitmq"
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

# Connection URLs carry a password, so they are files too: Compose mounts each one and
# the service reads it through DATABASE_URL_FILE or RABBITMQ_URL_FILE, so `docker inspect`
# shows a path, never the URL. A URL file is derived from the password file it names
# and rewritten whenever that password changes, so a rotation edits one file only.
database_url() { # database_url <role/database> <password file>
	printf 'postgres://%s:%s@postgres:5432/%s?sslmode=disable' "$1" "$(cat "$2")" "$1"
}
broker_url() { # broker_url <service>: the URL that logs in as the service's own account
	printf 'amqp://%s:%s@rabbitmq:5672/' "$1" "$(cat "$dir/rabbitmq/$1.password")"
}

write_url() { # write_url <file> <url>
	if [ ! -s "$1" ] || [ "$(cat "$1")" != "$2" ]; then
		printf '%s\n' "$2" >"$1"
		chmod 0444 "$1"
		echo "wrote $1"
	fi
}

for pair in auth-service:auth user-service:users stats-service:stats game-session:gamesession; do
	service=${pair%%:*}
	write_url "$dir/urls/$service.database_url" "$(database_url "${pair##*:}" "$dir/db/$service.password")"
done
for service in user-service stats-service game-session notification-gateway game-gateway; do
	write_url "$dir/urls/$service.rabbitmq_url" "$(broker_url "$service")"
done

# Environment files from before the URL files held the same URLs in plain text. Nothing
# reads them any more, so they are removed rather than left as a second copy.
for file in "$dir"/env/*.env; do
	[ -e "$file" ] || continue
	rm -f "$file"
	echo "removed $file (the URLs are files under $dir/urls now)"
done
rmdir "$dir/env" 2>/dev/null || true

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
