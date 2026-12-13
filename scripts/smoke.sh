set -euo pipefail

curl --fail --silent --show-error --connect-timeout 5 --max-time 10 --retry 20 --retry-delay 2 --retry-all-errors "http://127.0.0.1:${APP_PORT:-8080}/api/ready"
curl --fail --silent --show-error --connect-timeout 5 --max-time 10 "http://127.0.0.1:${WEB_PORT:-8082}/" | grep '<title>FlexCRM' > /dev/null
curl --fail --silent --show-error --connect-timeout 5 --max-time 10 "http://127.0.0.1:${WEB_PORT:-8082}/api/ready"
curl --fail --silent --show-error --connect-timeout 5 --max-time 10 --retry 20 --retry-delay 2 --retry-all-errors http://127.0.0.1:3000/api/health

for attempt in $(seq 1 30); do
  if curl --fail --silent --show-error --connect-timeout 5 --max-time 10 --get http://127.0.0.1:9090/api/v1/query \
    --data-urlencode 'query=up{job="flexcrm"}' | \
    python3 -c 'import json,sys; data=json.load(sys.stdin); assert data["status"] == "success"; assert any(float(row["value"][1]) == 1 for row in data["data"]["result"])'; then
    echo "Stack is ready"
    exit 0
  fi
  sleep 2
done

echo "Prometheus cannot scrape the backend" >&2
exit 1
