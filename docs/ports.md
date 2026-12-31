# Ports and packet identification

Rei Nation's game ports are the ones each retail client uses: the DNS name
gives the client the server's address, and the port is fixed in the client or
handed to it by the server from a constant in the adapter. They are not
configurable, so a title's ports must be free on the host (or on its own
address). `app.Config.Select` refuses overlaps between selected titles; this
page keeps them clear of the operator's other services.

## Layout

| Port | Protocol | Title | Use |
| --- | --- | --- | --- |
| 10600 | TCP | `nascar04` | Aries directory and lobby |
| 5000 | TCP | `nascar04` | EA Messenger (address and port sent in News document 0) |
| 3659, 9999 | UDP | `nascar04` | Race relay, host and peer sides |
| 3658 | TCP and UDP | shared | [Demangler](services/demangler.md): ProtoMangle lookups (TCP) and probes (UDP); NASCAR's race relay also takes the guest side's UDP here |
| 11100 | TCP | `tsbo` | Aries directory and lobby (`@dir` names the same port) |
| 10901 | UDP | `tsbo` | Relay for visits that fall back to ProtoMangle |
| 6000 | UDP | `tsbo` | Relayed headset voice (the game sends voice to the peer IP it linked with) |
| 21000, 21001 | TCP | `nbastreetv3` | Aries directory and lobby; the client opens 21001 first, over SSL 2.0 |
| 21002 | TCP and UDP | `nbastreetv3` | ProtoMangle lookups (TCP), and probes and relayed match and voice packets (UDP); the port is sent in News document 7 |
| 21003 | TCP | `nbastreetv3` | EA Messenger (address and port sent in News document 7) |
| 21080 | TCP | `nbastreetv3` | News, terms and FAQ pages over HTTP |
| 18040 | TCP | `gera` | FESL over SSL 2.0 |
| 18041 | TCP and UDP | `gera` | Theater and its UDP endpoint discovery |
| 18042 | TCP | `gera` | EA Messenger |
| 18043 | TCP | `gera` | Relay-node sign-in (TLS), only with `REI_NATION_GERA_RELAY_DIR`; restrict to the nodes' addresses |
| 18070 | TCP | `tsfp` | FESL over SSL 2.0 |
| 18071 | TCP and UDP | `tsfp` | Theater and its UDP endpoint discovery |
| 18072 | TCP | `tsfp` | EA Messenger |
| 18073 | TCP | `tsfp` | Remote relay control (TLS), only with `REI_NATION_TSFP_RELAY_TOKENS`; restrict to the relay's address |
| 20000-20255 | UDP | `tsfp` | Peer relay pool, on `REI_NATION_TSFP_RELAY_IP` (a separate address, or the remote relay host) |
| 18300 | TCP | `bf2142` | FESL over SSL 3.0 (OpenSpy's port) |
| 8086 | TCP, loopback only | — | `/healthz` and `/api/v1/stats` (`REI_NATION_HEALTH_PORT`) |
| 55434 | TCP, loopback only | — | Bundled PostgreSQL (Compose profile `postgres`, `REI_NATION_PG_PORT`); unused with an external database |

The demangler binds 3658 once for every selected title that uses it; no title
may bind 3658 itself ([title services](architecture.md#titles)). A new title
takes ports from its client's evidence; when the client lets the server choose
(as for Theater and Messenger, whose ports FESL's `Hello` reply supplies), pick
the next free ones beside the title's FESL port and list them here.

## Other services on the same host

Known neighbours from the operator's other projects (defaults): Tubisoft uses
TCP and UDP 30000-30099, UDP 32000-32599 and loopback 18080; Quetzal uses UDP
ports between 30060 and 30927; AngelWare uses 3074, 3075, 2273-2274 and a relay
pool at UDP 20000-20199, which overlaps TSFP's relay pool numerically, so the
TSFP relay must sit on its own address (as it does by design). None of the
others use Rei Nation's ports. When two services must share an IP and a port,
give each its own address.

## Telling Rei Nation's traffic apart

| Traffic | Where | How to recognize it |
| --- | --- | --- |
| Aries | TCP 10600, 11100, 21000, 21003, 5000, Theater and Messenger ports | every frame starts with a 12-byte header: a 4-byte ASCII command tag, a 4-byte code (status text in replies, a sequence number in FESL), and a 32-bit big-endian length including the header; the body is `KEY=value` text |
| FESL | TCP 18040, 18070 | an SSL 2.0 handshake (a 2-byte record header with the top bit set, then `CLIENT-HELLO`), then Aries frames whose tag is the FESL service (`fsys`, `acct`, `rank`, ...) and whose body carries `TXN=` |
| Theater discovery | UDP 18041, 18071 | one Aries frame per datagram, tag `ECHO` |
| ProtoMangle | TCP 3658, 21002 | HTTP `GET /getPeerAddress` with a `sessionID` cookie, or `POST /connectionStatus` |
| ProtoMangle probes | UDP 3658, 21002 | text starting `sourceIP=` or `tag=` |
| Race traffic | UDP 3658, 3659, 9999 | anything else on these ports: opaque DirtySock CommSRP datagrams between NASCAR peers |
| Bustin' Out visits | UDP 10901, 6000 | opaque CommSRP and voice datagrams from consoles' local ports 3658 and 6000, forwarded unchanged |
| NBA Street V3 matches | UDP 21002 | anything but a probe: opaque match and voice datagrams, forwarded unchanged |
| NBA Street V3 secure entry | TCP 21001 | an SSL 2.0 handshake, then Aries frames |
| Relay control | TCP 18043, 18073 | TLS |
| Relayed game traffic | UDP 20000-20255 and GoldenEye relay nodes | opaque peer datagrams, forwarded unchanged |

Logs name the listener for each TCP connection (`listener`: `main`,
`messenger`, `theater`, `fesl`) with its `local_port`; see [logging](logging.md).
