set -euo pipefail
umask 077

cd "$(dirname "$0")/.."
test -f .env
: "${IMAGE:?Set IMAGE to a published image with a commit tag}"

compose=(docker compose -f compose.yaml -f compose.monitoring.yaml)
"${compose[@]}" config --quiet
"${compose[@]}" pull app db migrate prometheus grafana
"${compose[@]}" up -d --wait --wait-timeout 120 db

mkdir -p backups
backup="backups/$(date -u +%Y%m%dT%H%M%SZ).sql"
"${compose[@]}" exec -T db sh -c 'pg_dump -U "$POSTGRES_USER" -d "$POSTGRES_DB"' > "$backup.tmp"
mv "$backup.tmp" "$backup"

"${compose[@]}" run --rm migrate
"${compose[@]}" up -d --no-build --no-deps --wait --wait-timeout 120 app prometheus grafana
"${compose[@]}" up -d --no-build --no-deps --pull never --force-recreate --wait --wait-timeout 120 web
app_address=$("${compose[@]}" port app 8080)
web_address=$("${compose[@]}" port web 8080)
APP_PORT="${app_address##*:}" WEB_PORT="${web_address##*:}" bash scripts/smoke.sh
for name in IMAGE; do
  if grep -q "^${name}=" .env; then
    sed -i "s|^${name}=.*|${name}=${!name}|" .env
  else
    printf '\n%s=%s\n' "$name" "${!name}" >> .env
  fi
done
printf '%s\n' "$IMAGE" > .deployed-image
echo "Deployed $IMAGE"
