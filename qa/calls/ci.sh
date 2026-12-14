#!/usr/bin/env bash
# Only runs on a disposable GitHub runner. Never install against an operator DB.
set -euo pipefail
test "${GITHUB_ACTIONS:-}" = true
test "${GITHUB_REPOSITORY:-}" = anubissbe/libredesk
test "${GITHUB_REF:-}" = refs/heads/feature/integrated-chat-calls
test "$LIBREDESK_DB__DATABASE" = libredesk_calls_test
test "$LIBREDESK_DB__HOST" = 127.0.0.1
test "$CALLS_BASE_URL" = http://127.0.0.1:9000
test -n "$DB_CONTAINER"
test ! -f config.toml
umask 077
dir=$(mktemp -d)
rtc_name="libredesk-rtc-$GITHUB_RUN_ID-$GITHUB_RUN_ATTEMPT"
server_pid=''
cleanup() {
  if [ -n "$server_pid" ]; then
    kill "$server_pid" 2>/dev/null || true
    wait "$server_pid" || true
  fi
  docker rm -f "$rtc_name" >/dev/null 2>&1 || true
  rm -f "$dir/livekit.yaml"
  rmdir "$dir"
}
trap cleanup EXIT

LIBREDESK_CALLS__API_KEY="ci$(openssl rand -hex 8)"
LIBREDESK_CALLS__API_SECRET="$(openssl rand -hex 32)"
LIBREDESK_APP__ENCRYPTION_KEY="$(openssl rand -hex 16)"
LIBREDESK_SYSTEM_USER_PASSWORD="Aa1!$(openssl rand -hex 14)"
export LIBREDESK_CALLS__API_KEY LIBREDESK_CALLS__API_SECRET LIBREDESK_APP__ENCRYPTION_KEY LIBREDESK_SYSTEM_USER_PASSWORD
for masked in "$LIBREDESK_CALLS__API_KEY" "$LIBREDESK_CALLS__API_SECRET" "$LIBREDESK_APP__ENCRYPTION_KEY" "$LIBREDESK_SYSTEM_USER_PASSWORD"; do
  echo "::add-mask::$masked"
done

cat > "$dir/livekit.yaml" <<YAML
port: 7880
bind_addresses: ["127.0.0.1"]
rtc:
  tcp_port: 7881
  udp_port: 7882
  node_ip: "127.0.0.1"
  use_external_ip: false
  enable_loopback_candidate: true
room:
  auto_create: false
keys:
  "$LIBREDESK_CALLS__API_KEY": "$LIBREDESK_CALLS__API_SECRET"
webhook:
  api_key: "$LIBREDESK_CALLS__API_KEY"
  urls: ["http://127.0.0.1:9000/api/v1/integrations/livekit/events"]
YAML

docker run -d --name "$rtc_name" --network host \
  -v "$dir/livekit.yaml:/etc/livekit.yaml:ro" \
  livekit/livekit-server:v1.14.0@sha256:b0d5e14b41154c43a4b0128f58f82be2aa2ed1eaddbc4bb9aec2913b4fc23df2 \
  --config /etc/livekit.yaml >/dev/null

wait_for_http() {
  for _ in $(seq 1 60); do
    if curl --silent --fail --max-time 2 "$1" >/dev/null; then return 0; fi
    if [ -n "$server_pid" ] && ! kill -0 "$server_pid" 2>/dev/null; then
      echo "::error::LibreDesk stopped during startup"
      return 1
    fi
    sleep 1
  done
  echo "::error::Timed out waiting for $1"
  return 1
}
wait_for_http "$LIBREDESK_CALLS__SERVICE_URL/"

mkdir -p uploads
cp config.sample.toml config.toml
./libredesk --install --idempotent-install --yes --config ./config.toml
./libredesk --upgrade --yes --config ./config.toml
docker exec -i "$DB_CONTAINER" psql -U libredesk -d libredesk_calls_test -v ON_ERROR_STOP=1 < qa/calls/seed.sql
./libredesk --config ./config.toml &
server_pid=$!
wait_for_http "$CALLS_BASE_URL/health"
curl -fsS "$CALLS_BASE_URL/api/v1/config" | node -e '
  const flags=JSON.parse(require("node:fs").readFileSync(0,"utf8")).data
  for (const key of ["collaboration.enabled", "calls.enabled", "calls.guests"]) {
    if (flags[key] !== true) throw Error(key+" was not enabled")
  }'
result=0
for scenario in smoke guest widget; do
  npm --prefix qa/calls run "$scenario" || result=1
done
test "$result" -eq 0
