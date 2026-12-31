# Presence

EA Messenger shows whether a friend is online and what they are playing. Every
Rei Nation title runs its own Messenger listener with its own wire details, but
friends are shared across titles (see [shared accounts](../architecture.md#shared-accounts)),
so a friend playing TimeSplitters should show as online to a GoldenEye player.
[`internal/service/presence`](../../internal/service/presence) is the directory
that makes this work. It is in memory and resets on restart.

## API

| Item | Purpose |
| --- | --- |
| `presence.New() *Hub` | The process-wide hub; `internal/server` builds one and hands it to every title in `title.Env.Presence` |
| `(*Hub).Set(title, persona, fields)` | Publishes the persona's status in `title`; `nil` fields mean it went offline there |
| `(*Hub).Elsewhere(title, persona) (Status, bool)` | The persona's newest status in any other title |
| `(*Hub).Watch(title, changed) (stop)` | Calls `changed(persona)` when another title publishes a change |
| `(*Hub).Follow(title, changed) Runner` | Watches at once and returns a `Runner` that ends the watch; `changed` gets a context canceled at shutdown, so titles return it from `Services()` |
| `presence.Keys` | `SHOW`, `STAT`, `PROD`, `TITL`: the only fields shared |

A nil `*Hub` holds nothing, so a title built without one (as in most tests)
keeps its presence to itself.

## Rules

- Each title publishes its *effective* local status: what its own clients
  would show for that persona, or nil when the persona has no Messenger or
  lobby presence there. The hub keeps one status per persona per title.
- A title prefers its own status. Only when a persona has none locally does it
  show `Elsewhere`, and when the last local connection goes it pushes the
  status from another title instead of `SHOW=DISC`.
- Session fields (`ATTR`, `SESS`, `TIID`, `EXTR`) describe one title's games
  and never cross titles.
- Persona names match without case; personas are global, so a name means the
  same player in every title.
- `Set` never calls out and `Watch` callbacks run on the watcher's own
  goroutine, one at a time and in order, with repeated changes to a persona
  coalesced. A title may therefore publish while holding its own locks
  (NASCAR's Messenger lock), and its callback may take them.
- The publishing title is never told about its own change.
- Each title publishes and reads under its own state lock, and reads a
  persona's status only after loading its roster, then sends under one push
  lock, so a slow roster query cannot deliver an older status after a newer
  one. An `AUTH` switch to another persona withdraws the first one's status.

## Titles

| Title | Publishes | Shows another title's status |
| --- | --- | --- |
| NASCAR 04 | From `messenger.broadcast`: the Messenger presence, or lobby-derived `CHAT` while only the lobby is signed in | Only to viewers whose last roster load listed that persona as an accepted buddy, rechecked against storage on each change so a friendship ended in another title stops it, and without `PROD`: the buddy menu exposes Challenge for `SHOW=CHAT` with a product set, and a challenge to a player in another title cannot succeed |
| GoldenEye: Rogue Agent | From `notifyPresence`: the newest ready connection's `PSET` | To accepted friends, in `PGET` pushes, `PADD` answers and `RGET PRES=Y` |
| TimeSplitters: Future Perfect | From `publishPresence`: the newest connection's `PSET` (empty while it has not sent one) | To accepted friends, in `PGET` pushes, `PADD` answers and `RGET PRES=Y` |
| NBA Street V3 | From `publish`: the Messenger presence of the persona's connection | To accepted friends and watched players, in `PGET` pushes and after `RGET` |

Showing another title's `PROD` and `TITL` in GoldenEye and TSFP follows EA
Messenger's cross-title design but has only synthetic coverage; no retail
client has been shown a friend from another title yet.

## What is not shared

- Roster changes are not pushed across titles. A friendship accepted in one
  title appears in another title's client on its next roster load (`RGET`).
- Messages stay in the title that sent them; see [shared accounts](../architecture.md#shared-accounts).

## Tests

`tests/service/presence` covers the hub. Each title has an in-package test
named `TestMessengerSharesFriendsAndPresence` (TSFP and NASCAR, against
PostgreSQL) or `TestMessengerSharesPresenceWithOtherTitles` (GoldenEye and
NBA Street V3) that
drives its Messenger over the wire while another title publishes to the hub.
