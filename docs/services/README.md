# Shared services

A shared service is behavior more than one title uses, implemented once under
`internal/service/<name>` with its own options. A title composes it through
`title.Definition.Services` or receives it in `title.Env`, and depends on it
through a small interface it declares itself. A shared service never checks a
title's key. See the [architecture](../architecture.md) for how the server
builds them.

| Service | Package | Owns | Title supplies | Page |
| --- | --- | --- | --- | --- |
| Demangler | `service/demangler` | TCP and UDP 3658, ProtoMangle lookups and probes, admitted pairs | session IDs and the pairs it admits; optionally a handler for non-probe UDP | [demangler.md](demangler.md) |
| Presence | `service/presence` | Each persona's latest Messenger presence per title | its effective local presence, and how it shows another title's | [presence.md](presence.md) |
| Stats | `service/stats` | The public `GET /api/v1/stats` document on the health listener | `stats.Reporter`: its counts, lobbies, and the game type, map and attributes it can decode | [stats.md](stats.md) |

`internal/service` itself holds the `Runner` type and the UDP and HTTP serving
loops that services and titles share.

## Composition

| Title | Demangler | Presence | Stats | Shared storage |
| --- | --- | --- | --- | --- |
| `nascar04` | `DemanglerOther`: race pairs, and guest race traffic on UDP 3658 | yes | rooms and races | accounts, personas, friends, blocks |
| `gera` | `Demangler`: voice chat pairs | yes | Theater games | accounts, personas, account profiles, friends, blocks |
| `tsfp` | no | yes | Theater games | accounts, personas, friends, blocks |
| `tsbo` | `Demangler`: visit fallback pairs, with `AdmitVia` when relayed | no Messenger | rooms and visits | accounts, personas |
| `nbastreetv3` | no: the client takes the port from the server, so the adapter answers lookups beside its relay on 21002 | yes | games and matches | accounts, personas, friends, blocks |
| `bf2142` | no | no Messenger | sign-ins only | accounts, personas, account profiles |

## What stays in the titles

Some behavior looks alike across titles but differs in fields, reply order or
lifetime, so it stays in `internal/games/<key>` until two titles can share a
tested contract:

- **Messenger listeners.** All four speak EA Messenger (`AUTH`, `PSET`,
  `RGET`, `RADD`, `SEND`, ...), but NASCAR 04 uses plain Aries tags, adds
  buddies at once and replays its inbox after the roster, while GoldenEye and
  TSFP use FESL-style requests with request-and-accept friendships and
  different presence and roster pushes. NBA Street V3 uses plain Aries tags with
  request-and-accept friendships. They share storage and presence.
- **Session keys.** NASCAR binds Messenger to the live lobby connection by key
  prefix and address; GoldenEye keys follow the FESL connection with a
  reconnect grace; TSFP keys last 24 hours with per-persona limits.
- **Theater and relays.** GoldenEye and TSFP each run a Theater listener and
  their own relay (`cmd/rei-relay` with `internal/games/gera/relay`,
  `cmd/tsfp-relay` with `internal/games/tsfp/relaynode`); NASCAR's race relay
  is fixed-port and lives in its adapter.
- **FESL accounts.** GoldenEye, TSFP and Battlefield 2142 implement FESL
  `acct` over the shared identity tables, with different transactions and
  field rules. TSFP and BF2142 share their password check
  (`internal/service/password`: bcrypt, and TSFP's migrated PBKDF2 hashes);
  GoldenEye checks bcrypt itself.
