# NAT lab: relay-free connections over Mainline DHT

A lab for the external (Mainline) DHT behind the `core/dht` facade. Nodes behind real NATs, with no
relays and no bootstrap nodes, find each other through the BitTorrent Mainline
DHT and connect directly with a TCP simultaneous open.

Everything runs in one privileged container with `--network none`, so the lab
cannot reach the internet, mainnet or testnet. Root is not needed: membership
in the `docker` group is enough.

```
./tests/natlab/run.sh pairs 20 cone restricted   # punch matrix, 20 attempts per pair
./tests/natlab/run.sh pairs 5                    # all three NAT types
./tests/natlab/run.sh mesh 20                    # 20 nodes + a newcomer
./tests/natlab/run.sh all                        # pairs (ATTEMPTS=10) and mesh
DHT_COUNT=32 KAD_WARMUP=540 ./tests/natlab/run.sh kad 60   # the DHT facade over punched links
./tests/natlab/run.sh predict 20                 # symmetric NATs with and without the port prognosis
NOISE="0 20 100" DHT_DELAY_MS=100 ./tests/natlab/run.sh predict 15 sequential:restricted
./tests/natlab/run.sh relay 10                   # libp2p DCUtR over a public relay, Mainline off
./tests/natlab/run.sh shell                      # topology only, interactive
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
| `symmetric`  | endpoint-dependent, random    | address- and port-dependent       | masquerade fully-random |
| `sequential` | endpoint-dependent, every new flow takes the next port (one counter for TCP and UDP) | address- and port-dependent | snat to `numgen inc` mapped onto 20000.. |
| `parity`     | the same counter with step 2  | address- and port-dependent       | snat to `numgen inc` mapped onto 20000, 20002, … |
| `jump`       | the same counter with steps +1 +1 +5 repeating | address- and port-dependent | snat to `numgen inc` mapped onto 20000, 20001, 20002, 20007, … |
| `block`      | a random port in one block of 256 (a CGN port block) | address- and port-dependent | snat to 20000-20255 random |

Unsolicited inbound packets are dropped, not rejected: a home router that sends
RST would abort the other side's SYN before the simultaneous open completes.

## Scenarios

**pairs**: for every pair of NAT types, node B starts and publishes its
address record. Node A starts knowing only B's peer ID and connects to it:
the routed host asks the DHT facade for B and gets the addresses from B's
Mainline record. The DHT of A finds B on the Mainline board, knocks on B's
mailbox and hands B to the hole puncher (`core/holepunch`); B reads the knock,
hands A to its own puncher and knocks back, and both sides dial at once.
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

Every node logs its Mainline events to stdout (`logs/*.log`) as `mainline: …`
lines and what its puncher learned of the NAT as `holepunch: NAT: …` lines.
`traffic` lines carry the Mainline UDP counters, and `resources.csv` holds
the peak RSS and CPU ticks of every stopped node.

**predict**: punches across a symmetric NAT, with the port prognosis of
`core/holepunch` (`github.com/Warp-net/libp2p-nat-predict`) on and off.
Every `A:B` pair runs `ATTEMPTS` times for every value of `PREDICT_MODES`
(`1 0` by default) and of `NOISE`, the foreign flows a second other hosts
behind the symmetric NAT open (`0` by default). `DHT_DELAY_MS` holds every
reply of the lab Mainline for that long ± 50%: the round trip to a real
node, which is the window foreign flows have to take the predicted ports.
The kernel of the lab has no netem, so the delay is in the DHT. Results:
`predict.csv` (with the rank of the mapped port in the prognosis and the
port itself, read from conntrack), `predict.txt`, `traces/*.log`.

Before a punch the puncher of a node behind a symmetric NAT asks 8 Mainline
nodes which address they see (BEP 42), all probes of a series from one UDP
socket and every series from a new one, and predicts the port of its next mapping.
While the punch runs the host advertises the prognosis, so the knock the DHT
writes next carries it; the DHT answers a knock with a knock, so the knocking
peer dials the prognosis too. The punch sends its first SYN before the knock
is written and takes the predicted port. For a NAT that keeps one mapping for
every destination the puncher advertises the external address of the listen
port instead. The DHT knows nothing of NATs: it
carries the addresses the host advertises, and two symmetric NATs are tried
too; the lab has not measured that pair.

**relay**: libp2p hole punching (DCUtR) alone, with the Mainline client off.
B reserves a slot on the public relay R, A connects to B over the circuit
once its DCUtR protocol is up, and the attempt counts when DCUtR upgrades
the connection to a direct one. Both talk to R and to a second public node
P first, so identify confirms their external addresses. Results:
`relay.csv`, `relay.txt`, `traces/*.log`. `PREDICT_MODES`, `NOISE` and
`DHT_DELAY_MS` work as in **predict**: a node behind a predictable symmetric NAT
probes it once a round and sends five of the likeliest ports with every try.

### Results, December 2026

Every method of the library against the port-restricted `restricted` NAT,
prognosis on, 10 attempts each way, lab Mainline without delay:

| NAT | method | noise 0/s | noise 20/s |
|---|---|---|---|
| `sequential` | counter, poisson | 20/20 | 19/20 |
| `parity` | linear | 20/20 | 20/20 |
| `jump` | jump | 19/20 | 20/20 |
| `block` | port block | 1/10 | |
| `symmetric` | random | 0/10 | |
| any of them, prognosis off | | 0/30 | |
| `sequential`, `symmetric` ↔ `cone` | | 40/40 | |

With `DHT_DELAY_MS=100`:

| noise/s | `sequential` | `parity` | `jump` |
|---|---|---|---|
| 20 | 19/20 | 19/20 | 14/20 |
| 100 | 15/20 | 14/20 | 5/20 |
| 300 (≈200 measured) | 10/20 | 9/20 | 9/20 |

Under noise the library took the `jump` NAT for a port block: foreign flows
take places of the jump pattern. The library now models a jump function as a
lattice of ports, foreign flows as skipped places on it, and keeps the
lattice from one probe series to the next. At noise 100 with
`DHT_DELAY_MS=100`:

| NAT | before | now |
|---|---|---|
| `jump` | 5/20 | 17/20 |
| `sequential` | 15/20 | 16/20 |
| `parity` | 14/20 | 17/20 |

A `block` or `symmetric` NAT needs a spray
of many ports, which the puncher does not send. Run side by side on one
machine, the code before the NAT moved to the puncher and this one punch
alike: 34/40 and 35/40 at noise 20 and 100, 19/30 and 17/30 at noise 300.

`develop` and this branch side by side:

| scenario | develop | this branch |
|---|---|---|
| pairs cone-cone, cone-restricted, cone-symmetric | 30/30 | 30/30 |
| pairs restricted-restricted | 8/10 | 10/10 |
| pairs restricted-symmetric, symmetric-symmetric | 0/20 | 0/20 |
| relay (DCUtR) restricted ↔ restricted, cone ↔ restricted | 30/30 | 30/30 |
| relay (DCUtR) sequential, symmetric ↔ restricted | 0/30 | 0/30 |
| mesh 20, `SETTLE=420`: direct edges, one component, no circuit | 364, 354 | 356, 364 |
| kad 60: avg peers found of 59 | 44.4, 50.4, 49.5 | 45.9, 45.0, 47.0, 48.3 |
| kad 60: runs with every node in one component | 2 of 3 | 0 of 4 |

In every kad run of this branch one early node stays alone: the lab
Mainline is saturated (thousands of send buffer errors on both branches)
and that node gets no board read or knock through in time.

DCUtR with the prognosis, the mobile node of `warpdroid/node` (started by a small
driver that is not part of the lab) behind the
`restricted` NAT as A and the `core/node` node behind the NAT of the row as B.
In brackets, the punches the first try made:

| NAT of B | noise/s | `DHT_DELAY_MS` | punched |
|---|---|---|---|
| `sequential` | 20 | 0 | 12/12 (12) |
| `sequential` | 100 | 0 | 9/9 (9) |
| `parity`, `jump` | 20 | 0 | 16/16 (16) |
| `sequential` | 20 | 100 | 12/12 (11) |
| `sequential` | 100 | 100 | 5/7 (5) |
| `sequential`, prognosis off | 0 | 0 | 0/3 |
| `symmetric` | 0 | 0 | 0/1 |
| `restricted`, `cone` | 0 | 0 | 10/10 (10) |

A punch fails when the mapped port is outside the prognosis, and now and
then with the port in it: the punched connection closes and the next dial
takes a new mapping. The attempt then waits out the 2 minute target timeout.

## Public Mainline cost

`core/dht/mainline_probe_test.go` (build tag `mainlineprobe`) measures the client
against the real Mainline DHT. It only reads: bootstrap, 32 get
traversals and mailbox polls, then an idle period.

```
go test -tags mainlineprobe -run TestPublicMainlineCost -v -timeout 30m ./core/dht/
```
