#!/usr/bin/env bash
# GitHub Actions deployment entrypoint (.github/workflows/deploy.yml), installed as the forced
# command /usr/local/sbin/rei-nation-deploy. Reads `git archive` of <revision> on stdin.
set -euo pipefail

root="$(getent passwd "$(id -un)" | cut -d: -f6)/rei-nation"
command=${SSH_ORIGINAL_COMMAND:-}
revision=${command#deploy }
if [[ $command != "deploy $revision" || ! $revision =~ ^[0-9a-f]{40}$ ]]; then
  echo 'Unsupported deployment command' >&2
  exit 1
fi

exec 9>"$root/deploy.lock"
flock 9
# A failed deployment that may have migrated the database names its pre-deploy dump here;
# nothing deploys until an operator restores it and removes the marker (docs/deployment.md).
if [[ -e $root/recovery-required ]]; then
  echo "Recovery pending; not deploying: $(cat "$root/recovery-required")" >&2
  exit 1
fi
archive=$(mktemp "$root/.archive.XXXXXX")
stage=$(mktemp -d "$root/.release.XXXXXX")
partial=
trap 'rm -f "$archive"; rm -rf "$stage" ${partial:+"$partial"}' EXIT
cat > "$archive"
if tar -tf "$archive" | grep -Eq '(^/|(^|/)\.\.(/|$))'; then
  echo 'Unsafe archive path' >&2
  exit 1
fi
tar -xf "$archive" -C "$stage" --no-same-owner --no-same-permissions
test -f "$stage/Dockerfile" && test -f "$stage/compose.yaml"

release="$root/releases/$revision"
install -d -m 0750 "$root/releases"
if [[ ! -d $release ]]; then
  mv "$stage" "$release"
  stage=$(mktemp -d "$root/.release.XXXXXX")
fi

# An .env from before the bundled database became a Compose profile has no
# COMPOSE_PROFILES line; keep the bundled database for it. An empty value selects
# an external database (docs/deployment.md#using-an-external-postgresql).
if ! grep -q '^COMPOSE_PROFILES=' "$root/.env"; then
  export COMPOSE_PROFILES=postgres
fi
compose() {
  (cd "$root" && REI_NATION_IMAGE=rei-nation:production docker compose --env-file .env "$@")
}

candidate="rei-nation:$revision"
docker build -t "$candidate" "$release"
# Migrations run at startup and an older image cannot undo them, so dump the database with the
# deployed compose.yaml first. Only a first deployment (no release and no volume) has nothing to dump.
predeploy=
# The deployed compose.yaml lists postgres when the bundled database is in use
# (always, for a release from before the profile); otherwise the server uses
# REI_NATION_DATABASE_URL, which the throwaway pg-client container dumps.
bundled=
if compose config --services | grep -x postgres > /dev/null; then
  bundled=1
fi
# A URL with the profile on would back up the idle bundled database instead of
# the one the server uses; refuse that combination. The rendered configuration
# holds the value the server gets, from .env or the shell.
external_url() {
  compose config | grep -E '^ +REI_NATION_DATABASE_URL: +("[^"]|[^" ])' > /dev/null
}
if [[ -n $bundled ]] && external_url; then
  echo 'REI_NATION_DATABASE_URL is set while the bundled postgres profile is on; set COMPOSE_PROFILES= or clear the URL' >&2
  exit 1
fi
# Each step is chained: set -e does not apply inside `if ! dump`.
dump() {
  if [[ -n $bundled ]]; then
    compose up -d --no-build --wait --wait-timeout 90 postgres &&
      install -d -m 0700 "$root/backups" "$partial" &&
      (umask 077 && compose exec -T postgres pg_dump -U eanation -d eanation -Fc < /dev/null > "$partial/eanation.dump") &&
      compose exec -T postgres pg_restore --list < "$partial/eanation.dump" > /dev/null
  else
    install -d -m 0700 "$root/backups" "$partial" &&
      (umask 077 && compose run --rm --no-deps -T pg-client 'exec pg_dump -d "$REI_NATION_DATABASE_URL" -Fc' \
        < /dev/null > "$partial/eanation.dump") &&
      compose run --rm --no-deps -T pg-client 'exec pg_restore --list' < "$partial/eanation.dump" > /dev/null
  fi
}
if [[ -L $root/current || -z $bundled ]] || docker volume inspect rei-nation_postgres >/dev/null 2>&1; then
  predeploy="$root/backups/pre-deploy-$(date -u +%Y%m%dT%H%M%SZ)-${revision:0:12}"
  partial="$predeploy.partial"
  # Stop the server first so no write lands after the dump; it is restarted below anyway.
  compose stop rei-nation
  if ! dump; then
    echo "Pre-deploy backup failed; restarting the deployed release" >&2
    compose up -d --no-build --wait --wait-timeout 90 rei-nation || true
    exit 1
  fi
  mv -- "$partial" "$predeploy"
  partial=
  echo "Pre-deploy backup: $predeploy/eanation.dump"
fi
if current=$(docker inspect --format '{{.Image}}' rei-nation-rei-nation-1 2>/dev/null); then
  docker tag "$current" rei-nation:rollback
fi
docker tag "$candidate" rei-nation:production
compose_backup=$(mktemp "$root/.compose.XXXXXX")
cp "$root/compose.yaml" "$compose_backup"
install -m 0644 "$release/compose.yaml" "$root/compose.yaml"

if ! compose up -d --no-build --wait --wait-timeout 90; then
  echo "Deployment of $revision failed; restoring the previous release" >&2
  install -m 0644 "$compose_backup" "$root/compose.yaml"
  recovered=
  if docker image inspect rei-nation:rollback >/dev/null 2>&1; then
    docker tag rei-nation:rollback rei-nation:production
    compose up -d --no-build --wait --wait-timeout 90 && recovered=1
  fi
  # No healthy rollback (or none to start) may leave a migrated database: block deploys.
  if [[ -z $recovered ]]; then
    echo "Rollback unavailable or unhealthy; if a migration ran, restore ${predeploy:-the pre-deploy dump}/eanation.dump" >&2
    if [[ -n $predeploy ]]; then
      printf '%s/eanation.dump (deploying %s)\n' "$predeploy" "$revision" > "$root/recovery-required"
    fi
  fi
  exit 1
fi
ln -sfn "$release" "$root/current"
rm -f "$compose_backup"
# Keep the ten newest pre-deploy dumps after a success; a failed deployment keeps them all.
{ ls -d "$root"/backups/pre-deploy-*Z-* 2>/dev/null || true; } | sort | head -n -10 | xargs -r rm -rf --
echo "Deployed $revision"
