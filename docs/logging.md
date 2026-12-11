# Logging

Rei Nation writes structured JSON logs (`log/slog`) to stderr, which Docker
keeps in its `json-file` log. The default level is meant to stay on in
production and still be enough to investigate a player's report: who
connected, from where, what they did and why it ended. Frame-level detail is
one setting away. This follows Tubisoft's logging conventions.

`REI_NATION_LOG_LEVEL` selects `debug`, `info` (default), `warn` or `error`.
`REI_NATION_LOG_FILE` also appends the same lines to a file outside Docker.
With Compose, `REI_NATION_LOG_MAX_SIZE` and `REI_NATION_LOG_MAX_FILES` set the
Docker log rotation (default 3 × 10 MB); give debug logging more room, for
example 10 × 50 MB.

Logs contain client IP addresses and account and persona names on purpose.
Treat them like the database: keep them private. Passwords, message text,
session keys, tickets, relay tokens and key material are never logged at any
level, and neither are Aries or FESL field values that could hold them.

## Levels

| Level | Use it for |
| --- | --- |
| `error` | A service failed or stopped: a listener died, the database was unreachable, a migration or startup step failed. |
| `warn` | Something an operator should look at: a demangler or relay limit reached, a configuration problem found at runtime, a storage call that failed for one request. |
| `info` | One line per meaningful event (below). Never one per frame. |
| `debug` | Frame flows: every Aries frame header received and sent (`frame received`, `frame sent`: `tag`, `code` in hex, `size`), each FESL transaction (`fesl request`: `service`, `txn`), GoldenEye's per-request messenger, account and rank lines with their field names, and other per-request detail, including each `/api/v1/stats` request (`stats document served`: `bytes`). Heartbeats the server sends are left out. |

Events logged at `info`:

- Startup: the demangler's listeners and each title's listeners.
- Connections, from the Aries transport on every TCP listener: `connection
  opened` (`conn`, `ip`, `port`, `listener`, `local_port`) and `connection
  closed` (`reason`, `duration_ms`). Titles add a line only when they have more
  to say about the close (NASCAR's lobby and Messenger sockets, TSFP's Theater).
- Accounts and personas: created, logged in, refused (`reason`), recovered.
- Messenger: sign-ins and sign-in refusals, roster changes, messages queued and
  delivered (sender and recipient, never text).
- Rooms, games and races: games created, joined and closed; race pairs and
  relay decisions; results recorded or ignored.
- Demangler: connection status reports and lookup misses (with the session ID,
  so a live test can confirm a title's derivation).
- Relays: nodes and members connecting and leaving, rooms opened and closed,
  endpoint changes.

## Fields

Use these keys, so one player's session can be filtered end to end.

| Key | Meaning |
| --- | --- |
| `game` | title key; every title line carries it (`env.Log` already has it) |
| `service` | shared service, such as `demangler` |
| `conn` | ID of a TCP connection; every line about that session should carry it |
| `ip`, `port` | client address (other ports get their own keys: `local_port`, `relay_port`) |
| `listener` | which socket: `main`, `messenger`, `theater`, `fesl` |
| `persona`, `persona_id` | persona name and ID once known |
| `lobby_connection`, `messenger_connection` | NASCAR's two sockets for one player, which have separate lifetimes |
| `gid`, `pid` | Theater game and player IDs |
| `reason` | why something was refused or closed |
| `duration_ms` | how long a connection lasted |
| `error` | an error value |

The message (`msg`) is a short event name, with details in fields rather than
in the text. New lines use lower case (`connection opened`, `fesl request`);
the `game` field already names the title, so a title prefix is not needed.
Older lines that start with a title name (`NASCAR lobby signed in`) keep their
wording so existing log searches still work.

Inside a connection handler, `c.Log()` (on `*aries.Client`) already carries
`game`, `conn`, `ip` and `port`; use the title's `env.Log` for events with no
connection. Check `Enabled(ctx, slog.LevelDebug)` before building expensive
debug fields.
