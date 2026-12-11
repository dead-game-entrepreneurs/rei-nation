# Revival stats API, version 1

Every game service (Tubisoft, Quetzal, AngelWare, Rei Nation, Sol, Y2K, ReOpenedSpy) serves
the same read-only document so one website can show who is online across all
of them. `stats-v1.schema.json` is the machine-readable contract; copy both
files verbatim into each repo (`docs/stats-api.md`, and the schema wherever the
repo keeps test fixtures) and validate responses against it in a test.

## Endpoint

- `GET /api/v1/stats` on the service's loopback HTTP listener (the one serving
  `/healthz`; add one where the service has none). Never route it through a
  public nginx location; the website reads it over loopback.
- `200`, `Content-Type: application/json`, `Cache-Control: no-store`.
- Built from a snapshot taken under the runtime lock; no storage calls, no
  per-request logging above `debug`.

## Document

```json
{
  "schema": "revival-stats/v1",
  "service": "tubisoft",
  "generated_at": "2026-12-10T15:43:00Z",
  "games": [
    {
      "slug": "r6",
      "name": "Tom Clancy's Rainbow Six 3",
      "platform": "PS2",
      "players_online": 5,
      "players_in_lobbies": 3,
      "lobbies": [
        {
          "id": "17",
          "state": "playing",
          "players": 3,
          "max_players": 8,
          "game_type": "Team Survival",
          "map": "Garage",
          "attributes": { "difficulty": "Veteran", "friendly_fire": true },
          "started_at": "2026-12-10T15:31:02Z"
        }
      ]
    }
  ]
}
```

| Field | Meaning |
| --- | --- |
| `schema` | Always `revival-stats/v1`. |
| `service` | The service's lowercase name: `tubisoft`, `quetzal`, `angelware`, `rei-nation`, `sol`, `y2k`, `reopenedspy`. |
| `generated_at` | UTC RFC 3339 time the snapshot was taken. |
| `games[]` | One entry per **enabled** title, in registration order, even with nobody online. ReOpenedSpy, which serves its whole catalog of GameSpy games, lists only games with players or servers right now. |
| `slug`, `name`, `platform` | The title's slug, display name and platform as the README lists them. |
| `players_online` | Players signed in to this title right now, counted as live sessions (one per connected client, so players sharing an anonymous account each count). A title that matches a different in-game "online" count states its rule in its Stats section. |
| `players_in_lobbies` | Of those, how many are in a game in `lobbies[]`: one someone is hosting, a match in progress or a game server. A player who is only signed in, browsing, or sitting in a chat room or the game's lobby counts as online only. |
| `lobbies[]` | Every game players host or play: a hosted game waiting for players, a match in progress, or a dedicated game server, listed while open even when empty. Chat rooms and the game's lobby rooms, where players wait without hosting (fixed public rooms, channels, neighborhoods, the main lobby), are not listed. Empty array when none. |
| `id` | Opaque string, stable for the lobby's lifetime (a counter is fine). Never derived from a name. |
| `state` | `waiting` (forming, joinable or in a pre-game room) or `playing` (match started). |
| `players` | Players currently in it. |
| `max_players` | Capacity, or `null` when the title doesn't say. |
| `game_type` | Human-readable game mode, or `null` when unknown. |
| `map` | Human-readable map or level, or `null` when unknown. |
| `attributes` | Other game-specific settings: snake_case keys, string, number or boolean values. `{}` when none. |
| `started_at` | When `state` became `playing`, or `null`. |

## Game-dependent fields

`game_type`, `map` and `attributes` come from each title's codec, because
every game encodes them differently. Decode to the names players see in game
when the title's notes or client code establish the mapping; otherwise give
the raw value as a string (for example `"map 7"`) rather than guessing. List
each title's keys, value meanings and evidence in `docs/games/<slug>/` (a
"Stats" section), labelled like other protocol claims (client code, observed,
candidate). Leave a field `null` rather than inventing it.

## Privacy

The document is meant to be public. It never contains player, account,
persona or character names, lobby or room names (games often default them to
the host's name), IP addresses or ports, chat or message text, or anything
that identifies a player. Counts and game settings only. Add a test that
asserts none of the synthetic account or lobby names used in the test appear
in the response body.
