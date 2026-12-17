#!/usr/bin/env bash
#
# Runs the relay-free NAT lab. No sudo: the docker group is enough, --privileged
# gives CAP_NET_ADMIN inside the container's own network namespace, and
# --network none keeps the lab off every real network.
#
#   ./deploy/natlab/run.sh pairs 20                 # punch matrix, 20 attempts per pair
#   ./deploy/natlab/run.sh pairs 5 restricted       # one NAT type only
#   ./deploy/natlab/run.sh mesh 20                  # discovery + connected graph
#   ./deploy/natlab/run.sh all                      # both
#   ./deploy/natlab/run.sh shell                    # topology only, interactive
#
# Results land in $OUT (default deploy/natlab/out): pairs.csv, pairs.txt,
# newcomer.txt, graph.txt, resources.csv, traces/*.csv, logs/*.log.

set -euo pipefail

repo_root=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
image=${IMAGE:-warpnet-natlab-mainline:latest}
out=${OUT:-$repo_root/deploy/natlab/out}
bin_dir=$(mktemp -d)
trap 'rm -rf "${bin_dir:?}"' EXIT

cd "$repo_root"
echo "== building natlab (-tags norelay)"
CGO_ENABLED=0 go build -tags norelay -o "$bin_dir/natlab" ./deploy/natlab
cp deploy/natlab/topology.sh "$bin_dir/"

echo "== building $image"
docker build -q -t "$image" deploy/natlab >/dev/null

mkdir -p "$out"
tty_args=()
[ "${1:-}" = shell ] && tty_args=(-it)
status=0
docker run --rm "${tty_args[@]}" --privileged --network none \
  --memory="${LAB_MEMORY:-6g}" -e SETTLE="${SETTLE:-240}" -e KAD_WARMUP="${KAD_WARMUP:-420}" -e DHT_COUNT="${DHT_COUNT:-8}" \
  -v "$bin_dir:/natlab:ro" -v "$out:/out" \
  "$image" "$@" || status=$?
docker run --rm --network none -v "$out:/out" --entrypoint chown "$image" -R "$(id -u):$(id -g)" /out
exit "$status"
