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
| Internet play and the UDP relay | 🧪 awaiting WAN and NAT-compatibility tests |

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

Theater picks each join's route before it hands the consoles their peer
addresses, and logs the route taken as `TSFP join route` with a reason
(`relay_failed` marks a relayed route that fell back to direct):

| `REI_NATION_RELAY` | Route |
| --- | --- |
| `auto` | Direct only in a match created for two players (`MAX-PLAYERS` 2), when the relay's probe showed the host answers unsolicited packets and the guest's `ECHO` came from the port it declared. Otherwise, including while the host is unprobed, the relay. Once a match has a relay room, later guests use it too |
| `always` | The relay for every join between distinct public addresses |
| `off` | Direct |

Consoles on one public address always play direct. See the
[relay assessment](#relay-assessment) for why these signals decide.

The relay may run on a separate host. Configure the control certificate, key,
and hashed token registry on Theater, then run `cmd/tsfp-relay` with its
plaintext token file and pinned control certificate. The node initiates the TLS
connection on TCP 18073; Theater accepts only the registered name, token digest,
declared public IP, and source IP. Live rooms remain open across a brief control
reconnect and expire after three minutes without game traffic.

### Relay assessment

The stock client takes one peer endpoint per join. When its direct probes
fail it retries once, at the host's alternate (`INT-IP`, `0x5A6428`). The
original server's notes tie the client's peer admission to a strict source
check (`0x5F8180`), so a host would likely refuse a guest arriving from a relay
port it was never told about. That retry is untested and not relied on: the
route is chosen before the handoff.

A direct join needs the guest's probes to get into the host's network and the
host's replies to come back from the address the guest was given. Theater
measures two things that predict this:

- **The host accepts unsolicited packets.** After `CGAM`, and again on a join
  when the host's endpoint changed, the relay sends a `PROB` to the host's
  endpoint from an address the host never sent to. An answer means the host's
  router does not filter by remote address, so the guest's probes reach it.
- **The guest's router kept its port.** The guest's `ECHO` to Theater UDP
  18071 came from the game port it declared in `EGAM`. A router that rewrites
  ports usually picks a new one for each destination, so the port Theater saw
  would not be the one the host sees. The original server's incident logs
  showed 32 of 37 joins entering when the ports matched and 6 of 29 when they
  did not.

Any join that fails either test is relayed, and so is every join to a match
with more than one guest seat. A later guest could fail the tests, and the host
gives each guest the others' addresses as it knows them, so a direct guest and
a relayed guest might not reach each other. `MAX-PLAYERS` is fixed when the
match is created, so a two-player match can never take a second guest.
Relaying does not depend on either
router: on `EGRQ` the host probes the guest's relay port, which opens the
host's router toward it, and the guest probes the host's relay port after
`EGEG`. Each relay port stands for one member, so every player sees each other
player at one fixed address, as the client's source check requires.

The relay learns where each member sends from, per relay port
([`relaypath`](../../../internal/games/tsfp/relaypath/relaypath.go)). A
datagram is matched to a member by the source last seen from it at that port,
then by Theater's observation, then by public IP, and the relay answers the
member at the source it used toward that port. A router that maps each
destination to a new port therefore works, in a mesh too. Only the room's
public IPs are accepted.

Once a member's source at a port is learned, another port at that IP is not
accepted there until the learned source has been quiet for ten seconds
(`RebindAfter`), which still lets a rebound mapping recover. Game traffic is
continuous, so another device at a member's public IP (carrier NAT) can pose as
that member only while the member is quiet.

Two members behind one IP are told apart by Theater's observation, or while one
of them has not yet used a port. If both reach a port from ports Theater did not
observe before either is heard there, neither is accepted, so the second
shared-IP guest must join after the first has started play. After both are
heard, a third new port at that IP is dropped rather than guessed.

Verified: loopback tests cover the route choice, a remapped guest and host
port through both relays, a Theater join relayed while the host is unprobed,
and a port-keeping guest relayed in a four-seat match so that a later remapped
guest shares its room. Not yet verified on consoles: a relayed match through a router that
remaps ports, and direct play under `auto` between two open routers.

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
