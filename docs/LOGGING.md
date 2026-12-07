# Operational logging

How the backend services log, measured on the running stack (`make up`). This is the operational log only:
debugging output on stdout. The security-audit trail is a separate record with its own policy (#161) and is never
turned off by a log level. No ELK, Prometheus or Grafana is used.

## Settings

| Variable | Values | Default | Read by |
| --- | --- | --- | --- |
| `APP_ENV` | `development`, `test`, `production` | `development` | Auth, User, Stats, both gateways |
| `LOG_FORMAT` | `json`, `text` | `json` in production, `text` otherwise | Auth, User, Stats, both gateways |
| `LOG_LEVEL` | `debug`, `info`, `warn`, `error` | by environment | Auth, User, Stats, both gateways |

The stack runs every service except Game Session with `APP_ENV=production`, so their logs are JSON on stdout. Game
Session (on the shared logger since #322) reads none of the three settings: it always logs JSON at the `info` level.
Containers never write a log file; Docker keeps stdout (`json-file`, 3 files of 10 MB per container).

## Fields

Every record is one JSON object:

| Field | Meaning | Present in |
| --- | --- | --- |
| `time`, `level`, `msg` | UTC timestamp, `DEBUG`/`INFO`/`WARN`/`ERROR`, a stable event name such as `http_request` | all six |
| `service` | the service name | Auth, User, Stats, gateways, Game Session |
| `environment` | `APP_ENV` | Auth, User, Stats, gateways (Auth, User and Stats since this change) |
| `request_id` | the id the ingress stamps (`X-Request-Id`), adopted by every service | access records of Auth, User, Stats, gateways, Game Session |
| `status`, `latency`, `method`, `path`, `client_ip` | one record per HTTP request | access records |

One `request_id` follows a request from the ingress's access log (same field, JSON, in
`deploy/ingress/nginx.conf`) through the services it calls.

## What is never logged

The shared logger redacts the value of any attribute whose key is sensitive (passwords, hashes, tokens, cookies,
authorization, credentials, secrets), using the same rule as API error bodies (`shared/sensitive`). Request
bodies, query strings and cookie values are not logged. `make security-test` checks that no generated secret and
no session or refresh cookie value appears in any container log after a full run.

## Gaps

| Gap | Effect | Fix | Owner |
| --- | --- | --- | --- |
| Game Session logs through the shared logger (#322) but ignores the settings | Its records carry `service` and `request_id` and are redacted like the others, but have no `environment` field and it ignores `APP_ENV`, `LOG_FORMAT` and `LOG_LEVEL`: always JSON at `info`. | Read the three settings with `shared/config`, as the other services do. | BercemES |
| The 14-day limit holds only while `make prune-logs` is scheduled | Nothing runs it by itself. If nobody does, a quiet service keeps its logs until its container is next recreated, and only the size bound (3 files of 10 MB per container) applies. | Run it daily from cron or a systemd timer (example below). | whoever operates the stack |
| Request-id propagation to asynchronous messages | `shared/rabbitmq` (#297) has `Inject` and `ContextFrom` for the header, but no service calls them: Game Session's relay publishes without a request id, its consumers (Stats, Game Gateway) do not read one, and User Service does not publish yet (#141). | Call `Inject` when publishing and `ContextFrom` when consuming. | zehraxaa |

## Retention

Approved on #161 (ygtdmr 2026-11-28, BercemES 2026-11-29):

- **Operational logs** (this document): at most 14 days. They are Docker-rotated stdout and are never shipped to a
  central store.
- **Audit records** (a separate trail, implemented by #6): 90 days, deleted by a daily cleanup in the audit service.
  When an account deletion completes, the deleted user's ids in audit rows become a keyed pseudonym.

### How the 14 days are enforced

Docker's `json-file` driver rotates a log by size (3 files of 10 MB per container) and never by age, and a log belongs
to its container. The services keep no state in their containers (the data is in volumes), so `make prune-logs`
(`scripts/prune-logs.sh`) recreates any service container that has lived longer than `LOG_MAX_AGE_DAYS` (default 13),
and its log goes with it. Run once a day, no log is older than 14 days.

- It covers the ingress and the seven services, whose stdout is the operational log. PostgreSQL and RabbitMQ are
  infrastructure; their logs stay bounded by size only.
- `scripts/prune-logs.sh --dry-run` shows each container's age and what it would recreate, and changes nothing.
- A recreate restarts those services for a few seconds: sockets drop and clients reconnect, as after `make restart`.
- It is not scheduled for you. For example, in cron: `17 3 * * * cd /path/to/ft_transcendence && make prune-logs`.

Nothing in this repository implements the audit trail yet.
