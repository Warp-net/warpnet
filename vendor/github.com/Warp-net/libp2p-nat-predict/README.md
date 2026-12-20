# natpredict

Predict the external port a symmetric NAT allocates next, so a hole punch
can aim at it instead of falling back to a relay.

One adapter is the entry point: `dcutr.New` returns a `Service` that takes
mappings, weighs every method against them and predicts the next port.
How the methods are weighed stays inside it.

```
natpredict/                types and interfaces: Observation, Candidate, Class,
│                          Prognosis, PortRange; Method, Sampler, Socket, Opener
├── methods/               the prediction methods: one file each; constructors
│                          return natpredict.Method, procedures are functions
├── dcutr/                dcutr.New → dcutr.Service: the library's adapter —
│                          probes, observations, prognosis, libp2p hole punching
├── tests/                 every test, the NAT allocator simulator, the fakes
└── examples/
    ├── reflector/         the adapter without libp2p: own prober, ProbeNow, Prognosis
    └── libp2p/            the adapter in a go-libp2p host
```

```go
svc := dcutr.New(ctx, dcutr.Config{ListenPort: 4001}, prober) // prober may be nil
svc.Observe(ctx, dcutr.TCP, natpredict.Observation{...})        // a mapping you saw
svc.ProbeNow(ctx)                                               // or let it probe
f := svc.Prognosis(dcutr.TCP, time.Now(), 4001, 8)               // f.Class, f.Candidates, f.Coverage
svc.Run(host)                                                   // and in libp2p: identify, DCUtR
```

Hidden: the method weighing, the class decision and the reset, the probe
loop, the DCUtR address filter, the method structs and their distributions,
the counter writers.

The library opens no connection to a third-party server by itself: the
caller supplies the sampler, any socket that reports the external address
of the mapping it created. Warpnet uses ping replies of the Mainline DHT
(BEP 42) and the observed addresses of identify.

```
go get github.com/Warp-net/libp2p-nat-predict
```

## Methods

| file in `methods` | method | source | API |
|---|---|---|---|
| `preservation.go` | qualification and a random local port per peer for a port-preserving NAT | RFC 6081 §5.4; Takeda 2003 §6.4 | `NewPreservation`, `QualifyPreservation`, `RandomPort`, `ProbePreservation` |
| `linear.go` | Δp from four requests (two addresses × two ports), candidates last + Δp, + 2Δp, … | Takeda 2003 §7.2, §8.4 | `NewLinear`, `MeasureLinear` |
| `jump.go` | linear and N-order jump function as a lattice (period P = M·N, N lines), foreign allocations as skipped lattice ports, posterior over every lattice the ports lie on | Yao, Hwang, Yeh 2014 | `NewJump` |
| `counter.go` | counter plus foreign traffic, Cᵢ = Cᵢ₋₁ + 1 + Xᵢ, Xᵢ ~ Poisson(λT); expected offset; baby-step giant-step | Klinec, Matyáš 2014 | `NewCounter`, `NewPerDestination`, `ExpectedOffset`, `BabyStepGiantStep` |
| `poisson.go` | network traffic model; EVM (eq. 3), PSM (eq. 4) | Huang, Wang, Fu, Zhang, He, Liu 2019 | `NewPoisson` (Bayesian), `PoissonRate`, `EVM`, `PSM` |
| `devm.go` | traffic rate (Algorithm 1), DEVM/DPSM for progressing NATs, monitored port + 1/2 for random NATs, their schedule | Keller, Hoßfeld, von Mammen 2022 | `TrafficRate`, `DEVM`, `DPSM`, `RandomTarget`, `SmallestTarget`, `Keller*` |
| `massopen.go` | predicted ports first, then mass opening; both sides | Wei, Yamada, Yoshida, Goto 2008; Tobe, Shimoda, Goto 2010 | `Waves`, `MassOpen` |
| `sourceport.go` | change source port: walk the local port to the wanted external one | Wang et al. 2006, via Huang et al. 2019 | `ChangeSourcePort` |
| `lowttl.go` | low-TTL packets that open our NAT and die before the peer's; TTL choice; ICMP port leak check | Wei et al. 2008; Keller et al. 2022; RFC 5508 | `LowTTLOpen`, `LowTTLProber`, `ParseTimeExceeded` |
| `echotest.go` | echo test: server, peer, server from one fresh port; floor((Lower + Upper)/2) | RFC 6081 §3.4, §5.5 | `EchoTest`, `EchoTestPredict` |
| `portblock.go` | port block per subscriber, random or sequential inside; RFC 7422, Junos, Cisco layouts | RFC 7422 §2; Juniper; Cisco | `NewPortBlock`, `NewPortBlockWith`, `RFC7422`, `Juniper`, `Cisco` |
| `birthday.go` | birthday spray, P = 1 − (1 − K/N)^M | Tailscale; EasyTier | `NewBirthday`, `Spray`, `BirthdayProbability`, `PortsFor` |
| `independent.go` | endpoint-independent mapping, no prediction method but needed so a cone NAT does not pass for a counter | RFC 4787 | `NewIndependent` |

### Where the sources differ from the usual summaries

* Takeda measures Δp from four requests a local port (eight in all), not two
  or three, and has no port preservation probe; that one is RFC 6081 §5.4.
* Yao, Hwang and Yeh have no λ: their model is the linear and N-order jump
  function, and its differences repeat only on a quiet NAT. `jump.go` adds
  the foreign allocations of the poisson model as skipped ports of the
  lattice the jump function draws. The counter with foreign traffic and an
  expected value is Klinec and Matyáš (SIN 2014), restated by Kumar (2025).
* "He & Liu" is Huang et al. (ICCIA 2019). PSM's sampler (Table 1) and eq. 4
  are printed with errors; `poisson_huang.go` documents what it implements.
* Low TTL opens holes, it does not measure ports. A NAT has to revert the
  header an ICMP error quotes to the internal port (RFC 5508 REQ-4a), so
  reading the external port from a Time Exceeded works only on a NAT that
  breaks that rule; `methods.LowTTLProber` reports `ErrReverted` otherwise.
* Keller et al. found the random-NAT heuristic no better than random ports
  against cone peers, and only a little better against progressing peers.
* DCUtR in libp2p does not spray; `dcutr` adds the prognosis to its CONNECT.

Not available in full text, so built from abstracts and secondary sources:
Yao 2014, Wei 2008, Tobe 2010, Klinec 2014. Their files say so.

## Inside the adapter

The service keeps a log-likelihood for every method, mixed with 2% uniform
noise and floored at e⁻¹⁴, so no method dies of one odd port and any can
come back. A class is scored by its best method, so it does not gain or lose
weight by how many methods implement it. On top it settles a class (0.7
posterior after three mappings), runs a CUSUM over the log-likelihood ratio
to the uniform allocator that resets everything after two confident misses
(a reboot, a new CGN block, another network), and skips a repeat of a live
mapping. It keeps one such model per transport, `dcutr.UDP` and `dcutr.TCP`;
the UDP class becomes the TCP prior.

## libp2p

`Service.Run` attaches the adapter to a libp2p host. It then probes with the
`Prober` every `ProbeInterval` (UDP, active) and takes the addresses identify
reports for outbound TCP connections from the listen port (passive).
`Service.AddrFilter`
is a `holepunch.AddrFilter` that appends the predicted ports to every
CONNECT, widening with every DCUtR retry: top-4, top-8, then the spray
budget. Old peers only see more addresses; peers that speak the protocol
(`/natpredict/1.0.0` by default) get every wave and can read the prognosis.
See `examples/libp2p`.

## Rate limits

| what | limit | default | past it |
|---|---|---|---|
| probe series, `ProbeNow` included | one per `Config.ProbeGap` | 10 s | `ErrRateLimited` |
| a series | 8 answers, 24 targets, 200 ms apart, every `ProbeInterval` | | |
| the DHT socket (Warpnet's Mainline) | anacrolix send limiter | 250 packets/s, burst 25 | waits |
| reads of the prognosis over the protocol, per peer | `FetchRate`, `FetchBurst` | 1/s, burst 3 | stream reset |
| predicted ports in all CONNECTs | `CandidateBudget` a minute | 512 | relay, reason `rate_limited` |
| ports of one attempt | waves of 4, 8, `SprayBudget`; 4 for old peers | spray 0 | |
| attempts and dials | DCUtR: 3 per relayed connection; libp2p: 8 dials per peer at once | | |

Every refusal counts in `natpredict_rate_limited_total{what="probe|fetch|ports"}`.
Not covered: a provider that drops the punch packets or a NAT out of
sessions shows only as `natpredict_relay_fallback_total{reason="punch_failed"}`.

## Examples

`examples/reflector` uses the adapter without libp2p: its own `Prober` (UDP
reflectors that answer with the address they saw), `ProbeNow`, `Prognosis`,
and `methods.NewPoisson` alone on the same answers for comparison. Without
flags it starts reflectors on loopback; to see a real NAT, run `-serve :3478`
on a host you control and probe it with `-targets host:3478,host:3479,...`
from behind the NAT.

```
$ go run ./examples/reflector
probed 8 reflectors from local port 57399, 8 answered
external 127.0.0.1, class preserving (weight 1.00), 8 mappings
next port, all methods (covers 98%): 57399 (0.98), ...
next port, Poisson alone:            57400 (1.00), 57401 (0.00), ...
the NAT is not symmetric: the address peers observe works as it is
```

`examples/libp2p` runs the adapter in a go-libp2p host and prints its TCP
prognosis every minute and on exit; `-connect` dials peers so identify has
public mappings to report.

## Simulation

```
go test -v -run 'TestMatrix|TestStaleness' ./tests/
```

Seven policies × foreign traffic 0/5/20 a second × probe interval 0.2/0.5 s ×
four servers or one, 200 trials each, 8 probes, the punch 100 ms after the
last one. Every method runs on its own next to the adapter, which weighs them all. Interval 0.2 s,
four servers, top-8:

| policy | noise/s | adapter top-1 | adapter top-8 | class | preserving | linear | jump | counter | poisson+1 | poisson+2 | block/256 |
|---|---|---|---|---|---|---|---|---|---|---|---|
| preserving | 5 | 100% | 100% | 100% | 100% | 0% | 0% | 0% | 0% | 0% | 0% |
| sequential | 5 | 63.5% | 100% | 100% | 0% | 55.0% | 100% | 100% | 100% | 29.5% | 99.5% |
| sequential | 20 | 20.5% | 99.5% | 98.5% | 0% | 20.5% | 99.5% | 100% | 100% | 47.5% | 99.0% |
| parity | 20 | 38.0% | 100% | 100% | 0% | 35.0% | 100% | 97.5% | 97.5% | 100% | 96.5% |
| jump | 5 | 38.5% | 98.0% | 98.5% | 0% | 38.5% | 98.0% | 99.0% | 99.0% | 29.5% | 97.0% |
| jump | 20 | 15.0% | 78.0% | 96.5% | 0% | 11.5% | 78.5% | 64.5% | 71.0% | 47.5% | 72.5% |
| per_destination | 5 | 0% | 0% | 100% | 0% | 0% | 0% | 0% | 0% | 0% | 0% |
| block (256) | 5 | 0.5% | 4.5% | 100% | 0% | 0% | 0% | 2.0% | 4.0% | 3.0% | 4.0% |
| random | 5 | 0% | 0% | 100% | 0% | 0% | 0% | 0% | 0% | 0% | 0% |

The jump function of the simulation hands out three ports in a row and skips
four, x[n] = 7·⌊n/3⌋ + n mod 3. With foreign traffic its differences never
repeat, and the lattice model is what finds it. The adapter before and after
it, the same trials for both, interval 0.2 s, four servers; two series are
ten minutes apart:

| policy | noise/s | series | trials | top-1 before | top-1 after | top-8 before | top-8 after |
|---|---|---|---|---|---|---|---|
| jump | 5 | 1 | 3000 | 17.7% | 38.7% | 98.4% | 98.4% |
| jump | 20 | 1 | 3000 | 10.6% | 20.3% | 67.5% | 78.0% |
| jump | 20 | 2 | 1000 | 11.0% | 27.0% | 66.4% | 99.2% |
| jump | 100 | 1 | 3000 | 3.9% | 11.5% | 39.0% | 59.2% |
| parity | 100 | 1 | 3000 | 13.7% | 17.3% | 72.7% | 91.6% |
| sequential | 5 | 1 | 10000 | 61.1% | 61.1% | 100% | 100% |
| sequential | 20 | 1 | 10000 | 24.8% | 25.5% | 99.4% | 99.7% |
| sequential | 100 | 1 | 10000 | 11.8% | 12.1% | 78.3% | 78.1% |
| parity | 20 | 1 | 10000 | 36.1% | 35.9% | 100% | 100% |
| block (256) | 20 | 1 | 3000 | 0.3% | 0.3% | 3.2% | 3.2% |

On a linear NAT a line is a jump function that has not jumped yet, so the
lattice model leaves those to linear, counter and poisson: the changes there
are within the noise of the trials (sign test, |z| < 1.5).

Sequential NAT, 5 foreign allocations a second, the punch later after the
last probe (top-8):

| delay | adapter | linear | counter | poisson+1 |
|---|---|---|---|---|
| 0.1 s | 100% | 13.0% | 100% | 100% |
| 1 s | 90.0% | 31.0% | 88.0% | 91.0% |
| 5 s | 31.0% | 18.0% | 41.0% | 30.5% |
| 30 s | 2.5% | 0% | 10.0% | 2.5% |

The adapter's value is the class: it knows when a list is worth sending
(`Prognosis.Coverage`) and when to stay on the relay.

## Limits

* A random allocator is not predictable; the bound is the birthday paradox.
* `per_destination` is classified but not predicted for a host never seen.
* Mobile networks allocate randomly more often than home routers.
* TCP and UDP have separate port pools; a NAT usually, not always, runs the
  same allocator for both.

## License

AGPL-3.0-or-later, as Warpnet.
