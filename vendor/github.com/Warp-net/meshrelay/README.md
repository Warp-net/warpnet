# meshrelay

NAT hole punching for Warpnet member nodes, agreed over a Meshtastic radio
mesh instead of a circuit relay.

Two member nodes behind NAT exchange four short radio messages through their
Meshtastic boards and then open a TCP connection to each other at the same
moment T. Data then flows directly over the internet; only a few hundred bytes
ever cross the radio. The relay node on the hosting keeps its jobs: it tells a
member node its external address and stays the fallback path for regular DCUtR.

This repository is the prototype from the design document: a library that a
running Warpnet node plugs in, later as `core/meshrelay` of Warpnet.

## How it works

```
member A ── USB ── board A ~~~~ LoRa ~~~~ board B ── USB ── member B
    │                                                          │
    └──────────── direct TCP, simultaneous open at T ──────────┘
```

| Message    | Sent to                               | Content                                          | Bytes   |
|------------|---------------------------------------|--------------------------------------------------|---------|
| HELLO      | broadcast on the Warpnet channel; direct as a reply | ed25519 key of the node            | 34      |
| WHO_HAS    | broadcast on the Warpnet channel      | 8-byte hash of the sought key                    | 10      |
| PUNCH_REQ  | direct to B                           | session, peer ID of A, 1–2 TCP addresses, T, signature | ≤ 152 |
| PUNCH_ACK  | direct to A                           | session, 1–2 TCP addresses, T, signature         | ≤ 113   |
| PUNCH_NACK | direct to A                           | session, reason, signature                       | 75      |

- The initiator picks T = now + Δ. Δ starts at 30 s and becomes three radio
  round trips once REQ→ACK has been measured; a missed ACK makes it longer.
- At T both sides dial with `network.WithSimultaneousConnect`; the peer with
  the smaller ID plays the TLS client of the camouflage transport, as in DCUtR.
- IP addresses travel only in direct messages, and the radio refuses to send
  those unless the board knows the recipient's public key, so the firmware
  uses PKC instead of a channel key.
- PUNCH_* are signed with the node's ed25519 key over the service name, the
  recipient's board number and the body. Only public `/ip4|ip6/…/tcp/…`
  addresses with a non-zero port are accepted, at most two.
- HELLO is short and rare: one at a random moment within 5 minutes after start,
  then every 3 h ± 20 %, a direct reply to newcomers, nothing while the channel
  is over 25 % busy. WHO_HAS goes out only when a punch needs a peer that was
  not heard.

## Layout

The libp2p surface lives in `p2p`, the way `core/warpnet` holds it for
Warpnet: aliases of the libp2p types (`p2p.PeerID`, `p2p.Multiaddr`,
`p2p.AddrInfo`, …), `p2p.Host` (the part of `host.Host` the service uses) and
the calls the service makes. Only `p2p` imports go-libp2p and multiaddr. The
node's host is passed to `NewMeshRelayService` as it is.

| Package             | What                                                                   |
|---------------------|------------------------------------------------------------------------|
| `meshrelay`         | the service, shaped after `p2p/discovery/mdns`: `Service`, `Notifee`, `NewMeshRelayService`, `Start`, `Close`, plus `Punch` |
| `core`              | what the others share: the `Radio` contract, packet limits, `Logger` |
| `wire`              | binary codec and signatures of the radio messages, on plain bytes and `crypto/ed25519` |
| `radio`             | Meshtastic stream API over USB serial or TCP 4403                      |
| `memradio`          | a mesh in memory, for tests                                            |
| `p2p`               | the libp2p surface: type aliases, `Host`, the dial at T as a simultaneous open, own key and addresses |

Imports go one way: `core` ← `wire`, `radio`, `memradio` ← `meshrelay`, and
`p2p` ← `meshrelay`; `p2p` imports no other meshrelay package.

```go
dev, err := radio.Dial(ctx, "/dev/ttyUSB0")
svc := meshrelay.NewMeshRelayService(host, dev, meshrelay.ServiceName, notifee,
	meshrelay.WithChannel(1),
	meshrelay.WithLogger(logrus.StandardLogger())) // any core.Logger; silent without it
err = svc.Start()
defer svc.Close()

err = svc.Punch(ctx, peerID) // when a direct connection did not work
```

The Warpnet wrapper (`Start(n)`, `Close()`, the default discovery handler:
connect, then punch) belongs in Warpnet next to `core/mdns`, the same way
`core/mdns` wraps go-libp2p mDNS.

## Board setup

1. Flash stock Meshtastic firmware, set the region (`EU_868` for 868 MHz) and
   the radio settings of the local mesh, and add a secondary channel `warpnet`
   with the default key `AQ==` at index 1:

   ```bash
   meshtastic --ch-add warpnet
   meshtastic --ch-index 1 --ch-set psk default
   ```

   The key is public on purpose: every Warpnet board must share it, and it
   protects nothing. HELLO and WHO_HAS carry only public keys, addresses go
   in direct messages under PKC, and PUNCH_* are signed.

   Close the Meshtastic web client or CLI afterwards: the serial port allows
   one client at a time.

2. Plug the board into the node and pass `radio.Dial(ctx, "/dev/ttyUSB0")` to
   the service. The radio delay of every session comes to the `EventTracer`
   as `PunchAckEvt.RTT`, the punch outcome as `PunchEndEvt`: Δ is tuned from
   these.

## Open items

- Reconnecting to a board that was unplugged; for now the service stops reading.
- Configuring the Warpnet channel from the node instead of by hand.
- Whether to ask Meshtastic for an own port number instead of `PRIVATE_APP`.
- Mobile nodes: a board over Bluetooth.

## License

AGPL-3.0-or-later, see [LICENSE.md](LICENSE.md).
