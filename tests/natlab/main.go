// Copyright 2025 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

// natlab drives the relay-free connection prototype inside the NAT lab
// (topology.sh). It takes no flags: warpnet's config parses pflags on init,
// so every setting comes from NATLAB_* environment variables.
package main

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"net"
	"os"
	"os/signal"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	warpdht "github.com/Warp-net/warpnet/core/dht"
	"github.com/Warp-net/warpnet/core/holepunch"
	"github.com/Warp-net/warpnet/core/node"
	"github.com/Warp-net/warpnet/core/ratelimit"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/anacrolix/dht/v2"
	"github.com/anacrolix/dht/v2/krpc"
	alog "github.com/anacrolix/log"
	"github.com/ipfs/go-cid"
	"github.com/ipfs/go-datastore"
	dssync "github.com/ipfs/go-datastore/sync"
	lpnetwork "github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/protocol"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/client"
	"github.com/multiformats/go-multihash"
	log "github.com/sirupsen/logrus"
	"golang.org/x/time/rate"
)

const (
	defaultNetwork = "natlab"
	targetTimeout  = 2 * time.Minute
	peerTimeout    = 10 * time.Second
	dcutrProtocol  = "/libp2p/dcutr"
	lookupTimeout  = time.Minute
)

// labNode hands the puncher the node and the DHT that observes its address.
type labNode struct {
	*node.WarpNode

	observer holepunch.AddrObserver
}

func (n labNode) AddrObserver() holepunch.AddrObserver {
	return n.observer
}

type noRatings struct{}

func (noRatings) ConnTag(warpnet.WarpPeerID) int { return 0 }

var (
	errUnknownRole  = errors.New("unknown NATLAB_ROLE")
	errCircuits     = errors.New("circuit connections found")
	errDisconnected = errors.New("network is not connected")
	errNoiseRate    = errors.New("NATLAB_NOISE_RATE must be a positive number")
)

func main() {
	log.SetOutput(os.Stdout)
	log.SetLevel(log.DebugLevel)
	log.SetFormatter(&log.TextFormatter{FullTimestamp: true, TimestampFormat: "15:04:05.000"})

	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "natlab: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	switch os.Getenv("NATLAB_ROLE") {
	case "id":
		_, id := identity(os.Getenv("NATLAB_SEED"))
		fmt.Println(id)
		return nil
	case "dht":
		return runDHT(ctx)
	case "node":
		return runNode(ctx)
	case "noise":
		return runNoise(ctx)
	case "graph":
		runDir, err := os.OpenRoot(os.Getenv("NATLAB_RUN_DIR"))
		if err != nil {
			return err
		}
		defer func() { _ = runDir.Close() }()
		return checkGraph(runDir, envInt("NATLAB_EXPECT", 0))
	default:
		return fmt.Errorf("%w: %q", errUnknownRole, os.Getenv("NATLAB_ROLE"))
	}
}

func runDHT(ctx context.Context) error {
	ip := os.Getenv("NATLAB_IP")
	base := envInt("NATLAB_DHT_BASE_PORT", 6881)
	count := envInt("NATLAB_DHT_COUNT", 8)

	servers := make([]*dht.Server, 0, count)
	for i := range count {
		conn, err := (&net.ListenConfig{}).ListenPacket(ctx, "udp4", net.JoinHostPort(ip, strconv.Itoa(base+i)))
		if err != nil {
			return err
		}
		if delay := time.Duration(envInt("NATLAB_DHT_DELAY_MS", 0)) * time.Millisecond; delay > 0 {
			conn = delayedConn{PacketConn: conn, delay: delay}
		}
		cfg := dht.NewDefaultServerConfig()
		cfg.Conn = conn
		cfg.NoSecurity = true
		cfg.Logger = alog.Default.WithFilterLevel(alog.Error)
		cfg.SendLimiter = rate.NewLimiter(rate.Limit(envInt("NATLAB_DHT_RATE", 20000)), 64)
		cfg.WaitToReply = true
		cfg.StartingNodes = func() ([]dht.Addr, error) { return nil, nil }
		s, err := dht.NewServer(cfg)
		if err != nil {
			return err
		}
		defer s.Close()
		servers = append(servers, s)
	}
	for _, s := range servers {
		for _, other := range servers {
			if s == other {
				continue
			}
			ua := other.Addr().(*net.UDPAddr)
			_ = s.AddNode(krpc.NodeInfo{ID: other.ID(), Addr: krpc.NodeAddr{IP: ua.IP, Port: ua.Port}})
		}
	}
	fmt.Printf("NATLAB event=dht_up nodes=%d ip=%s base=%d\n", count, ip, base)
	<-ctx.Done()
	return nil
}

func runNode(ctx context.Context) error {
	name := os.Getenv("NATLAB_NAME")
	runDir, err := os.OpenRoot(os.Getenv("NATLAB_RUN_DIR"))
	if err != nil {
		return err
	}
	defer func() { _ = runDir.Close() }()
	port := envInt("NATLAB_PORT", 4001)
	priv, id := identity(os.Getenv("NATLAB_SEED"))
	network := cmp.Or(os.Getenv("NATLAB_NETWORK"), defaultNetwork)
	psk := sha256.Sum256([]byte(network))

	mainlineNodes := strings.Split(os.Getenv("NATLAB_DHT"), ",")
	punchOpts := []holepunch.Option{holepunch.ProbeNAT(strconv.Itoa(port))}
	if os.Getenv("NATLAB_PREDICT") == "1" {
		punchOpts = append(punchOpts, holepunch.PredictPorts())
	}
	puncher := holepunch.NewHolePuncher(ctx, punchOpts...)
	dhtOpts := []warpdht.Option{
		warpdht.RoutingStore(dssync.MutexWrap(datastore.NewMapDatastore())),
		warpdht.Network(network),
		warpdht.ExternalBootstrap(mainlineNodes...),
	}
	// without knock callbacks the DHT runs no Mainline client: DCUtR alone punches
	if os.Getenv("NATLAB_MAINLINE") != "0" {
		dhtOpts = append(dhtOpts, warpdht.KnockCallbacks(puncher.HolePunchHandler))
	}
	table := warpdht.NewDHTable(ctx, dhtOpts...)
	opts := append([]warpnet.WarpOption{
		warpnet.WarpIdentity(priv),
		warpnet.NewWarpPrivateNetworkOption(warpnet.PSK(psk[:])),
		warpnet.NewListenAddrStringsOption(fmt.Sprintf("/ip4/0.0.0.0/tcp/%d", port)),
		warpnet.NewRoutingOption(table.StartRouting),
		warpnet.NewAddrsFactoryOption(puncher.AddrsFactory),
	}, warpnet.CommonOptions...)
	wn, err := node.NewWarpNode(ctx, noRatings{}, ratelimit.Settings{}, opts...)
	if err != nil {
		return err
	}
	defer wn.StopNode()
	defer table.Close()
	puncher.Run(labNode{WarpNode: wn, observer: table})
	defer puncher.Close()
	host := wn.Node()
	fmt.Printf("NATLAB event=node_up name=%s id=%s\n", name, id)
	connectPeers(ctx, host, os.Getenv("NATLAB_PEERS"))
	if relay := os.Getenv("NATLAB_RELAY"); relay != "" {
		go reserve(ctx, host, relay)
	}

	if target := os.Getenv("NATLAB_TARGET"); target != "" {
		go func() {
			targetID := warpnet.FromStringToPeerID(target)
			start := time.Now()
			connectCtx, cancel := context.WithTimeout(ctx, targetTimeout)
			defer cancel()
			info := warpnet.WarpAddrInfo{ID: targetID}
			// through the relay the connection is limited until DCUtR upgrades it
			if relay := os.Getenv("NATLAB_TARGET_RELAY"); relay != "" {
				waitProtocol(connectCtx, host, dcutrProtocol)
				if circuit, err := warpnet.NewMultiaddr(relay + "/p2p-circuit"); err == nil {
					info.Addrs = []warpnet.WarpAddress{circuit}
				}
				connectCtx = lpnetwork.WithAllowLimitedConn(connectCtx, "natlab")
			}
			connectErr := make(chan error, 1)
			go func() { connectErr <- host.Connect(connectCtx, info) }()
			for !isConnected(host, targetID) && connectCtx.Err() == nil {
				time.Sleep(100 * time.Millisecond)
			}
			result := "ok"
			if !isConnected(host, targetID) {
				result = strings.Join(strings.Fields(fmt.Sprintf("failed: %v", <-connectErr)), " ")
			}
			line := fmt.Sprintf("result=%s total_ms=%d\n", result, time.Since(start).Milliseconds())
			fmt.Print("NATLAB event=connect_done " + line)
			_ = runDir.WriteFile(name+".result", []byte(line), 0o600)
		}()
	}

	if lookupAt := envInt("NATLAB_LOOKUP_AT", 0); lookupAt > 0 {
		go func() {
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Until(time.Unix(int64(lookupAt), 0))):
			}
			h, err := multihash.Sum([]byte("warpnet/rendezvous/"+network), multihash.SHA2_256, -1)
			if err != nil {
				return
			}
			lookupCtx, cancel := context.WithTimeout(ctx, lookupTimeout)
			defer cancel()
			start := time.Now()
			found := 0
			for p := range table.FindProvidersAsync(lookupCtx, cid.NewCidV1(cid.Raw, h), 0) {
				if p.ID != host.ID() {
					found++
				}
			}
			line := fmt.Sprintf("%s,%d,%d\n", name, found, time.Since(start).Milliseconds())
			_ = runDir.WriteFile(name+".lookups", []byte(line), 0o600)
		}()
	}

	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		writePeers(host, runDir, name+".peers")
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// delayedConn holds every reply of the lab DHT for delay ± 50%, the round
// trip to a Mainline node; the kernel here has no netem.
type delayedConn struct {
	net.PacketConn

	delay time.Duration
}

func (c delayedConn) WriteTo(b []byte, addr net.Addr) (int, error) {
	buf := bytes.Clone(b)
	jitter := rand.N(c.delay) //nolint:gosec // lab jitter, not crypto
	time.AfterFunc(c.delay/2+jitter, func() { _, _ = c.PacketConn.WriteTo(buf, addr) })
	return len(b), nil
}

// runNoise is the foreign traffic of other hosts behind the NAT: new UDP flows
// with exponential gaps, NATLAB_NOISE_RATE a second on average.
func runNoise(ctx context.Context) error {
	rate, err := strconv.ParseFloat(os.Getenv("NATLAB_NOISE_RATE"), 64)
	if err != nil || rate <= 0 {
		return fmt.Errorf("%w: %q", errNoiseRate, os.Getenv("NATLAB_NOISE_RATE"))
	}
	dst := os.Getenv("NATLAB_NOISE_DST")
	var d net.Dialer
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(time.Duration(rand.ExpFloat64() / rate * float64(time.Second))): //nolint:gosec // lab traffic, not crypto
		}
		c, err := d.DialContext(ctx, "udp4", dst)
		if err != nil {
			continue
		}
		_, _ = c.Write([]byte{0})
		_ = c.Close()
	}
}

// connectPeers dials the public peers of NATLAB_PEERS, so that identify
// reports the external address of the node to more than one observer.
func connectPeers(ctx context.Context, host warpnet.P2PNode, peers string) {
	for addr := range strings.SplitSeq(peers, ",") {
		if addr == "" {
			continue
		}
		info, err := peer.AddrInfoFromString(addr)
		if err != nil {
			fmt.Printf("NATLAB event=peer_error addr=%s err=%v\n", addr, err)
			continue
		}
		connectCtx, cancel := context.WithTimeout(ctx, peerTimeout)
		if err := host.Connect(connectCtx, *info); err != nil {
			fmt.Printf("NATLAB event=peer_error addr=%s err=%v\n", addr, err)
		}
		cancel()
	}
}

// waitProtocol waits until the host serves proto: libp2p starts DCUtR only once
// the host knows a public address, and a peer that punches before gets no answer.
func waitProtocol(ctx context.Context, host warpnet.P2PNode, proto string) {
	for ctx.Err() == nil {
		if slices.Contains(host.Mux().Protocols(), protocol.ID(proto)) {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// reserve keeps a slot on the relay, so peers reach the node over a circuit.
func reserve(ctx context.Context, host warpnet.P2PNode, relay string) {
	info, err := peer.AddrInfoFromString(relay)
	if err != nil {
		fmt.Printf("NATLAB event=reserve_error err=%v\n", err)
		return
	}
	announced := false
	for {
		next := time.Second
		rsvp, err := client.Reserve(ctx, host, *info)
		if err == nil {
			if !announced {
				fmt.Printf("NATLAB event=reserved relay=%s\n", info.ID)
				announced = true
			}
			next = max(time.Until(rsvp.Expiration)/2, time.Second)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(next):
		}
	}
}

func checkGraph(runDir *os.Root, expect int) error {
	files, err := fs.Glob(runDir.FS(), "*.peers")
	if err != nil {
		return err
	}
	parent := map[string]string{}
	var find func(string) string
	find = func(x string) string {
		if parent[x] == "" || parent[x] == x {
			parent[x] = x
			return x
		}
		parent[x] = find(parent[x])
		return parent[x]
	}
	circuits, edges, minDegree := 0, 0, -1
	for _, f := range files {
		fh, err := runDir.Open(f)
		if err != nil {
			return err
		}
		sc := bufio.NewScanner(fh)
		var self string
		degree := 0
		for sc.Scan() {
			fields := strings.Fields(sc.Text())
			if len(fields) != 2 {
				continue
			}
			switch fields[0] {
			case "self":
				self = fields[1]
				find(self)
			case "circuit":
				n, _ := strconv.Atoi(fields[1])
				circuits += n
			case "direct":
				degree++
				edges++
				parent[find(self)] = find(fields[1])
			}
		}
		_ = fh.Close()
		if minDegree < 0 || degree < minDegree {
			minDegree = degree
		}
	}
	sizes := map[string]int{}
	for x := range parent {
		sizes[find(x)]++
	}
	var comps []int
	for _, n := range sizes {
		comps = append(comps, n)
	}
	sort.Sort(sort.Reverse(sort.IntSlice(comps)))
	fmt.Printf("NATLAB event=graph nodes=%d components=%v direct_edges=%d min_degree=%d circuit_conns=%d\n",
		len(parent), comps, edges, minDegree, circuits)
	if circuits > 0 {
		return fmt.Errorf("%w: %d", errCircuits, circuits)
	}
	if expect > 0 && (len(comps) != 1 || comps[0] != expect) {
		return fmt.Errorf("%w: components %v, expected one of %d", errDisconnected, comps, expect)
	}
	return nil
}

func writePeers(host warpnet.P2PNode, runDir *os.Root, path string) {
	var b strings.Builder
	fmt.Fprintf(&b, "self %s\n", host.ID())
	circuits := 0
	seen := map[warpnet.WarpPeerID]bool{}
	for _, c := range host.Network().Conns() {
		if c.Stat().Limited || warpnet.IsRelayMultiaddress(c.RemoteMultiaddr()) {
			circuits++
			continue
		}
		if !seen[c.RemotePeer()] {
			seen[c.RemotePeer()] = true
			fmt.Fprintf(&b, "direct %s\n", c.RemotePeer())
		}
	}
	fmt.Fprintf(&b, "circuit %d\n", circuits)
	tmp := path + ".tmp"
	if runDir.WriteFile(tmp, []byte(b.String()), 0o600) == nil {
		_ = runDir.Rename(tmp, path)
	}
}

func isConnected(host warpnet.P2PNode, id warpnet.WarpPeerID) bool {
	for _, c := range host.Network().ConnsToPeer(id) {
		if !c.Stat().Limited {
			return true
		}
	}
	return false
}

func identity(seed string) (ed25519.PrivateKey, warpnet.WarpPeerID) {
	s := sha256.Sum256([]byte("natlab/" + seed))
	priv := ed25519.NewKeyFromSeed(s[:])
	id, err := warpnet.IDFromPublicKey(priv.Public().(ed25519.PublicKey))
	if err != nil {
		panic(err)
	}
	return priv, id
}

func envInt(key string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(key)); err == nil {
		return v
	}
	return def
}
