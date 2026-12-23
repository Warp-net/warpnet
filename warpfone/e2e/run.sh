#!/bin/bash

set -uo pipefail

E2E_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
APP="$1"
BIN="$2"
export OUT="$3"
WS="ws://127.0.0.1:4999/ws"
WORK="$(mktemp -d)"
FAILED=0
NODE_PID=""

mkdir -p "$OUT" "$WORK/home"
: > "$OUT/results.txt"

report() {
    echo "$1 | $2" | tee -a "$OUT/results.txt"
    [ "$1" = PASS ] || FAILED=1
}

start_node() {
    HOME="$WORK/home" "$BIN/remote" --node.network=testnet --node.self-update=false \
        --node.port=4001 --node.server.port=4999 --logging.format=text >> "$OUT/node.log" 2>&1 &
    NODE_PID=$!
    for _ in $(seq 60); do
        curl -s -o /dev/null http://127.0.0.1:4999/ && break
        sleep 0.5
    done
    "$BIN/probe" "$WS" login > "$WORK/info.json"
}

stop_node() {
    [ -n "$NODE_PID" ] || return 0
    kill "$NODE_PID" 2>/dev/null
    for _ in $(seq 40); do
        kill -0 "$NODE_PID" 2>/dev/null || break
        sleep 0.5
    done
    if kill -9 "$NODE_PID" 2>/dev/null; then
        echo "NOTE | the node ignored SIGTERM for 20 s and was killed" | tee -a "$OUT/results.txt"
    fi
    wait "$NODE_PID" 2>/dev/null
    NODE_PID=""
}

ui() {
    xcrun simctl terminate "$UDID" com.example.warpfone > /dev/null 2>&1
    TEST_RUNNER_OUT="$OUT" TEST_RUNNER_STEP="$1" TEST_RUNNER_MARKER="${MARKER:-}" \
        xcodebuild test-without-building -project "$E2E_DIR/E2E.xcodeproj" -scheme E2E \
        -derivedDataPath "$WORK/dd" -destination "id=$UDID" -collect-test-diagnostics never \
        -only-testing:"E2E/SimulatorTests/$2" > "$OUT/$1.log" 2>&1
}

step() {
    echo "$(date -u +%T) $1"
    if ui "$1" "$2"; then
        report PASS "$1 $2"
    else
        report FAIL "$1 $2"
        grep -E 'error:|Failing|failed' "$OUT/$1.log" | head -20
    fi
}

step_during() {
    echo "$(date -u +%T) $1"
    rm -f "$OUT/signal"
    ui "$1" "$2" &
    local pid=$!
    while [ ! -f "$OUT/signal" ] && kill -0 "$pid" 2>/dev/null; do sleep 1; done
    "$3"
    if wait "$pid"; then
        report PASS "$1 $2"
    else
        report FAIL "$1 $2"
        grep -E 'error:|Failing|failed' "$OUT/$1.log" | head -20
    fi
}

sees() {
    if tesseract "$OUT/$1.png" - > "$OUT/$1.txt" 2>/dev/null && tr '\n' ' ' < "$OUT/$1.txt" | grep -qi "$2"; then
        report PASS "$1 shows \"$2\""
    else
        report FAIL "$1 shows \"$2\""
        cat "$OUT/$1.txt"
    fi
}

same_device() {
    local devices
    devices="$("$BIN/probe" "$WS" devices | jq -r '.devices[].node_id' | sort | tr '\n' ' ')"
    [ -n "${DEVICE:-}" ] || DEVICE="$devices"
    if [ -n "$devices" ] && [ "$devices" = "$DEVICE" ] && [ "$(wc -w <<< "$devices")" -eq 1 ]; then
        report PASS "$1 the node knows exactly the same device"
    else
        report FAIL "$1 the node knows \"$devices\", expected \"$DEVICE\""
    fi
}

tweet() {
    MARKER="$1"
    "$BIN/probe" "$WS" tweet "$1" > /dev/null
}

restart_node() {
    stop_node
    start_node
}

unpair() {
    "$BIN/probe" "$WS" unpair
}

cleanup() {
    stop_node
    xcrun simctl delete "$UDID" 2>/dev/null
    rm -rf "$WORK"
}
trap cleanup EXIT

UDID="$(xcrun simctl create warpfone-e2e "${DEVICE_TYPE:-iPhone 17}")"
xcrun simctl boot "$UDID"
(cd "$E2E_DIR" && xcodegen generate --quiet)
xcodebuild build-for-testing -project "$E2E_DIR/E2E.xcodeproj" -scheme E2E -derivedDataPath "$WORK/dd" \
    -destination "id=$UDID" > "$OUT/build-e2e.log" 2>&1 || { tail -40 "$OUT/build-e2e.log"; exit 1; }
xcrun simctl bootstatus "$UDID" -b
xcrun simctl list devices | grep "$UDID"
xcrun simctl install "$UDID" "$APP" || exit 1

for round in 1 2 3; do
    demo="01-demo-$round"
    step "$demo" testDemoWorks
    grep 'E2E alert' "$OUT/$demo.log"
    sees "$demo-timeline" "Welcome to Warpnet"
    sees "$demo-tweet" "Demo tweet zebra"
    sees "$demo-notifications" "alice"
    sees "$demo-chat" "every message stays on your phone"
    [ "$round" = 3 ] && break
    xcrun simctl uninstall "$UDID" com.example.warpfone
    xcrun simctl install "$UDID" "$APP"
done
step 02-demo-relaunch testDemoIsNotRemembered

start_node
tweet "Marker alpha"
xcrun simctl pbcopy "$UDID" < "$WORK/info.json"
step 03-pair testPair
sees 03-pair-paired "Marker alpha"
same_device 03-pair
[ -n "${DEVICE:-}" ] || { echo "pairing did not succeed, nothing further to check"; exit 1; }

step 04-cold-start testOpensPaired
sees 04-cold-start-paired "Marker alpha"
same_device 04-cold-start

FIRST_TOKEN="$(jq -r .token "$WORK/info.json")"
restart_node
[ "$FIRST_TOKEN" != "$(jq -r .token "$WORK/info.json")" ] \
    && report PASS "05 the node draws a new session token on restart" \
    || report FAIL "05 the node kept its session token"
tweet "Marker bravo"
step 05-node-restart testOpensPaired
sees 05-node-restart-paired "Marker bravo"
same_device 05-node-restart

step_during 06-foreground-restart testStaysPairedInForeground restart_node
same_device 06-foreground-restart

stop_node
step_during 07-node-down testWaitsForTheNodeAndOpens start_node
sees 07-node-down-waiting "Could not reach your node"
sees 07-node-down-paired "Marker bravo"
same_device 07-node-down

stop_node
step 08-demo-while-paired testDemoWhileTheNodeIsDown
sees 08-demo-while-paired-timeline "Welcome to Warpnet"
start_node
step 09-after-demo testOpensPaired
sees 09-after-demo-paired "Marker bravo"
same_device 09-after-demo

xcrun simctl shutdown "$UDID"
xcrun simctl boot "$UDID"
xcrun simctl bootstatus "$UDID" -b > /dev/null
step 10-phone-reboot testOpensPaired
sees 10-phone-reboot-paired "Marker bravo"
same_device 10-phone-reboot

xcrun simctl install "$UDID" "$APP"
step 11-reinstall testOpensPaired
sees 11-reinstall-paired "Marker bravo"
same_device 11-reinstall

step_during 12-removed-while-open testRemovedWhileOpen unpair
sees 12-removed-while-open-screen "no longer accepted"

restart_node
DEVICE=""
xcrun simctl pbcopy "$UDID" < "$WORK/info.json"
step 13-pair-again testPair
sees 13-pair-again-paired "Marker bravo"
same_device 13-pair-again

xcrun simctl terminate "$UDID" com.example.warpfone
unpair
step 14-removed-while-closed testRemovedWhileClosed
sees 14-removed-while-closed-screen "no longer accepted"

echo "===== results"
cat "$OUT/results.txt"
exit "$FAILED"
