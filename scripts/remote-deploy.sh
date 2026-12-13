set -euo pipefail
umask 077

commit=$1
image=$2
registry_user=$3
[[ "$commit" =~ ^[0-9a-f]{40}$ ]]
[[ "$image" == "ghcr.io/chupssss/flexcrm-backend:$commit" ]]

docker_config=$(mktemp -d /tmp/flexcrm-docker.XXXXXX)
trap 'rm -rf "$docker_config"' EXIT
export DOCKER_CONFIG="$docker_config"
docker login ghcr.io --username "$registry_user" --password-stdin

cd /opt/flexcrm
git fetch origin "$commit"
git checkout --detach "$commit"
IMAGE="$image" bash scripts/deploy.sh
