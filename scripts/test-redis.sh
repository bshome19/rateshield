#!/usr/bin/env bash
# Runs the store/redis integration tests against disposable real Redis servers: one
# standalone server and a three-master cluster, all in a single Docker container.
#
# Usage: [REDIS_IMAGE=redis:8-alpine] scripts/test-redis.sh
set -euo pipefail

IMAGE="${REDIS_IMAGE:-redis:8-alpine}"
NAME="rateshield-redis-test-$$"
STANDALONE=16379
NODES=(17000 17001 17002)

cd "$(dirname "$0")/.."
trap 'docker rm -f "$NAME" >/dev/null 2>&1 || true' EXIT

publish=()
for port in "$STANDALONE" "${NODES[@]}"; do
  publish+=(-p "127.0.0.1:$port:$port")
done

echo "==> Starting $IMAGE"
docker run -d --name "$NAME" "${publish[@]}" "$IMAGE" \
  redis-server --port "$STANDALONE" --save "" --protected-mode no >/dev/null

cli() { docker exec "$NAME" redis-cli "$@"; }

# wait_for <description> <expected text> <redis-cli args...>
wait_for() {
  local what="$1" want="$2" out=""
  shift 2
  for _ in $(seq 60); do
    out="$(cli "$@" 2>&1 || true)"
    if [[ "$out" == *"$want"* ]]; then return 0; fi
    sleep 0.5
  done
  echo "ERROR: timed out waiting for $what. Last reply: $out" >&2
  docker logs "$NAME" >&2 || true
  return 1
}

wait_for "port $STANDALONE" PONG -p "$STANDALONE" ping

node_flags=(--save "" --protected-mode no --cluster-enabled yes --cluster-announce-ip 127.0.0.1)
# Newer Redis versions refuse a cluster bus without TLS unless told that its port is on a
# trusted network. These nodes share one container and never publish that port.
if [[ -n "$(cli -p "$STANDALONE" config get cluster-bus-port-protected-mode)" ]]; then
  node_flags+=(--cluster-bus-port-protected-mode no)
fi
# The nodes announce 127.0.0.1 so the same addresses work between them and from the host.
for port in "${NODES[@]}"; do
  docker exec -d "$NAME" sh -c 'mkdir -p "/tmp/$1" && cd "/tmp/$1" && shift && exec redis-server "$@"' \
    sh "$port" --port "$port" "${node_flags[@]}"
done
for port in "${NODES[@]}"; do
  wait_for "port $port" PONG -p "$port" ping
done
cli --cluster create "${NODES[@]/#/127.0.0.1:}" --cluster-replicas 0 --cluster-yes >/dev/null
for port in "${NODES[@]}"; do
  wait_for "cluster node $port" cluster_state:ok -p "$port" cluster info
done
cli -p "$STANDALONE" info server | grep -E '^(redis|valkey)_version' || true

cluster_addrs="$(printf '127.0.0.1:%s,' "${NODES[@]}")"
export RATESHIELD_TEST_REDIS_ADDR="127.0.0.1:$STANDALONE"
export RATESHIELD_TEST_REDIS_CLUSTER_ADDRS="${cluster_addrs%,}"
cd store/redis
go test -race -shuffle=on -count=1 -run '^TestIntegration_' "$@" ./...
