# ft_transcendence

Go backend services and the React frontend of `ft_transcendence`, a real-time multiplayer word-association game
inspired by Codenames.

## Branch

This is the `backend` development branch, based on `main` and periodically synchronized with `origin/main`. Stable, verified work merges back into `main` through a reviewed Pull Request.

## Related branches

- `main` — primary integration branch, canonical integrated project state.
- `frontend` — React frontend implementation; its `frontend/` directory is merged here and served by the stack.
- `game` — room/game domain implementation and tests; transport and persistence integration require verification.
- `auth-service` — authentication and User Service work, including subsystem PRs; this does not imply integration into `main`.
- `bruno` — REST and WebSocket API contract (Bruno collection); treat it as the source of truth for endpoints, payloads and events.
- `ui-design` — visual design system and reference assets.

## Run it

On this branch the eight Go services and the frontend build and run as one stack. You need Docker (Compose v2) and `openssl`:

```
make up                # creates secrets and a local TLS certificate, builds, starts, waits until ready
make security-test     # negative and least-privilege checks against the running stack
make integration-test  # gateway and Auth admission and revocation, with a real WebSocket client
make flows-test        # registration while User Service is down, friends and blocks, presence
make rotation-drill    # a service credential rotates with no downtime
make outage-drill      # PostgreSQL, RabbitMQ and each service go away and come back; nothing needs a restart
make upgrade-test      # each database keeps its data when migrated from an older version
make concurrency-test  # sixteen users act at the same moment
make release-check     # every module's tests with the race detector against real PostgreSQL, RabbitMQ and
                       # Redis, then the stack suites; writes the evidence report to release-evidence/
make down              # stop, keeping the data
```

The app answers on `https://localhost:8443` (the frontend, with `/api` and `/ws` on the same origin) with a
self-signed certificate. `make help` lists every target.

- **`docs/DEPLOY.md`**: services and who owns them, networks, secrets and how a credential rotates, what each
  verification suite proves and does not prove, and the **known gaps** table.
- **`docs/SCHEMA.md`**: every table of the four databases, generated from the migrations
  (`make schema-doc`; `make release-check` fails when it is stale).
- **`docs/LOGGING.md`**: what is logged, the retention limits and how the 14-day limit is enforced.
- **`backend/<service>/README.md`**: each service's routes, configuration and tests.
- **`frontend/ARCHITECTURE.md`** and **`frontend/README.md`**: the frontend's structure, styling and contract rules,
  and how to run it on its own with the development server and the mocks.

## Status

The services build, start and pass the suites above on one machine. That is not "complete":

- **Events do not flow end to end yet.** The RabbitMQ topology (#189), the publishers of User Service's and Game
  Session's outbox events (#141, #171) and their consumers are being built; until they land, room sockets are
  admitted but receive no room events and the notification socket receives no social events.
- **The frontend is served by the stack**, but the full evaluation flow has not been checked against it end to end
  (#26).
- The remaining gaps are in the *Known gaps* table of `docs/DEPLOY.md`, each with its owner.

What a given run proved, with the commit, the host and the counts, is in the report `make release-check` writes
and, for pull requests, in the `backend-check` workflow (when it is enabled).
