*This project has been created as part of the 42 curriculum by yidemir, fguryel, bekinci-, aaydogdu.*

# ft_transcendence

A real-time multiplayer word-association game for the web, built for 42's `ft_transcendence`. Two teams race to find
their own words on a shared board of 25 cards. Each team's Spymaster gives one-word clues, and the team's Operatives
guess which cards the clue points to.

## Table of Contents

- [Description](#description)
- [Instructions](#instructions)
- [Team Information](#team-information)
- [Project Management](#project-management)
- [Technical Stack](#technical-stack)
- [Database Schema](#database-schema)
- [Features List](#features-list)
- [Modules](#modules)
- [Individual Contributions](#individual-contributions)
- [Resources](#resources)
- [Known Limitations](#known-limitations)
- [Repository Guide](#repository-guide)
- [License and Credits](#license-and-credits)

## Description

ft_transcendence is the final project of the 42 Common Core. Its goal is a complete, secure web application built by a
team: a real-time multiplayer game with user accounts, social features and a backend split into services.

ft_transcendence is a browser game for four to twenty players. A player registers with an email address and a
password or signs in with Google. From the Lobby, the player creates a room or joins one with its six-character code.
Inside the room, each member claims a team (Red or Blue) and a role (Spymaster or Operative) and marks themselves
ready. When both teams are staffed and everyone is ready, the room counts down and the match starts.

The server is authoritative for everything that matters. It generates the board, keeps the turn order and the score,
and decides the winner. Each player receives only what their role may see: Spymasters see every card's color, while
Operatives see a card's color only after it is revealed. A dropped connection does not end a match. The player
reconnects into the same seat, and a team that loses a player pauses the match until the seat is filled or a deadline
ends it. After a match, the members see the result and are back in the room's lobby a few seconds later, ready for the next game.

### Key Features

- Live matches for 4 to 20 players in two teams, with clue, guess, pass, turn timer, win and assassin rules enforced
  on the server.
- Role-safe game state: Operatives never receive unrevealed card colors, before or after a reconnect.
- Rooms with a shareable code, a host who sets capacity, turn timer and word language, and can remove a member.
- Reconnection, paused matches and a staffing deadline when a seated player leaves.
- Accounts with email and password or Google sign-in, sessions in HttpOnly cookies, and silent session renewal.
- Profiles with avatar presets or uploaded images, levels, wins and losses, and match history.
- Friends, friend requests, blocks, player reports and live online status.
- Self-service account deletion that removes the user's data from every service.
- An interface in English, French and Turkish, with board word packs in the same three languages.
- A custom design system: design tokens, typography, icons and reusable components.
- Privacy Policy and Terms of Service pages, linked from every page footer.
- A public status page with every service's health, automated daily backups of all data, and a tested
  disaster-recovery procedure.
- Tested in Chrome, Firefox and Safari.

## Instructions

### Prerequisites

| Tool | Version | Used for |
| --- | --- | --- |
| Docker Engine | 29 (tested with 29.10) | Building and running every service |
| Docker Compose plugin | 2 or later (tested with 5.8) | Starting the stack with one command |
| GNU Make | 3.81 or later | The `make` targets below |
| OpenSSL | 3 (tested with 3.4) | The local TLS certificate and the generated secrets |
| A web browser | latest stable Google Chrome, Mozilla Firefox or Apple Safari ([`docs/BROWSERS.md`](docs/BROWSERS.md)) | Playing the game |

No local Go or Node.js installation is needed: every service and the frontend build inside Docker.

### Configuration

- **Secrets** are generated, not written by hand. `make up` creates every missing secret under `secrets/` (database
  passwords, service credentials, the JWT signing key and the broker accounts) and never overwrites an existing one.
  The `secrets/` directory and `.env` are ignored by Git.
- **`.env`** is optional. Copy `.env.example` to `.env` only to change a default:
  - `INGRESS_PORT` (default `8443`) is the host port of the HTTPS entry point.
  - `PUBLIC_BASE_URL` (default `https://localhost:8443`) is the origin a browser uses.
  - `GOOGLE_CLIENT_ID` turns on Google sign-in.
- **Google sign-in** is off until `GOOGLE_CLIENT_ID` is set in `.env` and the client secret is written to
  `secrets/google_client_secret`. The steps, including the redirect URI to register at Google, are in
  [`docs/DEPLOY.md`](docs/DEPLOY.md#google-sign-in).

### Execution

```sh
git clone https://github.com/ygtdmr/ft_transcendence.git
cd ft_transcendence
make up
```

`make up` creates the secrets and a self-signed TLS certificate, builds and starts the whole stack, loads the RabbitMQ
topology and waits until every service reports ready. Then open <https://localhost:8443> and accept the self-signed
certificate. The frontend, `/api` and `/ws` share that one origin.

| Command | What it does |
| --- | --- |
| `make up` | Create secrets and certificate, build, start and wait until ready |
| `make down` | Stop the stack and keep its data |
| `make restart` | Rebuild and recreate the services, keeping data |
| `make logs` | Follow the logs of every service |
| `make backup` | Take a backup of every database and the avatar files now |
| `make restore` | Restore a backup after data loss (destructive; asks first) |
| `make help` | List every target |

The status page is at <https://localhost:8443/status>. Backups, restores and the recovery procedure are described in
[`docs/DISASTER-RECOVERY.md`](docs/DISASTER-RECOVERY.md).

### Verification

These suites run against the running stack. `make release-check` runs all of them, plus every module's tests with the
race detector against real PostgreSQL and RabbitMQ, and writes an evidence report to `release-evidence/`.

| Command | What it proves |
| --- | --- |
| `make security-test` | Negative and least-privilege checks: admission, origins, cookies, private routes |
| `make integration-test` | Gateway and Auth admission and session revocation, with a real WebSocket client |
| `make flows-test` | Registration while User Service is down, friends and blocks, presence |
| `make concurrency-test` | Sixteen users act at the same moment and the invariants hold |
| `make outage-drill` | PostgreSQL, RabbitMQ and each service go away and come back without a restart |
| `make rotation-drill` | A service credential rotates with no downtime |
| `make upgrade-test` | Each database keeps its data when migrated from an older version |
| `make dr-drill` | The PostgreSQL volume is deleted and a backup brings back every row and every avatar file |

The frontend can also run on its own with in-memory mocks for REST and both sockets. See
[`frontend/README.md`](frontend/README.md).

## Team Information

| Member | 42 login | GitHub | Role | Responsibilities |
| --- | --- | --- | --- | --- |
| Yiğit | `yidemir` | `ygtdmr` | Team Lead, Technical Lead and Architect, Backend Lead, Frontend Lead, Developer | System architecture and API contracts; Auth, User, Stats and Web BFF services; the whole frontend; integration and final verification; assigns and reviews backend work with Furkan |
| Furkan | `fguryel` | `guryelf` | Project Manager and Scrum Master, Developer | Planning and follow-up; DevOps, Docker Compose and ingress; security policy; shared backend libraries; Game Gateway and Notification Gateway; the verification suites and CI |
| Berçem | `bekinci-` | `BercemES` | Product Owner, Developer | Product scope and game rules; Game Session: game engine, rooms, board generator, the room WebSocket protocol and its persistence |
| Ayşe | `aaydogdu` | `zehraxaa` | Developer | RabbitMQ topology; the outbox relays that publish Game Session and User Service events; independent QA test suites |

Two former members contributed before leaving the project:

- **Umut** (42 login `usogukpi`, GitHub `UmutSogukpinar`): the first Auth Service, with registration, login, the session lifecycle and its
  migrations.
- **Beşir** (42 login `mmunajed`, GitHub `Melovii`): User Service bootstrap, its PostgreSQL schema and idempotent profile provisioning, and the
  first leave-penalty computation.

## Project Management

- **Organization.** The team met weekly to review progress, agree on decisions and split the next work. Each service
  has one owner who controls its code and migrations; contributors working inside another member's service follow
  that owner's rules. Yiğit and Furkan assign and review backend work, and Yiğit owns the frontend.
- **Contract first.** The REST and WebSocket contract was written first, as a [Bruno](https://www.usebruno.com/)
  collection on the `bruno` branch. Frontend and backend were built against it in parallel; the frontend used mocks
  of both sockets and the REST API until the services were ready.
- **Tasks.** GitHub Issues hold every task, with an owner, acceptance criteria and dependencies. Work lands through
  pull requests that reference their issue, follow Conventional Commits and are reviewed before they merge.
- **Decisions and documentation.** Notion holds the project brief, the architecture, the selected modules, team roles
  and the record of decisions.
- **Communication.** Weekly meetings in person at the 42 campus and over Google Meet or Zoom, plus discussion on
  GitHub issues and pull requests.

## Technical Stack

| Layer | Technology |
| --- | --- |
| Frontend | React 19, TypeScript, Vite, React Router, Zustand, Tailwind CSS v4 with design tokens, i18next, Font Awesome |
| Backend | Go 1.27 with the Gin framework, in seven services |
| Real time | WebSockets with `gorilla/websocket`, served by two gateways |
| Messaging | RabbitMQ with publisher confirms, fed by transactional outboxes |
| Database | PostgreSQL 17, one database and one login role per service |
| Database access | GORM in every service that owns a database, on a `pgx` connection pool; SQL migrations with golang-migrate |
| Entry point | nginx (unprivileged image) for TLS, static files and routing |
| Containers | Docker and Docker Compose, started with one command |
| API contract | Bruno collections (`bruno` branch) |

### Services

```mermaid
flowchart LR
    Browser["Browser (React SPA)"] -->|HTTPS| Ingress
    Browser -->|WSS| Ingress
    Ingress -->|"/api"| BFF["Web BFF"]
    Ingress -->|"/ws/v2/rooms"| GG["Game Gateway"]
    Ingress -->|"/ws/v2/notifications"| NG["Notification Gateway"]
    BFF --> Auth["Auth Service"]
    BFF --> User["User Service"]
    BFF --> Stats["Stats Service"]
    BFF --> Game["Game Session"]
    GG --> Game
    Game -->|"room.events, game.events"| MQ[(RabbitMQ)]
    User -->|"user.events"| MQ
    MQ --> GG
    MQ --> NG
    MQ --> Stats
    Auth --> PG[(PostgreSQL)]
    User --> PG
    Stats --> PG
    Game --> PG
```

| Service | Responsibility |
| --- | --- |
| Ingress | Terminates TLS, serves the built frontend and routes `/api` and `/ws` on one origin |
| Web BFF | The single entry point for browser REST calls: checks the session, then forwards to the owning service |
| Auth Service | Accounts, password hashing, sessions, refresh-token rotation, Google sign-in, account-deletion steps |
| User Service | Profiles, avatars, friends, blocks, reports, presence queries and the account-deletion coordinator |
| Stats Service | Finalized match results, wins and losses, levels derived from wins, match history and penalty points |
| Game Session | Rooms, membership, the game engine and board generator, the room protocol, deadlines and match results |
| Game Gateway | Holds the room sockets and delivers each member's room and game events |
| Notification Gateway | Holds each signed-in user's notification socket and delivers social and profile events |
| Status Service | Polls every component's readiness and serves the public status page with the age of the newest backup |
| Backup job | Backs up the four databases and the avatar files at start and once a day, and checks every backup |

### Technical Choices

- **React and TypeScript** give typed, component-based UI code. A feature-based folder structure keeps auth, room,
  game, friends, profile and stats separate, and Zustand keeps session, connection, room and game state in small,
  separate stores.
- **Go and Gin** suit many concurrent connections and small, independent services with predictable performance and
  simple deployment as single binaries.
- **PostgreSQL** gives transactions and row locks. Game Session serializes conflicting room commands with them, and
  each service writes its outgoing events in the same transaction as the change (transactional outbox).
- **RabbitMQ** carries events between services with publisher confirms and dead-letter queues, so a crash or a
  restart does not lose an event.
- **HttpOnly cookies** carry the session for REST calls and WebSocket upgrades alike, so no credential is ever visible
  to JavaScript.

## Database Schema

Every service owns one PostgreSQL database and one login role, and each role is refused on every other database.
Services refer to each other's data by id (a user id, a room id), never by foreign key. The complete, generated
description of every table, column, type and key is in [`docs/SCHEMA.md`](docs/SCHEMA.md) (`make schema-doc`
rebuilds it from the migrations).

### Auth Service (`auth`)

```mermaid
erDiagram
    users ||--o{ sessions : "has"
    sessions ||--o{ refresh_tokens : "rotates"
    users ||--o{ oauth_links : "signs in with"
    users ||--o| provisioning_operations : "is provisioned by"
    users {
        bigint id PK "never reused"
        text email UK
        text username
        text password_hash "bcrypt; null for Google-only accounts"
        text status
    }
    sessions {
        uuid id PK
        bigint user_id FK
        timestamptz revoked_at
    }
    refresh_tokens {
        uuid id PK
        uuid session_id FK
        text token_hash "only a hash is stored"
        timestamptz expires_at
        uuid replaced_by "next token in the rotation"
    }
    oauth_links {
        text provider PK
        text subject PK
        bigint user_id FK
    }
```

Also: `oauth_states` (single-use OAuth `state` values), `session_revocations` and `account_deletions`.

### User Service (`users`)

```mermaid
erDiagram
    profiles ||--o{ friend_requests : "sends or receives"
    profiles ||--o{ friendships : "belongs to"
    profiles ||--o{ blocks : "blocks or is blocked"
    profiles {
        bigint user_id PK "the Auth account id"
        text username UK
        text avatar_kind "preset or upload"
        text avatar_ref
    }
    friend_requests {
        bigint id PK
        bigint requester_id FK
        bigint addressee_id FK
        text state
        timestamptz resolved_at
    }
    friendships {
        bigint user_low PK
        bigint user_high PK
        bool active "false while a block suspends it"
    }
    blocks {
        bigint blocker_id PK
        bigint blocked_id PK
    }
    outbox {
        bigint id PK
        uuid event_id UK
        text event_type
        jsonb payload
        timestamptz published_at
        int attempts
        timestamptz next_attempt_at
    }
```

Also: `reports`, `provisioning_operations` and `deletion_operations` (durable account-deletion progress).

### Stats Service (`stats`)

```mermaid
erDiagram
    matches ||--o{ match_participants : "has"
    matches {
        bigint game_id PK
        bigint room_id
        text winner
        text end_reason
        int score_red
        int score_blue
        timestamptz finished_at
    }
    match_participants {
        bigint game_id FK
        bigint user_id "null after account deletion"
        text username
        text team
        text role
    }
    user_stats {
        bigint user_id PK
        int wins
        int losses
        int penalty_points
    }
    penalties {
        text event_id PK
        bigint user_id
        bigint game_id
        text reason
        int points
    }
```

Also: `deleted_users`, which keeps account cleanup idempotent.

### Game Session (`gamesession`)

```mermaid
erDiagram
    rooms ||--o{ room_members : "has"
    rooms ||--o{ games : "hosts"
    games ||--o{ game_cards : "has 25"
    games ||--o{ game_players : "seats"
    games ||--o{ game_history : "records"
    rooms {
        bigint room_id PK
        varchar room_code UK "six characters"
        varchar status
        bigint host_user_id
        int max_players
        int turn_timer_seconds
        text language
        bigint event_sequence
    }
    room_members {
        bigint room_id FK
        bigint user_id
        varchar state
        varchar team
        varchar role
        bool ready
        timestamptz grace_ends_at
    }
    games {
        bigint game_id PK
        bigint room_id FK
        varchar phase
        varchar current_team
        text clue_word
        int guesses_remaining
        timestamptz turn_deadline_at
        varchar winner
        varchar end_reason
    }
    game_cards {
        bigint game_id FK
        int card_id
        text word
        varchar color "sent to an Operative only once revealed"
        bool revealed
    }
    outbox_events {
        uuid event_id PK
        bigint room_id
        text event_type
        bigint recipient_user_id
        bigint event_sequence
        timestamptz published_at
    }
```

Also: `command_ledger` (idempotent room commands), `session_departures` and `account_cleanups`.

The diagrams show the key fields; [`docs/SCHEMA.md`](docs/SCHEMA.md) lists every column and its exact type.

## Features List

| Feature | Description | Team members |
| --- | --- | --- |
| Registration and login | Email, username and password with validation on both sides; bcrypt-hashed passwords; rate limits | Yiğit, Umut |
| Sessions | `ft_session` and rotating `ft_refresh` HttpOnly cookies; silent renewal; revocation closes the user's sockets | Yiğit, Umut, Furkan |
| Google sign-in | OAuth 2.0 with PKCE and a single-use `state`; creates or links an account | Yiğit |
| Lobby | Create a room, join one by code with a live preview, see online friends | Yiğit |
| Rooms | Team and role seats, ready state, host controls (capacity, turn timer, word language, remove a member), countdown | Berçem, Yiğit |
| Game | 25-card board from the word pack, clues, guesses, pass, turn timer, win and assassin endings | Berçem, Yiğit |
| Role-safe state | Card colors are filtered per recipient; Operatives see only revealed colors | Berçem, Furkan |
| Reconnection and pauses | Reconnect into the same seat; a deficient team pauses the match until a seat is filled or a deadline ends it; leave penalties | Berçem, Furkan, Yiğit, Beşir |
| Post-game | Results screen with every card revealed; each member returns to the reusable room's lobby, by choice or automatically 10 seconds after the end | Berçem, Yiğit |
| Profiles | Own and public profiles, username changes, avatar presets and uploads, levels, wins and losses, and the own leave penalty points | Yiğit, Beşir |
| Match history | Each player's finished matches, with team, role, opponents, result and score | Yiğit |
| Friends and blocks | Friend requests, accept, decline, cancel, remove, block and unblock, all live on both sides | Yiğit |
| Presence | Online status from both gateways, and "unknown" instead of "offline" while a gateway's registry is lost | Yiğit, Furkan |
| Player reports | Report a player with a reason | Yiğit |
| Account deletion | Typed confirmation; Auth, User, Game Session and Stats each delete their own data; resumes after a crash | Yiğit, Berçem |
| Event delivery | Transactional outboxes, RabbitMQ with confirms and dead-letter queues, delivery to every open tab, deduplication | Ayşe, Furkan, Berçem, Yiğit |
| Languages | English, French and Turkish interface, switchable at any time; board words in the same three languages | Yiğit, Berçem |
| Design system | Tokens, typography, icons and reusable components, responsive from phone to desktop, keyboard accessible | Yiğit |
| Legal pages | Privacy Policy and Terms of Service with real content, linked from every footer | Yiğit |
| Deployment and security | One-command start, TLS, least-privilege database roles and broker accounts, per-caller service credentials, secrets as files | Furkan |
| Verification | Security, integration, flow, concurrency, outage, rotation and upgrade suites, and CI | Furkan, Yiğit, Ayşe |
| Status page | Public page with each component's state, response time and last change, and the backups' state, in three languages | Yiğit |
| Backups and disaster recovery | Daily verified backups of every database and the avatar files, 7-day retention, `make restore`, and a drill that proves the restore | Yiğit |
| Browser support | Every flow tested in Chrome, Firefox and Safari; limitations documented | Berçem, Furkan, Yiğit |

## Modules

The project claims **13 modules: 7 Major and 6 Minor, for 20 points** (7 × 2 + 6 × 1). The subject requires 14
points and counts at most 5 bonus points, so at most 19 count; the sixth bonus point keeps that total if one module
is not validated.

| # | Module | Type | Points | Team members |
| --- | --- | --- | --- | --- |
| 1 | Complete web-based game | Major | 2 | Berçem, Yiğit |
| 2 | Remote players | Major | 2 | Berçem, Furkan, Yiğit |
| 3 | Multiplayer game (more than two players) | Major | 2 | Berçem, Yiğit |
| 4 | Real-time features using WebSockets | Major | 2 | Furkan, Berçem, Ayşe, Yiğit |
| 5 | Frontend and backend frameworks | Major | 2 | Yiğit, Furkan, Berçem |
| 6 | Standard user management and authentication | Major | 2 | Yiğit, Umut, Beşir |
| 7 | Backend as microservices | Major | 2 | Furkan, Yiğit, Berçem, Ayşe |
| 8 | Remote authentication with OAuth 2.0 (Google) | Minor | 1 | Yiğit |
| 9 | ORM for the database | Minor | 1 | Berçem, Yiğit |
| 10 | Multiple languages (at least three) | Minor | 1 | Yiğit |
| 11 | Custom-made design system | Minor | 1 | Yiğit |
| 12 | Support for additional browsers (Firefox, Safari) | Minor | 1 | Berçem, Furkan, Yiğit |
| 13 | Health check and status page with automated backups and disaster recovery | Minor | 1 | Yiğit |
| | **Total** | **7 Major + 6 Minor** | **20** (19 counted at most) | |

### Module Details

1. **Complete web-based game**
   - *Why:* a team word game with hidden information, turns and real-time play exercises every part of a live
     multiplayer system, and it is the core of the project.
   - *How:* Game Session holds the rules: board generation from a 400-word pack, clue validation, guesses, pass, an
     optional turn timer, and the two ways a match ends (a team reveals all its cards, or the assassin is revealed).
     The frontend renders the board for both roles and never decides an outcome itself.
2. **Remote players**
   - *Why:* the game is meant to be played by friends on their own computers, so dropped connections and late
     players are normal situations, not errors.
   - *How:* players on different computers play through the Game Gateway. A dropped socket keeps the member's seat
     for a grace period; on reconnect, the server sends a fresh, role-safe `room.state` instead of replaying events.
     When a departure leaves a team without its Spymaster or without Operatives, the match pauses with a server
     deadline and resumes when the seat is filled, or is cancelled when the deadline passes.
3. **Multiplayer game (more than two players)**
   - *Why:* the game needs at least four players in two teams, so it cannot exist as a two-player game.
   - *How:* a room holds 4 to 20 members in two teams of one Spymaster and one or more Operatives. All players see
     the same board in real time. Game Session serializes conflicting commands with row locks and records each
     command's id, so a repeated command does not apply twice.
4. **Real-time features using WebSockets**
   - *Why:* clues, guesses, seats, friend requests and online status must reach every player at once, without
     polling.
   - *How:* two socket kinds serve the app: the room socket (`/ws/v2/rooms/{id}`) for room and game events, and the
     notification socket (`/ws/v2/notifications`) for friend, profile and presence changes. Both gateways admit a
     socket only with a valid session cookie and a same-site `Origin`, deliver every event to each open tab, and
     close sockets with defined codes when a session ends or a member is removed. Events travel from the services'
     outboxes through RabbitMQ, with deduplication by `event_id`.
5. **Frontend and backend frameworks**
   - *Why:* frameworks give structure, routing and tested building blocks, so the team could spend its time on the
     game and its services.
   - *How:* React with TypeScript on the frontend; Gin in every Go service on the backend.
6. **Standard user management and authentication**
   - *Why:* players need an identity to keep friends, statistics and match history, and to be found by others.
   - *How:* users register, log in, edit their username, choose an avatar preset or upload an image (JPEG, PNG or
     WebP under 2 MiB, checked on the server) and get a default avatar until they choose one, add and remove friends, see friends' online status, and view profile
     pages with level, wins, losses and match history. Passwords are hashed with bcrypt; credentials live only in
     HttpOnly cookies.
7. **Backend as microservices**
   - *Why:* authentication, social data, statistics and live games change at different rates and fail in different
     ways; separate services keep each one small, owned by one member and replaceable.
   - *How:* seven Go services, each with a single responsibility, its own database and login role, its own
     migrations and its own README. They talk over private REST APIs, where each caller holds its own service
     credential with limited scopes, and over RabbitMQ events. No service reads another service's tables.
8. **Remote authentication with OAuth 2.0 (Google)**
   - *Why:* signing in with an existing Google account removes the need for a new password.
   - *How:* Google sign-in uses the authorization-code flow with PKCE (`S256`) and a single-use `state`. The first
     sign-in creates an account without a password; later sign-ins open a session for the linked account. It
     issues the same cookies as a password login.
9. **ORM for the database**
   - *Why:* an ORM maps each service's tables to Go types and keeps its transactions readable.
   - *How:* all four services that own a database access PostgreSQL through GORM: Game Session (rooms, members,
     games, cards, history, the command ledger and the outbox), Auth (accounts, sessions, refresh tokens, OAuth
     state, provisioning and deletion), User (profiles, friends, requests, blocks, reports, deletion and the
     outbox) and Stats (matches, counters, penalties and cleanup). Their repositories use GORM models, queries and
     transactions on the service's `pgx` pool. PostgreSQL advisory locks and calls to SQL functions go through
     GORM as SQL, since they have no ORM form. Each schema is owned by its SQL migrations.
10. **Multiple languages**
    - *Why:* the team and its players speak Turkish, English and French, and a word game is played in a language.
    - *How:* the whole interface is translated into English, French and Turkish with i18next, including error
      messages and accessible labels. A switcher on every page changes the language at once and remembers it. Each
      room also picks the language of its board words.
11. **Custom-made design system**
    - *Why:* a game needs its own look, and one set of tokens and components keeps every screen consistent and
      accessible.
    - *How:* a Tailwind CSS v4 theme of design tokens (palette, typography with Baloo 2, spacing, radii, shadows,
      motion) and reusable components in `frontend/src/shared/ui`: `Button`, `ButtonIcon`, `Input`, `Textarea`,
      `Avatar`, `Badge`, `Card`, `Dialog`, `ConfirmDialog`, `Toast`, `WordCard`, `Alert`, `Skeleton`,
      `LoadingState`, `ErrorState` and `Icon`, documented in
      [`frontend/src/shared/ui/README.md`](frontend/src/shared/ui/README.md).
12. **Support for additional browsers**
    - *Why:* players join a room from their own computers, and not every player uses Chrome; a match mixes browsers.
    - *How:* the application relies only on standards all three engines implement (Blink, Gecko, WebKit). Every flow,
      from registration to a full match, reconnection and account deletion, is tested in Firefox and Safari as well
      as Chrome, with the console open and at phone and desktop widths. The procedure, the results and the
      browser-specific limitations are in [`docs/BROWSERS.md`](docs/BROWSERS.md).
13. **Health check and status page system with automated backups and disaster recovery**
    - *Why:* a multi-service stack fails in parts. Players and the team need to see which part is down, and the
      accounts, friendships and match history must survive the loss of the database.
    - *How:* every service answers `/healthz` and `/readyz`. The Status Service polls them, PostgreSQL and RabbitMQ
      every 10 seconds and serves `/status` (in the three languages, linked from the footer) and `/status.json`,
      including the age of the newest backup. The backup job dumps the four databases with `pg_dump` and archives
      the avatar files at start and once a day, verifies each backup and keeps 7 days. `make restore` rebuilds
      PostgreSQL from a backup, and `make dr-drill` proves it: it deletes the database volume, restores, and checks
      every row and file against a fingerprint taken before. The procedure, RPO and RTO are in
      [`docs/DISASTER-RECOVERY.md`](docs/DISASTER-RECOVERY.md).

## Individual Contributions

### Yiğit (`ygtdmr`)

- **Architecture and contracts.** Designed the service split, the cookie-based authentication across REST and
  WebSocket, and the Game v2 room model, and wrote and maintained the Bruno contract that every service and the
  frontend follow.
- **Auth Service.** Refresh-token rotation, session reads, revocation, Google sign-in with PKCE, provisioning of new
  accounts through User Service, and Auth's steps of account deletion.
- **User Service.** Profiles, username changes, avatar presets and uploads, friends, blocks, reports, presence
  aggregation from both gateways, the transactional outbox and the account-deletion coordinator.
- **Stats Service and Web BFF.** Match ingestion, levels and history, penalty points; the BFF that checks sessions and
  forwards REST calls.
- **Database access.** Moved Auth, User and Stats to GORM, so every service that owns a database uses the ORM.
- **Operations.** The Status Service and its status page, the backup job, the restore procedure and the
  disaster-recovery drill; tested the application in Safari.
- **Frontend.** The whole React application: every page and flow, the REST and socket clients with reconnection, the
  mocks, the design system, the three translations and the legal pages.
- **Challenge.** Two members left mid-project, and their User and Stats work moved to Yiğit. Writing the contract
  first in Bruno let the frontend and the services move in parallel and made the handover possible without blocking
  the rest of the team.

### Furkan (`guryelf`)

- **Infrastructure.** Docker Compose, the nginx ingress, TLS, the one-command start, secret generation, networks, and
  least-privilege database roles and broker accounts.
- **Gateways.** The Game Gateway and the Notification Gateway: session and origin admission, socket registries,
  delivery from RabbitMQ to every tab, and close codes.
- **Shared libraries.** Configuration, structured logging with request ids, health and readiness, private-API
  credentials and the shared event queue consumer.
- **Verification.** The security, integration, flow, concurrency, outage, rotation and upgrade suites,
  `make release-check`, CI and the vulnerability scan.
- **Browser testing.** Tested the application in Firefox.
- **Challenge.** Proving behavior across many services on one machine. The suites start from a clean stack, stop and
  restart real dependencies, and record what each run proved.

### Berçem (`BercemES`)

- **Game engine and rooms.** Board generation, clue and guess rules, turns, the turn timer and win conditions; rooms,
  membership, seating, readiness, the countdown and post-game return.
- **Game Session service.** The room WebSocket protocol, the per-recipient projection that hides card colors from
  Operatives, persistence with GORM, the command ledger, the transactional outbox, leave penalties, staffing pauses
  and deadlines.
- **Browser testing.** Tested the application in Chrome, the reference browser for the other two.
- **Challenge.** Keeping a running match consistent when several players act at once or leave mid-turn. Room commands
  run under a row lock, each command is recorded once, and a deficient team pauses the match with a server deadline
  instead of ending it at once.

### Ayşe (`zehraxaa`)

- **Messaging.** The RabbitMQ topology: exchanges, queues, dead-letter routing and its operation guide.
- **Outbox relays.** Game Session's relay to `game.events` and `room.events`, and User Service's publisher to
  `user.events`, both with publisher confirms.
- **Quality assurance.** Independent QA test suites kept in a separate private repository.
- **Challenge.** Delivering events at least once without losing or repeating side effects: rows are marked published
  only after the broker confirms them, and consumers deduplicate by `event_id`.

### Former Members

- **Umut (`UmutSogukpinar`).** The first Auth Service: registration, login, session lifecycle with durable revocation,
  the account migrations and their tests.
- **Beşir (`Melovii`).** User Service bootstrap and PostgreSQL schema, idempotent profile provisioning with a payload
  fingerprint, internal route protection, and the first leave-penalty computation.

## Resources

### References

- The `ft_transcendence` subject and evaluation sheet (42 intranet)
- [React](https://react.dev/learn), [TypeScript Handbook](https://www.typescriptlang.org/docs/handbook/intro.html),
  [React Router](https://reactrouter.com/), [Zustand](https://zustand.docs.pmnd.rs/),
  [Tailwind CSS](https://tailwindcss.com/docs), [i18next](https://www.i18next.com/), [Vite](https://vite.dev/guide/)
- [Go documentation](https://go.dev/doc/), [Gin](https://gin-gonic.com/docs/),
  [gorilla/websocket](https://pkg.go.dev/github.com/gorilla/websocket), [GORM](https://gorm.io/docs/),
  [pgx](https://pkg.go.dev/github.com/jackc/pgx/v5)
- [PostgreSQL documentation](https://www.postgresql.org/docs/), in particular explicit locking and `SKIP LOCKED`
- [RabbitMQ: publisher confirms and consumer acknowledgements](https://www.rabbitmq.com/docs/confirms) and
  [dead-letter exchanges](https://www.rabbitmq.com/docs/dlx)
- [Transactional outbox pattern](https://microservices.io/patterns/data/transactional-outbox.html)
- [RFC 6749: OAuth 2.0](https://www.rfc-editor.org/rfc/rfc6749), [RFC 7636: PKCE](https://www.rfc-editor.org/rfc/rfc7636),
  [Google OpenID Connect](https://developers.google.com/identity/openid-connect/openid-connect)
- [RFC 6455: The WebSocket Protocol](https://www.rfc-editor.org/rfc/rfc6455)
- [OWASP Password Storage](https://cheatsheetseries.owasp.org/cheatsheets/Password_Storage_Cheat_Sheet.html) and
  [Session Management](https://cheatsheetseries.owasp.org/cheatsheets/Session_Management_Cheat_Sheet.html) cheat sheets
- [Docker Compose](https://docs.docker.com/compose/) and [nginx](https://nginx.org/en/docs/)
- [Bruno](https://docs.usebruno.com/) for the API collections
- [WAI-ARIA Authoring Practices](https://www.w3.org/WAI/ARIA/apg/) for dialogs, focus and keyboard use

### AI Usage

The team used AI tools only for planning and for gathering information. All operational work on the project was
carried out by the team members, and every decision was taken by the team.

**Planning**

- Breaking the subject and the selected modules into tasks with acceptance criteria and dependencies, before the team
  turned them into GitHub issues.
- Comparing options before a team decision: service boundaries, how events travel between services, session and
  cookie handling, and how a match behaves when a player leaves.
- Checking the module selection and its point count against the subject's rules.

**Gathering information**

- Reading the subject and the evaluation sheet, and answering questions about them with references to the source.
- Explaining concepts the team needed to understand: OAuth 2.0 with PKCE, refresh-token rotation, the transactional
  outbox, RabbitMQ publisher confirms and dead-letter queues, WebSocket close codes, and accessible dialogs and focus
  handling.
- Finding the relevant parts of the documentation of the libraries in the stack (Gin, gorilla/websocket, GORM, pgx,
  React Router, Zustand, i18next, Tailwind CSS).
- Explaining error messages and unexpected library behavior during debugging, so the team could find the cause.

**Parts of the project concerned:** the architecture and planning documents, the API contract design, and the
background research for the backend services, the gateways and the frontend.

Every answer from an AI tool was checked against the official documentation, discussed within the team and tested
before the team relied on it.

## Known Limitations

- Game Session's outbox relay is safe with one instance only. Its claim is atomic, so no row is sent twice, but a
  second instance could interleave batches of the same room; the stack runs one. A broker outage does not count as a
  failure: rows wait and are sent when RabbitMQ returns. A row whose payload cannot be encoded is parked after 10
  failures (`attempts = 10`, `last_error` set) and skipped; an operator resets it with
  `UPDATE outbox_events SET attempts = 0, last_error = NULL WHERE event_id = '<id>'`.
- The post-game results window (60 s) counts from the end of the game. Consumers reconnect to RabbitMQ every 30 s, so
  after an outage of more than about a minute players return to the lobby without the results screen. The match is
  still recorded in Stats.
- The stack is designed and tested for one instance of each service on one host.
- Backups are kept in a Docker volume on the same host. They survive the loss of the database, not the loss of the
  host; copying them off the host is a manual step ([`docs/DISASTER-RECOVERY.md`](docs/DISASTER-RECOVERY.md)).
- The full list, with an owner for each gap, is the *Known gaps* table in [`docs/DEPLOY.md`](docs/DEPLOY.md#known-gaps-stated-not-hidden).

## Repository Guide

| Path | Contents |
| --- | --- |
| `frontend/` | The React application; [`ARCHITECTURE.md`](frontend/ARCHITECTURE.md) and [`README.md`](frontend/README.md) |
| `backend/<service>/` | One Go service each, with its routes, configuration and tests in its own `README.md` |
| `backend/shared/` | Shared Go libraries: configuration, logging, health, private-API credentials, event queues |
| `deploy/` | Ingress, PostgreSQL initialization, RabbitMQ topology and broker accounts, the backup job |
| `scripts/` | Secret and certificate generation, readiness checks, restore and recovery drill, release check |
| `tests/` | Stack-level integration and security suites |
| `docs/` | [`DEPLOY.md`](docs/DEPLOY.md), [`SCHEMA.md`](docs/SCHEMA.md), [`LOGGING.md`](docs/LOGGING.md), [`DISASTER-RECOVERY.md`](docs/DISASTER-RECOVERY.md) and [`BROWSERS.md`](docs/BROWSERS.md) |

Other branches: `bruno` holds the REST and WebSocket contract as a Bruno collection, and `ui-design` holds the design
source and assets.

## License and Credits

Third-party fonts, icons and libraries, with their licenses and attributions, are listed in
[`frontend/THIRD_PARTY_NOTICES.md`](frontend/THIRD_PARTY_NOTICES.md).
