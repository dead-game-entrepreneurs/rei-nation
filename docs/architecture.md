# Architecture

Rei Nation is one Go process that serves EA Nation's online services to unmodified
game clients (PS2 titles, and Battlefield 2142's EA sign-in on PC). Each title is an adapter under `internal/games/<key>` that speaks
its client's dialect of Aries or FESL. Behavior several titles need, such as
the ProtoMangle demangler and Messenger presence, is a shared service under
`internal/service/<name>`, and all titles share one PostgreSQL database with
one account per player.

## Layout

| Path | Owns |
| --- | --- |
| `cmd/rei-nation` | Entry point; `definitions()` registers every title |
| `cmd/rei-relay`, `cmd/tsfp-relay` | Remote relay nodes for GoldenEye and TSFP |
| `internal/app` | `REI_NATION_*` configuration, title selection and port validation |
| `internal/server` | Binds every listener, builds shared services and title runtimes, health and stats endpoints |
| `internal/service` | `Runner` and the UDP and HTTP serving loops |
| `internal/service/<name>` | A shared service and its options (`demangler`, `presence`, `stats`) |
| `internal/title` | `Definition`, `Services`, `Env` and `Runtime`: the contract between server and title |
| `internal/game` | `game.Info`: a title's key, display name, platform and the ports it owns |
| `internal/games/<key>` | A title's handlers, wire field choices, rooms, social behavior, races and relay policy |
| `internal/protocol/{aries,fesl,ssl2,ssl3}` | Aries framing and TCP transport, FESL messages, the SSL 2.0 and SSL 3.0 transports |
| `internal/storage` | PostgreSQL queries, transactions and embedded migrations |
| `tests/` | Public-API suites mirroring the source path; harnesses in `tests/support` |
| `configs/`, `deploy/`, `scripts/`, `tools/` | DNS examples and the TSFP certificate; deploy, backup and relay files; test and import scripts; the publication audit |

## Startup

1. `cmd/rei-nation` reads the configuration with `app.FromEnv`, then
   `app.Config.Select` picks the titles named in `REI_NATION_GAMES` from
   `definitions()` and refuses overlapping ports. Every title's own ports must
   be unique; titles that use the demangler share port 3658 and only one of
   them may claim its non-probe UDP. Each title's `Validate` checks its
   settings (TSFP loads its certificate here) before anything is bound.
2. `storage.Open` connects and applies pending migrations.
3. `server.Run` binds the health endpoint, then the shared services the
   selected titles compose, then every title's TCP and UDP listeners. A bind
   failure releases everything bound so far.
4. The server builds the presence hub, the demangler (when a selected title
   asks for it) and then each title, in `REI_NATION_GAMES` order, by calling
   its `New(title.Env)`. It runs every `Runner` (service loops, each title's
   main listener and its `Services()`) until one fails or the process is
   signalled, then stops them all.

## Titles

A title is a `title.Definition`:

```go
func Definition() title.Definition {
	return title.Definition{
		Info: game.Info{Key: "nascar04", TCPPort: 10600, AuxTCP: []uint16{buddyPort},
			UDP: []uint16{hostPort, peerPort}},
		// Shared services beyond presence, which every title receives.
		Services: title.Services{DemanglerOther: true},
		New: func(env title.Env) title.Runtime { ... },
		// Optional: Serve for SSL or other transport limits, Validate for settings.
	}
}
```

`title.Env` carries the advertised address, the store (titles type-assert the
storage interfaces they use), a logger tagged with `game`, the title's bound
listeners by port, the shared services it asked for (`Demangler`) or that all
titles get (`Presence`), and operator settings (relay mode and directories,
the recovery mail sender). The returned `title.Runtime` is the main
listener's `aries.Handler` plus `Services()`, the runners for its other
listeners and timers. A runtime that also implements `stats.Reporter` fills
its entry in the public stats document ([stats](services/stats.md)).

Titles depend on shared services through small consumer-side interfaces:
GoldenEye's voice chat needs only `Admit`, NASCAR's race code needs `Admit`,
`HandleOther` and `Conn`, and Bustin' Out's visits need `Admit` and `AdmitVia`. A shared service never checks a title's key; a title
that needs different behavior gets an option, not a branch.

## Shared services

| Service | Page |
| --- | --- |
| Demangler (ProtoMangle, port 3658) | [services/demangler.md](services/demangler.md) |
| Presence (Messenger presence across titles) | [services/presence.md](services/presence.md) |
| Stats (the public `GET /api/v1/stats` document) | [services/stats.md](services/stats.md) |

The [service index](services/README.md) lists which titles compose which
service and what deliberately stays per title.

## Concurrency

There is no process-wide state lock. Each title guards its state with its own
mutexes (lobby, Messenger, Theater), and shared services have their own. Two
rules keep that safe:

- Log and call storage outside your locks where you can; shared services never
  call back into a title while holding their own lock. The presence hub
  delivers changes on a watcher goroutine, so a title may publish under its
  lock and take that lock in its callback.
- NASCAR 04 takes its lobby lock before its Messenger lock when it needs both.

Login, persona selection, room membership, Messenger and race admission are
separate lifetimes. NASCAR 04 can replace its lobby socket during a race while
Messenger stays open; see the [NASCAR notes](games/nascar04/online-map.md).

## State and storage

### Shared accounts

One account works in every title, and so does everything social:

| Shared by every title | Kept per title |
| --- | --- |
| Accounts, passwords, recovery, account profiles | Race results and standings (`race_*`), FESL stats (`player_stats`) |
| Personas (names are unique without case) | Player reports and reputation |
| Friends, friend requests and blocks (`buddies`, `ignored`) | Messenger mail (`mailbox.title`) |
| Messenger presence (in memory, [presence](services/presence.md)) | TSFP maps, ratings, feedback and stats (`tsfp_*`) |
| | Rooms, games, sessions and session keys (in memory) |

Friendship semantics follow the title that changes them, on one shared row per
pair: GoldenEye and TSFP send a request that the other side accepts, while
NASCAR 04 adds a buddy at once, as its retail client expects, and its add also
accepts a pending request in either direction. NASCAR lists only accepted
buddies. A block in any title ends the friendship and the pair's queued mail
in every title.

Mail stays in the title that wrote it, because each client encodes its bodies
differently (NASCAR's quoted text, GoldenEye's subject and body, TSFP's
legacy kinds). A message waits for the recipient to open that title.

### Migrations

The schema lives in `internal/storage/migrations/NNNN_name.sql`, applied in
order in one transaction under an advisory lock and recorded in
`eanation.schema_migrations`. A database newer than the binary is refused.

- `0001_initial.sql` is the schema the earlier startup code created. Every
  statement is idempotent, so an existing database adopts it unchanged.
- `0002_shared_social.sql` merges each title's friends and blocks into one
  graph. A block in any title applies everywhere and removes that pair's
  friendship and mail; a pair accepted in any title, or requested by both
  sides in different titles, becomes a friendship; other requests stay
  pending. Accounts and personas are untouched.

Migrations only move forward, and an older binary cannot start on a migrated
database (its startup code still expects per-title social columns). Before
upgrading, stop the running instance and take a consistent backup (for
Compose with the bundled database, `docker compose exec -T postgres pg_dump -U
eanation -Fc eanation > backup.dump`; see [backup and
restore](deployment.md#backup-and-restore) for an external one). To roll back, restore that backup before starting the previous
binary.

The shared ignore roster lists the first 100 blocks, the old per-title limit.
A player who had more across titles before 0002 keeps them all, and the extra
ones still apply but don't show in the client. An operator can list and lift
them:

```sql
SELECT target FROM eanation.ignored WHERE owner = '<persona>' ORDER BY target OFFSET 100;
DELETE FROM eanation.ignored WHERE owner = '<persona>' AND target = '<blocked persona>';
```

A new block is refused once the owner has 100 across all titles.

Rosters show up to 100 friends the same way. A player merged past that keeps
every friendship: pair checks (watching a friend, answering a request) and
presence pushes use every accepted row, and only the client's roster lists the
first 100 by name. A friend who doesn't fit can be removed in a client that
takes a typed name, or by an operator:

```sql
SELECT a, b, accepted FROM eanation.buddies WHERE '<persona>' IN (a, b) ORDER BY a, b;
DELETE FROM eanation.buddies WHERE (a, b) IN (('<persona>', '<friend>'), ('<friend>', '<persona>'));
```

Rooms, sessions, session keys, presence and relay leases are transient and
reset on restart.

## Adding a title

1. Record its disc serial, region, menu flows and protocol evidence under
   `docs/games/<key>/`, labelling what was observed in a retail run, read from
   client code, or is still a candidate.
2. Create `internal/games/<key>` with `Definition()`: `game.Info` (a key, the
   README's name and platform, and ports no other title uses, added to
   [ports](ports.md)), the shared services it composes in
   `title.Services`, `New`, and `Serve`/`Validate` if its transport or
   settings need them. Reuse `internal/protocol` codecs where the client's
   framing matches and keep field choices in the adapter.
3. Use the shared services through interfaces declared in the adapter. Publish
   Messenger presence to `env.Presence` and show `Elsewhere` to friends; see
   [presence](services/presence.md). If its clients use ProtoMangle, ask for
   the demangler and pick session IDs from client evidence.
4. Use the shared account, persona and friend storage. Per-title data gets
   its own tables or a `title` column in a new migration, and a store
   interface the title type-asserts from `env.Store`.
5. Implement `stats.Reporter` on its runtime for the public stats document,
   decoding game type, map and attributes only where its notes establish them,
   and add a "Stats" section to its notes ([stats](services/stats.md)).
6. Decide its relay: prefer adaptive relay when the client can retry after a
   direct failure, otherwise offer forced relay for Internet play, and
   document which routes were verified.
7. Register it in `definitions()` in `cmd/rei-nation/main.go` and add its key
   to `defaultGames` in `internal/app` (every title runs by default), and add its
   settings to `.env.example`, `compose.yaml` and [deployment](deployment.md),
   with a DNS example in `configs/` using documentation addresses.
8. Add its row to the [composition table](services/README.md#composition) and
   the README supported-games, DNS and ports tables, and its status to the
   title's notes.
9. Test it over the wire: in-package tests for handlers that need internals,
   and public-API suites under `tests/games/<key>`. Use synthetic accounts and
   frames.

## Tests

Tests use [testify](https://github.com/stretchr/testify) (`require` by
default, `assert` only where a test deliberately keeps going):

- Suites that use a package only through its public API live in `tests/`,
  mirroring the source path without `internal/` (`tests/app`, `tests/server`,
  `tests/storage`, `tests/service/presence`, ...), as external `_test`
  packages. Shared harnesses live in `tests/support` (`pgtest` opens the test
  database and makes synthetic personas).
- Tests that need unexported internals stay next to the code as in-package
  tests, which covers most title handler tests (session keys, Theater state,
  in-memory stores) and the step-by-step migration tests. Nothing is exported
  only for tests.
- PostgreSQL-backed tests skip unless `REI_NATION_TEST_DATABASE_URL` is set.
  `scripts/test-postgres` runs the whole suite against a disposable database,
  and `scripts/test-integration.sh` runs the NASCAR and TSFP flows against a
  Compose stack with real listeners.
