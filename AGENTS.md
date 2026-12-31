# Working on Rei Nation

Rei Nation revives EA Nation's Aries and FESL online services for unmodified
game clients (PS2 titles so far): NASCAR Thunder 2004 (`nascar04`), GoldenEye:
Rogue Agent (`gera`), TimeSplitters: Future Perfect (`tsfp`), The Sims
Bustin' Out (`tsbo`) and NBA Street V3 (`nbastreetv3`). One process runs every selected title; each title is an
adapter that composes shared services (the ProtoMangle demangler, Messenger
presence) and shares one account per player. Read the [README](README.md) and [architecture](docs/architecture.md)
first, then the [service pages](docs/services/README.md), [ports](docs/ports.md)
and the title's notes under `docs/games/<key>/` before changing wire behavior.

## Where code goes

| Path | Owns |
| --- | --- |
| `cmd/rei-nation` | Process entry point; `definitions()` registers every title |
| `cmd/rei-relay`, `cmd/tsfp-relay` | Remote relay nodes for GoldenEye and TSFP |
| `internal/app` | `REI_NATION_*` configuration, title selection and port validation |
| `internal/server` | Listener binding, shared-service and title construction, readiness, shutdown |
| `internal/service` | `Runner` and the UDP and HTTP serving loops |
| `internal/service/<name>` | A shared service and its options (`demangler`, `presence`) |
| `internal/title` | `Definition`, `Services`, `Env`, `Runtime`: the server–title contract |
| `internal/game` | `game.Info`: a title's key and the ports it owns |
| `internal/games/<key>` | Command handling, wire field choices, rooms, social behavior, races, title relay policy |
| `internal/protocol/{aries,fesl,ssl2}` | Aries framing and transport, FESL messages, SSLv2 |
| `internal/storage` | PostgreSQL queries, transactions and embedded migrations |
| `tests/` | Public-API suites mirroring the source path; harnesses in `tests/support` |
| `configs/` | Title DNS examples and the TSFP FESL certificate the image ships |
| `deploy/`, `scripts/` | RackNerd deploy and backup scripts, relay units; the Go-in-Docker, PostgreSQL and integration test runners, the TSFP importer |
| `tools/` | The publication audit and its tests |

Start a new behavior in its adapter. Shared behavior belongs in
`internal/service/<name>` once two titles need the same tested contract; a
shared service never checks a title's key, so add an option instead. Titles
reach services through small interfaces they declare. Identical command names
can hide different field meanings, reply order or session lifetimes, so keep
those differences visible in each adapter ([what stays per title](docs/services/README.md#what-stays-in-the-titles)).
Adding a title follows [Adding a title](docs/architecture.md#adding-a-title);
also add its ports to [ports](docs/ports.md), its settings to `compose.yaml`,
`.env.example` and [deployment](docs/deployment.md), its rows to the README
games, DNS and ports tables and the [composition table](docs/services/README.md#composition),
and a DNS example under `configs/`.

Accounts, personas, account profiles, friends, blocks and presence are shared
by every title; stats, reports, mail, rooms and title content are per title
([shared accounts](docs/architecture.md#shared-accounts)). Schema changes are
new files in `internal/storage/migrations`; never edit an applied migration.

[Quetzal](https://github.com/dead-game-entrepreneurs/quetzal),
[AngelWare](https://github.com/dead-game-entrepreneurs/angelware) and
Tubisoft follow the same layout. Check the client protocol before reusing a
mechanism across repos. When adapting code from another project, keep its
license header, check its license is GPLv3-compatible, and record it in
[THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md); add every new Go module
compiled into a binary there too.

## Work from client evidence

1. Identify the title, region, disc revision and menu action. Trace the
   ordinary path through the client and the server before editing either side.
2. Use Ghidra, the PCSX2 debugger, a redacted packet timeline or a reproducible
   retail test to check command names, directions, separators, reply order and
   socket lifetime. Label what the client sent, what the server inferred and
   what remains open, in the title's notes.
3. Reproduce the problem through the usual handler or service and add a
   focused regression case. Use synthetic accounts and frames.

Treat login, persona selection, room membership, Messenger and race admission
as distinct lifetimes. NASCAR 04 can replace its lobby socket before reporting
a race while its Messenger socket stays open. Preserve report deduplication and
test reconnects when changing ownership or cleanup. If code takes both locks,
the NASCAR lobby lock comes before the Messenger lock. Log and call storage
outside locks where you can.

Changing a title's connectivity (peer handoff, demangler pairs, relay) needs a
relay assessment in the pull request or `docs/games/<key>/`. Prefer adaptive
relay for Internet play when the stock client can switch after a direct
failure. If it cannot, provide a forced relay option and document how to enable
it. Explain client limitations that rule out either approach and identify which
routes have been verified, with working-direct and blocked-direct outcomes.

## Verify

`scripts/go` runs the Go version pinned in [go.mod](go.mod) in Docker (a local
Go of that version works too). CI (`.github/workflows/ci.yml`, "Test and audit")
runs the equivalent of:

```sh
scripts/go fmt ./...                # CI fails on: gofmt -l cmd internal tests
scripts/go vet ./...
scripts/go mod tidy -diff
scripts/test-postgres -race ./...   # disposable PostgreSQL; every test, including database-backed ones
scripts/go build -o bin/rei-nation ./cmd/rei-nation
python3 tools/publication_audit.py --git
python3 -m unittest discover -s tools -p 'test_*.py'
scripts/test-integration.sh         # Linux with Docker, OpenSSL and a local Go with cgo
```

`scripts/go test ./...` is the quick run without a database. `-race` needs
cgo, which `scripts/test-postgres` has (or set
`REI_NATION_GO_IMAGE=golang:1.27.4` for `scripts/go`). The integration script
runs the host's `go test -race` against its loopback stack, so it needs the
go.mod Go version installed locally with a working cgo toolchain. Run the integration
script for changes to PostgreSQL, listeners or flows that cross services. Keep
the live stack available while testing; coordinate any restart with the person
running the console test. A push to `main` deploys to production after CI
passes (`.github/workflows/deploy.yml`), so work on a branch.

## Docs, logs and publication

Keep handwritten code comments to about two lines; explain why the code is
needed or what constraint it preserves, and put longer explanations in
`docs/games/<key>/` or `docs/services/` with a link. Update `.env.example`,
`compose.yaml`, [deployment](docs/deployment.md), [ports](docs/ports.md) and
the README together when an operator-facing setting or port changes, and keep
the [architecture](docs/architecture.md) and [service pages](docs/services/README.md)
current with the code. Put title DNS
examples in `configs/` with documentation addresses. Keep synthetic test
coverage separate from behavior verified on PCSX2 or hardware.

Logging follows [docs/logging.md](docs/logging.md): client IPs and account and
persona names are logged on purpose; passwords, message text, session keys,
tickets, key material and frame bodies never are. One `info` line per
meaningful event; frames and per-request detail at `debug`.

Docs, tests and fixtures use only documentation addresses (192.0.2.0/24,
198.51.100.0/24, 203.0.113.0/24) and loopback; the publication audit rejects
other IPv4 addresses (tests may use private ones), real email addresses,
home-directory paths and key material. Its `--git` mode reads only tracked and
staged files, so `git add` new files first. Never commit `.env` files,
credentials, database contents or dumps, packet captures, logs, disc images or
decompiler output ([publication boundary](docs/deployment.md#publication-boundary)).
Review the staged file list before publishing.
