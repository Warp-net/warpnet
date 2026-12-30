#!/usr/bin/env bash
#
# NAT lab for the relay-free prototype. Runs inside a privileged container
# (run.sh); nothing outside the container's network namespace is touched.
#
#   root ns = "the internet", bridge inet 11.0.0.0/16
#     ├── local Mainline DHT       11.0.0.1:6881..6888 (anacrolix nodes)
#     ├── public node N            11.0.2.N
#     └── [ns rtr-N] wan 11.0.1.N  NAT of type cone|restricted|symmetric
#              └── [ns host-N] 10.N.0.2  node behind the NAT
#
# NAT types (RFC 4787 terms):
#   cone        endpoint-independent mapping, port preserved, endpoint-independent
#               filtering: once the host sent from a port, anyone reaches it
#   restricted  endpoint-independent mapping, port preserved, address-and-port-
#               dependent filtering (plain masquerade: the common home router)
#   symmetric   endpoint-dependent mapping (masquerade fully-random)
#   sequential  endpoint-dependent mapping from one counter shared by TCP and
#               UDP: every new flow takes the next port (SEQ_BASE..)
#   parity      the same counter with step 2
#   jump        the same counter with steps +1 +1 +5 repeating (a jump function)
#   block       a random port inside one block of 256 (a CGN port block)
#
#   topology.sh pairs [ATTEMPTS] [TYPES...]   punch success matrix -> pairs.csv
#   topology.sh mesh [NODES]                  discovery + connected graph check
#   topology.sh relay [ATTEMPTS] [A:B...]     libp2p DCUtR over a public relay, Mainline off
#   topology.sh predict [ATTEMPTS] [A:B...]   punches with symmetric NATs, with and
#                                             without the port prognosis -> predict.csv
#   topology.sh all

set -euo pipefail

NATLAB_BIN=${NATLAB_BIN:-/natlab/natlab}
OUT=${OUT:-/out}
RUN_DIR=$OUT/run
LOG_DIR=$OUT/logs
PORT=4001
DHT_IP=11.0.0.1
DHT_COUNT=${DHT_COUNT:-8}
DHT_LIST=$(for i in $(seq 0 $((DHT_COUNT - 1))); do printf '%s:%d,' "$DHT_IP" $((6881 + i)); done)
DHT_LIST=${DHT_LIST%,}
SEQ_BASE=20000
SEQ_PORTS=${SEQ_PORTS:-40000}
BLOCK_PORTS=256
NOISE_DST=11.0.0.254:9
GOMEMLIMIT=${GOMEMLIMIT:-384MiB}
export GOMEMLIMIT

declare -A PIDS=()
declare -A NOISE_PIDS=()
DHT_PID=

say() { printf '\n\033[1m== %s\033[0m\n' "$*"; }
die() { printf '\033[31mFAIL: %s\033[0m\n' "$*" >&2; exit 1; }

cleanup() {
  local pid
  for pid in "${PIDS[@]:-}" "${NOISE_PIDS[@]:-}" "$DHT_PID"; do
    [ -n "$pid" ] && kill "$pid" 2>/dev/null || true
  done
  wait 2>/dev/null || true
}
trap cleanup EXIT

setup_internet() {
  ip link add inet type bridge
  ip addr add 11.0.0.254/16 dev inet
  ip addr add "$DHT_IP/16" dev inet
  ip link set inet up
  mkdir -p "$RUN_DIR" "$LOG_DIR"
  NATLAB_ROLE=dht NATLAB_IP=$DHT_IP NATLAB_DHT_COUNT=$DHT_COUNT NATLAB_DHT_DELAY_MS=${DHT_DELAY_MS:-0} \
    "$NATLAB_BIN" >"$LOG_DIR/dht.log" 2>&1 &
  DHT_PID=$!
  for _ in $(seq 40); do grep -q event=dht_up "$LOG_DIR/dht.log" 2>/dev/null && return; sleep 0.25; done
  die "local Mainline did not start"
}

# add_host IDX TYPE: creates the namespaces for node IDX behind a NAT of TYPE.
add_host() {
  local i=$1 type=$2 rtr=rtr-$1 host=host-$1 wan=w$1 lan=l$1
  ip netns add "$host"
  ip -n "$host" link set lo up
  if [ "$type" = public ]; then
    ip link add "h$i" type veth peer name "b$i"
    ip link set "b$i" master inet up
    ip link set "h$i" netns "$host"
    ip -n "$host" addr add "11.0.2.$i/16" dev "h$i"
    ip -n "$host" link set "h$i" up
    return
  fi
  ip netns add "$rtr"
  ip -n "$rtr" link set lo up
  ip link add "$wan" type veth peer name "b$i"
  ip link set "b$i" master inet up
  ip link set "$wan" netns "$rtr"
  ip -n "$rtr" addr add "11.0.1.$i/16" dev "$wan"
  ip -n "$rtr" link set "$wan" up
  ip link add "$lan" type veth peer name "h$i"
  ip link set "$lan" netns "$rtr"
  ip link set "h$i" netns "$host"
  ip -n "$rtr" addr add "10.$i.0.1/24" dev "$lan"
  ip -n "$rtr" link set "$lan" up
  ip -n "$host" addr add "10.$i.0.2/24" dev "h$i"
  ip -n "$host" link set "h$i" up
  ip -n "$host" route add default via "10.$i.0.1"
  ip netns exec "$rtr" sysctl -qw net.ipv4.ip_forward=1
  nat_rules "$i" "$type" | ip netns exec "$rtr" nft -f -
}

# counter_ports TYPE: "flow : port, " for every flow a counter allocator of
# TYPE serves before it runs out of ports
counter_ports() {
  awk -v t="$1" -v base="$SEQ_BASE" -v max="$SEQ_PORTS" 'BEGIN {
    for (i = 0; i < max; i++) {
      if (t == "parity") p = base + 2 * i
      else if (t == "jump") p = base + 7 * int(i / 3) + i % 3
      else p = base + i
      if (p > 65535) break
      printf "%d : %d, ", i, p
    }
  }'
}

nat_rules() {
  local wan=w$1 hostip=10.$1.0.2 type=$2 masq=masquerade
  [ "$type" = symmetric ] && masq="masquerade fully-random"
  [ "$type" = block ] && masq="meta l4proto { tcp, udp } snat ip to 11.0.1.$1:$SEQ_BASE-$((SEQ_BASE + BLOCK_PORTS - 1)) random
    oifname \"$wan\" masquerade"
  echo "table ip natlab {"
  case $type in
    sequential | parity | jump)
      # numgen counts new flows; the map turns the count into a port
      local elements count
      elements=$(counter_ports "$type")
      count=$(grep -o ' : ' <<<"$elements" | wc -l)
      printf '  map seq_ports { type mark : inet_service; elements = { %s} ; }\n' "$elements"
      masq="meta l4proto { tcp, udp } snat ip to 11.0.1.$1 : numgen inc mod $count map @seq_ports
    oifname \"$wan\" masquerade"
      ;;
  esac
  if [ "$type" = cone ]; then
    cat <<NFT
  set tcp_open { type inet_service; flags timeout; timeout 120s; }
  set udp_open { type inet_service; flags timeout; timeout 120s; }
  chain nat_pre {
    type nat hook prerouting priority dstnat; policy accept;
    iifname "$wan" tcp dport @tcp_open dnat to $hostip
    iifname "$wan" udp dport @udp_open dnat to $hostip
  }
  chain open_ports {
    type filter hook postrouting priority 110; policy accept;
    oifname "$wan" ip protocol tcp update @tcp_open { tcp sport }
    oifname "$wan" ip protocol udp update @udp_open { udp sport }
  }
NFT
  fi
  cat <<NFT
  chain nat_post {
    type nat hook postrouting priority srcnat; policy accept;
    oifname "$wan" $masq
  }
  chain filter_forward {
    type filter hook forward priority filter; policy accept;
    iifname "$wan" ct status dnat accept
    iifname "$wan" ct state new,invalid drop
  }
  chain filter_input {
    type filter hook input priority filter; policy accept;
    iifname "$wan" ct state new,invalid drop
  }
}
NFT
}

reset_nat() {
  local i=$1
  ip netns exec "rtr-$i" conntrack -F >/dev/null 2>&1 || true
  ip netns exec "rtr-$i" nft flush set ip natlab tcp_open 2>/dev/null || true
  ip netns exec "rtr-$i" nft flush set ip natlab udp_open 2>/dev/null || true
}

# start_noise IDX RATE: foreign flows through the NAT of node IDX
start_noise() {
  local i=$1 rate=$2
  [ "$rate" = 0 ] && return
  ip netns exec "host-$i" env NATLAB_ROLE=noise NATLAB_NOISE_RATE="$rate" NATLAB_NOISE_DST="$NOISE_DST" \
    "$NATLAB_BIN" >/dev/null 2>&1 &
  NOISE_PIDS[$i]=$!
}

stop_noise() {
  local pid=${NOISE_PIDS[$1]:-}
  [ -z "$pid" ] && return
  kill "$pid" 2>/dev/null || true
  wait "$pid" 2>/dev/null || true
  unset "NOISE_PIDS[$1]"
}

# start_node IDX NAME SEED [TARGET]
start_node() {
  local i=$1 name=$2 seed=$3 target=${4:-}
  rm -f "${RUN_DIR:?}/${name:?}".{peers,result}
  ip netns exec "host-$i" env NATLAB_ROLE=node NATLAB_NAME="$name" NATLAB_SEED="$seed" \
    NATLAB_PREDICT="${PREDICT:-0}" NATLAB_MAINLINE="${MAINLINE:-1}" NATLAB_PEERS="${PEERS:-}" \
    NATLAB_RELAY="${RELAY:-}" NATLAB_TARGET_RELAY="${TARGET_RELAY:-}" \
    NATLAB_PORT=$PORT NATLAB_DHT="$DHT_LIST" NATLAB_RUN_DIR="$RUN_DIR" NATLAB_TARGET="$target" \
    NATLAB_LOOKUP_AT="${LOOKUP_AT:-0}" NATLAB_NETWORK="${NETWORK:-natlab}" \
    "$NATLAB_BIN" >"$LOG_DIR/$name.log" 2>&1 &
  PIDS[$name]=$!
}

stop_node() {
  local name=$1 pid=${PIDS[$1]:-}
  [ -z "$pid" ] && return
  # peak RSS (KiB) and CPU time (clock ticks) of the node, for the resource table
  if [ -r "/proc/$pid/status" ]; then
    local hwm ticks
    hwm=$(awk '/VmHWM/ {print $2}' "/proc/$pid/status")
    ticks=$(awk '{print $14 + $15}' "/proc/$pid/stat")
    echo "$name,$hwm,$ticks" >>"$OUT/resources.csv"
  fi
  kill "$pid" 2>/dev/null || true
  wait "$pid" 2>/dev/null || true
  unset "PIDS[$name]"
}

node_id() { NATLAB_ROLE=id NATLAB_SEED="$1" "$NATLAB_BIN" | tail -n1; }

wait_published() {
  local name=$1 timeout=${2:-90}
  for _ in $(seq $((timeout * 2))); do
    grep -q 'mainline: wrote own record to the board' "$LOG_DIR/$name.log" 2>/dev/null && return 0
    sleep 0.5
  done
  return 1
}

# ------------------------------------------------------------------ pairs

run_pairs() {
  local attempts=$1; shift
  local types=("$@")
  say "pairs: ${types[*]}, $attempts attempts each"
  echo "a_type,b_type,attempt,result,total_ms" >"$OUT/pairs.csv"
  echo "name,vm_hwm_kib,cpu_ticks" >"$OUT/resources.csv"
  local n=${#types[@]} ai bi k
  for ((ai = 0; ai < n; ai++)); do
    for ((bi = ai; bi < n; bi++)); do
      local ta=${types[$ai]} tb=${types[$bi]} ia=$((ai * 2 + 1)) ib=$((bi * 2 + 2))
      for ((k = 1; k <= attempts; k++)); do
        reset_nat "$ia"; reset_nat "$ib"
        local seed_b="pair-$ta-$tb-$k-b" seed_a="pair-$ta-$tb-$k-a" NETWORK="pair-$ta-$tb-$k"
        start_node "$ib" "B-$tb" "$seed_b"
        if ! wait_published "B-$tb" 90; then
          echo "$ta,$tb,$k,b_not_published,0" | tee -a "$OUT/pairs.csv"
          stop_node "B-$tb"; continue
        fi
        start_node "$ia" "A-$ta" "$seed_a" "$(node_id "$seed_b")"
        local res="timeout,0"
        for _ in $(seq 300); do
          if [ -s "$RUN_DIR/A-$ta.result" ]; then
            res=$(sed -E 's/^result=(ok|failed).* total_ms=([0-9]+).*/\1,\2/' "$RUN_DIR/A-$ta.result")
            break
          fi
          sleep 0.5
        done
        echo "$ta,$tb,$k,$res" | tee -a "$OUT/pairs.csv"
        mkdir -p "$OUT/traces"
        cp "$LOG_DIR/A-$ta.log" "$OUT/traces/$ta-$tb-$k-a.log" 2>/dev/null || true
        cp "$LOG_DIR/B-$tb.log" "$OUT/traces/$ta-$tb-$k-b.log" 2>/dev/null || true
        stop_node "A-$ta"; stop_node "B-$tb"
      done
    done
  done
  say "pair results"
  awk -F, 'NR > 1 { key = $1 "-" $2; n[key]++; if ($4 == "ok") { ok[key]++; t[key] = t[key] " " $5 } }
    END { for (k in n) printf "  %-22s %2d/%-2d ok  times_ms:%s\n", k, ok[k], n[k], t[k] }' "$OUT/pairs.csv" | sort | tee "$OUT/pairs.txt"
}

# ---------------------------------------------------------------- predict

# tcp_port IDX: the external port the NAT of node IDX mapped its listen port
# to, for the punch (the reply tuple of the conntrack entry)
tcp_port() {
  ip netns exec "rtr-$1" conntrack -L -p tcp --orig-port-src "$PORT" 2>/dev/null |
    awk '{ n = 0; for (i = 1; i <= NF; i++) if ($i ~ /^dport=/ && ++n == 2) { sub("dport=", "", $i); print $i; exit } }'
}

# prognosis_ports LOG: the ports of the last prognosis the node made
prognosis_ports() {
  grep 'holepunch: NAT: class' "$1" 2>/dev/null | tail -n1 | sed -E 's/.*ports \[([0-9 ]*)\].*/\1/'
}

# prognosis_rank IDX LOG: "rank,port": the 1-based rank of the mapped port in
# the prognosis (0 if missing, - if the node made none) and the port itself
prognosis_rank() {
  local ports actual k=0 p
  ports=$(prognosis_ports "$2")
  actual=$(tcp_port "$1")
  [ -z "$ports" ] && { echo "-,${actual:--}"; return; }
  for p in $ports; do
    k=$((k + 1))
    [ "$p" = "$actual" ] && { echo "$k,$actual"; return; }
  done
  echo "0,${actual:--}"
}

symmetric_type() { case $1 in symmetric | sequential | parity | jump | block) return 0 ;; esac; return 1; }

run_predict() {
  local attempts=$1; shift
  local pairs=("$@") modes=(${PREDICT_MODES:-1 0}) noises=(${NOISE:-0})
  say "predict: ${pairs[*]}, modes ${modes[*]}, noise ${noises[*]}/s, DHT delay ${DHT_DELAY_MS:-0}ms, $attempts attempts each"
  echo "a_type,b_type,predict,noise,attempt,result,total_ms,prognosis_rank,mapped_port" >"$OUT/predict.csv"
  echo "name,vm_hwm_kib,cpu_ticks" >"$OUT/resources.csv"
  local idx=1 pair
  declare -A slot=()
  for pair in "${pairs[@]}"; do
    local ta=${pair%%:*} tb=${pair##*:}
    slot[$pair]=$idx
    add_host "$idx" "$ta"
    add_host $((idx + 1)) "$tb"
    idx=$((idx + 2))
  done
  local mode noise k
  for noise in "${noises[@]}"; do
    for mode in "${modes[@]}"; do
      for pair in "${pairs[@]}"; do
        local ta=${pair%%:*} tb=${pair##*:} ia=${slot[$pair]} ib=$((${slot[$pair]} + 1))
        for ((k = 1; k <= attempts; k++)); do
          reset_nat "$ia"; reset_nat "$ib"
          symmetric_type "$ta" && start_noise "$ia" "$noise"
          symmetric_type "$tb" && start_noise "$ib" "$noise"
          local tag="$ta-$tb-p$mode-n$noise-$k" PREDICT=$mode
          local NETWORK="predict-$tag"
          start_node "$ib" "B-$tb" "$tag-b"
          if ! wait_published "B-$tb" 90; then
            echo "$ta,$tb,$mode,$noise,$k,b_not_published,0,-,-" | tee -a "$OUT/predict.csv"
            mkdir -p "$OUT/traces" && cp "$LOG_DIR/B-$tb.log" "$OUT/traces/$tag-b.log" 2>/dev/null || true
            stop_node "B-$tb"; stop_noise "$ia"; stop_noise "$ib"; continue
          fi
          start_node "$ia" "A-$ta" "$tag-a" "$(node_id "$tag-b")"
          local res="timeout,0"
          for _ in $(seq 300); do
            if [ -s "$RUN_DIR/A-$ta.result" ]; then
              res=$(sed -E 's/^result=(ok|failed).* total_ms=([0-9]+).*/\1,\2/' "$RUN_DIR/A-$ta.result")
              break
            fi
            sleep 0.5
          done
          local rank=-,-
          if symmetric_type "$ta"; then rank=$(prognosis_rank "$ia" "$LOG_DIR/A-$ta.log")
          elif symmetric_type "$tb"; then rank=$(prognosis_rank "$ib" "$LOG_DIR/B-$tb.log"); fi
          echo "$ta,$tb,$mode,$noise,$k,$res,$rank" | tee -a "$OUT/predict.csv"
          mkdir -p "$OUT/traces"
          cp "$LOG_DIR/A-$ta.log" "$OUT/traces/$tag-a.log" 2>/dev/null || true
          cp "$LOG_DIR/B-$tb.log" "$OUT/traces/$tag-b.log" 2>/dev/null || true
          stop_node "A-$ta"; stop_node "B-$tb"; stop_noise "$ia"; stop_noise "$ib"
        done
      done
    done
  done
  say "predict results"
  awk -F, 'NR > 1 { key = sprintf("%-22s predict=%s noise=%-3s", $1 "->" $2, $3, $4); n[key]++
      if ($6 == "ok") ok[key]++
      if ($8 != "-") { f[key]++; if ($8 > 0) hit[key]++ } }
    END { for (k in n) printf "  %s  punched %3d/%-3d %5.1f%%   prognosis hit %s\n", k, ok[k], n[k], 100 * ok[k] / n[k],
      (f[k] ? sprintf("%d/%d", hit[k], f[k]) : "-") }' "$OUT/predict.csv" | sort | tee "$OUT/predict.txt"
}

# ------------------------------------------------------------------ relay

wait_event() {
  local name=$1 event=$2 timeout=${3:-30}
  for _ in $(seq $((timeout * 2))); do
    grep -q "NATLAB event=$event" "$LOG_DIR/$name.log" 2>/dev/null && return 0
    sleep 0.5
  done
  return 1
}

# run_relay: B reserves a slot on the public relay R, A connects to B over the
# circuit and waits for DCUtR to upgrade it to a direct connection. Both talk
# to R and to the public P, so identify confirms their external addresses.
run_relay() {
  local attempts=$1; shift
  local pairs=("$@") modes=(${PREDICT_MODES:-1 0}) noises=(${NOISE:-0})
  say "relay: ${pairs[*]}, modes ${modes[*]}, noise ${noises[*]}/s, $attempts attempts each, DCUtR over a public relay, Mainline off"
  echo "a_type,b_type,predict,noise,attempt,result,total_ms" >"$OUT/relay.csv"
  echo "name,vm_hwm_kib,cpu_ticks" >"$OUT/resources.csv"
  local ir=200 ip=201 idx=1 pair k
  add_host "$ir" public
  add_host "$ip" public
  declare -A slot=()
  for pair in "${pairs[@]}"; do
    slot[$pair]=$idx
    add_host "$idx" "${pair%%:*}"
    add_host $((idx + 1)) "${pair##*:}"
    idx=$((idx + 2))
  done
  local mode noise
  for noise in "${noises[@]}"; do
    for mode in "${modes[@]}"; do
      for pair in "${pairs[@]}"; do
        local ta=${pair%%:*} tb=${pair##*:} ia=${slot[$pair]} ib=$((${slot[$pair]} + 1))
        for ((k = 1; k <= attempts; k++)); do
          reset_nat "$ia"; reset_nat "$ib"
          symmetric_type "$ta" && start_noise "$ia" "$noise"
          symmetric_type "$tb" && start_noise "$ib" "$noise"
          local tag="relay-$ta-$tb-p$mode-n$noise-$k" MAINLINE=0 PREDICT=$mode
          local NETWORK=$tag raddr paddr
          raddr="/ip4/11.0.2.$ir/tcp/$PORT/p2p/$(node_id "$tag-r")"
          paddr="/ip4/11.0.2.$ip/tcp/$PORT/p2p/$(node_id "$tag-p")"
          start_node "$ir" R "$tag-r"
          start_node "$ip" P "$tag-p"
          wait_event R node_up && wait_event P node_up
          PEERS="$raddr,$paddr" RELAY=$raddr start_node "$ib" "B-$tb" "$tag-b"
          if ! wait_event "B-$tb" reserved 30; then
            echo "$ta,$tb,$mode,$noise,$k,b_not_reserved,0" | tee -a "$OUT/relay.csv"
            stop_node "B-$tb"; stop_node R; stop_node P; stop_noise "$ia"; stop_noise "$ib"; continue
          fi
          # B runs long before anyone dials it: it knows its NAT and may probe it again
          for _ in $(seq 40); do grep -q "holepunch: NAT: class" "$LOG_DIR/B-$tb.log" && break; sleep 0.25; done
          sleep 3
          PEERS="$raddr,$paddr" TARGET_RELAY=$raddr start_node "$ia" "A-$ta" "$tag-a" "$(node_id "$tag-b")"
          local res="timeout,0"
          for _ in $(seq 90); do # DCUtR gives up after 30 s
            if [ -s "$RUN_DIR/A-$ta.result" ]; then
              res=$(sed -E 's/^result=(ok|failed).* total_ms=([0-9]+).*/\1,\2/' "$RUN_DIR/A-$ta.result")
              break
            fi
            sleep 0.5
          done
          echo "$ta,$tb,$mode,$noise,$k,$res" | tee -a "$OUT/relay.csv"
          mkdir -p "$OUT/traces"
          cp "$LOG_DIR/A-$ta.log" "$OUT/traces/$tag-a.log" 2>/dev/null || true
          cp "$LOG_DIR/B-$tb.log" "$OUT/traces/$tag-b.log" 2>/dev/null || true
          stop_node "A-$ta"; stop_node "B-$tb"; stop_node R; stop_node P; stop_noise "$ia"; stop_noise "$ib"
        done
      done
    done
  done
  say "relay results"
  awk -F, 'NR > 1 { key = $1 "->" $2 " predict=" $3 " noise=" $4; n[key]++; if ($6 == "ok") ok[key]++ }
    END { for (k in n) printf "  %-48s punched %3d/%-3d %5.1f%%\n", k, ok[k], n[k], 100 * ok[k] / n[k] }' "$OUT/relay.csv" | sort | tee "$OUT/relay.txt"
}

# ------------------------------------------------------------------- mesh

run_mesh() {
  local count=$1 i
  local mix=(public cone restricted restricted symmetric restricted cone restricted restricted restricted)
  say "mesh: $count nodes + a newcomer"
  rm -f "${RUN_DIR:?}"/*.peers
  echo "name,vm_hwm_kib,cpu_ticks" >"$OUT/resources.csv"
  local base=100
  for ((i = 0; i < count; i++)); do
    local type=${mix[$((i % ${#mix[@]}))]} idx=$((base + i))
    add_host "$idx" "$type"
    start_node "$idx" "m$i-$type" "mesh-$i"
  done
  for ((i = 0; i < count; i++)); do
    local type=${mix[$((i % ${#mix[@]}))]}
    wait_published "m$i-$type" 120 || echo "  m$i-$type did not publish"
  done

  local nidx=$((base + count))
  add_host "$nidx" restricted
  local started found_at="" linked_at=""
  started=$(date +%s.%N)
  start_node "$nidx" newcomer "mesh-newcomer"
  for _ in $(seq 300); do
    if [ -z "$found_at" ] && awk 'match($0, /mainline: read [0-9]+ peers from the board/) { split(substr($0, RSTART, RLENGTH), a, " "); if (a[3] + 0 >= 10) f = 1 } END { exit !f }' "$LOG_DIR/newcomer.log" 2>/dev/null; then
      found_at=$(date +%s.%N)
    fi
    local direct
    direct=$(grep -c '^direct ' "$RUN_DIR/newcomer.peers" 2>/dev/null || true)
    if [ -z "$linked_at" ] && [ "${direct:-0}" -ge 10 ]; then
      linked_at=$(date +%s.%N)
    fi
    [ -n "$found_at" ] && [ -n "$linked_at" ] && break
    sleep 0.5
  done
  awk -v s="$started" -v f="${found_at:-0}" -v l="${linked_at:-0}" 'BEGIN {
    printf "NATLAB event=newcomer found_10_s=%s connected_10_s=%s\n",
      (f > 0 ? sprintf("%.1f", f - s) : "never"), (l > 0 ? sprintf("%.1f", l - s) : "never") }' | tee "$OUT/newcomer.txt"

  say "letting the mesh settle for ${SETTLE:-240}s"
  sleep "${SETTLE:-240}"
  NATLAB_ROLE=graph NATLAB_RUN_DIR="$RUN_DIR" NATLAB_EXPECT=$((count + 1)) "$NATLAB_BIN" | tee "$OUT/graph.txt" || true
  # the nodes rewrite their peers while they stop: keep the files the graph read
  mkdir -p "$OUT/peers" && cp "$RUN_DIR"/*.peers "$OUT/peers/"
  echo "log lines mentioning p2p-circuit: $(cat "$LOG_DIR"/m*.log "$LOG_DIR/newcomer.log" | grep -c p2p-circuit || true)" | tee -a "$OUT/graph.txt"
  for name in "${!PIDS[@]}"; do stop_node "$name"; done
}

# ------------------------------------------------------------------- kad

run_kad() {
  local count=$1 i
  local mix=(public cone restricted restricted symmetric restricted cone restricted restricted restricted)
  local warmup=${KAD_WARMUP:-420} now
  now=$(date +%s)
  LOOKUP_AT=$((now + warmup))
  say "kad: $count nodes, rendezvous lookups at +${warmup}s"
  echo "name,vm_hwm_kib,cpu_ticks" >"$OUT/resources.csv"
  for ((i = 0; i < count; i++)); do
    local type=${mix[$((i % ${#mix[@]}))]} idx=$((100 + i))
    add_host "$idx" "$type"
    start_node "$idx" "k$i-$type" "kad-$i"
  done
  local deadline=$((LOOKUP_AT + 300))
  while [ "$(date +%s)" -lt "$deadline" ] && [ "$(find "$RUN_DIR" -name '*.lookups' | wc -l)" -lt "$count" ]; do
    sleep 5
  done
  NATLAB_ROLE=graph NATLAB_RUN_DIR="$RUN_DIR" NATLAB_EXPECT="$count" "$NATLAB_BIN" | tee "$OUT/graph.txt" || true
  echo "name,found,ms" >"$OUT/lookups.csv"
  cat "$RUN_DIR"/*.lookups >>"$OUT/lookups.csv" 2>/dev/null || true
  awk -F, -v peers=$((count - 1)) 'NR > 1 {
      n++; sum += $2; if (min == "" || $2 < min) min = $2; ms += $3
      split($1, a, "-"); tn[a[2]]++; ts[a[2]] += $2
    }
    END {
      printf "rendezvous lookups=%d avg_found=%.1f/%d min_found=%d avg_ms=%.0f\n", n, (n ? sum / n : 0), peers, min, (n ? ms / n : 0)
      for (k in tn) printf "  %-12s avg_found=%.1f\n", k, ts[k] / tn[k]
    }' "$OUT/lookups.csv" | tee "$OUT/kad.txt"
  awk '/^Udp:/ { n++; if (n == 1) split($0, h); else for (i = 2; i <= NF; i++) if (h[i] ~ /Errors/) printf "  lab dht udp %s=%s\n", h[i], $i }' /proc/net/snmp | tee -a "$OUT/kad.txt"
  for ((i = 0; i < count; i++)); do
    ip netns exec "host-$((100 + i))" awk -v n="k$i" '/^Udp:/ { if (++l == 2) print n, $4, $6, $7 }' /proc/net/snmp
  done | awk '{ e += $2; r += $3; s += $4; if ($2 + $3 + $4 > 0) printf "  node udp %s InErrors=%d RcvbufErrors=%d SndbufErrors=%d\n", $1, $2, $3, $4 }
    END { printf "  node udp total InErrors=%d RcvbufErrors=%d SndbufErrors=%d\n", e, r, s }' | tail -8 | tee -a "$OUT/kad.txt"
  cat "$LOG_DIR"/k*.log | awk '/dht: external: knocked on peer/ { w++ } /dht: external: knock from peer/ { s++ } /dht: external: found .*peer/ { r["ok"]++ } /dht: external: find peer .*value not found/ { r["not_found"]++ }
    END { printf "  knocks written=%d seen=%d record lookups ok=%d not_found=%d\n", w, s, r["ok"], r["not_found"] }' | tee -a "$OUT/kad.txt"
  for name in "${!PIDS[@]}"; do stop_node "$name"; done
}

setup_internet
scenario=${1:-all}
shift || true
case "$scenario" in
  pairs | all)
    attempts=${1:-${ATTEMPTS:-10}}
    shift || true
    types=("$@")
    [ ${#types[@]} -eq 0 ] && types=(cone restricted symmetric)
    for ((t = 0; t < ${#types[@]}; t++)); do
      add_host $((t * 2 + 1)) "${types[$t]}"
      add_host $((t * 2 + 2)) "${types[$t]}"
    done
    run_pairs "$attempts" "${types[@]}"
    if [ "$scenario" = all ]; then run_mesh 20; fi
    ;;
  predict)
    attempts=${1:-${ATTEMPTS:-10}}
    shift || true
    pairs=("$@")
    [ ${#pairs[@]} -eq 0 ] && pairs=(sequential:restricted restricted:sequential sequential:cone cone:sequential symmetric:restricted restricted:symmetric)
    run_predict "$attempts" "${pairs[@]}"
    ;;
  relay)
    attempts=${1:-${ATTEMPTS:-10}}
    shift || true
    pairs=("$@")
    [ ${#pairs[@]} -eq 0 ] && pairs=(restricted:restricted cone:restricted restricted:cone sequential:restricted restricted:sequential symmetric:restricted)
    run_relay "$attempts" "${pairs[@]}"
    ;;
  mesh) run_mesh "${1:-20}" ;;
  kad) run_kad "${1:-60}" ;;
  shell) exec bash ;;
  *) die "unknown scenario $scenario" ;;
esac
