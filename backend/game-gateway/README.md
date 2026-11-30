# Game Gateway

Holds the room sockets (`GET /ws/v2/rooms/{room_id}`, contract
`collections/v2/game-websocket`) and talks to Game Session over its private
`room.socket` routes (`collections/internal/v1/service-rest-api/09 - Game Gateway Calls`).

The gateway holds no room or game data and makes no membership decision.
Game Session owns rooms, membership and every command; the gateway forwards
messages to it and writes back what it answers.

## Handshake

The checks run in this order, before any upgrade:

1. **Origin.** Exactly one `Origin` equal to `PUBLIC_BASE_URL`, else a bare
   `403`. No cookie is examined.
2. **Upgrade.** A request that isn't a WebSocket upgrade is `400 VALIDATION_ERROR`.
3. **Session.** The credential is the `ft_session` cookie only (no query token,
   header or `ft_refresh`), validated by Auth:
   - an invalid session is `401 UNAUTHORIZED`;
   - an Auth outage is `503`, never a logout.
4. **Room id.** A positive integer, else `404 ROOM_NOT_FOUND`.
5. **Report socket opened** (`PUT /internal/v1/rooms/{room_id}/connections/{user_id}`).
   - Game Session's verdict refuses the handshake with the same status and
     code: `403 NOT_ROOM_MEMBER`, `404 ROOM_NOT_FOUND`, `409 INVALID_ROOM_STATE`.
   - Any other failure is `503 SERVICE_UNAVAILABLE`, never a membership verdict.
6. **Upgrade.** If the upgrade then fails, the member's "last socket closed" is
   reported.

Until Game Session has acknowledged **Report gateway started**
(`DELETE /internal/v1/room-connections`, sent at startup and retried with
backoff), every handshake gets `503` and readiness fails.

## On an open socket

- **Commands.** Every text message goes to Game Session unchanged
  (`POST /internal/v1/rooms/{room_id}/commands`, `X-User-Id` and a lowercase
  `X-Session-Id` from the validated session).
  - One socket's messages are forwarded one at a time, in order, retries
    included.
  - The reply is written to that socket only.
  - If a call still fails after its retries, nothing is written. The client
    may repeat the same `request_id`, and Game Session's ledger answers it once.
- **Closures in a reply.** They close every room socket of the named member with
  the given code (`4403`, `4404`). When the sender is that member, its reply is
  written first.
- **Other messages.** An empty message is ignored, a binary message closes with
  `1003`, and one over 64 KiB closes with `1009`.
- **Multi-tab.** Each tab is a socket; none adds a member. Only the member's
  last room socket on this instance reports "last socket closed". One member's
  reports are serialized, so a late disconnect can never overtake a newer
  connection.
- **Slow clients.** A full send queue closes the socket with `1013`.
- **Keep-alive.** Pings go out every `SOCKET_PING_INTERVAL`. A connection silent
  for `SOCKET_PONG_WAIT` is closed.
- **Shutdown.** Readiness fails, then every socket closes with
  `1001 GOING_AWAY` and each member's last socket is reported. A restart sends
  Report gateway started again.

This revision runs as a single Game Gateway instance (contract, folder `09`).

## Private routes (private listener only)

| Route | Scope, caller | Behaviour |
| --- | --- | --- |
| `GET /internal/v1/connections?user_id=…` | `connections.read`, user-service | Which of the 1–100 requested users hold an open room socket here, ascending |
| `PUT /internal/v1/session-revocations/{session_id}` | `session.revocation.notify`, auth-service | Body `{user_id, cause}`. The session's sockets get the `UNAUTHORIZED` error, then a `4401` close with the cause as reason. Other sessions stay open. Always `204`. For 15 minutes the session can't register a new socket here. |

## Room events from RabbitMQ

Game Session writes every room-socket event to its outbox with the recipient (`outbox_events`, rows with a
`recipient_user_id`). Its relay (#171) publishes them to the topic exchange `room.events`
(`ROOM_EVENTS_EXCHANGE`), routing key = event type, as

```
{"event_id", "event_type", "occurred_at", "room_id", "room_version", "event_sequence", "recipient_user_id", "payload"}
```

The gateway turns each into the contract's frame `{"type", "event_id", "room_id", "sent_at", "payload"}` with
`event_id` = `evt_<event_sequence>` and delivers it to every socket of the recipient **for that room**
(`internal/events`). The first `room.state` after a connect arrives this way.

- **`socket.close`** is not a frame: it closes the recipient's sockets for the room with the `code` and
  `reason` of its payload. Only 4000 to 4999 is accepted, the rule the gateway already applies to the
  closures Game Session returns with a command.
- **One queue per instance.** Each connection declares its own queue (unnamed, exclusive, auto-delete) bound
  with `#`; the exchange carries only room-socket traffic. Nothing is replayed: after a reconnect the next
  `room.state` is authoritative (contract). An event for a user with no socket here is acknowledged and
  dropped.
- **Acknowledgement.** After the event was offered to the sockets, or when its `event_id` was already
  delivered (the last 8192 ids are remembered). A message that cannot be projected (not JSON, bad shape,
  a close code outside 4000 to 4999) is rejected without requeue, goes to `ROOM_EVENTS_DEAD_LETTER_EXCHANGE`
  (`room.events.dlx`) when the topology has one, and the next messages are processed.
- **Failures.** The consumer reconnects with backoff (1 s to 30 s). It does not affect `/readyz`.

The message format is **proposed, not agreed**: see the comment on #89.

## Not done yet

- **Publisher.** Nothing publishes to `room.events` yet: the relay is #171 and the exchange is #189 (#330).
  Until both exist a room socket is admitted but receives nothing.

Game Session serves the `room.socket` routes (`PUT`/`DELETE
/internal/v1/rooms/{room_id}/connections/{user_id}`, `DELETE
/internal/v1/room-connections`, `POST /internal/v1/rooms/{room_id}/commands`).
This module's tests use a stub that implements the contract; `make
integration-test` runs the gateway against the real service.

## Build and test

From `backend/`:

```
cd game-gateway && gofmt -l . && GOWORK=off go vet ./... && GOWORK=off go test -race -count=1 ./...
docker build -f game-gateway/Dockerfile .
```
