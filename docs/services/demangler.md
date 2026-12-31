# Demangler (ProtoMangle)

ProtoMangle is DirtySock's peer introduction service. EA titles resolve
`demangler.ea.com` and use it to learn a peer's public UDP endpoint before
opening a direct link. Rei Nation runs one demangler per process in
[`internal/service/demangler`](../../internal/service/demangler), because
clients hardcode port 3658 and several titles can be enabled together.

## API and ownership

| Item | Purpose |
| --- | --- |
| `demangler.Port` | 3658, TCP for HTTP lookups and UDP for probes |
| `demangler.Options` | `PublicIP` (the probe target it advertises), `Log`, and the bound `TCP` listener and `UDP` socket; a nil listener leaves that half unserved, as in tests; `ProbePort` is the port it tells clients to probe, 3658 by default |
| `demangler.New(Options) *Service` | Builds the service |
| `(*Service).Admit(id, host, guest, expires) (release, ok)` | Lets two addresses look each other up under a session ID |
| `(*Service).AdmitVia(id, host, guest, expires, via) (release, ok)` | `Admit` for a relayed pair: `success` carries `via` (the title's relay) instead of the other peer |
| `(*Service).HandleOther(func(from, data)) bool` | Claims port 3658's non-probe UDP; the first claim wins |
| `(*Service).Conn() *net.UDPConn` | The UDP socket, for a title that must answer from port 3658 |
| `(*Service).Runners()` | The HTTP and UDP loops `internal/server` runs |
| `ServeHTTP`, `Probe` | The lookup handler and probe classifier, exported for tests and the UDP loop |

- A title asks for the service in its definition:
  `title.Services{Demangler: true}`, or `DemanglerOther: true` to also claim the
  non-probe UDP. `app.Config.Select` refuses a title that binds 3658 itself and
  a second `DemanglerOther` claimant.
- `internal/server` binds TCP and UDP 3658 once, before any title, when at
  least one selected title asks for it, builds the `Service`, runs its
  `Runners` beside the titles', and hands it to those titles in
  `title.Env.Demangler`. No other code binds the port.
- Titles depend on it through small interfaces they declare themselves:
  GoldenEye's `voiceDemangler` (only `Admit`), NASCAR 04's `raceDemangler`
  (`Admit`, `HandleOther`, `Conn`) and Bustin' Out's `sessionDemangler`
  (`Admit`, `AdmitVia`).
- A title calls `Admit(sessionID, hostIP, guestIP, expires)` for each pair it
  introduces and calls the returned function when the pair ends.
- Session IDs are scoped by address: a lookup must come from one of the
  admitted IPs, and a new pair replaces an older one with the same ID only when
  they share an address. Titles therefore pick IDs without coordinating.
- `AdmitVia` keeps the probe exchange, so each console still opens its NAT
  mapping from the game port, then answers that console with the relay
  endpoint once it has probed, without waiting for the other. Two PCSX2
  Sockets-mode consoles behind one router report the same LAN endpoint and
  share a slot, so waiting for the second slot would stall them. The relay is the title's; the demangler only names it. A pair
  admitted with a different `via` (or none) counts as a different pair.
- Admitting the exact same pair again, such as two personas sharing two
  GoldenEye rooms, shares one session until every admission releases it.
- `Admit` reports false when the session limit refuses a pair, and the title
  logs it after releasing its own lock. Lookup misses are logged after the
  demangler lock is released, so a slow log sink cannot hold up probes or
  NASCAR relay traffic.
- One title at most may claim the non-probe UDP on port 3658 with
  `HandleOther`. NASCAR 04 does, because its race code sends the guest side to
  that port (see the [NASCAR notes](../games/nascar04/online-map.md)).

## Versions

The client sends its revision as `version` in the query or form body. The
server dispatches on that value and logs any version or path it does not know,
with the source address and method. Add a revision only from a client trace,
and record which titles send it here.

| Version | Titles | Evidence |
| --- | --- | --- |
| `1.0` | NASCAR 04 (`SLUS-20824`), GoldenEye: Rogue Agent (`SLUS-21064`), The Sims Bustin' Out (`SLUS-20842`) | Static: request strings in each disc's `DRTYSCKF.IRX` (Bustin' Out's sits in `MODULES.DAT`). Synthetic: the demangler tests, the NASCAR integration test and the Bustin' Out handoff tests. Not yet seen live. |

## Titles

| Title | Session ID | Notes |
| --- | --- | --- |
| NASCAR 04 | Host persona name | Admitted per race. The race path does not use the demangler; see the [NASCAR notes](../games/nascar04/online-map.md). |
| GoldenEye: Rogue Agent | `<smaller persona ID>gera<larger persona ID>` | Voice chat, local port 6000, feature `gera-ps2-2004`. See the [GoldenEye notes](../games/gera/online-map.md#voice-chat). |
| The Sims Bustin' Out | Host persona name (the client copies `HOST` from `+ses`) | Fallback after a 10-second direct attempt, local port 3658, feature `SIMSBUSTINOUT-PS2-2004`; relayed pairs use `AdmitVia`. See the [Bustin' Out notes](../games/tsbo/online-map.md#peer-path). |

NBA Street V3 takes its ProtoMangle address from the server, so its adapter answers on
port 21002 beside its relay. With `REI_NATION_RELAY=off` it builds its own `Service`
with `ProbePort` 21002 and session IDs `#<first>&<second>` for the match and
`%<first>&<second>` for voice ([notes](../games/nbastreetv3/online-map.md#relay-assessment)).

A lookup with no matching session logs `demangler lookup missed` with the
session ID the client sent, so a live test can confirm a title's derivation.

## Limitations

ProtoMangle 1.0 identifies a client only by its session cookie, public address
and reported LAN endpoint. A different device behind the same public address
that knows a pair's session ID can claim an unclaimed slot in that pair. If it
also knows a claimed slot's LAN endpoint, its lookup is answered as that slot,
which can reveal the other peer's endpoint without a probe of its own. A probe
with that slot's tag replaces its observed endpoint once the last observation
is a minute old, which can direct the other peer to the wrong device. This
matters most behind carrier-grade NAT. The server cannot tell the devices apart
without a secret that the stock clients do not send.

## Version 1.0 wire format

Strings below were read from GoldenEye's `GE2/IOP/DRTYSCKF.IRX`. NASCAR's
`SYSTEM/DRTYSCKF.IRX` has the same lookup and probe strings but no
`/connectionStatus` request, so the status report is optional in 1.0.

1. The client sends `GET /getPeerAddress?myIP=<lan ip>&myPort=<port>&version=1.0`
   with `Cookie: sessionID=<id>`.
2. The server answers with `key=value` lines starting with `status=`:
   - `status=probe` with `targetIP-0`, `targetPort-0`, `tag-0`, `sendCount-0`
     and `sourcePort-0`. The client sends `sendCount` UDP datagrams of
     `sourceIP=…\r\nsourcePort=…\r\ntag=…\r\nsendCount=…\r\n` to the target.
   - `status=success` with `peerIP` and `peerPort` once both peers have
     probed within the last minute.
   - `status=failure` for an unknown session, address or request.
3. The client may `POST /connectionStatus` with a form body of `myIP`, `myPort`,
   `version=1.0`, `status=connected|failed`, `gameFeatureID` and an optional
   `latency`. The server logs the status, feature and latency and replies with
   an empty body.

The server keeps the client's reported LAN endpoint and the endpoint it
observes on the probes. Peers that share a public address receive each other's
LAN endpoint instead.

## Tests

Lookups, probes and the UDP split are tested through the public API in
`tests/service/demangler`. Address scoping, shared pairs, the session limit and
version dispatch stay in-package because they inspect unexported state.
`tests/app` checks port sharing in `Select`, and `internal/games/gera`'s
voice tests admit pairs through a real `Service`.
