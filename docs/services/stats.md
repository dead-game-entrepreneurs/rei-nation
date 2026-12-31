# Stats

`internal/service/stats` builds the public, read-only `revival-stats/v1`
document: per enabled title, players online, players in a room or match, and
each room's or match's state, size and settings. The contract every revival
service serves is [stats-api.md](../stats-api.md); this page is how Rei Nation
fills it.

## Endpoint

`GET /api/v1/stats` on the loopback health listener (`REI_NATION_HEALTH_PORT`,
8086 by default), next to `/healthz`. It answers `200` with
`Content-Type: application/json` and `Cache-Control: no-store`, makes no
storage calls and logs only at `debug`. Keep it off any public nginx location;
a website reads it over loopback.

`service` is `rei-nation`. `games` lists the titles in `REI_NATION_GAMES`
order (registration order when it is unset, the default), each with its key as
`slug` and the README's name and platform from `game.Info`, even with nobody
online.

## What titles supply

A title's runtime implements `stats.Reporter`:

```go
type Reporter interface {
	Stats(now time.Time) stats.Snapshot
}
```

`Stats` takes only the title's own locks (NASCAR 04 takes its lobby lock and
then its Messenger lock, the usual order) and returns counts and lobbies. The
shared code checks no title key: game type, map and attributes come from the
adapter, which fills them only where its notes or client code establish what a
value means and leaves them empty (`null`) otherwise. The encoder trims text to
the schema's limits and drops attribute keys or values it does not allow.

`players_online` counts live sessions, one per connected console. A console
holds several sockets (lobby and Messenger, or FESL, Theater and Messenger) and
signs in as one persona at a time, so each title folds its sockets into one
session per persona (or per FESL connection), never per account.

| Title | One session is | Lobbies | Notes |
| --- | --- | --- | --- |
| `nascar04` | a persona with a lobby socket, a Messenger socket or a seat in a race | head-to-head races | [Stats](../games/nascar04/online-map.md#stats) |
| `gera` | a persona with a logged-in FESL connection (its latest key) or a Theater connection, counted once; a FESL connection logged in to an account before it picks a persona counts on its own | Theater's hosted games | [Stats](../games/gera/online-map.md#stats) |
| `tsfp` | a FESL connection signed in to an account | Theater's hosted games | [Stats](../games/tsfp/online-map.md#stats) |
| `tsbo` | a persona with a lobby socket or on a visit | visits | [Stats](../games/tsbo/online-map.md#stats) |
| `nbastreetv3` | a persona with a lobby socket or in a match | open games and matches | [Stats](../games/nbastreetv3/online-map.md#stats) |
| `bf2142` | a FESL connection signed in to an account | none (games are GameSpy's) | [FESL](../games/bf2142/fesl.md#state-stats-and-logs) |

## Privacy

The document never carries account, persona or room names, IP addresses,
ports, chat or proposal text. Room IDs are `room-<n>`, `game-<n>`, `race-<n>`
or `visit-<n>` counters. The only names it includes are fixed ones the server
defines, such as Bustin' Out's neighbourhoods. `tests/service/stats` and each
title's `stats_test.go` sign in synthetic players, then assert that none of
their account, persona, room or game names (nor the server address) appear in
the body, and validate every body against the schema in
`tests/support/statstest/testdata/stats-v1.schema.json`.
