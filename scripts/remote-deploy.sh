set -euo pipefail
umask 077

component=backend
if [[ $# == 4 ]]; then
  component=$1
  shift
fi
commit=$1
image=$2
registry_user=$3
[[ "$commit" =~ ^[0-9a-f]{40}$ ]]
case "$component" in
  backend) [[ "$image" == "ghcr.io/chupssss/flexcrm-backend:$commit" ]] ;;
  frontend) [[ "$image" == "ghcr.io/egorkanatov/flexcrm_frontend:$commit" ]] ;;
  *) exit 1 ;;
esac

exec 9>/opt/flexcrm/.deploy.lock
flock -w 600 9

docker_config=$(mktemp -d /tmp/flexcrm-docker.XXXXXX)
trap 'rm -rf "$docker_config"' EXIT
export DOCKER_CONFIG="$docker_config"
docker login ghcr.io --username "$registry_user" --password-stdin

cd /opt/flexcrm
if [[ "$component" == frontend ]]; then
  docker pull "$image"
  WEB_IMAGE="$image" docker compose -f compose.yaml -f compose.monitoring.yaml up -d --no-deps --no-build --pull never --wait --wait-timeout 120 web
  bash scripts/smoke.sh
  sed -i "s|^WEB_IMAGE=.*|WEB_IMAGE=$image|" .env
  printf '%s\n' "$image" > .deployed-web-image
  echo "Deployed frontend $commit"
  exit 0
fi
git fetch origin "$commit"
git checkout --detach "$commit"
IMAGE="$image" bash scripts/deploy.sh
install -m 700 scripts/remote-deploy.sh "$HOME/.local/bin/flexcrm-deploy.next"
mv "$HOME/.local/bin/flexcrm-deploy.next" "$HOME/.local/bin/flexcrm-deploy"
