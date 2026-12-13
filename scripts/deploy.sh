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
app_address=$("${compose[@]}" port app 8080)
APP_PORT="${app_address##*:}" bash scripts/smoke.sh
printf '%s\n' "$IMAGE" > .deployed-image
echo "Deployed $IMAGE"
