#!/usr/bin/env bash
#
# Runs the relay-free NAT lab. No sudo: the docker group is enough, --privileged
# gives CAP_NET_ADMIN inside the container's own network namespace, and
# --network none keeps the lab off every real network.
#
#   ./tests/natlab/run.sh pairs 20                 # punch matrix, 20 attempts per pair
#   ./tests/natlab/run.sh pairs 5 restricted       # one NAT type only
#   ./tests/natlab/run.sh mesh 20                  # discovery + connected graph
#   ./tests/natlab/run.sh all                      # both
#   ./tests/natlab/run.sh shell                    # topology only, interactive
#
# Results land in $OUT (default tests/natlab/out): pairs.csv, pairs.txt,
# newcomer.txt, graph.txt, resources.csv, traces/*.log, logs/*.log.

set -euo pipefail

repo_root=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
image=${IMAGE:-warpnet-natlab-mainline:latest}
out=${OUT:-$repo_root/tests/natlab/out}
bin_dir=$(mktemp -d)
trap 'rm -rf "${bin_dir:?}"' EXIT

cd "$repo_root"
echo "== building natlab"
CGO_ENABLED=0 go build -o "$bin_dir/natlab" ./tests/natlab
cp tests/natlab/topology.sh "$bin_dir/"

echo "== building $image"
docker build -q -t "$image" tests/natlab >/dev/null

mkdir -p "$out"
tty_args=()
[ "${1:-}" = shell ] && tty_args=(-it)
status=0
docker run --rm "${tty_args[@]}" --privileged --network none \
  --memory="${LAB_MEMORY:-6g}" -e SETTLE="${SETTLE:-240}" -e KAD_WARMUP="${KAD_WARMUP:-420}" -e DHT_COUNT="${DHT_COUNT:-8}" -e NOISE="${NOISE:-0}" -e DHT_DELAY_MS="${DHT_DELAY_MS:-0}" -e PREDICT_MODES="${PREDICT_MODES:-1 0}" \
  -v "$bin_dir:/natlab:ro" -v "$out:/out" \
  "$image" "$@" || status=$?
docker run --rm --network none -v "$out:/out" --entrypoint chown "$image" -R "$(id -u):$(id -g)" /out
exit "$status"
