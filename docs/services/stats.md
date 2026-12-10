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

| Title | Players online | Lobbies | Notes |
| --- | --- | --- | --- |
| `nascar04` | lobby sessions, Messenger sessions and drivers in a race | the rooms, then head-to-head races | [Stats](../games/nascar04/online-map.md#stats) |
| `gera` | live FESL keys and signed-in Theater sessions | Theater's hosted games | [Stats](../games/gera/online-map.md#stats) |
| `tsfp` | signed-in FESL sessions | Theater's hosted games | [Stats](../games/tsfp/online-map.md#stats) |
| `tsbo` | lobby sessions and Sims on a visit | the five neighbourhood rooms, then visits | [Stats](../games/tsbo/online-map.md#stats) |

## Privacy

The document never carries account, persona or room names, IP addresses,
ports, chat or proposal text. Room IDs are `room-<n>`, `game-<n>`, `race-<n>`
or `visit-<n>` counters. The only names it includes are fixed ones the server
defines, such as Bustin' Out's neighbourhoods. `tests/service/stats` and each
title's `stats_test.go` sign in synthetic players, then assert that none of
their account, persona, room or game names (nor the server address) appear in
the body, and validate every body against the schema in
`tests/support/statstest/testdata/stats-v1.schema.json`.
