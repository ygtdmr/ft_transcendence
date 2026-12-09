# Status Service

The public status page of the stack. It polls every component on a fixed interval and shows, at
`https://<host>/status`, whether each one is up, how fast it answered and when its state last
changed, together with the age of the newest backup. It owns no database and holds no secret.

## Routes

| Route | Through the ingress | Answer |
| --- | --- | --- |
| `GET /status` | yes | The page: server-rendered HTML, no script, refreshed by the browser every 15 s. `?lang=en\|fr\|tr` picks the language, otherwise `Accept-Language`, otherwise English |
| `GET /status.css` | yes | Its stylesheet |
| `GET /status.json` | yes | The same data for machines (below) |
| `GET /healthz` | no | `200` while the process runs |
| `GET /readyz` | no | `200` once the first poll has finished, `503` before |

The ingress gives the page its own Content-Security-Policy: its stylesheet only, no script, no
frame, no form.

```json
{
  "overall": "operational",
  "updated_at": "2026-12-09T12:00:00Z",
  "services": [{"name": "auth-service", "status": "UP", "latency_ms": 3, "since": "2026-12-09T08:00:00Z"}],
  "backups": {"status": "OK", "latest": "20261209T020000Z", "latest_at": "2026-12-09T02:00:00Z",
              "age_seconds": 36000, "size_bytes": 5242880, "count": 3, "max_age_seconds": 93600}
}
```

`overall` is `operational` when every component is `UP` and the backups are `OK`, `degraded`
otherwise, and `starting` before the first poll. A backup is `OK`, `STALE` (older than
`BACKUP_MAX_AGE`), `MISSING` (none yet) or `UNKNOWN` (the volume cannot be read).

## What it probes

Compose lists the components in `STATUS_TARGETS`. Each service is probed through its `/readyz`,
which checks the service's own dependencies; PostgreSQL and RabbitMQ through a TCP connection.
Game Session is read on its private listener (`game-session.private:8081/readyz`, which needs no
credential and carries no data), so this service does not join the `game-rest` network.

The service sits on `edge`, where the ingress reaches it, and on `private`, where the components
are. It calls nothing but readiness endpoints and TCP ports.

## Backups

The backups volume is mounted read-only at `BACKUP_DIR`. A backup counts only once its directory
holds a `MANIFEST`, the file the backup job writes last
([`deploy/backup/backup.sh`](../../deploy/backup/backup.sh)). The page shows the newest one's time,
age and size and how many are kept; the dumps themselves are not readable by this service.

## Configuration

| Variable | Default | Meaning |
| --- | --- | --- |
| `STATUS_TARGETS` | required | `name=http://host:port/path` or `name=tcp://host:port`, comma-separated |
| `STATUS_POLL_INTERVAL` | `10s` | Time between two polls |
| `STATUS_PROBE_TIMEOUT` | `2s` | Limit of one probe; shorter than the interval |
| `BACKUP_DIR` | empty | The backups volume; empty leaves backups off the page |
| `BACKUP_MAX_AGE` | `26h` | Age after which the newest backup is reported stale |
| `PORT`, `APP_ENV`, `LOG_FORMAT`, `LOG_LEVEL` | as every service | |

## Tests

```sh
cd backend/status-service && GOWORK=off go test ./...
```

The unit tests cover the target list, both probe kinds, the backup scan (incomplete and partial
backups are ignored, stale detection), state transitions, the three languages of the page, HTML
escaping and the readiness rule. `make dr-drill` exercises the page against the running stack.
