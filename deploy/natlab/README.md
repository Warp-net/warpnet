# NAT lab: relay-free connections over Mainline DHT

A lab for the external (Mainline) DHT behind the `core/dht` facade. Nodes behind real NATs, with no
relays and no bootstrap nodes, find each other through the BitTorrent Mainline
DHT and connect directly with a TCP simultaneous open.

Everything runs in one privileged container with `--network none`, so the lab
cannot reach the internet, mainnet or testnet. Root is not needed: membership
in the `docker` group is enough.

```
./deploy/natlab/run.sh pairs 20 cone restricted   # punch matrix, 20 attempts per pair
./deploy/natlab/run.sh pairs 5                    # all three NAT types
./deploy/natlab/run.sh mesh 20                    # 20 nodes + a newcomer
./deploy/natlab/run.sh all                        # pairs (ATTEMPTS=10) and mesh
DHT_COUNT=32 KAD_WARMUP=540 ./deploy/natlab/run.sh kad 60   # the DHT facade over punched links
./deploy/natlab/run.sh shell                      # topology only, interactive
```

The lab runs no relay nodes, so a node connects to others only directly. A lab node is `core/node.NewWarpNode` with
`warpnet.CommonOptions` and a PSK, routed through the `core/dht` facade:
libp2p kad-dht inside the network, Mainline outside.

## Topology

```
root ns = "the internet", bridge 11.0.0.0/16
  ├── local Mainline DHT      11.0.0.1:6881.. (DHT_COUNT anacrolix nodes, 8 by default)
  ├── public node N           11.0.2.N
  └── [ns rtr-N] 11.0.1.N     NAT (nftables)
           └── [ns host-N] 10.N.0.2:4001   node
```

| NAT type     | Mapping                       | Filtering                         | nftables |
| ------------ | ----------------------------- | --------------------------------- | -------- |
| `cone`       | endpoint-independent, port kept | endpoint-independent (full cone) | masquerade + a timed set of opened ports, DNAT on it |
| `restricted` | endpoint-independent, port kept | address- and port-dependent      | masquerade, new inbound dropped |
| `symmetric`  | endpoint-dependent            | address- and port-dependent       | masquerade fully-random |

Unsolicited inbound packets are dropped, not rejected: a home router that sends
RST would abort the other side's SYN before the simultaneous open completes.

## Scenarios

**pairs**: for every pair of NAT types, node B starts and publishes its
address record. Node A starts knowing only B's peer ID and connects to it:
the routed host asks the DHT facade for B and gets the addresses from B's
Mainline record. The DHT of A finds B on the Mainline board, knocks on B's
mailbox and hands B to the hole puncher (`core/holepunch`); B reads the knock
and hands A to its own puncher, and both sides dial at once.
Each attempt uses fresh identities, flushed conntrack tables and its own
network name, so the board carries no peers of earlier attempts. Results:
`pairs.csv`, `pairs.txt`, `traces/*.log`.

**mesh**: 20 nodes of mixed NAT types start at once. After they have published,
a newcomer behind a restricted NAT starts. The lab records how long the
newcomer takes to find 10 nodes on the board and to hold 10 direct
connections (`newcomer.txt`). After the mesh settles, `graph.txt` reports the
connected components and the number of circuit connections, which must be zero.

**kad**: 60 nodes of mixed NAT types run the `core/dht` facade: libp2p
kad-dht inside, Mainline outside. After `KAD_WARMUP` seconds every node looks
up the providers of the rendezvous namespace, which every node advertises.
`kad.txt` reports how many of the other nodes each one finds, the lab DHT UDP
errors and the knock counters. `DHT_COUNT` sets the number of lab Mainline
servers; 8 of them drop replies under a 60-node knock burst.

Every node logs its Mainline events to stdout (`logs/*.log`) as
`mainline: <event>: <result>, nat <type>, peer <key> (<nat>), took <duration>`.
`traffic` lines carry the Mainline UDP counters, and `resources.csv` holds
the peak RSS and CPU ticks of every stopped node.

## Public Mainline cost

`core/dht/mainline_probe_test.go` (build tag `mainlineprobe`) measures the client
against the real Mainline DHT. It only reads: bootstrap, NAT detection, 32 get
traversals and mailbox polls, then an idle period.

```
go test -tags mainlineprobe -run TestPublicMainlineCost -v -timeout 30m ./core/dht/
```
