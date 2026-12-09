# Health Checks, Status Page, Backups and Disaster Recovery

This document is the operating procedure for three questions: is the stack healthy, what is backed up, and how is
it brought back after the data is lost. Every command below runs from the repository root against the stack that
`make up` starts.

## Health checks

Every service answers two endpoints on its public listener:

| Endpoint | Meaning |
| --- | --- |
| `GET /healthz` | Liveness: the process runs. |
| `GET /readyz` | Readiness: the service can do its work. It checks the service's own dependencies (its database, its broker connection, its upstreams) and answers `503` while one is missing or while the service shuts down. |

Game Session also answers both on its private listener, without a credential, so that a probe on the private
network does not need a place on `game-rest`. They are used in three places:

- `make up` waits until every service is ready (`scripts/wait-ready.sh`).
- The PostgreSQL, RabbitMQ and ingress containers carry Docker health checks; services that need PostgreSQL wait
  for it to be healthy before they start.
- The status page polls every readiness endpoint every 10 seconds.

`make outage-drill` stops PostgreSQL, RabbitMQ and each service in turn and proves that readiness follows the outage
and that everything recovers without a restart.

## Status page

`https://localhost:8443/status` (also linked as **Status** from the footer of the landing and legal pages) shows:

- the overall state: **operational** when every component is up and the newest backup is fresh, **degraded**
  otherwise;
- each component (the Web BFF, Auth, User, Stats, Game Session, both gateways, PostgreSQL and RabbitMQ) with its
  state, response time and the time of its last change;
- the backups: state, time, age and size of the newest backup, and how many are kept.

It is written in English, French and Turkish (`?lang=en|fr|tr`), is rendered on the server with no script, and
refreshes every 15 seconds. `https://localhost:8443/status.json` returns the same data for scripts. The Status
Service and its routes are described in [`backend/status-service/README.md`](../backend/status-service/README.md).

## What is backed up

The `backup` container ([`deploy/backup/backup.sh`](../deploy/backup/backup.sh)) takes a backup when it starts and
then every `BACKUP_INTERVAL` seconds (default 86400, once a day).

| Data | How | File |
| --- | --- | --- |
| The four service databases: `auth`, `users`, `stats`, `gamesession` | `pg_dump --format=custom`, each in one consistent snapshot | `<database>.dump` |
| Uploaded avatar images (the `user-avatars` volume) | `tar` + gzip | `avatars.tar.gz` |

Each backup is a directory in the `backups` volume named after its UTC start time, for example
`20261209T020000Z`. It is written under a `.partial` name, every dump is read back with `pg_restore --list`, a
`SHA256SUMS` file records a checksum of every file, and a `MANIFEST` is written last before the directory gets its
final name. A directory without a `MANIFEST` is never treated as a backup. Backups older than
`BACKUP_RETENTION_DAYS` (default 7) are deleted, but the newest three are always kept.

Not in a backup, on purpose:

| Data | Why |
| --- | --- |
| Database roles and passwords | `deploy/postgres/init-databases.sh` recreates them from `secrets/` on a fresh volume. |
| `secrets/` and `certs/` | They are the keys to the backups and the stack. Keep a copy of `secrets/` together with any off-host copy of the backups; without it a restored stack cannot log in to its own databases. |
| RabbitMQ | It holds no data of record. Events wait in each service's outbox table in PostgreSQL until the broker confirms them, so a restored database re-sends whatever was not yet delivered. |
| Logs | Operational, kept for 14 days (`docs/LOGGING.md`). |

## Commands

| Command | What it does |
| --- | --- |
| `make backup` | Take a backup now. |
| `make backups` | List the complete backups, newest first. |
| `make restore` | **Destructive.** Replace PostgreSQL and the avatar files with the newest backup. `make restore NAME=<backup>` restores a given one. It asks for the backup name before deleting anything. |
| `make dr-drill` | Prove the whole procedure on the running stack (below). |

## Restoring after a loss

Use this when the PostgreSQL volume is lost or its data is wrong (a broken host disk, an accidental
`make clean`, a bad manual change).

1. Make sure `secrets/` is the one the backup was taken with (the database passwords come from it).
2. If the stack is not running, start it with `make up`. The backup job and the status page start with it.
3. Run `make backups` and choose the backup: the newest one, or the last one taken before the bad change.
4. Run `make restore NAME=<backup>` and type the backup name when asked.

`scripts/restore.sh` then:

1. verifies the backup's checksums and every dump, and stops before deleting anything if one fails;
2. stops the four services that write to PostgreSQL, and the backup job;
3. deletes the PostgreSQL volume and starts a fresh PostgreSQL, whose init script recreates the roles and the
   empty databases from `secrets/`;
4. loads each database's dump in a single transaction, so a database is either fully restored or left empty;
5. replaces the avatar files, written as User Service's own user;
6. starts the stack again and waits until every service is ready. Migrations that are newer than the backup apply
   on start, as on any upgrade.

Everything written after the chosen backup is lost (see RPO below).

### When the whole host is lost

The `backups` volume lives on the same host as the database, so it does not survive the loss of the host. To keep
a copy elsewhere, copy the volume and `secrets/` off the host after each backup, for example:

```sh
docker run --rm -v ft-transcendence_backups:/backups:ro -v "$PWD":/out alpine \
  tar -czf /out/backups-$(date -u +%Y%m%d).tar.gz -C /backups .
tar -czf secrets-$(date -u +%Y%m%d).tar.gz secrets/
```

On the new host: clone the repository, put `secrets/` back, run `make up`, unpack the archive into the new
`ft-transcendence_backups` volume the same way, then follow the steps above. This copy is a manual step; the stack
does not ship backups off the host by itself.

## The drill

`make dr-drill` runs the whole procedure on the running stack and fails on any difference:

1. stops the services that write, so nothing changes during the drill;
2. takes a backup and records a fingerprint: the row count and a hash of every row of every table in the four
   databases, and a hash of every avatar file;
3. deletes the PostgreSQL volume and the avatar files and restores the backup with `scripts/restore.sh`;
4. fingerprints again, compares, starts the stack and waits until it is ready, and prints the recovery time.

`make release-check` runs the drill with the other stack suites. While it runs, the status page shows the
outage and then the recovery.

## Recovery objectives

- **RPO** (data that can be lost): up to one `BACKUP_INTERVAL`, one day by default. A backup taken with
  `make backup` just before a risky change brings it to zero for that change.
- **RTO** (time to recover): under a minute on a development machine, from deleting the volume to a ready stack
  (38 s in a `make dr-drill` run; the drill prints it each time). Recovering from the loss of a host adds the time to copy the backups back.
