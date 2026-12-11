# TimeSplitters: Future Perfect on PlayStation 2

The `tsfp` adapter targets the US retail PS2 release (`SLUS-21148`).

## Status

| Feature | Status |
| --- | --- |
| FESL account login and persona selection | ✅ tested on a stock PS2 |
| Theater matchmaking and endpoint discovery | 🧪 covered by automated tests |
| Messenger friends, presence and offline messages | 🧪 covered by automated tests |
| Map sharing, ratings and persona statistics | 🧪 covered by automated tests |
| Direct play on a LAN | 🧪 ready for a two-console test |
| Internet play and the optional UDP relay | 🧪 awaiting WAN and NAT-compatibility tests |

The adapter uses the retail client's SSLv2 transport. The server image ships
the FESL certificate and key the client expects under `/tsfp-certs`.

## Startup

1. Leave `REI_NATION_GAMES` unset (every title) or include `tsfp`, and set
   `REI_NATION_PUBLIC_IP` to the IPv4 address reachable by the clients.
2. Redirect `tsfp.fesl.ea.com` to that address. Configure PS2 DNAS with a
   separate service, as for NASCAR.
3. The container image includes the PEM RSA certificate and key for FESL at
   `/tsfp-certs/fesl-cert.pem` and `/tsfp-certs/fesl-key.pem`. With the Go
   binary directly, use `REI_NATION_TSFP_CERT` and `REI_NATION_TSFP_KEY`.
4. Apply the settings with `docker compose up -d --build --wait`. Allow TCP
   18070, TCP and UDP 18071, and TCP 18072 from the trusted test network.

The retail game uses SSLv2 with RC4-MD5 and has separate trust requirements for
the `fesl.ea.com` identity. The Go server validates the supplied PEM and key at
startup. A synthetic client can use an ordinary test certificate. Confirm that
the retail client accepts the operator's certificate before testing the remaining
services. Use passwords dedicated to this service and keep legacy listeners
restricted to trusted clients.

## Service flow

- FESL replies to `Hello`, sends `MemCheck`, and advertises Theater and
  Messenger. Logging in as a persona issues a key those services can use
  independently. Accounts and personas use Rei Nation's shared identity
  tables. Keys live in the running process and expire after 24 hours.
- Theater uses `CONN` and `USER` before listing lobbies. `CGAM` returns a game
  ID and a secret for subsequent host-bound UDP `ECHO`. Anonymous `ECHO`
  reflects the client's translated port and dispatch `TYPE`. The adapter
  updates endpoint state only when it can identify the session.
- `EGAM` reserves a seat and sends `EGRQ` to the host. `EGRS` causes an
  `EGEG` approval or denial. `PENT` moves an approved entry from the joining
  count to the active count and makes it visible in `PDAT`. Guest cancellation
  or disconnect frees its seat and sends `KICK` to the host for an approved
  guest. Removing the game or losing its host sends `GREM` to affected peers.
- Messenger uses `AUTH` and `PSET` on an independent connection. Friendship
  requests and queued messages survive reconnects. The server removes a
  queued message after a successful socket write. The client does not send
  an application-level delivery receipt.
- FESL keeps map uploads, ratings, feedback and all-time persona stats in
  PostgreSQL. Map transfers and longer responses use FESL fragments within
  the SSL records. Ranking accepts persona-owned type-3 deltas and
  deduplicates identical retransmissions on the same login connection.
  The totals are client-reported.

## Map uploads

All 309 maps uploaded through the legacy server are exactly `0x800a` bytes.
Each stores `iconid=-1`, `formattype=6`, and 13 game-mode attributes. The
legacy server copied these values from the client unchanged, so the retail
`AddBlob` sends `ICONID=-1`. Rei Nation accepts any signed 32-bit `ICONID` and
`FORMATTYPE` of up to 11 characters and stores its canonical decimal form, so
padding cannot enlarge catalog replies. It ignores attribute `TYPE`, as the
legacy server did, and replies with type 0. Rejected uploads log the
connection ID, command, error code, and a short cause such as `format` or
`duplicate`.

A full map is about 43 KB once base64 encoded, so every retail upload arrives
in FESL fragments. A synthetic test covers that shape. A retail upload to Rei
Nation has not been verified yet.

## Diagnostics

Theater, FESL, and Messenger log each disconnect with its connection ID and
close reason. Theater also logs the hosted game it closed and the guest seats
it freed. Join denials log the game ID, reply code, and cause: no game, full,
closed, relay room lost, or persona already listed. Host refusals log the game
ID, seat, and numeric reason. Theater queues these records and writes them
after releasing its lock. A relay room close logs forwarded, dropped, and rejected datagram
counts and its idle time. Logs omit persona names and addresses.

## Peer routing

Gameplay goes directly between consoles by default, commonly on UDP 3000.
For a relay, set `REI_NATION_TSFP_RELAY_IP` to a distinct public IPv4 that
clients can reach and allow UDP 20000–20255 on it. The client treats packets
from the advertised Theater address as control traffic, so a container-only
address on the Theater host is insufficient. Each admitted relay member gets a
UDP port that represents them to the other players.

With an address configured, `REI_NATION_RELAY=always` uses the relay for joins
between distinct public addresses. In `auto`, Theater probes the host from the
relay address and uses the relay only after a verified response. Set `off` for
direct play only. The stock client has no automatic relay retry after Theater
hands off an endpoint.

The relay may run on a separate host. Configure the control certificate, key,
and hashed token registry on Theater, then run `cmd/tsfp-relay` with its
plaintext token file and pinned control certificate. The node initiates the TLS
connection on TCP 18073; Theater accepts only the registered name, token digest,
declared public IP, and source IP. Live rooms remain open across a brief control
reconnect and expire after three minutes without game traffic.

## Cutover and website

Use `scripts/migrate-tsfp-sqlite.py` for the original SQLite state; it carries
accounts, legacy passwords, personas, friendships, queued messages, maps and
ratings. The retired Django database has already been migrated, and its
one-time importer is no longer in the repository. The commands and cutover
order are in [deployment](../../deployment.md#migrating-an-original-tsfp-server).
Keep the original database backup until record counts and the stock-client
login agree.

For a future community site, start with public server status and read-only map
and leaderboard views backed by a dedicated API. Account linking, publication
controls and any browser-based editor need a separate design decision. The
existing site assets and administration code live in the original project.

The DNAS-to-FESL startup and an existing-account login have been verified on a
stock PS2. The port still needs a completed two-console match, a WAN relay test,
and retail-client map upload and download. Match telemetry and historical
dashboards from the optional Django stack are outside the current Go server.

## Stats

What the public stats document ([stats](../../services/stats.md)) reports for
TimeSplitters: Future Perfect:

| Field | Value | Evidence |
| --- | --- | --- |
| `players_online` | Live sessions: FESL connections signed in to an account, so two consoles on one account count twice | Server state. |
| `players_in_lobbies` | Of those, sessions whose persona hosts a game or is an active (`PENT`) guest | Server state; Theater knows personas, so FESL sessions are matched by persona. |
| Lobbies | `game-<GID>`, `waiting`, the host plus active guests (the host's own self-join is not counted twice), the slot limit from `B-FILLEDSLOTS`, `B-PUBLICSLOTS` and `B-FRIENDSLOTS` when all three are numbers, otherwise `MAX-PLAYERS` | Synthetic test of the admission rule in `theater.go`; not yet seen from a retail host. |
| `attributes` | `joinable`: `false` once the host sets `JOIN=C` | Server state: Theater refuses joins to a `C` game. |

Open: which `B-` attribute names the mode and map is unknown (the stock-PS2
test has not hosted a match yet), so `game_type` and `map` are `null` and the
other `B-` attributes are left out. Started matches are not distinguished, so
every hosted game is `waiting` with `started_at` `null`.
