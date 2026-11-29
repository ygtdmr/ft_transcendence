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

The stack runs every service except Game Session with `APP_ENV=production`, so its logs are JSON on stdout.
Containers never write a log file; Docker keeps stdout (`json-file`, 3 files of 10 MB per container).

## Fields

Every record is one JSON object:

| Field | Meaning | Present in |
| --- | --- | --- |
| `time`, `level`, `msg` | UTC timestamp, `DEBUG`/`INFO`/`WARN`/`ERROR`, a stable event name such as `http_request` | all six |
| `service` | the service name | Auth, User, Stats, gateways |
| `environment` | `APP_ENV` | Auth, User, Stats, gateways (Auth, User and Stats since this change) |
| `request_id` | the id the ingress stamps (`X-Request-Id`), adopted by every service | access records of Auth, User, Stats, gateways |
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
| Game Session does not use the shared logger | Its records have no `service`, `environment` or `request_id`, no redaction, and it ignores `LOG_FORMAT` and `LOG_LEVEL`. | Build its logger with `shared/logging` (it does not import `shared` today). | BercemES |
| The 14-day operational-log limit is not enforced | Docker rotates by size (3 files of 10 MB per container), not by age, so a quiet service keeps its logs for longer than 14 days. | Decide how to enforce an age limit (a scheduled prune of the Docker logs), or accept the size bound for this release. | not assigned |
| Request-id propagation to asynchronous messages | The header is carried by `shared/rabbitmq` (#297); no service publishes or consumes yet. | Adoption with #189/#171. | zehraxaa |

## Retention

Approved on #161 (ygtdmr 2026-11-28, BercemES 2026-11-29):

- **Operational logs** (this document): at most 14 days. They are Docker-rotated stdout and are never shipped to a
  central store.
- **Audit records** (a separate trail, implemented by #6): 90 days, deleted by a daily cleanup in the audit service.
  When an account deletion completes, the deleted user's ids in audit rows become a keyed pseudonym.

What the stack enforces today is only the size bound (3 files of 10 MB per container, `json-file`), not the 14 days;
see the gap above. Nothing in this repository implements the audit trail yet.
