#!/usr/bin/env bash
# Daily private PostgreSQL backup, installed as /home/logan/rei-nation/bin/backup and run by
# /etc/cron.d/rei-nation-backup. Keeps the fourteen newest verified dumps.
set -euo pipefail
umask 077
root=$(cd -- "$(dirname -- "$0")/.." && pwd)
install -d -m 0700 "$root/backups"
exec 9>"$root/backup.lock"
flock -n 9 || exit 0
stamp=$(date -u +%Y%m%dT%H%M%SZ)
staging=$(mktemp -d "$root/backups/.partial.XXXXXXXX")
trap 'rm -rf -- "$staging"' EXIT
compose() {
  (cd "$root" && docker compose --env-file .env "$@")
}
compose exec -T postgres pg_dump -U eanation -d eanation -Fc < /dev/null > "$staging/eanation.dump"
compose exec -T postgres pg_restore --list < "$staging/eanation.dump" > /dev/null
mv -- "$staging" "$root/backups/$stamp"
{ ls -d "$root"/backups/[0-9]*T[0-9]*Z 2>/dev/null || true; } | sort | head -n -14 | xargs -r rm -rf --
printf 'Private PostgreSQL backup verified: %s\n' "$stamp"
