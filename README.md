<p align="center">
  <img src="docs/assets/rei-nation-logo.png" alt="Rei Nation" width="360">
</p>

<h3 align="center">Bringing EA Nation games back online</h3>

<p align="center">
  A Go replacement for <b>EA Nation's Aries and FESL online services</b>,<br>
  with PlayStation 2 adapters for <b>NASCAR Thunder 2004</b> and <b>TimeSplitters: Future Perfect</b>.
</p>

<p align="center">
  <img alt="Go" src="https://img.shields.io/badge/Go-1.27-00ADD8?logo=go&logoColor=white">
  <img alt="Docker Compose" src="https://img.shields.io/badge/Docker-Compose-2496ED?logo=docker&logoColor=white">
  <img alt="PlayStation 2" src="https://img.shields.io/badge/PlayStation%202-online-003791?logo=playstation&logoColor=white">
  <a href="https://github.com/dead-game-entrepreneurs/rei-nation/actions/workflows/ci.yml"><img alt="Test and audit" src="https://github.com/dead-game-entrepreneurs/rei-nation/actions/workflows/ci.yml/badge.svg"></a>
</p>

<p align="center">
  <a href="#status">Status</a> ·
  <a href="#dns-redirects">DNS redirects</a> ·
  <a href="#running-the-server">Running the server</a> ·
  <a href="docs/games/nascar04/online-map.md">NASCAR 04 notes</a> ·
  <a href="docs/games/gera/online-map.md">GoldenEye notes</a> ·
  <a href="docs/games/tsfp/online-map.md">TSFP notes</a> ·
  <a href="#credits">Credits</a>
</p>

---

## Status

**NASCAR Thunder 2004** (US PS2, `SLUS-20824`) is the first adapter. Testing used two PCSX2 clients on a LAN.

| Feature | Status |
| --- | --- |
| Account creation, persona selection and login | ✅ tested in game |
| Regional rooms, player previews and created rooms | ✅ tested in game |
| Head-to-head challenges and declines | ✅ tested in both directions |
| Direct and relayed race traffic | ✅ tested on a LAN |
| Ranked results after a lobby reconnect | ✅ a ranked result updated both drivers' standings |
| EA Messenger buddy presence and direct messages | ✅ tested between two clients after a race |
| Inbox replay, account recovery and relay ownership | 🧪 covered by automated tests |
| Physical consoles, other disc regions and Internet NAT combinations | 🧪 awaiting wider testing |
| Relay for EA SPORTS Talk | Unimplemented |

**GoldenEye: Rogue Agent** (US PS2, `SLUS-21064`) has a `gera` adapter that uses EA FESL. Two PCSX2 machines on one LAN have signed in, registered accounts and personas, come online in the messenger, hosted, joined and played a full match. Stats, leaderboards and buddy lists are implemented but not yet tried in game. Play between different networks has not been tested. An optional UDP relay for strict NATs (`cmd/rei-relay`, ported from the TimeSplitters server) has only loopback tests. Voice chat is not done. See the [GoldenEye notes](docs/games/gera/online-map.md) and [Internet play](docs/games/gera/internet-play.md).

The client owns race simulation. The server handles accounts, rooms, Messenger, peer setup, and ranked statistics. Message history is restored after the client loads its buddy and ignore lists. The game can display restored messages as unread again.

**TimeSplitters: Future Perfect** (US PS2, `SLUS-21148`) is enabled alongside NASCAR 04 by default.

| Feature | Status |
| --- | --- |
| FESL account login and persona selection | ✅ tested on a stock PS2 |
| Theater matchmaking and endpoint discovery | 🧪 covered by automated tests |
| Messenger friends, presence and offline messages | 🧪 covered by automated tests |
| Map sharing, ratings and persona statistics | 🧪 covered by automated tests |
| Direct play on a LAN | 🧪 ready for a two-console test |
| Internet play and the optional UDP relay | 🧪 awaiting WAN and NAT-compatibility tests |

The TSFP adapter uses the retail client's SSLv2 transport and keeps
title-specific wire behavior under `internal/games/tsfp`. See the
[TSFP operator guide](docs/games/tsfp/online-map.md) for its service flow and
remaining validation work.

**One account works in every game.** Accounts, personas, friends, blocks and
Messenger presence are shared: a friend added in GoldenEye is on your NASCAR
and TSFP buddy lists, and shows as online while playing another title.
Statistics, rankings, maps and Messenger mail stay with the game they belong
to. See [shared accounts](docs/architecture.md#shared-accounts).

## How it fits together

```text
PS2 / PCSX2 ── DNS ──────────▶ your resolver
     ├── DNAS ───────────────▶ separately configured DNAS service
     ├── NASCAR Aries ───────▶ Rei Nation TCP 10600
     ├── NASCAR Messenger ───▶ Rei Nation TCP 5000
     ├── TSFP FESL ──────────▶ Rei Nation TCP 18070
     ├── TSFP Theater ───────▶ Rei Nation TCP and UDP 18071
     ├── TSFP Messenger ─────▶ Rei Nation TCP 18072
     └── Game traffic ───────▶ the other console directly or through a configured relay
```

The lobby issues the key used to authenticate Messenger on its own connection. The game can close and reopen its lobby socket during a race while Messenger stays connected. The [NASCAR 04 network map](docs/games/nascar04/online-map.md) covers the wire protocol and result flow.

## DNS redirects

Point `ps2nascar04.ea.com` at the IPv4 address your PS2 or PCSX2 clients use to reach the server. Use that same address for `REI_NATION_PUBLIC_IP` in `.env`.

```text
address=/ps2nascar04.ea.com/192.0.2.10
```

Replace `192.0.2.10` with your server address. The line above is for dnsmasq. Use [configs/nascar04.dns.yaml](configs/nascar04.dns.yaml) for revive-dns.

For GoldenEye: Rogue Agent, add `gera` to `REI_NATION_GAMES` and point both FESL names at the server. Voice chat also looks up `demangler.ea.com`. Use [configs/gera.dns.yaml](configs/gera.dns.yaml) for revive-dns.

```text
address=/gera.en_US.fesl.ea.com/192.0.2.10
address=/gera.fesl.ea.com/192.0.2.10
address=/demangler.ea.com/192.0.2.10
```

Configure the PS2 network profile or PCSX2 to use your resolver and keep DNAS routing configured separately.

For TSFP, redirect `tsfp.fesl.ea.com` to the same advertised address. A [revive-dns example](configs/tsfp.dns.yaml) is available. The two titles can share the resolver.

## Running the server

Use Docker Compose on a Linux host with host networking.

```sh
git clone https://github.com/dead-game-entrepreneurs/rei-nation.git
cd rei-nation
cp .env.example .env
chmod 600 .env
```

Set `REI_NATION_PUBLIC_IP` in `.env` to the server's LAN or public IPv4 address.
Choose a unique `POSTGRES_PASSWORD`. NASCAR 04 and TSFP run together by
default. Set `REI_NATION_GAMES` only when intentionally limiting a deployment
to a subset of the supported adapters. Then start the stack.

```sh
docker compose up -d --build --wait
docker compose logs -f rei-nation
```

Allow these ports for the features you use.

| Port | Purpose |
| --- | --- |
| TCP 10600 | Aries directory and lobby |
| TCP 5000 | EA Messenger |
| TCP and UDP 3658 | Shared [ProtoMangle demangler](docs/services/demangler.md) for GoldenEye voice chat. It opens at startup whenever NASCAR or GoldenEye is selected, and startup fails if another process holds either socket. NASCAR's race relay also receives guest traffic on UDP 3658. |
| UDP 3659, 9999 | NASCAR peer relay |
| TCP 18070 | TSFP FESL |
| TCP and UDP 18071 | TSFP Theater and endpoint discovery |
| TCP 18072 | TSFP Messenger |
| TCP 18073 | Optional remote-relay control; restrict to the registered relay IP |
| UDP 20000–20255 | Optional TSFP peer relay on its separate public address |
| TCP 18040 | GoldenEye FESL (SSL 2.0), when `gera` is enabled |
| TCP and UDP 18041 | GoldenEye Theater and endpoint discovery |
| TCP 18042 | GoldenEye Messenger |
| TCP 18043 | Optional GoldenEye relay-node sign-in; restrict to the registered relay IP |

PostgreSQL and `/healthz` bind to the host loopback interface on ports `55434` and `8086` by default. `docker compose down` stops both services and keeps the database volume. The legacy client uses plaintext Aries on the network. Create an account password dedicated to the game.

The image includes the TSFP FESL certificate and key under `/tsfp-certs`, so
Compose does not need a certificate volume. Direct binary runs can override the
paths with `REI_NATION_TSFP_CERT` and `REI_NATION_TSFP_KEY`.
Because direct binary runs also select both games by default, they must point
those variables at readable certificate files (for a source checkout, use
`configs/tsfp-certs/fesl-cert.pem` and `configs/tsfp-certs/fesl-key.pem`). An
existing NASCAR-only binary deployment can instead keep its previous behavior
with `REI_NATION_GAMES=nascar04`.

### Relay

Set `REI_NATION_RELAY` in `.env` to choose the route before matchmaking hands off to the clients.

| Value | Behavior |
| --- | --- |
| `auto` | Uses direct play until the host's public mapping is verified, then selects the relay for distinct public addresses. |
| `always` | Prefers the relay when both peers have distinct source IPv4 addresses, including on a LAN. |
| `off` | Uses direct play. |

For TSFP, relay members are pinned to the UDP address observed during matchmaking; packets from another source port are rejected. This requires endpoint-independent NAT behavior: a NAT that assigns a different public source port for Theater and relay traffic cannot use the relay. If both consoles share an address, the server offers direct play. The stock client accepts one endpoint per attempt and has no automatic relay retry. NASCAR race traffic uses the relay independently; EA SPORTS Talk uses UDP `6000` directly between peers.

If the remote relay restarts or expires an active room, Rei Nation tears down
that match when it detects the lost state so players restart matchmaking with
current relay ports instead of continuing with stale destinations.

The TSFP relay must use a public IPv4 distinct from Theater. If that address is
assigned to the same host, set `REI_NATION_TSFP_RELAY_IP` and leave the remote
relay settings empty. For a separate relay host, also set
`REI_NATION_TSFP_RELAY_TOKENS`, `REI_NATION_TSFP_RELAY_CONTROL_CERT`, and
`REI_NATION_TSFP_RELAY_CONTROL_KEY`. The token registry uses the original
`name sha256:<digest> public-ip` format and stores no plaintext token.

Build the remote node and install the supplied systemd unit and environment
template from `deploy/`. The node keeps the plaintext token in its root-owned
token file, pins the control certificate, and dials Theater over TLS. Theater
also verifies the token digest, node name, declared public address, and TCP
source address. Allow its UDP range publicly and allow TCP 18073 on Theater
only from the registered relay address.

```sh
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o tsfp-relay ./cmd/tsfp-relay
```

GoldenEye has its own optional relay, `cmd/rei-relay`. Register a node with
`rei-relay setup`, then set `REI_NATION_GERA_RELAY_DIR=/gera-relay` and point
`REI_NATION_GERA_RELAY_HOST_DIR` at the directory it wrote; Compose mounts it
read-only. `REI_NATION_GERA_RELAY_FORCE` lists personas that always join through
a relay. See [GoldenEye Internet play](docs/games/gera/internet-play.md#relay).

### Logs

The server logs JSON to stderr (`docker compose logs -f rei-nation`). Set
`REI_NATION_LOG_LEVEL=debug` in `.env` to troubleshoot: it adds every Aries
frame header and FESL transaction name, never field values or message text.
Raise `REI_NATION_LOG_MAX_SIZE` and `REI_NATION_LOG_MAX_FILES` with it so Docker
keeps enough history. See [logging](docs/logging.md) for levels and fields.

### Messenger and account recovery

If the game's fast sign-in restores the lobby but Messenger still errors, sign out of EA Online and sign back in to rerun the game's Messenger startup.

To enable **Forgot Account Name** and **Forgot Password**, configure `REI_NATION_SMTP_ADDR` and `REI_NATION_SMTP_FROM`. The mail server must support STARTTLS. Set `REI_NATION_SMTP_USER` and `REI_NATION_SMTP_PASSWORD` if it requires authentication. A recovery password expires after 30 minutes or becomes the account password on first use. Players can then choose another password with **Edit Account**.

### Upgrading

The server migrates its database at startup, and an upgraded database cannot
go back to an older release. Stop the server and take a backup before
upgrading; to roll back, restore the backup before starting the older
release. See [migrations](docs/architecture.md#migrations).

```sh
docker compose stop rei-nation
docker compose exec -T postgres pg_dump -U eanation -Fc eanation > rei-nation-backup.dump
```

### Production backups

The RackNerd deployment backs up PostgreSQL the same way Tubisoft does:

- **Before every deployment**, [`deploy/racknerd-deploy.sh`](deploy/racknerd-deploy.sh)
  (installed as `/usr/local/sbin/rei-nation-deploy`) stops the server, so no
  write lands after the dump, and dumps the database with the still-deployed
  `compose.yaml` into
  `~/rei-nation/backups/pre-deploy-<UTC time>-<revision>/eanation.dump`,
  checks the archive is readable, and prints the path. It keeps the ten newest
  after a successful deployment; a failed dump restarts the deployed release. If
  a failed deployment has no healthy rollback, it writes `~/rei-nation/recovery-required` naming the dump
  and refuses further deployments until an operator removes it.
- **Daily**, [`deploy/racknerd-backup.sh`](deploy/racknerd-backup.sh)
  (installed as `~/rei-nation/bin/backup`, run at 03:37 UTC by
  `/etc/cron.d/rei-nation-backup`, logging to `~/rei-nation/backup.log`) writes
  a verified dump to `~/rei-nation/backups/<UTC time>/eanation.dump` and keeps
  fourteen.

Backups stay on the host with mode 0700/0600; copy them off-host as well. To
restore after a failed migration, use the pre-deploy dump the failed
deployment printed (a daily dump may postdate the migration):

```sh
dump=backups/pre-deploy-<UTC time>-<revision>/eanation.dump  # from the deploy's output
cd ~/rei-nation && bash -euo pipefail -s "$dump" <<'RESTORE'
# A child shell: the lock and any failure end with it.
dump=$1
exec 9>deploy.lock && flock 9    # no deployment can start meanwhile
compose() { docker compose --env-file .env "$@"; }
compose exec -T postgres pg_restore --list < "$dump" > /dev/null   # check before dropping
compose stop rei-nation < /dev/null
# exec reads stdin, which here is this script: give each exec its own input.
compose exec -T postgres dropdb -U eanation --if-exists eanation < /dev/null
compose exec -T postgres createdb -U eanation eanation < /dev/null
compose exec -T postgres pg_restore -U eanation -d eanation --no-owner \
  --exit-on-error --single-transaction < "$dump"
REI_NATION_IMAGE=rei-nation:rollback compose up -d --no-build --wait --wait-timeout 90 rei-nation
rm -f recovery-required          # allow deployments again, only once healthy
RESTORE
```

Start the release that matches the dump (`rei-nation:rollback` is the image
that ran before the failed deployment, and `compose.yaml` was already put
back).

### Migrating an original TSFP server

The SQLite importer preserves account IDs, legacy passwords, personas,
friendships, queued messages, maps and map ratings. Take a consistent copy of
the original `accounts.sqlite3`, initialize an empty Rei Nation database, stop
the Rei Nation process while importing, and run:

```sh
set -e
docker compose up -d --build --wait
docker compose stop rei-nation
import_sql="$(mktemp)"
trap 'rm -f "$import_sql"' EXIT
python3 scripts/migrate-tsfp-sqlite.py /path/to/accounts.sqlite3 > "$import_sql"
docker compose exec -T postgres psql -v ON_ERROR_STOP=1 -U eanation -d eanation < "$import_sql"
docker compose start rei-nation
```

The importer is transactional and refuses to load into a database that already
contains accounts. When legacy accounts reuse one recovery email, the first
account keeps it and later duplicates are cleared to satisfy Rei Nation's unique
email rule. The retired Django production database has already been migrated;
its one-time importer is intentionally not part of the active server tooling.

## Development

`scripts/go` runs the Go version pinned in [go.mod](go.mod) in Docker, so no
local Go install is needed. These are the checks GitHub Actions runs:

```sh
scripts/go fmt ./...
scripts/go vet ./...
scripts/go mod tidy -diff
scripts/test-postgres -race ./...
scripts/go build -o bin/rei-nation ./cmd/rei-nation
python3 tools/publication_audit.py --git
python3 -m unittest discover -s tools -p 'test_*.py'
scripts/test-integration.sh
```

The publication audit reads tracked and staged files, so `git add` new files
first. It rejects key material, home-directory paths, real email addresses and
network addresses outside the documentation ranges (tests may also use private
ones), and prints locations without the matched values.

`scripts/go test ./...` is a quick run that skips the PostgreSQL-backed
tests. `scripts/test-postgres` starts a disposable PostgreSQL container and
runs every test against it; pass `go test` arguments to narrow it.

Run `scripts/test-integration.sh` on Linux with Docker, OpenSSL and a local install of the go.mod Go version with cgo (it runs the host's `go test -race`) to test NASCAR's deployed sockets and TSFP's PostgreSQL-backed service flows in a disposable Compose project. It binds the test stack to loopback. `REI_NATION_TEST_BIND`, `REI_NATION_TEST_PG_PORT`, and `REI_NATION_TEST_HEALTH_PORT` can move the test listeners if their defaults are already in use.

Pushes to `main` deploy both the server and remote TSFP relay only after the
"Test and audit" workflow passes, and only while that revision is still the tip
of `main` (a newer push deploys itself). Deployment credentials live in the
protected `production` GitHub environment, never in the public repository.
Deploys run without manual approval; the environment only limits them to `main`. The SSH key is
also restricted on each host to the matching script under `deploy/`.

Title adapters live under `internal/games/<key>` and compose the shared
services under `internal/service` (the ProtoMangle demangler and Messenger
presence). `internal/server` binds listeners and runs them,
`internal/protocol` handles Aries, FESL and SSLv2, and `internal/storage`
holds the PostgreSQL schema and queries. The [architecture](docs/architecture.md)
and [service pages](docs/services/README.md) describe how they fit together,
and [AGENTS.md](AGENTS.md) collects the contribution rules.

## Credits

- [mrsavage0789](https://github.com/mrsavage0789) led the original local PS2 revival and NASCAR Thunder 2004 client research that made this port possible.
- [a-blondel and the EA Nation Server contributors](https://github.com/a-blondel/ea-nation-server) provided the GPLv3 Aries server implementation and codec reference. The Go SSC2 decoder adapts the upstream `CryptSSC2` and `LobbyTagField` code and uses a public upstream test vector.
- [mohh-master-server contributors](https://github.com/a-blondel/mohh-master-server) developed the predecessor to EA Nation Server.
- [riperiperi and Breakin-In contributors](https://github.com/riperiperi/Breakin-In) published the Apache-2.0 server for The Sims: Bustin' Out (PS2). Rei Nation's initial Go adapter targets NASCAR Thunder 2004.
- [Quetzal contributors](https://github.com/dead-game-entrepreneurs/quetzal) provided the reference for the Docker and DNS setup.

## License

Rei Nation is distributed under the [GNU General Public License, version 3](LICENSE). It is an independent preservation project. Game names belong to their respective owners.
