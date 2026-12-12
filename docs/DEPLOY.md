# Deploying the backend stack

One command starts everything the backend needs:

```sh
make up      # generates secrets and a local certificate, builds, starts, waits until ready
make deploy  # the same from published images: pulls, never builds (see Server deployment)
make down    # stops, keeps data          make clean   # stops and DELETES data
make help    # every target
```

Requirements: Docker with Compose v2, `make`, `openssl`. The first build takes a few minutes: the images build one at a
time to keep the machine's load down, and `make up PARALLEL_BUILD=1` builds them all at once instead.
The backend answers on `https://localhost:8443` (`INGRESS_PORT` in `.env` changes the port).

## What runs

| Container | Image | Role |
| --- | --- | --- |
| `ingress` | `nginxinc/nginx-unprivileged` with the frontend's build (`deploy/ingress/Dockerfile`) | TLS, the frontend, the public allowlist (`/api/` to the Web BFF, the two sockets, the avatar files, the status page), the cross-site write rule. The only published port, on `127.0.0.1`. |
| `web-bff` | built from `backend/web-bff` | The browser's REST entry: origin check, session check through Auth, then the route table to Auth, User, Stats and Game Session, and room presence composed from Game Session members and User Service presence. One public listener, no private one. |
| `auth-service`, `user-service`, `stats-service`, `game-session` | built from `backend/<service>` | One public listener (8080) and one private listener (8081, `/internal/v1`). |
| `game-gateway`, `notification-gateway` | built from `backend/<service>` | The room socket and the notification socket, plus a private listener. |
| `postgres` | `postgres:17.12-alpine` | One database and one login role per service. |
| `rabbitmq` | `rabbitmq:4.4.1-alpine` | The broker. It imports `deploy/rabbitmq/definitions.json` (queues, exchanges, bindings) each time it starts, and `make up` applies it again to a running broker and checks it (`scripts/sync-broker.sh`); that file is the broker topology. |
| `auth-migrate`, `game-migrate` | `migrate/migrate` | One-shot: apply each service's `migrations/` before it starts. |
| `status-service` | built from `backend/status-service` | The public status page (`/status`): every component's readiness and the newest backup's age. No database, no secret. |
| `backup` | built from `deploy/backup` | A backup of the four databases and the avatar files at start and every `BACKUP_INTERVAL`, kept `BACKUP_RETENTION_DAYS`; restores and the drill are in [`DISASTER-RECOVERY.md`](DISASTER-RECOVERY.md). |

User Service and Stats apply their embedded migrations when they start (`MIGRATE_ON_START`). Redis is
left out: it is optional and never holds durable state. The tables, columns and keys of the four databases are in
`docs/SCHEMA.md`, generated from the migrations by `make schema-doc` (`make schema-doc-check` fails when it is stale, and `make release-check` runs that check, so a migration without a regenerated document fails the release check).

The frontend (`frontend/`, a React single-page app) is built into the ingress image: `deploy/ingress/Dockerfile`
runs `npm ci` and `npm run build` with `frontend/` as the build context (so nothing of the backend, `secrets/` or
`certs/` reaches the builder) and copies the result next to nginx, so `make up` serves the app and the API from one
origin, which is what the frontend expects (`/api` and `/ws` are same-origin; the session cookie is the only
credential). `index.html` answers only the app's own routes (`/`, `/login`, `/register`, `/lobby`, `/privacy`, `/terms`
and `/room/<id>`, from `frontend/src/shared/constants/routes.ts`) and is never cached; the hashed build files under
`/assets/` are cached for good; every other path is still a 404, so a new route in the app needs its pattern added
to `deploy/ingress/nginx.conf`. The app's page has its own Content-Security-Policy: its own script only (no inline
script, no `eval`), the Google Fonts stylesheet and fonts, `blob:`/`data:` images for avatar previews, and inline
styles, which Font Awesome injects; everything else keeps the policy that runs nothing. The page loads its font from
Google, so a visitor's address reaches Google; serving the font from the image would avoid that. `make up` builds it
in about 35 seconds; the frontend's own development server and mocks are described in `frontend/README.md`.

## RabbitMQ topology

`deploy/rabbitmq/definitions.json` declares the durable broker topology. On each start, `docker-compose.yml` waits for the broker to be ready and then runs `rabbitmqctl import_definitions` to load it. The broker's own `load_definitions` setting is not used: on a fresh volume it skips creating the default account, leaving the stack with no way to log in.

**After a pull that changes `deploy/rabbitmq/`** — `make up` does not restart a broker whose Compose settings did not change, so the start-time import alone would never see a new exchange, queue, binding or account permission. `make up` therefore runs `scripts/sync-broker.sh` (also `make sync-broker`) on the running broker: it imports the checkout's `definitions.json` and runs `create-accounts.sh` with the checkout's `accounts.tsv` again (both are repeatable, so nothing restarts and no consumer disconnects), then compares the broker with the definitions (`deploy/rabbitmq/check-topology.erl`, read only) and **fails `make up`** if any queue, exchange or binding is missing or differs, naming it. The files are sent from the checkout rather than read through the broker's mounts, because a mount of a single file can keep showing the old file once git replaces it. Removing something from the file removes nothing from the broker.

**The broker keeps its data across new containers** — RabbitMQ stores everything (accounts, queues, the messages in them) under its node name, `rabbit@<hostname>`. The service has a fixed `hostname: rabbitmq`; before that, each new container (an image bump, a changed setting, `make restart`) had a new random hostname and started on an empty database next to the old one, so the durable queues and the events waiting in them (Stats' `stats.game-events`, the dead-letter queues) were left behind without any error, and the start-time import made the topology look intact. Checked on the stack: a durable queue holding one persistent message keeps both across two `docker compose up -d --force-recreate rabbitmq`. The first start after this change is the last one on an empty database. The directories of the earlier containers stay in the `rabbitmq-data` volume, unused (a few hundred KB each); to remove them:

```sh
docker compose exec rabbitmq sh -c 'cd /var/lib/rabbitmq/mnesia && ls -d rabbit@* | grep -v "^rabbit@rabbitmq" | xargs rm -rf'
```

**Upgrading an existing volume** — if `stats.game-events` already exists without `x-dead-letter-exchange` (i.e. the stack was started before this topology was imported), delete the queue and restart so it is re-created with the correct arguments:

```sh
docker compose exec rabbitmq rabbitmqctl delete_queue stats.game-events
make restart
```

`make clean` (removes all volumes) also resets it, but loses all broker state.

**Dead-letter queues** — rejected or expired messages land in `game.events.dead-letter` (from Stats), `user.events.dead-letter` (from Notification Gateway) and `room.events.dead-letter` (from Game Gateway). To replay them, re-publish each message to the original exchange with its original routing key (the `x-death` header records both). To purge without replaying:

```sh
docker compose exec rabbitmq rabbitmqctl purge_queue game.events.dead-letter
docker compose exec rabbitmq rabbitmqctl purge_queue user.events.dead-letter
docker compose exec rabbitmq rabbitmqctl purge_queue room.events.dead-letter
```

There is no TTL or max-length on any dead-letter queue. If a consumer is down for an extended period the queue grows unbounded. Inspect depths with:

```sh
docker compose exec rabbitmq rabbitmqctl list_queues name messages
```

## Networks

```
 browser ──TLS──> ingress ──edge network──> web-bff, game-gateway, notification-gateway (:8080)
                                      ├──> user-service (:8080, /static/avatars/ only)
                                      └──> status-service (:8080, /status, /status.css, /status.json)

 private network (internal: true, no route out)
   postgres, rabbitmq, web-bff ──> the public listeners (:8080) of Auth, User and Stats
   and every service's private listener (:8081), each on a fixed address

 game-rest network (internal: true, no route out)
   web-bff ──> game-session public listener (:8080), and nothing else is on it
```

- Only `ingress` publishes a port. The ingress is on `edge` only; PostgreSQL and RabbitMQ are on `private` only.
- `edge` holds the ingress, the Web BFF, both gateways, User Service (avatar files), the Status Service (status
  page) and Auth (Google sign-in needs a route out). Stats and Game Session are not on it: their public listeners answer the Web BFF, and the
  ingress cannot reach them at all. The BFF reaches Stats as `stats-service.private:8080`.
- **Game Session's public listener answers the Web BFF only.** Its room routes take the caller from the
  `X-User-Id` header, and only from a request that carries the BFF's service credential (scope `room.rest`,
  `secrets/credentials/web-bff-to-game-session`); any other request is `401 SERVICE_UNAUTHENTICATED`. The network
  adds a second line: the gateways must reach Game Session's private listener, so they share `private` with it, and
  `PUBLIC_HOST` binds the public listener to Game Session's address on `game-rest`, a network that holds the BFF and
  Game Session and nothing else (the private listener binds `INTERNAL_HOST` on `private`, as everywhere).
  `make security-test` proves both: a container on `private` gets no connection to port 8080 by name or by address,
  and a container on `game-rest` reaches it but is refused without the credential.
- The Status Service probes every component from `private`: each service's `/readyz`, and a TCP connection to
  PostgreSQL and RabbitMQ. Game Session answers `/healthz` and `/readyz` on its private listener without a
  credential (they carry no data), so the status page does not need a place on `game-rest`. The backup job is on
  `private` only. Both are described in [`DISASTER-RECOVERY.md`](DISASTER-RECOVERY.md).
- Every service binds its private listener to its own `private` address (`INTERNAL_HOST`), so the ingress cannot
  connect to it even though it shares `edge` with four of them (`make security-test` checks all four).
- Auth trusts two proxies for the client address (`TRUSTED_PROXIES`): the ingress, which overwrites
  `X-Forwarded-For`, and the Web BFF, which appends the ingress's address. Both have fixed addresses.
- Services reach each other through `<name>.private:8081`. Those names exist on the private network only.
- **Plaintext on the private network is a decision, not an oversight.** Private calls are HTTP with a
  per-pair `Authorization: Bearer` credential. The network has no route out, no host can join it from outside, and
  nothing on it terminates TLS. This holds under these conditions:
  an internal-only network, no host ports, a route allowlist at the ingress with `/internal` answered 404, a fresh
  random credential per pair, and capabilities dropped. If the stack ever spans hosts, the private listeners need
  TLS first.

## Secrets

`make secrets` (run by `make up`) creates what is missing under `secrets/` (git-ignored, mode 0700) and never
overwrites anything. Nothing secret is in an image, a Compose file or `VITE_*`.

| File | Used by |
| --- | --- |
| `credentials/<caller>-to-<receiver>` (16) | the caller's outbound credential and the receiver's inbound credential for that caller |
| `db/<service>.password` (4), `postgres_superuser` | PostgreSQL roles |
| `urls/<service>.database_url` (4), `urls/<service>.rabbitmq_url` (5) | the service's PostgreSQL URL and broker URL (its own account), mounted as `DATABASE_URL_FILE` and `RABBITMQ_URL_FILE`, so `docker inspect` shows a path, never a password; rewritten from the password files on every `make up` |
| `rabbitmq/<service>.password` (3) | the service's broker account, read by the broker (below) |
| `jwt_secret` | Auth's signing key, mounted as `JWT_SECRET_FILE` |
| `google_client_secret` | Auth's Google client secret, mounted as `GOOGLE_CLIENT_SECRET_FILE` (empty: sign-in off) |
| `rabbitmq_password`, `rabbitmq.conf` | the operator account of the broker, which no service uses |

The 16 pairs: `auth-service` to `user-service`, `game-session`, `game-gateway`, `notification-gateway`;
`user-service` to `auth-service`, `game-gateway`, `notification-gateway`, `stats-service`, `game-session`;
`game-session` to `user-service`; `web-bff` to `user-service`; `stats-service`, `game-gateway`,
`notification-gateway`, `web-bff` to `auth-service`; `game-gateway` to `game-session`. A credential works for one
receiver and the scopes that receiver grants that caller; there is no shared secret. The Web BFF holds two
credentials: one for Auth's `session.validate` and one for User Service's `presence.read`, which room presence uses.

**Broker accounts.** Each service that connects to RabbitMQ has its own account, and the account may touch
only what the service needs. `deploy/rabbitmq/accounts.tsv` is the single source: for each service the three
patterns (configure, write, read) over queue and exchange names. After the broker starts, `create-accounts.sh`
creates or updates every account from that file and `secrets/rabbitmq/<service>.password` (the password goes in on
standard input, so it never shows in a process list); the operator account (`rabbitmq.conf`) is used by nobody.
- **Stats** may read the queue `stats.game-events` and nothing else: it cannot publish, declare or delete.
- **The Notification Gateway** may declare its own server-named exclusive queue, bind it from `user.events` and name
  `user.events.dlx` as its dead-letter exchange; it cannot publish to any exchange, so a compromised gateway cannot
  forge a `match.finalized` or a friend event, delete the topology or read another queue.
- The tests in `backend/stats-service`, `backend/notification-gateway` and `backend/game-gateway` log in with exactly the account the file
  describes and prove both halves: the consumer works, and every other operation is refused with `403`.
- **The Game Gateway** has the same kind of account for `room.events` and `room.events.dlx`.
- **Game Session** may publish to `game.events` and `room.events` only: it cannot declare, delete or consume.
- **User Service** may publish to `user.events` only: it cannot declare, delete or consume.
- **Rotation:** change `secrets/rabbitmq/<service>.password`, run `make secrets` (it rewrites the service's
  `urls/<service>.rabbitmq_url` from the new password), then `make restart`.

**Changing a queue that already exists.** The broker imports `deploy/rabbitmq/definitions.json` at every start,
and an import only adds: it never changes the arguments of a queue (a dead-letter exchange, a type) that is already
there, and it reports success either way. So after the file changes a queue's arguments, a stack that has run before keeps
the old queue until that queue is deleted; a fresh volume gets the new one. `make up` no longer lets that pass silently:
its broker check fails and prints the queue's arguments next to the file's. Checked on a throwaway broker: a queue
imported without `x-dead-letter-exchange` stays without it when a file that has one is imported over it, and has it after
`rabbitmqctl delete_queue` and another import. For one queue:

```
docker compose exec rabbitmq rabbitmqctl delete_queue stats.game-events
make restart
```

Deleting a queue deletes the messages in it, so do it when it is empty or the loss is acceptable (the consumer
reconnects by itself and the queue comes back at the restart). `make clean` also fixes it, by deleting every volume,
the databases included: not for this.

Compose mounts these as plain bind mounts, so the files containers read are mode 0444 inside the 0700
`secrets/` directory, which is what keeps other users of the host out. The files are not 0400:
a container's unprivileged user cannot read a 0400 file owned by the host user on Linux,
and Compose ignores the `uid`/`mode` fields for file secrets.

### Rotating a credential

A receiver accepts a current and a previous credential per caller (`<CALLER>_PREVIOUS_CREDENTIAL_FILE`), so a
pair rotates without downtime:

1. Give the receiver the new value as current and the old one as previous; recreate the receiver.
2. Give the caller the new value; recreate the caller.
3. Remove the previous value from the receiver; recreate the receiver.

`make rotation-drill` runs steps 1 and 3 for one pair with temporary files and shows that both values work
during the overlap and the old one is refused afterwards. The real secrets are untouched.

## Verifying

`make integration-test` proves gateway and Auth admission and revocation through the real ingress with
a real WebSocket client: cookie-only admission (no query-string or header token, no `ft_refresh` as a session),
origin refused before the cookie is read, expired, wrongly signed and unknown sessions, membership and unknown
rooms, then logout and refresh-token reuse closing every tab with `4401` while other sessions and users keep
their sockets, nothing usable left for the revoked session, and a Game Gateway restart that members reconnect
after. Rooms are created and joined through the Web BFF with the users' own session cookies, as a browser does.
The same run proves the BFF's own admission: no, expired, forged and unknown sessions are a `401` on every protected
route, the caller is the session's user whatever identity headers the client sends, a cross-site write is a `403
FORBIDDEN_ORIGIN` before the session is looked at, and private paths are a `404`. It also stops Auth and User Service
for real: with Auth down a verified session is a `503 SERVICE_UNAVAILABLE`, never a pass-through and never a logout,
and the same session works again once Auth is back, with no trace of the refused room create.
It does not cover a second gateway instance, nor slow-client queue bounds (those are proven in each gateway's own
test suite). The run registers one account more than the gateway tests, five in all, which is Auth's registration
limit per client (five per ten minutes); `make integration-test` restarts Auth first to reset it.

`make flows-test` proves the user flows of the release checklist through the real
ingress and Web BFF with the users' own cookies. With User Service stopped, registration and login are a `503
SERVICE_UNAVAILABLE` and set no cookie, so no session exists before the profile does. Once it is back, retrying the
same registration, or logging in, finishes the waiting account with one profile (a search finds exactly one); the
same e-mail with another password gets `409 EMAIL_TAKEN`, and so does a retry after success. A friend request, its
acceptance or decline, and a removal are visible to both users on the next request: a declined request can no longer
be accepted, and a new request makes the users friends again. Presence follows the user's notification and room sockets, in the
profile and in the friend list; with the Notification Gateway stopped, a user holding a room socket is still online,
and one with no socket is a `503 SERVICE_UNAVAILABLE`, never offline. A member the host kicks over the room
socket has every room socket closed with `4403 KICKED_FROM_ROOM` while their notification socket and the host's
socket stay open, loses the membership (a new handshake is a `403 NOT_ROOM_MEMBER`) and may join again. It sends five registrations, Auth's limit per
client, so it restarts Auth first; it stops User Service and the Notification Gateway for real and starts them again
even when it fails, and takes about ten seconds. That a provisioning replay never brings back a deleted profile is
proven against real PostgreSQL by User Service's `TestProvisionRespectsDeletion`, not on the stack. It does not cover
the notification events of these changes (User Service's and the Notification Gateway's own tests prove their
publishing and delivery against a real broker) or a real Google sign-in.

`make outage-drill` takes the stack's dependencies away for real and checks what a client and an
operator see. With PostgreSQL stopped, Auth, User Service, Stats and Game Session answer `/readyz` with `503` and a
logged-in request is a `503 SERVICE_UNAVAILABLE`, while the Web BFF and both gateways, which hold no database, stay
ready; once it is back the four are ready again within seconds and the same session works, and no container was
restarted (each service's pool reconnects by itself). With RabbitMQ stopped every service stays ready, because the
event consumers do not gate readiness, and requests keep working; once it is back every consumer the broker had
before (Stats' `stats.game-events` and the Notification Gateway's own queue) is there again, with no restart. Last,
each of the seven services is stopped and started in turn: each exits `0`, so it shut down on `SIGTERM` within
Compose's grace period instead of being killed, and the drill's session and profile are still there afterwards. It
registers one account, starts PostgreSQL and RabbitMQ again on exit whatever happens, and takes about 40 seconds. It
does not cover a service killed mid-request, or what a socket sees while its gateway restarts (`make
integration-test` covers that for the Game Gateway).

`make upgrade-test` proves that an upgrade keeps the data. For Auth, User, Stats and Game Session it
brings a throwaway PostgreSQL to an old migration version (Auth 1, User 2 then 5, Stats 1, Game Session 3), writes rows
with that version's schema, applies every newer migration with golang-migrate and the stack's own files, and checks
that each row is still there, that the documented effects of the later migrations reached them (Auth accounts become
`ACTIVE`, Stats participants can be anonymised, User's fingerprint is backfilled and its outbox rows get an
`event_id`), that the final version is the newest file and not dirty, and that a second `up` changes nothing. A
migration that loses or breaks existing rows fails it; I checked by planting one that deletes an account. It does not
start a database from an older build of a service or use rows written by the services' own code. It needs only Docker
and runs in `make release-check`.

`make concurrency-test` makes sixteen users act at the same moment against the running stack, behind a
start barrier so the requests overlap, and checks the invariants only concurrency can break: four registrations racing
for one e-mail address leave exactly one account and three clean `409`s; sixteen registrations at once give sixteen
distinct ids; fourteen users each trying to join two rooms that have three free seats at the same moment fill every seat
exactly once (6 seats, none twice, each user in at most one room, each room at exactly its capacity, `active_room_id`
agreeing with the room); every seated user can hold a room socket and a notification socket together; eight pairs
sending each other a friend request at the same moment end with one request and one friendship each; and over the whole
run no request is answered with a 5xx, no container stops and no panic is logged. It reports the number of requests,
their latency percentiles per phase and the stack's own limits, and sets no performance target. The run needs Auth's
per-address registration and login limits relaxed (one client address would exhaust them at once), which
`docker-compose.load.yml` does for the run only: `make concurrency-test` puts the normal values back when it ends. The
ingress limits (50 requests per second with a burst of 100, 20 sockets per address) stay, and sixteen users with two
sockets each is the most one address can hold. Four seated users deleting their accounts at the same moment lose
their session, sockets and profile within a minute, each room shrinks by its deleted members, and the others keep
their sessions and sockets.

`make vuln-scan` (`scripts/vuln-scan.py`) reports published vulnerabilities in what the services are built from. It
lists the packages compiled into each service binary, asks the public OSV database about every third-party module
version and about the Go standard library of the pinned toolchain, and compares each advisory's affected packages with
the ones compiled in. It is an import-level match, not `govulncheck`'s symbol-level reachability, and only module paths
and versions leave the machine. An advisory the team decides does not apply goes in `scripts/vuln-allowlist.txt` with
its reason; it is still printed. The `vulnerability-scan` job of the `backend-check` workflow runs it on every backend
change, as its own job, because the advisory database changes without a commit.

`make security-test` runs 155 checks against the running stack: TLS versions and headers, the frontend's routes
and its page's Content-Security-Policy, cookie attributes,
CSRF/CORS/WebSocket origin, private listeners unreachable from the ingress, credentials and scopes, injection and
oversized input, rate limits, profile IDOR, container, database and broker least privilege, and no secret in any log or
tracked file. It restarts Auth first because rate-limit counters live in memory.

## Release check

`make release-check` is the one command that produces the evidence a release proof needs. It starts
throwaway PostgreSQL 17.12, RabbitMQ 4.4.1 and two Redis 7 containers on random loopback ports (the stack's data is
never touched), and for each of the eight backend modules runs `gofmt -l`, `GOWORK=off go build`, `go vet`,
`go mod tidy -diff` and `go test -race -count=1 -v` with every real-dependency test enabled. It then brings the stack
up and runs `make security-test`, `make integration-test`, `make flows-test`, `make rotation-drill` and
`make outage-drill`.

It writes `release-evidence/<UTC time>-<commit>.md` (git-ignored) with the commit, the number of tracked files that
are modified, the host, Go, Docker and Compose versions, the exact commands, and per-module counts of passed, failed
and skipped tests, with the logs next to it. A failed step does not stop the run, but the exit status is non-zero if
any step failed **or any test was skipped**, because a skipped real-dependency test proves nothing
(`RELEASE_ALLOW_SKIPS=1` reports skips without failing). `scripts/release-check.sh` without `--stack` runs the modules
only.

It does not prove behaviour under representative load, a real Google sign-in, the frontend's flows in a browser
(the stack only checks that the app is served, under its policy), a second gateway
instance or an upgrade with a new migration; the report says so.

## Server deployment

A server does not build. The `images` workflow builds the eight images (`auth-service`, `user-service`,
`stats-service`, `game-session`, `web-bff`, `game-gateway`, `notification-gateway`, `ingress`) for `linux/amd64` on
every commit on `main` and publishes them to `ghcr.io/ygtdmr/ft_transcendence/<image>` with the tags `main` and
`sha-<short>`. The images hold no secret: `secrets/`, `certs/` and `.env` are mounted at runtime.

The server still needs the checkout, because Compose mounts files from it (the nginx and RabbitMQ configuration,
and the Auth and Game Session migrations). On the server:

```sh
git clone https://github.com/ygtdmr/ft_transcendence.git && cd ft_transcendence
cp .env.example .env    # then set the values below
make deploy             # creates secrets and a certificate if missing, pulls, starts, waits until ready
```

| `.env` | Value on a server |
| --- | --- |
| `IMAGE_PREFIX` | `ghcr.io/ygtdmr/ft_transcendence` |
| `IMAGE_TAG` | `main`, or `sha-<short>` to pin one commit |
| `INGRESS_BIND`, `INGRESS_PORT` | `0.0.0.0` and `443`, so browsers reach the ingress; open TCP 443 in the host firewall |
| `PUBLIC_BASE_URL` | the public origin, for example `https://<domain>`; it must match what browsers use |

To update, `git pull` and run `make deploy` again: it pulls the new images and recreates only what changed. If the
packages are private, run `docker login ghcr.io` once with a token that has `read:packages`.

The running stack uses about 240 MB of memory (RabbitMQ about 100 MB, PostgreSQL about 45 MB, each Go service
10 to 15 MB, nginx about 12 MB), measured after the integration and flow tests. With the operating system and
Docker, plan at least 1 GB of memory. Building the images needs more than running them, which is one reason they build
one at a time.

## Real certificates

`make up` creates a self-signed certificate (`certs/`), which browsers warn about. For a real deployment put a CA
certificate at `certs/server.crt` and `certs/server.key` (the same file names) and set `PUBLIC_BASE_URL` in `.env`
to the public `https://` origin: the gateways refuse any other `Origin`, and Auth builds the Google redirect URI
from it. Google sign-in then needs that origin's redirect URI, see below.

## Google sign-in

Google sign-in is off until `GOOGLE_CLIENT_ID` is set in `.env` and the client secret is written to
`secrets/google_client_secret`; Auth refuses to start with only one of the two. To turn it on:

1. In the Google Cloud console, create a project and configure the OAuth consent screen as **External**. Auth asks
   only for `openid`, `email` and `profile`, which are not sensitive scopes, so the app can be set to
   **In production** without Google's verification; while it is in **Testing**, only the listed test users can
   sign in.
2. Create an OAuth client ID of type **Web application** with this authorized redirect URI, built from
   `PUBLIC_BASE_URL` (Google compares it exactly, port included):
   `{PUBLIC_BASE_URL}/api/v1/auth/oauth/google/callback`, by default
   `https://localhost:8443/api/v1/auth/oauth/google/callback`.
3. Put `GOOGLE_CLIENT_ID=<id>.apps.googleusercontent.com` in `.env`.
4. Write the client secret into `secrets/google_client_secret` with an editor, not with `echo`, so it stays out of
   the shell history: `chmod 600` the file first, and `chmod 444` it afterwards so the service user in the
   container can read it. Surrounding whitespace is ignored. Neither file is tracked by Git.
5. Run `make up` (or `docker compose up -d auth-service` on a running stack).

`curl -k -D - -o /dev/null https://localhost:8443/api/v1/auth/oauth/google/authorize` then answers `302` to
`accounts.google.com` with that `redirect_uri`, PKCE (`S256`) and a `state`, and sets the `ft_oauth` cookie. A
`redirect_uri_mismatch` page on Google means the registered URI and `PUBLIC_BASE_URL` differ. The first sign-in
creates an account without a password and a lowercase username derived from the Google name; a later sign-in with
the same Google account opens a new session of that account. No automated test signs in at Google: the provider is
replaced by a stub in Auth's tests, and the full flow is checked by hand in a browser.

## Known gaps (stated, not hidden)

| Gap | Effect | Owner |
| --- | --- | --- |
| Game Session's relay assumes a single instance | The claim is atomic, so no row is sent twice, but two instances could publish consecutive batches of the same room interleaved; a second instance would need the claim extended to whole rooms. After a publish error the other rows of that batch stay claimed for up to 30 s, so an event the room produces in that window can overtake them. A broker outage does not increase `attempts`; rows wait and `last_error` shows the broker error, and it stays set after the row is published. A row whose payload is permanently bad (10 `Body()` failures) is parked with `attempts = 10` and `last_error` set; to replay it after fixing the root cause: `UPDATE outbox_events SET attempts = 0, last_error = NULL WHERE event_id = '<id>';` | BercemES, zehraxaa |
| Results screen after a long RabbitMQ outage | The post-game window (60 s) counts from the end of the game, and consumers reconnect to RabbitMQ every 30 s. After an outage of more than about a minute, `room.post_game.started` and `room.post_game.completed` arrive together and players return to the lobby without the results screen. Stats still records the match. | BercemES |
| One instance of each service | The Game Gateway contract assumes a single instance. | contract |

## Repository access

Checked 2026-11-27 with `gh api repos/ygtdmr/ft_transcendence/collaborators`: four collaborators (`ygtdmr` admin;
`guryelf`, `zehraxaa`, `BercemES` write). The former members UmutSogukpinar and Melovii are not listed. Deploy
keys, webhooks and Actions secrets need admin rights to read and were not checked: the repository admin has to
confirm that none was created by a former member, and that any credential they could see has been rotated. This
document changes no permission.
