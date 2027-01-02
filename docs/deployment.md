# Deployment

Rei Nation runs as two Compose services on a Linux host: a bundled PostgreSQL
and the server, which uses host networking so it sees players' real addresses.
The server can use an external PostgreSQL instead
([below](#using-an-external-postgresql)). Every setting is an environment
variable read from `.env`; [`.env.example`](../.env.example) lists them with
their defaults, and Compose passes each one explicitly.

## Configuration

| Setting | Default | Meaning |
| --- | --- | --- |
| `REI_NATION_PUBLIC_IP` | required | IPv4 address players reach; advertised to every client |
| `POSTGRES_PASSWORD` | required | Database password; choose a unique one. With an external database, that role's password |
| `COMPOSE_PROFILES` | `postgres` (`.env.example`) | `postgres` runs the bundled database; empty uses `REI_NATION_DATABASE_URL` |
| `REI_NATION_DATABASE_URL` | empty | External database URL, without its password; empty uses the bundled database |
| `REI_NATION_GAMES` | `nascar04,gera,tsfp,tsbo,nbastreetv3` | Comma-separated title keys to run (`nascar04`, `gera`, `tsfp`, `tsbo`, `nbastreetv3`, and the opt-in `bf2142`) |
| `REI_NATION_BIND` | `0.0.0.0` (Compose) | IPv4 address the listeners bind to |
| `REI_NATION_HEALTH_PORT` | `8086` | Loopback `/healthz` and [`/api/v1/stats`](services/stats.md) port |
| `REI_NATION_PG_PORT` | `55434` | Loopback port of the bundled PostgreSQL |
| `REI_NATION_RELAY` | `auto` | Peer relay choice: `auto`, `always` or `off` (below) |
| `REI_NATION_LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error` ([logging](logging.md)) |
| `REI_NATION_LOG_MAX_SIZE`, `REI_NATION_LOG_MAX_FILES` | `10m`, `3` | Docker log rotation; give debug logging more room |
| `REI_NATION_SMTP_*` | unset | Account recovery mail (below) |
| `REI_NATION_BF2142_*` | see the title | Battlefield 2142's certificate, renwspy link and Hello fields ([BF2142](games/bf2142/fesl.md#settings)) |

PostgreSQL, `/healthz` and `/api/v1/stats` listen on loopback only. The stats
document ([contract](stats-api.md)) is meant for a public website but carries
only counts and game settings; serve it through the website's own backend, not
a public proxy location. `docker compose down` stops both services and keeps
the database volume.

An `.env` written before the bundled database became a Compose profile has no
`COMPOSE_PROFILES` line, and Compose then leaves the database out. The deploy
and backup scripts treat a missing line as `postgres`; add
`COMPOSE_PROFILES=postgres` to such an `.env` so plain `docker compose`
commands keep the database too. [Ports](ports.md) lists every
listener and how to tell its traffic apart.

### TSFP certificate

The image includes the TSFP FESL certificate and key the retail client
expects, under `/tsfp-certs`, so Compose needs no certificate volume. A binary
run outside Docker that selects `tsfp` (the default) must point
`REI_NATION_TSFP_CERT` and `REI_NATION_TSFP_KEY` at readable files; from a
source checkout, use `configs/tsfp-certs/fesl-cert.pem` and
`configs/tsfp-certs/fesl-key.pem`.

### Battlefield 2142

`bf2142` needs files the image does not ship: a FESL certificate and key and
the token renwspy's EA link endpoint shares with it, by default in
`./bf2142-certs` (`REI_NATION_BF2142_CERT_DIR`), mounted read-only at
`/bf2142-certs`. `make bf2142-certs` makes them (with `LINK_TOKEN=` naming
renwspy's token file to copy it). The checkout ships the directory empty so
Docker does not create it as root; where each revision runs from its own
release directory, as in production, set `REI_NATION_BF2142_CERT_DIR` to an
absolute path outside the releases. renwspy must run on the same host, as it
does in production ([BF2142 startup](games/bf2142/fesl.md#startup)).

### Account recovery mail

To enable **Forgot Account Name** and **Forgot Password**, set
`REI_NATION_SMTP_ADDR` and `REI_NATION_SMTP_FROM`; the mail server must support
STARTTLS. Set `REI_NATION_SMTP_USER` and `REI_NATION_SMTP_PASSWORD` if it
requires authentication. A recovery password expires after 30 minutes or
becomes the account password on first use; players can then choose another
with **Edit Account**.

## Using an external PostgreSQL

The server can share one PostgreSQL server with other services, each with its
own database and role. Rei Nation's database and role are both `eanation`, and
its tables live in the `eanation` schema, created by the first migration. The
role must own the database; it needs no superuser rights. A role that only
holds a `CREATE` grant is not enough: the external restore's
`DROP OWNED BY CURRENT_USER` revokes grants made to the role, and the restore
could then not recreate the schema.

1. Create the role and database on the server, for example with
   `CREATE ROLE eanation LOGIN PASSWORD '...'`, `CREATE DATABASE eanation OWNER
   eanation` and `REVOKE CONNECT ON DATABASE eanation FROM PUBLIC`.
2. In `.env`, set `COMPOSE_PROFILES=` (empty), set
   `REI_NATION_DATABASE_URL=postgres://eanation@127.0.0.1:55430/eanation?sslmode=disable`
   (with your server's address and port), and set `POSTGRES_PASSWORD` to the
   role's password. `sslmode=disable` is only for a server on loopback, like
   the shared server on `127.0.0.1:55430`. For any other host, use an encrypted
   path: `sslmode=verify-full` with `sslrootcert` naming the server's CA (see
   below), or a tunnel. Keep the password out of the URL: the server adds
   `POSTGRES_PASSWORD` to a URL that names no password, and the dump client
   passes it as `PGPASSWORD`.
3. `docker compose up -d --wait` starts only the server, which migrates the
   new database at startup.

The server and the `pg-client` dump client both read the same URL, so a CA
file named by `sslrootcert` must exist at the same path in both containers.
Mount it read-only in each with a `compose.override.yaml` next to
`compose.yaml` (Compose, and so the deploy and backup scripts, load it
automatically), and name the container path in the URL, for example
`...?sslmode=verify-full&sslrootcert=/run/pg-ca.crt`:

```yaml
services:
  rei-nation:
    volumes: ["/etc/rei-nation/pg-ca.crt:/run/pg-ca.crt:ro"]
  pg-client:
    volumes: ["/etc/rei-nation/pg-ca.crt:/run/pg-ca.crt:ro"]
```

To move an existing installation, write the external settings to a separate
`.env.external` first (a copy of `.env` with `COMPOSE_PROFILES=`,
`REI_NATION_DATABASE_URL` and the role's `POSTGRES_PASSWORD`). Then stop the
server, dump the bundled database, swap in the new `.env`, load the dump into
the empty external database and start the same release again. On the RackNerd
host, run it in the checkout under `deploy.lock`, as below, so an automatic
deployment cannot restart the bundled server between the dump and the switch.
It writes `recovery-required` before the switch, so deployments stay blocked
if anything fails afterwards, and removes it only once the production image is
healthy on the restored data:

```sh
cd ~/rei-nation && bash -euo pipefail <<'MOVE'
exec 9>deploy.lock && flock 9    # no deployment can start meanwhile
exec 8>backup.lock && flock 8    # nor the daily backup
unset REI_NATION_DATABASE_URL    # only .env and .env.external choose the database
compose() { REI_NATION_IMAGE=rei-nation:production docker compose --env-file .env "$@"; }
test ! -e recovery-required      # a pending recovery comes first
grep -q '^COMPOSE_PROFILES=' .env || export COMPOSE_PROFILES=postgres
compose stop rei-nation < /dev/null
if ! (umask 077 && compose exec -T postgres pg_dump -U eanation -d eanation -Fc < /dev/null > move.dump); then
  compose up -d --no-build --wait --wait-timeout 90 rei-nation < /dev/null   # nothing switched yet
  exit 1
fi
unset COMPOSE_PROFILES
echo "move to external database: the server has not started on it; restore $PWD/move.dump or put .env.bundled back" > recovery-required
cp .env .env.bundled && mv .env.external .env
compose run --rm --no-deps -T pg-client 'set -e; pg_restore --no-owner --no-privileges -f /tmp/restore.sql
  exec psql -q -1 -v ON_ERROR_STOP=1 -d "$REI_NATION_DATABASE_URL" -o /dev/null -f /tmp/restore.sql' < move.dump
echo "move to external database: the server may have started on it and accepted writes; keep the external database" > recovery-required
compose up -d --no-build --wait --wait-timeout 90 rei-nation < /dev/null
rm -f recovery-required          # allow deployments again, only once healthy
MOVE
```

If a step after the switch fails, `recovery-required` keeps deployments and
daily backups blocked, and its text says how far the move got. The move
rewrites it just before it starts the server on the external database:

- "the server may have started on it": the server may have accepted writes
  there even if it is stopped now, so keep the external database. Start the
  production image, confirm it is healthy and remove the marker.
- "the server has not started on it": the external database holds at most
  the restored dump. Either finish the restore and start the production
  image, or put `.env.bundled` back and start the bundled release, then
  remove the marker.

When in doubt, keep the external database. Elsewhere, run the same commands without the lock and
the marker, and without `REI_NATION_IMAGE` and `--no-build`, so Compose uses
your own image. The bundled volume stays until you remove it. The deploy and backup scripts
refuse an `.env` that sets `REI_NATION_DATABASE_URL` while the `postgres`
profile is on, since the server would use the URL and the scripts would dump
the idle bundled database.

The `pg-client` Compose service is a throwaway `postgres:18` client on the host
network with the server's URL and password; the scripts below run `pg_dump`,
`pg_restore` and `psql` through it, so nothing is installed on the host.
`scripts/test-external-postgres.sh` starts the stack this way against a
separate PostgreSQL container and checks the dump and restore.

## Relays

`REI_NATION_RELAY` chooses the route before matchmaking hands peers to each
other:

| Value | Behavior |
| --- | --- |
| `auto` | Each title's adaptive choice; TSFP, Bustin' Out and NBA Street V3 are described below |
| `always` | The relay whenever both peers have distinct source IPv4 addresses, including on a LAN |
| `off` | Direct play |

NASCAR 04 race traffic uses the server's fixed-port relay (UDP 3658, 3659 and
9999); EA SPORTS Talk uses UDP 6000 directly between peers. The stock clients
take one endpoint per attempt and have no automatic relay retry, which is why
`always` exists for Internet play; see each title's notes.

The Sims Bustin' Out tries a direct link for 10 seconds and then asks the
demangler. Under `auto` that second answer points at the relay on UDP 10901
(voice on UDP 6000) for consoles on distinct public addresses. `always` also
makes the direct attempt fail, and `off` returns the peers' probed endpoints
instead. See the [Bustin' Out notes](games/tsbo/online-map.md#relay-assessment).

NBA Street V3 cannot retry, so `auto` and `always` both relay the match and
voice packets of every match that reaches ProtoMangle through UDP 21002, and
`off` returns the peers' probed endpoints. A match skips ProtoMangle and
connects directly when the server sees either console at the console's own
address, as for a console on the server's LAN or one with a public address. No
relay mode changes that. See the [NBA Street V3 notes](games/nbastreetv3/online-map.md#relay-assessment).

### TSFP relay

Under `auto`, TSFP plays direct only in a two-player match whose host the
relay's probe shows accepts unsolicited packets and whose guest's router kept
its game port; every other join between distinct public addresses is relayed.
The relay learns each player's source per relay port, so routers that use a new
port for each destination work, except that two guests behind one address must
not start at the same moment. Consoles on one address play direct. See the
[TSFP relay assessment](games/tsfp/online-map.md#relay-assessment). If the remote relay restarts or expires an
active room, Rei Nation tears that match down so players rematch with current
relay ports.

The TSFP relay must use a public IPv4 distinct from Theater. If that address is
on the same host, set `REI_NATION_TSFP_RELAY_IP` and leave the remote settings
empty. For a separate relay host, also set `REI_NATION_TSFP_RELAY_TOKENS`,
`REI_NATION_TSFP_RELAY_CONTROL_CERT` and `REI_NATION_TSFP_RELAY_CONTROL_KEY`.
The token registry uses the original `name sha256:<digest> public-ip` format
and stores no plaintext token.

Build the node and install the systemd unit and environment template from
`deploy/`. The node keeps its plaintext token in a root-owned file, pins the
control certificate and dials Theater over TLS; Theater checks the token
digest, node name, declared public address and TCP source address. Open its UDP
range publicly and TCP 18073 on Theater only to the registered relay address.

```sh
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o tsfp-relay ./cmd/tsfp-relay
```

### GoldenEye relay

GoldenEye has its own optional relay, `cmd/rei-relay`. Register a node with
`rei-relay setup`, then set `REI_NATION_GERA_RELAY_DIR=/gera-relay` and point
`REI_NATION_GERA_RELAY_HOST_DIR` at the directory it wrote; Compose mounts it
read-only. `REI_NATION_GERA_RELAY_FORCE` lists personas that always join
through a relay. See [GoldenEye Internet play](games/gera/internet-play.md#relay).

## Backup and restore

The server migrates its database at startup ([migrations](architecture.md#migrations)),
and an upgraded database cannot go back to an older release. Before upgrading
by hand, stop the server and take a backup; to roll back, restore it before
starting the older release.

Each command writes a new file in a private directory (`set -C` refuses to
overwrite one, so an existing file's permissions never apply). With the
bundled database:

```sh
install -d -m 0700 ~/rei-nation-backups
docker compose stop rei-nation
(umask 077 && set -C && docker compose exec -T postgres pg_dump -U eanation -Fc eanation \
  > ~/rei-nation-backups/eanation-$(date -u +%Y%m%dT%H%M%SZ).dump)
```

With an external database:

```sh
install -d -m 0700 ~/rei-nation-backups
docker compose stop rei-nation
(umask 077 && set -C && docker compose run --rm --no-deps -T pg-client 'exec pg_dump -d "$REI_NATION_DATABASE_URL" -Fc' \
  > ~/rei-nation-backups/eanation-$(date -u +%Y%m%dT%H%M%SZ).dump)
```

Keep backups out of the checkout, and copy them off-host.

### Production backups

The RackNerd deployment backs up PostgreSQL the same way Tubisoft does. Both
scripts dump the bundled database when the deployed `compose.yaml` lists the
`postgres` service, and otherwise dump `REI_NATION_DATABASE_URL` through
`pg-client`:

- **Before every deployment**, [`deploy/racknerd-deploy.sh`](../deploy/racknerd-deploy.sh)
  (installed as `/usr/local/sbin/rei-nation-deploy`) stops the server, so no
  write lands after the dump, and dumps the database with the still-deployed
  `compose.yaml` into
  `~/rei-nation/backups/pre-deploy-<UTC time>-<revision>/eanation.dump`. It
  checks the archive is readable, prints its path and keeps the ten newest
  after a successful deployment; a failed dump restarts the deployed release.
  If a failed deployment has no healthy rollback, it writes
  `~/rei-nation/recovery-required` naming the dump and refuses further
  deployments until an operator removes it.
- **Daily**, [`deploy/racknerd-backup.sh`](../deploy/racknerd-backup.sh)
  (installed as `~/rei-nation/bin/backup`, run at 03:37 UTC by
  `/etc/cron.d/rei-nation-backup`, logging to `~/rei-nation/backup.log`) writes
  a verified dump to `~/rei-nation/backups/<UTC time>/eanation.dump` and keeps
  fourteen. It skips the run and exits with an error while
  `~/rei-nation/recovery-required` exists, so a database in doubt never adds
  a dump or rotates good ones out.

To restore after a failed migration, use the pre-deploy dump the failed
deployment printed (a daily dump may postdate the migration):

```sh
dump=backups/pre-deploy-<UTC time>-<revision>/eanation.dump  # from the deploy's output
cd ~/rei-nation && bash -euo pipefail -s "$dump" <<'RESTORE'
# A child shell: the lock and any failure end with it.
dump=$1
exec 9>deploy.lock && flock 9    # no deployment can start meanwhile
grep -q '^COMPOSE_PROFILES=' .env || export COMPOSE_PROFILES=postgres   # an .env from before the profile
compose() { docker compose --env-file .env "$@"; }
compose exec -T postgres pg_restore --list < "$dump" > /dev/null   # check before dropping
compose stop rei-nation < /dev/null
# exec reads stdin, which here is this script: give each exec its own input.
compose exec -T postgres dropdb -U eanation --if-exists eanation < /dev/null
compose exec -T postgres createdb -U eanation eanation < /dev/null
compose exec -T postgres pg_restore -U eanation -d eanation --no-owner \
  --exit-on-error --single-transaction < "$dump"
REI_NATION_IMAGE=rei-nation:rollback compose up -d --no-build --wait --wait-timeout 90 rei-nation
rm -f recovery-required          # allow deployments again, only once healthy
RESTORE
```

With an external database, the role cannot drop and create its database, so
the restore drops everything the role owns and loads the dump in one
transaction instead:

```sh
dump=backups/pre-deploy-<UTC time>-<revision>/eanation.dump  # from the deploy's output
cd ~/rei-nation && bash -euo pipefail -s "$dump" <<'RESTORE'
dump=$1
exec 9>deploy.lock && flock 9
compose() { docker compose --env-file .env "$@"; }
pg() { compose run --rm --no-deps -T pg-client "$1"; }
# Convert the whole dump first; only then drop and load it in one transaction.
restore='set -e; pg_restore --no-owner --no-privileges -f /tmp/restore.sql
  exec psql -q -1 -v ON_ERROR_STOP=1 -d "$REI_NATION_DATABASE_URL" -o /dev/null \
    -c "DROP OWNED BY CURRENT_USER" -f /tmp/restore.sql'
pg 'exec pg_restore --list' < "$dump" > /dev/null   # check before dropping
compose stop rei-nation < /dev/null
pg "$restore" < "$dump"
REI_NATION_IMAGE=rei-nation:rollback compose up -d --no-build --wait --wait-timeout 90 rei-nation
rm -f recovery-required
RESTORE
```

Start the release that matches the dump: `rei-nation:rollback` is the image
that ran before the failed deployment, and `compose.yaml` was already put back.

## Migrating an original TSFP server

The SQLite importer preserves account IDs, legacy passwords, personas,
friendships, queued messages, maps and map ratings. Take a consistent copy of
the original `accounts.sqlite3`, initialize an empty Rei Nation database, stop
the server while importing, and run:

```sh
set -e
docker compose up -d --build --wait
docker compose stop rei-nation
import_sql="$(mktemp)"
trap 'rm -f "$import_sql"' EXIT
python3 scripts/migrate-tsfp-sqlite.py /path/to/accounts.sqlite3 > "$import_sql"
docker compose exec -T postgres psql -v ON_ERROR_STOP=1 -U eanation -d eanation < "$import_sql"
docker compose start rei-nation
```

With an external database, load it through the client instead:
`docker compose run --rm --no-deps -T pg-client 'exec psql -v ON_ERROR_STOP=1 -d "$REI_NATION_DATABASE_URL"' < "$import_sql"`.

The importer is transactional and refuses to load into a database that already
holds accounts. When legacy accounts share one recovery email, the first keeps
it and later ones are cleared to satisfy Rei Nation's unique email rule. The
retired Django production database has already been migrated; its one-time
importer is intentionally not part of the active tooling.

## Automatic deployment

Each push to `main` that passes "Test and audit" is deployed to RackNerd by
[`.github/workflows/deploy.yml`](../.github/workflows/deploy.yml), without
manual approval; the `production` environment only limits deployments to
`main` and holds the credentials, never the public repository. The workflow
deploys a revision only while it is still the tip of `main` (a newer push
deploys itself), streams `git archive` of it over SSH to a key that may run
only `rei-nation-deploy`, and then ships the TSFP relay to its own host the same
way. The deploy script builds the image, takes the pre-deploy dump above,
starts the release and rolls back to the previous image if it does not become
healthy within 90 seconds. A deploy restarts the server, which disconnects
everyone signed in.

## Publication boundary

Only source, synthetic tests, deployment templates, tooling and sanitized
research notes belong in Git. `.env` files, database dumps, keys and
certificates (other than the published TSFP FESL pair under `configs/`),
captures, logs, disc images and decompiler output stay private.
`.dockerignore` admits only the Go module files, `cmd/`, `internal/`, the TSFP
certificate and the license files to the build context. Run
`python3 tools/publication_audit.py --git` in the clean publication checkout
before each push, and review the staged file list and the commit's author
identity too.
