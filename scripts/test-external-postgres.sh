#!/usr/bin/env bash
# Starts the Compose stack without its bundled PostgreSQL (COMPOSE_PROFILES=
# empty) against a separate postgres:18 container set up like the shared server:
# a non-superuser `eanation` role owning an `eanation` database that PUBLIC
# cannot connect to. Then checks /healthz and /api/v1/stats, and the pg-client
# dump and restore that deploy/racknerd-*.sh and docs/deployment.md use.
set -euo pipefail

cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.."
project="rei-nation-external-$$"
database="$project-db"
compose=(docker compose --project-name "$project" --env-file /dev/null)
if [[ -n "$(docker compose ls --all --filter "name=^$project$" --quiet)" ]]; then
  printf 'The test project %s already exists.\n' "$project" >&2
  exit 1
fi

export REI_NATION_BIND="${REI_NATION_TEST_EXTERNAL_BIND:-127.0.0.22}"
if [[ "$REI_NATION_BIND" != 127.* ]]; then
  printf 'The test bind address must be on loopback.\n' >&2
  exit 1
fi
pg_port="${REI_NATION_TEST_EXTERNAL_PG_PORT:-55489}"
export REI_NATION_PUBLIC_IP="$REI_NATION_BIND"
export REI_NATION_GAMES=nascar04,gera,tsfp,tsbo,nbastreetv3 REI_NATION_RELAY=off
export REI_NATION_TSFP_RELAY_IP=''
export REI_NATION_HEALTH_PORT="${REI_NATION_TEST_EXTERNAL_HEALTH_PORT:-58089}"
export REI_NATION_IMAGE="$project:local"
export REI_NATION_SMTP_ADDR='' REI_NATION_SMTP_FROM=''
export REI_NATION_SMTP_USER='' REI_NATION_SMTP_PASSWORD=''
# External mode: no bundled database, a URL without its password, and the
# role's password in POSTGRES_PASSWORD.
export COMPOSE_PROFILES=''
export REI_NATION_DATABASE_URL="postgres://eanation@127.0.0.1:$pg_port/eanation?sslmode=disable"
export POSTGRES_PASSWORD
POSTGRES_PASSWORD="$(openssl rand -hex 24)"
superuser_password="$(openssl rand -hex 24)"
workdir="$(mktemp -d)"

cleanup() {
  local status=$?
  if (( status != 0 )); then
    "${compose[@]}" logs --no-color || true
  fi
  "${compose[@]}" down --volumes || true
  docker rm -fv "$database" >/dev/null 2>&1 || true
  if docker image inspect "$REI_NATION_IMAGE" >/dev/null 2>&1; then
    docker image rm "$REI_NATION_IMAGE" >/dev/null
  fi
  rm -rf -- "$workdir"
}
trap cleanup EXIT

# Passwords go through files and stdin, never argv.
docker run -d --name "$database" -p "127.0.0.1:$pg_port:5432" \
  --env-file <(printf 'POSTGRES_PASSWORD=%s\n' "$superuser_password") postgres:18 >/dev/null
for _ in $(seq 60); do
  docker exec "$database" pg_isready -h 127.0.0.1 -U postgres -q && break
  sleep 1
done
docker exec -i "$database" psql -q -v ON_ERROR_STOP=1 -h 127.0.0.1 -U postgres <<SQL
\set password '$POSTGRES_PASSWORD'
CREATE ROLE eanation LOGIN PASSWORD :'password';
CREATE DATABASE eanation OWNER eanation;
REVOKE CONNECT ON DATABASE eanation FROM PUBLIC;
SQL

"${compose[@]}" up -d --build --wait --wait-timeout 90
if "${compose[@]}" config --services | grep -x postgres > /dev/null; then
  printf 'The bundled postgres service is still enabled.\n' >&2
  exit 1
fi
if docker volume inspect "${project}_postgres" >/dev/null 2>&1; then
  printf 'The bundled database volume was created.\n' >&2
  exit 1
fi
health="http://127.0.0.1:$REI_NATION_HEALTH_PORT"
curl -fsS "$health/healthz" >/dev/null
curl -fsS -D "$workdir/headers" "$health/api/v1/stats" > "$workdir/stats.json"
grep -qi '^cache-control: no-store' "$workdir/headers"
python3 - "$workdir/stats.json" <<'PY'
import json, sys
doc = json.load(open(sys.argv[1]))
assert doc["schema"] == "revival-stats/v1" and doc["service"] == "rei-nation", doc
assert [g["slug"] for g in doc["games"]] == ["nascar04", "gera", "tsfp", "tsbo", "nbastreetv3"], doc
assert all(g["players_online"] == 0 for g in doc["games"]), doc
PY

pg_client() {
  "${compose[@]}" run --rm --no-deps -T pg-client "$1"
}
# Dump, as the deploy and backup scripts do in external mode.
pg_client 'exec pg_dump -d "$REI_NATION_DATABASE_URL" -Fc' < /dev/null > "$workdir/eanation.dump"
pg_client 'exec pg_restore --list' < "$workdir/eanation.dump" | grep 'TABLE DATA eanation schema_migrations' > /dev/null
# Restore, as docs/deployment.md does in external mode, after a change to roll back.
"${compose[@]}" stop rei-nation
pg_client 'exec psql -q -v ON_ERROR_STOP=1 -d "$REI_NATION_DATABASE_URL" -c "CREATE TABLE eanation.after_dump ()"' < /dev/null
restore='set -e; pg_restore --no-owner --no-privileges -f /tmp/restore.sql
  exec psql -q -1 -v ON_ERROR_STOP=1 -d "$REI_NATION_DATABASE_URL" -o /dev/null \
    -c "DROP OWNED BY CURRENT_USER" -f /tmp/restore.sql'
# A truncated dump fails in pg_restore and must leave the database untouched.
head -c 4096 "$workdir/eanation.dump" > "$workdir/truncated.dump"
if pg_client "$restore" < "$workdir/truncated.dump" 2>/dev/null; then
  printf 'A truncated dump was restored.\n' >&2
  exit 1
fi
tables=$(pg_client 'exec psql -tA -d "$REI_NATION_DATABASE_URL" -c "SELECT count(*) FROM pg_tables WHERE schemaname = '"'"'eanation'"'"' AND tablename = '"'"'after_dump'"'"'"' < /dev/null)
if [[ $tables != 1 ]]; then
  printf 'A failed restore changed the database.\n' >&2
  exit 1
fi
pg_client "$restore" < "$workdir/eanation.dump"
tables=$(pg_client 'exec psql -tA -d "$REI_NATION_DATABASE_URL" -c "SELECT count(*) FROM pg_tables WHERE schemaname = '"'"'eanation'"'"' AND tablename = '"'"'after_dump'"'"'"' < /dev/null)
if [[ $tables != 0 ]]; then
  printf 'The restore kept a table created after the dump.\n' >&2
  exit 1
fi
"${compose[@]}" up -d --no-build --wait --wait-timeout 90 rei-nation
curl -fsS "$health/healthz" >/dev/null
printf 'External PostgreSQL mode: stack, stats, dump and restore verified.\n'
