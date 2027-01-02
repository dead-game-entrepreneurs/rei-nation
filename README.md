<p align="center"><img src="docs/images/rei-nation-logo.png" alt="Rei Nation" width="360"></p>

# Rei Nation

A revival of EA Nation, Electronic Arts' online service for console games, so
unmodified games can sign in and play online again.

The supported games so far are PlayStation 2 titles, but nothing in the server
is tied to one platform: any game that spoke EA's Aries or FESL lobby
protocols can be added.

One server runs every supported game. Players create one account and use it in
all of them, with one friends list and Messenger presence across games. Each
game gets the online features it shipped with: accounts and personas, EA
Messenger friends and messages, lobbies or game browsers and matchmaking,
rankings and statistics, map sharing where the game had it, and peer
introduction with a relay so players behind home routers can host and join.

## How it works

EA Nation was a set of services: the Aries lobby (older titles) or FESL with
its Theater game browser (later ones), EA Messenger for friends and presence,
and the ProtoMangle demangler that introduces peers. Rei Nation keeps that
shape. Each game is an adapter that speaks its client's dialect of Aries or
FESL and composes shared services (the demangler, Messenger presence) and
shared PostgreSQL storage, so adding a game means writing its adapter, not a
new server.

- [Architecture](docs/architecture.md): layout, how games compose services, shared accounts, adding a game
- [Service reference](docs/services/README.md): what each shared service does and which games use it
- [Deployment](docs/deployment.md): configuration, relays, backups, upgrades and automatic deployment
- [Ports and packet identification](docs/ports.md)
- [Logging](docs/logging.md)
- Per-game protocol notes and status: `docs/games/<key>/`

## Supported games

| Game | Platform | Key | Protocol | Status |
| --- | --- | --- | --- | --- |
| NASCAR Thunder 2004 | PS2 (`SLUS-20824`) | `nascar04` | Aries | Lobby, challenges, races, rankings and Messenger tested with two PCSX2 clients on a LAN ([notes](docs/games/nascar04/online-map.md)) |
| GoldenEye: Rogue Agent | PS2 (`SLUS-21064`) | `gera` | FESL | Sign-in, Messenger and a full LAN match played on PCSX2; Internet play and voice untested ([notes](docs/games/gera/online-map.md), [Internet play](docs/games/gera/internet-play.md)) |
| TimeSplitters: Future Perfect | PS2 (`SLUS-21148`) | `tsfp` | FESL | Sign-in tested on a stock PS2; matchmaking, Messenger and map sharing covered by automated tests ([notes](docs/games/tsfp/online-map.md)) |
| Battlefield 2142 | PC | `bf2142` | FESL (SSL 3.0) | EA sign-in, soldiers and the GameSpy ticket covered by automated tests; GameSpy itself runs on [renwspy](https://github.com/dead-game-entrepreneurs/renwspy); opt-in ([notes](docs/games/bf2142/fesl.md)) |
| The Sims Bustin' Out | PS2 (`SLUS-20842`) | `tsbo` | Aries | Lobbies, chat, invites and visits tested with two PCSX2 emulators: relayed and fallback-direct on a LAN, and two emulators behind one router through the production relay; relay between two different Internet connections not yet played ([notes](docs/games/tsbo/online-map.md)) |
| NBA Street V3 | PS2 (`SLUS-21126`) | `nbastreetv3` | Aries | Sign-in, courts, all three game modes, a dunk contest, rankings and Messenger tested with two PCSX2 clients on one PC, which need the [match-start patch](configs/pcsx2/SLUS-21126_E31858FD.pnach); two networks and real consoles untested ([notes](docs/games/nbastreetv3/online-map.md)) |

[Adding a game](docs/architecture.md#adding-a-title) covers bringing another
title, from any platform, onto the server.

Every game but `bf2142` is enabled by default; set `REI_NATION_GAMES` to a
comma-separated list of keys (for example `nascar04,tsfp`) to choose.
`bf2142` runs only when listed, since it needs a certificate and a renwspy
server; `make bf2142-certs` makes the certificate and keys
([startup](docs/games/bf2142/fesl.md#startup)).

## Running a server

Requires Docker with Compose on a Linux host.

```sh
git clone https://github.com/dead-game-entrepreneurs/rei-nation.git
cd rei-nation
cp .env.example .env
chmod 600 .env
# Set REI_NATION_PUBLIC_IP (the IPv4 players reach) and POSTGRES_PASSWORD.
docker compose up -d --build --wait
docker compose logs -f rei-nation
```

Compose starts PostgreSQL and the server; to use an existing PostgreSQL server
instead, see [using an external PostgreSQL](docs/deployment.md#using-an-external-postgresql).
The server uses host networking so it
sees players' real addresses; set `REI_NATION_BIND` to the address it should
listen on if the host has several. [Deployment](docs/deployment.md) covers the
other settings, account recovery mail, relays, backups, upgrades and migrating
an original TSFP server.

### DNS

Point these names at `REI_NATION_PUBLIC_IP` for every enabled game:

| Game | Names |
| --- | --- |
| `nascar04` | `ps2nascar04.ea.com` |
| `gera` | `gera.en_US.fesl.ea.com`, `gera.fesl.ea.com`, and `demangler.ea.com` for voice chat |
| `tsfp` | `tsfp.fesl.ea.com` |
| `tsbo` | `ps2sims04.ea.com`, and `demangler.ea.com` for the fallback when a direct visit fails |
| `nbastreetv3` | `ps2nbastreet05.ea.com` |
| `bf2142` | `bf2142-pc.fesl.ea.com` (the GameSpy names go to renwspy) |

`configs/` has [revive-dns](configs/nascar04.dns.yaml) examples for each game;
with dnsmasq, one line per name does it (`address=/ps2nascar04.ea.com/192.0.2.10`).
Everything else (Messenger, Theater and relay addresses) is handed to the game
by the server. Platform services the games check first, such as the PS2's
DNAS, are not part of this repository; use your existing setup for those.

### Ports to open

For each enabled game (see [docs/ports.md](docs/ports.md) for the layout and
how to tell each port's traffic apart):

| Game | TCP | UDP |
| --- | --- | --- |
| `nascar04` | 10600 (lobby), 5000 (Messenger) | 3659, 9999 (race relay) |
| `gera` | 18040 (FESL), 18041 (Theater), 18042 (Messenger); 18043 for relay nodes, from their addresses only | 18041 |
| `tsfp` | 18070 (FESL), 18071 (Theater), 18072 (Messenger); 18073 for the remote relay, from its address only | 18071; relay 20000-20255 on its own address |
| `tsbo` | 11100 (directory and lobby) | 10901 (relay), 6000 (relayed voice) |
| `nbastreetv3` | 21000 and 21001 (lobby), 21002 (peer lookup), 21003 (Messenger), 21080 (news pages) | 21002 (relay) |
| `bf2142` | 18300 (FESL) | |
| shared | 3658 ([demangler](docs/services/demangler.md)), when `nascar04`, `gera` or `tsbo` is enabled | 3658 (demangler, and NASCAR guests' race traffic) |

PostgreSQL and the health port stay on loopback (ports 55434 and 8086). The
health port also serves [`/api/v1/stats`](docs/services/stats.md), a public,
read-only document of players online and open rooms and matches per game, with
no names or addresses, for a website to read over loopback.

### Relay

The stock clients accept one peer endpoint per attempt and cannot retry
through a relay after a direct failure, so the server picks the route before
handing peers to each other. `REI_NATION_RELAY` chooses it: `auto` (default)
picks per title from what the server measures (TSFP plays direct only in
two-player matches, with a host that accepts unsolicited packets and a guest
whose router kept its port,
[relay assessment](docs/games/tsfp/online-map.md#relay-assessment)), `always` relays whenever the peers' addresses differ (for Internet play), and
`off` keeps play direct. The Sims Bustin' Out is the exception: it retries
through the demangler after a failed direct link, so `auto` sends only that
retry through the relay. NBA Street V3 cannot retry, so `auto` relays every
match that asks the server for a route. A console whose own address is public
connects directly instead, which is untested
([relay assessment](docs/games/nbastreetv3/online-map.md#relay-assessment)).
GoldenEye and TSFP can also use relay nodes on other hosts
([relays](docs/deployment.md#relays)).

## Accounts, data and logs

One account and its personas work in every game, and friends, blocks and
Messenger presence are shared: a friend added in GoldenEye is on your NASCAR
and TSFP buddy lists and shows as online while playing another game. Stats,
rankings, maps and Messenger mail stay with the game they belong to
([shared accounts](docs/architecture.md#shared-accounts)).

Everything lives in PostgreSQL (the `postgres` volume), with the schema in
numbered migrations applied at startup. Passwords are stored as bcrypt hashes,
but the games send them with obsolete or no protection, so players should use a
password unique to the game. Back up with `pg_dump`
([backup and restore](docs/deployment.md#backup-and-restore)).

Logs contain client IP addresses and account and persona names, so keep them as
private as the database; passwords, message text and keys are never logged.
`REI_NATION_LOG_LEVEL=debug` adds every frame header and FESL transaction.

## Development

`scripts/go` runs the Go version pinned in [go.mod](go.mod) in Docker; no local
Go install is needed.

```sh
scripts/go fmt ./...
scripts/go vet ./...
scripts/go mod tidy -diff
scripts/go test ./...
scripts/test-postgres -race ./...   # adds the PostgreSQL-backed tests
python3 tools/publication_audit.py --git
python3 -m unittest discover -s tools -p 'test_*.py'
scripts/test-integration.sh         # the real Compose stack; needs a local Go with cgo
scripts/test-external-postgres.sh   # the stack against an external PostgreSQL
```

The race detector needs cgo, which the default image lacks: use
`scripts/test-postgres` as above. The audit's `--git` mode checks tracked and
staged files, so `git add` new files before running it.
`scripts/test-integration.sh` starts a disposable loopback Compose project and
runs NASCAR's and TSFP's flows against its listeners and PostgreSQL;
`REI_NATION_TEST_BIND`, `REI_NATION_TEST_PG_PORT` and
`REI_NATION_TEST_HEALTH_PORT` move it if the defaults are taken.
`scripts/test-external-postgres.sh` starts the stack without its bundled
database against a separate PostgreSQL container and checks the stats
endpoint and the external dump and restore (`REI_NATION_TEST_EXTERNAL_BIND`,
`REI_NATION_TEST_EXTERNAL_PG_PORT` and `REI_NATION_TEST_EXTERNAL_HEALTH_PORT`
move it).

Tests use testify. Suites that test a package through its public API live in
`tests/`; unit tests of internals sit next to the code. CI ("Test and audit")
runs formatting, vet, the race-detector suite against PostgreSQL, the
publication audit, the Compose stack with the integration tests, and the
stack against an external PostgreSQL. A push to
`main` that passes it is deployed automatically, which restarts the server
([automatic deployment](docs/deployment.md#automatic-deployment)). Pull
requests are reviewed by CodeRabbit (`.coderabbit.yaml`); [AGENTS.md](AGENTS.md)
collects the contribution rules, and changing a game's connectivity needs the
relay assessment described in [Adding a game](docs/architecture.md#adding-a-title).

No game assets, extracted code, captures, credentials or deployment secrets are
distributed.

## Credits

- [mrsavage0789](https://github.com/mrsavage0789) led the original local PS2 revival and NASCAR Thunder 2004 client research that made this port possible.
- [a-blondel and the EA Nation Server contributors](https://github.com/a-blondel/ea-nation-server) provided the GPLv3 Aries server implementation and codec reference. The Go SSC2 decoder adapts the upstream `CryptSSC2` and `LobbyTagField` code and uses a public upstream test vector.
- [mohh-master-server contributors](https://github.com/a-blondel/mohh-master-server) developed the predecessor to EA Nation Server.
- [riperiperi and Breakin-In contributors](https://github.com/riperiperi/Breakin-In) published the Apache-2.0 server for The Sims: Bustin' Out (PS2). Rei Nation's `tsbo` adapter follows its lobby field choices.
- [Quetzal contributors](https://github.com/dead-game-entrepreneurs/quetzal) provided the reference for the Docker and DNS setup.

## License

Original project code is licensed under **GPLv3** ([LICENSE](LICENSE)). The
adapted EA Nation Server code and the Go modules and CA certificates shipped in
the images keep their [third-party notices](THIRD_PARTY_NOTICES.md), which the
images also carry under `/licenses`. It is an independent preservation project;
game names belong to their respective owners.
