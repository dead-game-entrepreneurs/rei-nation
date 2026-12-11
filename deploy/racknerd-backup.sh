#!/usr/bin/env bash
# Daily private PostgreSQL backup, installed as ~/rei-nation/bin/backup and run by
# /etc/cron.d/rei-nation-backup. Keeps the fourteen newest verified dumps.
set -euo pipefail
umask 077
root=$(cd -- "$(dirname -- "$0")/.." && pwd)
install -d -m 0700 "$root/backups"
exec 9>"$root/backup.lock"
flock -n 9 || exit 0
# A pending recovery (failed deployment or database move) leaves the target in
# doubt; keep the existing dumps rather than add one of the wrong database.
if [[ -e $root/recovery-required ]]; then
  printf 'Recovery pending; not backing up: %s\n' "$(cat "$root/recovery-required")" >&2
  exit 1
fi
stamp=$(date -u +%Y%m%dT%H%M%SZ)
staging=$(mktemp -d "$root/backups/.partial.XXXXXXXX")
trap 'rm -rf -- "$staging"' EXIT
# Without a COMPOSE_PROFILES line, .env predates the profile: bundled database.
if ! grep -q '^COMPOSE_PROFILES=' "$root/.env"; then
  export COMPOSE_PROFILES=postgres
fi
compose() {
  (cd "$root" && docker compose --env-file .env "$@")
}
# A URL with the profile on would back up the idle bundled database instead of
# the one the server uses; refuse that combination. The rendered configuration
# holds the value the server gets, from .env or the shell.
external_url() {
  compose config | grep -E '^ +REI_NATION_DATABASE_URL: +("[^"]|[^" ])' > /dev/null
}
if compose config --services | grep -x postgres > /dev/null; then
  if external_url; then
    echo 'REI_NATION_DATABASE_URL is set while the bundled postgres profile is on; not backing up' >&2
    exit 1
  fi
  compose exec -T postgres pg_dump -U eanation -d eanation -Fc < /dev/null > "$staging/eanation.dump"
  compose exec -T postgres pg_restore --list < "$staging/eanation.dump" > /dev/null
else
  # External database: a throwaway postgres:18 client with the server's own URL and password.
  compose run --rm --no-deps -T pg-client 'exec pg_dump -d "$REI_NATION_DATABASE_URL" -Fc' \
    < /dev/null > "$staging/eanation.dump"
  compose run --rm --no-deps -T pg-client 'exec pg_restore --list' < "$staging/eanation.dump" > /dev/null
fi
mv -- "$staging" "$root/backups/$stamp"
{ ls -d "$root"/backups/[0-9]*T[0-9]*Z 2>/dev/null || true; } | sort | head -n -14 | xargs -r rm -rf --
printf 'Private PostgreSQL backup verified: %s\n' "$stamp"
