# The Sims Bustin' Out online protocol

The addresses below refer to the US PS2 executable `SLUS_208.42`
(`SLUS-20842`, `VER=1.00`). The lobby field choices come from
[Breakin-In](https://github.com/riperiperi/Breakin-In), the Apache-2.0 server
FreeSO ran for this mode. The peer path was read from the executable in Ghidra.
A relayed visit has been played between two emulators in PCSX2 Sockets mode on
separate LAN devices; see [status](#status).

| Stage | Flow |
| --- | --- |
| Startup | The client checks DNAS separately, resolves `ps2sims04.ea.com` and sends `@dir` to TCP 11100. Rei Nation names the same port in the reply, so directory and lobby share one listener. |
| Login | `skey`, `auth`, `acct` for a new account, `cper`/`dper`, then `pers`. Accounts and personas are the shared Rei Nation ones. |
| Lobbies | After `auth` the server lists five permanent neighbourhood rooms (`+rom`). `move NAME=<room>` joins one: `move`, `+who` for the local Sim, a `+usr` row for every Sim in the room, and `+pop` to every signed-in player. An empty `move` backs out. |
| Chat | `mesg` without `PRIV` goes to the room as `+msg N= T=`. With `PRIV`, it goes to that persona; `ATTR=N<x>` arrives as `F=EP<x>`. |
| Invite | Each side sends `chal PERS=<other>`; the inviter adds `HOST=1 KIND=0`. When both name each other, `+ses` goes to both. `PERS=*` withdraws. |
| Visit | The game links the two consoles with DirtySock CommSRP on UDP 3658; see [peer path](#peer-path). |

## Status

| Feature | Status |
| --- | --- |
| Directory, accounts, personas, lobbies, chat, invites and `+ses` | ✅ two emulators (PCSX2 Sockets mode, separate LAN devices): wrong password, persona delete and re-create, room counts across moves and back-out, invite decline both ways |
| Forced relay: ProtoMangle fallback to the relay on UDP 10901 | ✅ visit played, direct game UDP blocked by firewall |
| ProtoMangle fallback connecting the consoles directly (no relay) | ✅ visit played under `auto` on a LAN |
| Direct attempt with a PCSX2 Sockets-mode host | ❌ cannot connect: Sockets mode drops UDP from addresses the console has not sent to, and the host only listens; the fallback takes over |
| `auto` relay between public addresses | 🧪 relay admission test only; no lobby or PCSX2 test |
| Same-router PCSX2 Sockets pairs through the relay | ✅ visit played on the production server from one home network |
| Relayed voice on UDP 6000 | 🧪 synthetic tests; no headset tested |
| Physical consoles | Not yet tested |
| Room creation (`room`) | Unanswered, as in Breakin-In |

## Lobby fields

The client's lobby library is the same EA Aries library NASCAR 04 links, so it
reads `+ses` with the same keys: `NAME SELF HOST OPPO P1–P4 AUTH ADDR FROM SEED
WHEN` and an optional `SESS` (decoder at `0x3850a0`). Rei Nation sends those
keys plus Breakin-In's `IDENT ROOM COUNT USERFLAGS SYSFLAGS KIND OPID`, with
`OPPO` and `OPID` naming the other Sim. `WHEN` uses Breakin-In's
`YYYY.M.D HH:MM:SS` format.

Breakin-In's history notes that the client accepts names with spaces
unquoted, so `PERSONAS` and `+usr` carry them as typed. Breakin-In leaves
`addr`, `chal`, `mesg` and unknown commands unanswered and Rei Nation does
the same. It keeps a private `addr` value so two Sims behind one public address
can be handed each other's LAN address.

Lobby flags such as `+usr F` are letters, one bit each (`@`=1, `A`=2 …
`Z`=`0x4000000`, `0`–`3` the top bits; table at `0x3f3b78`). `U` (`0x200000`)
marks the local Sim: the `+usr` decoder keeps that row's flags as the
player's own, and the user-list copy at `0x265100` turns the bit into a field
the invite menu checks. The client drops a private `+msg` carrying `U`. Rei
Nation sends the local Sim its own row with `F=HU`. Breakin-In sent `F=H`, so a
Sim could invite itself. A private `mesg ATTR=N3` arrives as `F=EP3`, where
`P` marks it private and `3` (`0x40000000`) takes the invite branch at
`0x263768`.

Room counts come from three places (decoder at `0x3850a0`). `+who RI`/`RT` set
the current room and its count, and only when `RI` changes. `+usr T` updates
the current room's count. `+pop Z=<id>/<count>` updates every other room and
is ignored for the current one. Rei Nation sends real counts in `RT` and `T`
(Breakin-In hardcoded 1 and 2). When a Sim backs out with an empty `move`, it
gets `+who RI=0` and then `+pop` for the room it left, in that order, so its
room browser shows the new count.

Invites are private `mesg` text with fixed keywords (`challenge`, `accept`,
`accept_ack`, `decline`, `inviting`, `invited`, `cancel`; handler at
`0x263768`), all sent with `ATTR=N3`. The matchmaking screen maps keys by its
dialog state (`+0x360`). With an incoming invite open, Select accepts and Cancel
declines, sending `decline` and then `chal PERS=*` (`0x1e8870`, `0x1e8478`).
With no dialog open, Cancel leaves the room with an empty `move`. A doubled
Cancel therefore declines and then leaves (seen once on PCSX2, 230 ms apart).
The room list's Select sends `move NAME=<room>` (`0x1eb608`).

After `+ses`, both clients send `chal PERS=*` and close the lobby socket before
the visit starts (seen on PCSX2).

## Peer path

The game's `+ses` handler at `0x263ae8` reads `SELF`, `HOST`, `OPPO`, `ADDR`
and `FROM`. When `HOST` equals `SELF` the console hosts and takes `ADDR`;
otherwise it takes `FROM`. Both are set to the other console's address. The
handler then copies `HOST` into the ProtoMangle session name (`0x268060`).

1. **Direct.** The host listens on CommSRP `:3658` (`0x2682e0`, "Listening");
   the guest connects to `<FROM>:3658` (`0x268af8`). Each sets a 10-second timer.
2. **ProtoMangle.** If no link exists when the timer fires, the session loop at
   `0x267720` creates ProtoMangle for `demangler.ea.com`, port 3658, feature
   `SIMSBUSTINOUT-PS2-2004`, and connects with the host persona as
   `sessionID`. The disc's `DRTYSCKF.IRX` sends ProtoMangle 1.0 requests,
   including `/connectionStatus`. The overall deadline is 150 seconds.
3. **Link.** On `status=success` the host listens and the guest connects to
   `peerIP:3658:peerPort` (format `%s:%d:%d` at `0x3d8860`), so game traffic
   leaves each console's local port 3658 for whatever endpoint the demangler
   returned. There is no third attempt.

With a headset, the session loop asks CommSRP for the peer IP (`peip`) and starts
voice on UDP 6000 to that address (`0x38b8c0(ip, 6000, 6000)`).

## Relay assessment

The client retries once after a direct failure, through the demangler, so
adaptive relay is possible. Rei Nation decides at `chal` (in
[`lobby.go`](../../../internal/games/tsbo/lobby.go)) and admits the pair to the
shared demangler under the host persona:

| `REI_NATION_RELAY` | `+ses` address (10 s direct attempt) | Demangler `success` |
| --- | --- | --- |
| `auto` | the other console | the relay, UDP 10901, when both lobby connections come from distinct public IPv4 addresses and the relay has room; otherwise the other console's probed endpoint |
| `always` | `192.0.2.1` (TEST-NET-1), so the direct attempt fails | the relay whenever the two addresses differ |
| `off` | the other console | the other console's probed endpoint (hole punching) |

The relay uses the demangler's `AdmitVia` option, which tells each console to
connect to the relay instead of to the other once that console has probed. It then
forwards by source address on UDP 10901 (game) and UDP 6000 (voice, since
`peip` returns the relay address). One public address belongs to one relay pair
at a time. The lobby keeps each persona's latest handoff after its lobby socket
closes; a new `chal` from either Sim releases that handoff's demangler and relay
holds first, so the demangler takes fresh probes. A pair admitted or carrying
traffic in the last minute keeps its addresses against other consoles; after
that it yields. Holds end 5 minutes after `+ses` without traffic, 10 minutes
after the last datagram, or after 6 hours.

### Consoles behind one router

When both lobby connections come from one public address, consoles that each
reported a private LAN address in `addr` get each other's LAN address in
`+ses`. The demangler fallback also hands out LAN endpoints, and the relay is
not used. PCSX2 in Sockets mode gives every emulated PS2 `192.0.2.100` and
binds UDP 3658 on its host's own address. Two such emulators behind one router
report the same `addr` and the same ProtoMangle `myIP:myPort`, so neither the
lobby nor the demangler can tell them apart. Their game sockets still map to
different public ports. For a same-address pair without two LAN addresses (in
`auto` when the address is public, or under `always`), Rei Nation:

- sends the direct attempt to TEST-NET-1;
- admits the pair with `AdmitVia`, whose `success` needs only the asking
  console's probe, so it does not matter that both share a slot;
- has the relay take the first two endpoints it hears from that address as the
  two sides and forward between them.

Seen on PCSX2: both Sockets-mode clients sent `addr ADDR=192.0.2.100` with
their lobby TCP source port as `PORT`. On 2026-12-10 two such emulators on one
home network played a visit through the production server under `auto`. The
lobby chose the relay, and a packet count on the server showed both consoles
sending from the same public address on different router ports (one mapped to
3658, the other to 1043) to UDP 10901. The relay forwarded each stream to the
other.

Under `always`, `+ses` sends the direct attempt to the unrouted TEST-NET-1
address rather than this server. The server's UDP 3658 can carry NASCAR's race
relay, which pins the first unknown endpoint from a pair's address.

Inferred, not observed: that voice leaves from local port 6000.

Verified routes: forced relay (`always`) on 2026-12-10. Two emulators in PCSX2
Sockets mode on separate LAN devices had their direct game UDP (3658 and 6000)
blocked by a host firewall. Both looked up the demangler under the host persona
after the direct attempt, and the visit loaded. A packet count showed each
console sending from local port 3658 to the relay on UDP 10901, with the relay
forwarding both ways and no direct traffic. That confirms the host's CommSRP
listen sends to its given address. Neither client sent `/connectionStatus`.

Demangler fallback without relay (`auto`, private LAN addresses) on
2026-12-10, captured on the wire. The guest's 10 s direct attempt went from its
local port 3659 to the host's 3658 and got no answer. PCSX2's Sockets mode
drops UDP from a source the emulated console has not sent to
(`UDP_FixedPort::Recv`), and the listening host had sent nothing. The guest
then polled `/getPeerAddress` (`myIP=192.0.2.100`, `myPort=3658`) and received
`status=probe` until the host started its own fallback 17 s after `+ses`. Both
got `success` with the other's LAN address and port 3658 within a second.
Game traffic then ran directly between the two 3658 ports, about 15–20 packets
a second each way. When one Sim quit the visit, the other reported a lost
connection.

Same-router relay under `auto` on the production server, 2026-12-10: see
[Consoles behind one router](#consoles-behind-one-router). This was the first
relay selection through the lobby under `auto`.

Synthetic only: relay forwarding for voice, and `auto` relay between two
different public addresses (the direct attempt failing across the Internet).

## Stats

What the public stats document ([stats](../../services/stats.md)) reports for
The Sims Bustin' Out:

| Field | Value | Evidence |
| --- | --- | --- |
| `players_online` | Live sessions, one per persona with a lobby socket, plus both Sims of each visit in progress | Seen on PCSX2: both clients close their lobby sockets before the visit starts. |
| `players_in_lobbies` | Of those, personas in a neighbourhood room or on a visit | Server state. |
| Rooms | `room-<id>`, `waiting`, members, 24, attribute `neighborhood` (`Veronaville`, `Strangetown`, `Pleasantview`, `Belladonna Cove`, `Riverblossom Hills`) | Breakin-in's five fixed rooms, listed only while a Sim is in one; the client cannot create rooms, so these names are never a player's. |
| Visits | `visit-<n>`, `playing`, 2 of 2, `game_type` `Visit`, `started_at` at the `+ses` handoff | Seen on PCSX2: an invitation pairs two Sims for one visit. |
| Visit `attributes` | `kind`: the raw `KIND` the inviting Sim sent with `HOST=1` | Only `0` has been seen (in breakin-in and on PCSX2); its meaning is unknown, so it stays raw. |

A visit counts as in progress from `+ses` until either Sim signs in to the
lobby again on a new socket (it stays over after that socket closes), a new
invitation replaces it, or six hours pass (the handoff's lifetime). Open: the server does not see a visit end, so a
visit whose consoles switch off without returning stays listed until then.
`map` is `null`: the visited lot is not sent to the server.
