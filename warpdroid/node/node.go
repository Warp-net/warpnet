//go:build mobile

package node

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	camouflage "github.com/Warp-net/libp2p-camouflage-transport"
	"github.com/libp2p/go-libp2p"
	rcmgr "github.com/libp2p/go-libp2p/p2p/host/resource-manager"
	"github.com/libp2p/go-libp2p/p2p/muxer/yamux"
	"github.com/libp2p/go-libp2p/p2p/net/connmgr"
	"github.com/multiformats/go-multiaddr"
	"io"
	"net"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	dht "github.com/libp2p/go-libp2p-kad-dht"
	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/event"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/protocol"
	"github.com/libp2p/go-libp2p/p2p/net/swarm"
	"github.com/libp2p/go-libp2p/p2p/protocol/holepunch"
	"github.com/libp2p/go-libp2p/p2p/protocol/identify"
	"github.com/libp2p/go-libp2p/p2p/security/noise"
	manet "github.com/multiformats/go-multiaddr/net"
)

const (
	// readIdleTimeout is how long the paired node may stay silent
	// mid-response before the request is given up on.
	readIdleTimeout = 30 * time.Second

	// maxResponseSize caps a single response. The largest legitimate one
	// is a 36 MiB video, which arrives base64-encoded.
	maxResponseSize = 64 << 20

	lanHeadStart = 250 * time.Millisecond

	// pairedPeerTag protects the paired node from connection manager trims.
	// A relayed connection to it carries no other tag, so DHT peers would
	// outrank it once the client is over the high-water mark.
	pairedPeerTag = "warpnet-paired-node"

	// punchReadyWait bounds the wait for the hole punching service before the
	// paired node is dialled: that node punches once and never again.
	punchReadyWait = 2 * time.Second
)

type clientNode struct {
	host          host.Host
	ctx           context.Context
	cancel        context.CancelFunc
	desktopPeerID peer.ID
	mu            sync.RWMutex
	dht           *dht.IpfsDHT
	privKey       crypto.PrivKey
	limiter       *pairedNodeLimiter
	puncher       io.Closer
	observedAddr  atomic.Pointer[multiaddr.Multiaddr]

	// Event ring buffer for libp2p connectedness changes. Notifiee
	// callbacks push here cheaply; the buffer is drained to log only
	// when the Kotlin side actually calls a method on the node (so we
	// don't have a polling goroutine eating the battery).
	eventsMu sync.Mutex
	events   []string
}

// pairedNodeLimiter lifts the per-peer limits from the paired node: it is the
// owner's own node, and dials to all of its addresses run at once.
type pairedNodeLimiter struct {
	rcmgr.Limiter
	unlimited rcmgr.Limiter
	paired    atomic.Pointer[peer.ID]
}

func (l *pairedNodeLimiter) isPaired(p peer.ID) bool {
	paired := l.paired.Load()
	return paired != nil && *paired == p
}

func (l *pairedNodeLimiter) GetPeerLimits(p peer.ID) rcmgr.Limit {
	if l.isPaired(p) {
		return l.unlimited.GetPeerLimits(p)
	}
	return l.Limiter.GetPeerLimits(p)
}

func (l *pairedNodeLimiter) GetStreamLimits(p peer.ID) rcmgr.Limit {
	if l.isPaired(p) {
		return l.unlimited.GetStreamLimits(p)
	}
	return l.Limiter.GetStreamLimits(p)
}

// nodeNotifiee is a network.Notifiee that records connection events into
// the parent clientNode's lazy event buffer. No I/O happens in the
// callbacks — just an in-memory append.
type nodeNotifiee struct{ c *clientNode }

func (n *nodeNotifiee) Listen(_ network.Network, _ multiaddr.Multiaddr)      {}
func (n *nodeNotifiee) ListenClose(_ network.Network, _ multiaddr.Multiaddr) {}

func (n *nodeNotifiee) Connected(_ network.Network, conn network.Conn) {
	n.c.recordEvent("Connected", conn)
}

func (n *nodeNotifiee) Disconnected(_ network.Network, conn network.Conn) {
	n.c.recordEvent("Disconnected", conn)
}

func (c *clientNode) recordEvent(kind string, conn network.Conn) {
	dir := "?"
	switch conn.Stat().Direction {
	case network.DirInbound:
		dir = "in"
	case network.DirOutbound:
		dir = "out"
	}
	transient := ""
	if conn.Stat().Limited {
		transient = " (limited)"
	}
	line := fmt.Sprintf(
		"libp2p %s %s peer=%s remote=%s%s",
		kind, dir, conn.RemotePeer(), conn.RemoteMultiaddr(), transient,
	)
	c.eventsMu.Lock()
	c.events = append(c.events, line)
	// Cap buffer so a long idle period can't grow it unboundedly.
	if len(c.events) > 256 {
		c.events = c.events[len(c.events)-256:]
	}
	c.eventsMu.Unlock()
}

// flushEvents prints any buffered libp2p events through fmt.Printf (which
// gomobile redirects to adb logcat under the GoLog tag). Called at the top
// of every public clientNode method so events surface only on real
// interaction with the binding — no background poller.
func (c *clientNode) flushEvents() {
	c.eventsMu.Lock()
	if len(c.events) == 0 {
		c.eventsMu.Unlock()
		return
	}
	events := c.events
	c.events = nil
	c.eventsMu.Unlock()
	for _, line := range events {
		logf(LogLevelInfo, "%s", line)
	}
}

// newClient creates a new WarpNet thin client configured as per requirements
func newClient(
	privKey []byte,
	psk []byte,
	warpNetwork string,
	bootstrapNodes []string,
) (*clientNode, error) {
	if len(psk) == 0 {
		return nil, errors.New("psk is required")
	}
	if warpNetwork == "" {
		warpNetwork = "testnet"
	}
	if len(bootstrapNodes) == 0 {
		return nil, errors.New("bootstrap nodes required")
	}
	ctx, cancel := context.WithCancel(context.Background())

	// Generate a new private key for this client instance
	// Ed25519 has a fixed key size, so -1 is used when the parameter is not applicable
	privateKey, err := crypto.UnmarshalEd25519PrivateKey(privKey)
	if err != nil {
		cancel()
		return nil, fmt.Errorf("failed to generate key pair: %w", err)
	}
	connManager, err := connmgr.NewConnManager(
		2, // low water
		5, // high water
		connmgr.WithGracePeriod(20*time.Second),
		connmgr.WithSilencePeriod(10*time.Second),
	)
	if err != nil {
		cancel()
		return nil, fmt.Errorf("failed to create conn manager: %w", err)
	}

	limits := rcmgr.DefaultLimits
	libp2p.SetDefaultServiceLimits(&limits)
	limiter := &pairedNodeLimiter{
		Limiter: rcmgr.NewFixedLimiter(limits.Scale(
			16<<20, // 16 MB
			128,
		)),
		unlimited: rcmgr.NewFixedLimiter(rcmgr.InfiniteLimits),
	}
	rm, _ := rcmgr.NewResourceManager(limiter)

	// Harmless data race: a re-Initialize after Shutdown writes the same constants
	// while a session of the old host may still read them.
	ya := yamux.DefaultTransport
	ya.KeepAliveInterval = 15 * time.Second
	ya.ConnectionWriteTimeout = 30 * time.Second

	// Build libp2p options matching thin client requirements
	opts := []libp2p.Option{
		libp2p.DisableMetrics(), // Lightweight
		libp2p.EnableRelay(),    // Circuit-v2 client so /p2p-circuit bootstrap addrs are dialable
		libp2p.DisableIdentifyAddressDiscovery(),
		libp2p.NoTransports,
		libp2p.ListenAddrStrings("/ip4/0.0.0.0/tcp/0", "/ip6/::/tcp/0"), // Hole punching reuses the listen port
		libp2p.AddrsFactory(announceNothing),
		libp2p.IPv6BlackHoleSuccessCounter(nil),
		libp2p.PrivateNetwork(psk),
		libp2p.Identity(privateKey),                         // Client identity
		libp2p.Security(noise.ID, noise.New),                // Noise protocol for encryption
		libp2p.Transport(camouflage.NewCamouflageTransport), // TCP transport
		libp2p.UserAgent("warpdroid"),                       // Custom user agent
		libp2p.Muxer(yamux.ID, ya),
		libp2p.ConnectionManager(connManager),
		libp2p.ResourceManager(rm),
		libp2p.SwarmOpts(swarm.WithDialRanker(lanFirstDialRanker)),
	}

	// Create the libp2p host
	h, err := libp2p.New(opts...)
	if err != nil {
		cancel()
		return nil, fmt.Errorf("failed to create libp2p host: %w", err)
	}

	var infos []peer.AddrInfo
	for _, addr := range bootstrapNodes {
		maddr, _ := multiaddr.NewMultiaddr(addr)
		addrInfo, _ := peer.AddrInfoFromP2pAddr(maddr)
		if addrInfo == nil {
			continue
		}
		infos = append(infos, *addrInfo)
	}

	hashTable, err := dht.New(
		h,
		dht.Mode(dht.ModeClient),
		dht.ProtocolPrefix(protocol.ID("/"+warpNetwork)),
		dht.Concurrency(3),
		dht.RoutingTableRefreshPeriod(6*time.Hour),
		dht.MaxRecordAge(time.Hour),
		dht.DisableAutoRefresh(),
		dht.QueryFilter(dht.PublicQueryFilter),
		dht.RoutingTableRefreshQueryTimeout(time.Second*30), //nolint:mnd
		dht.BootstrapPeers(infos...),
		dht.RoutingTableLatencyTolerance(time.Second*20),
		dht.BucketSize(10), //nolint:mnd
	)
	if err != nil {
		cancel()
		return nil, err
	}

	cn := &clientNode{
		host:    h,
		ctx:     ctx,
		cancel:  cancel,
		dht:     hashTable,
		privKey: privateKey,
		limiter: limiter,
	}
	h.Network().Notify(&nodeNotifiee{c: cn})
	if err := cn.startHolePunching(); err != nil {
		_ = cn.close()
		return nil, fmt.Errorf("failed to start hole punching: %w", err)
	}

	for _, addr := range bootstrapNodes {
		if _, err := cn.dial(addr, false); err != nil {
			logf(LogLevelWarn, "failed to connect to bootstrap node %s: %v", addr, err)
			continue
		}
	}
	return cn, nil
}

// announceNothing keeps the device's addresses out of the DHT: the node lists
// its paired devices publicly, so anyone could look up where they are.
func announceNothing([]multiaddr.Multiaddr) []multiaddr.Multiaddr { return nil }

// startHolePunching runs libp2p's service with the device's own address list.
// The built-in one finds no address on Android 11+, which hides the network
// interfaces, and shares what it finds with every peer.
func (c *clientNode) startHolePunching() error {
	h, ok := c.host.(interface{ IDService() identify.IDService })
	if !ok {
		return errors.New("host has no identify service")
	}
	sub, err := c.host.EventBus().Subscribe(new(event.EvtPeerIdentificationCompleted))
	if err != nil {
		return err
	}
	c.puncher, err = holepunch.NewService(c.host, h.IDService(), c.punchAddrs)
	if err != nil {
		_ = sub.Close()
		return err
	}
	go func() {
		defer func() { _ = sub.Close() }()
		for {
			select {
			case <-c.ctx.Done():
				return
			case ev := <-sub.Out():
				if identified, ok := ev.(event.EvtPeerIdentificationCompleted); ok {
					c.storeObservedAddr(identified.Conn, identified.ObservedAddr)
				}
			}
		}
	}()
	return nil
}

// storeObservedAddr keeps the external IPv4 address of the listen port. The
// last one wins: it belongs to the network the device is on now.
func (c *clientNode) storeObservedAddr(conn network.Conn, observed multiaddr.Multiaddr) {
	if conn == nil || observed == nil || isRelayAddr(observed) || !manet.IsPublicAddr(observed) {
		return
	}
	if _, err := observed.ValueForProtocol(multiaddr.P_IP4); err != nil {
		return
	}
	port, err := conn.LocalMultiaddr().ValueForProtocol(multiaddr.P_TCP)
	if err != nil || port != c.listenPort(multiaddr.P_IP4) {
		return
	}
	c.observedAddr.Store(&observed)
}

func (c *clientNode) listenPort(ipProtocol int) string {
	for _, addr := range c.host.Network().ListenAddresses() {
		if _, err := addr.ValueForProtocol(ipProtocol); err != nil {
			continue
		}
		if port, err := addr.ValueForProtocol(multiaddr.P_TCP); err == nil {
			return port
		}
	}
	return ""
}

func (c *clientNode) punchAddrs() []multiaddr.Multiaddr {
	var addrs []multiaddr.Multiaddr
	if observed := c.observedAddr.Load(); observed != nil {
		addrs = append(addrs, *observed)
	}
	if addr := c.publicIPv6Addr(); addr != nil {
		addrs = append(addrs, addr)
	}
	return addrs
}

// publicIPv6Addr asks the routing table for the device's own IPv6 address;
// connecting a UDP socket sends no packet.
func (c *clientNode) publicIPv6Addr() multiaddr.Multiaddr {
	port := c.listenPort(multiaddr.P_IP6)
	if port == "" {
		return nil
	}
	conn, err := (&net.Dialer{}).DialContext(c.ctx, "udp6", "[2000::1]:9")
	if err != nil {
		return nil
	}
	defer func() { _ = conn.Close() }()
	local, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok {
		return nil
	}
	addr, err := multiaddr.NewMultiaddr(fmt.Sprintf("/ip6/%s/tcp/%s", local.IP, port))
	if err != nil || !manet.IsPublicAddr(addr) {
		return nil
	}
	return addr
}

func (c *clientNode) waitHolePunching() {
	ctx, cancel := context.WithTimeout(c.ctx, punchReadyWait)
	defer cancel()
	for !slices.Contains(c.host.Mux().Protocols(), holepunch.Protocol) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func lanFirstDialRanker(addrs []multiaddr.Multiaddr) []network.AddrDelay {
	var private, rest []multiaddr.Multiaddr
	for _, addr := range addrs {
		if manet.IsPrivateAddr(addr) && !isRelayAddr(addr) {
			private = append(private, addr)
			continue
		}
		rest = append(rest, addr)
	}
	if len(private) == 0 {
		return swarm.DefaultDialRanker(addrs)
	}

	ranked := make([]network.AddrDelay, 0, len(addrs))
	for _, addr := range private {
		ranked = append(ranked, network.AddrDelay{Addr: addr})
	}
	for _, delayed := range swarm.DefaultDialRanker(rest) {
		delayed.Delay += lanHeadStart
		ranked = append(ranked, delayed)
	}
	return ranked
}

func isRelayAddr(addr multiaddr.Multiaddr) bool {
	_, err := addr.ValueForProtocol(multiaddr.P_CIRCUIT)
	return err == nil
}

// connect dials the paired desktop node and makes it the peer every
// request goes to.
func (c *clientNode) connect(peerInfo string) error {
	c.flushEvents()
	_ = c.dht.Bootstrap(c.ctx)
	c.dht.RefreshRoutingTable()

	if peerInfo == "" {
		return fmt.Errorf("not connected to desktop node")
	}

	c.waitHolePunching()
	peerID, err := c.dial(peerInfo, true)
	if err != nil {
		return err
	}

	cm := c.host.ConnManager()
	c.mu.Lock()
	if c.desktopPeerID != "" && c.desktopPeerID != peerID {
		cm.Unprotect(c.desktopPeerID, pairedPeerTag)
	}
	c.desktopPeerID = peerID
	c.mu.Unlock()
	cm.Protect(peerID, pairedPeerTag)
	return nil
}

// dial accepts one or more newline-separated multiaddrs for a single
// peer and hands them all to host.Connect in one call so the dial ranker
// can rank and dial them in parallel. It leaves the paired peer alone, so
// bootstrap nodes dialled through it never stand in for the desktop node.
func (c *clientNode) dial(peerInfo string, isPaired bool) (peer.ID, error) {
	var (
		peerID peer.ID
		addrs  []multiaddr.Multiaddr
	)
	for _, line := range strings.Split(peerInfo, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		maddr, err := multiaddr.NewMultiaddr(line)
		if err != nil {
			// Skip unparseable entries silently so a single typo in
			// the QR can't kill the whole dial. The caller already
			// validated structurally before getting here.
			continue
		}
		info, err := peer.AddrInfoFromP2pAddr(maddr)
		if err != nil || info == nil {
			continue
		}
		if peerID == "" {
			peerID = info.ID
		} else if peerID != info.ID {
			// Mixed peer IDs in one batch — bug on the caller side.
			// Drop the mismatched entries and keep going.
			continue
		}
		addrs = append(addrs, info.Addrs...)
	}
	if peerID == "" || len(addrs) == 0 {
		return "", fmt.Errorf("invalid peer info: %s", peerInfo)
	}
	if len(peerID) > 52 {
		return "", fmt.Errorf("stream: node id is too long: %s", peerID)
	}
	if err := peerID.Validate(); err != nil {
		return "", err
	}
	if isPaired {
		c.limiter.paired.Store(&peerID)
		// A scope opened before pairing keeps the limits it was created with.
		_ = c.host.Network().ResourceManager().ViewPeer(peerID, func(scope network.PeerScope) error {
			if limited, ok := scope.(rcmgr.ResourceScopeLimiter); ok {
				limited.SetLimit(c.limiter.GetPeerLimits(peerID))
			}
			return nil
		})
	}

	// Peerstore is internally thread-safe and host.Connect can take 30s —
	// don't hold c.mu across either, or pause/resume/disconnect would
	// block on the dial.
	c.host.Peerstore().AddAddrs(peerID, addrs, 8*time.Hour)
	c.clearDialBackoff(peerID, addrs)

	ctx, cancel := context.WithTimeout(c.ctx, 30*time.Second)
	defer cancel()

	err := c.host.Connect(ctx, peer.AddrInfo{ID: peerID, Addrs: addrs})
	if err != nil && isPaired {
		err = c.connectFound(peerID, err)
	}
	if err != nil {
		logf(LogLevelWarn, "dial %s: %v", peerID, err)
		return "", fmt.Errorf("connection failed: %w", err)
	}
	return peerID, nil
}

// connectFound dials the paired node at the addresses the DHT knows: the node
// may hold its slot on a relay the device was never told about.
func (c *clientNode) connectFound(p peer.ID, dialErr error) error {
	ctx, cancel := context.WithTimeout(c.ctx, 30*time.Second)
	defer cancel()
	ctx = network.WithAllowLimitedConn(ctx, "warpnet")

	found, err := c.dht.FindPeer(ctx, p)
	if err != nil {
		return errors.Join(dialErr, err)
	}
	c.clearDialBackoff(p, found.Addrs)
	return c.host.Connect(ctx, found)
}

// clearDialBackoff forgets the swarm dial backoff of p and of the relays its
// circuit addrs go through: dials failed while offline would otherwise block
// reconnects for up to five minutes. ConnectionMonitor owns reconnect pacing.
func (c *clientNode) clearDialBackoff(p peer.ID, addrs []multiaddr.Multiaddr) {
	sw, ok := c.host.Network().(*swarm.Swarm)
	if !ok {
		return
	}
	sw.Backoff().Clear(p)
	for _, addr := range addrs {
		if !isRelayAddr(addr) {
			continue
		}
		relay, err := addr.ValueForProtocol(multiaddr.P_P2P)
		if err != nil {
			continue
		}
		if relayID, err := peer.Decode(relay); err == nil {
			sw.Backoff().Clear(relayID)
		}
	}
}

func (c *clientNode) stream(protocolID string, data []byte) ([]byte, error) {
	c.flushEvents()
	c.mu.RLock()
	desktopPeerID := c.desktopPeerID
	c.mu.RUnlock()
	if desktopPeerID == "" {
		return nil, fmt.Errorf("not connected to desktop node")
	}

	if protocolID == "" {
		return nil, fmt.Errorf("empty protocol ID")
	}

	ctx, cancel := context.WithTimeout(c.ctx, 15*time.Second)
	defer cancel()

	// Hole punching upgrades a relayed connection only after it is open; a
	// stream that has to dial must be allowed to ride one.
	ctx = network.WithAllowLimitedConn(ctx, "warpnet")

	stream, err := c.host.NewStream(ctx, desktopPeerID, protocol.ID(protocolID))
	if err != nil {
		return nil, fmt.Errorf("failed to open stream: %w", err)
	}
	defer stream.Close()

	var rw = bufio.NewReadWriter(bufio.NewReader(stream), bufio.NewWriter(stream))
	if data != nil {
		_, err = rw.Write(data)
	}
	flush(rw)
	closeWrite(stream)
	if err != nil {
		return nil, fmt.Errorf("stream: writing: %w", err)
	}

	resp, err := readResponse(rw, stream)
	if err != nil {
		return nil, fmt.Errorf(
			"stream: reading response from %s: %w", desktopPeerID.String(), err,
		)
	}

	return resp, nil
}

type readDeadliner interface {
	SetReadDeadline(time.Time) error
}

// readResponse reads the whole response, bounded both ways: the peer gets
// readIdleTimeout to produce the next bytes, and maxResponseSize in total.
// A video comes back base64-encoded inside JSON, which is what sets the
// size ceiling.
func readResponse(rw io.Reader, s readDeadliner) ([]byte, error) {
	buf := bytes.NewBuffer(nil)
	chunk := make([]byte, 32<<10)

	for {
		if err := s.SetReadDeadline(time.Now().Add(readIdleTimeout)); err != nil {
			return nil, err
		}

		n, err := rw.Read(chunk)
		if n > 0 {
			if buf.Len()+n > maxResponseSize {
				return nil, fmt.Errorf("response exceeds %d bytes", maxResponseSize)
			}
			buf.Write(chunk[:n])
		}
		if errors.Is(err, io.EOF) {
			return buf.Bytes(), nil
		}
		if err != nil {
			return nil, err
		}
	}
}

func flush(rw *bufio.ReadWriter) {
	if err := rw.Flush(); err != nil {
		logf(LogLevelWarn, "stream: flush: %s", err)
	}
}

func closeWrite(s network.Stream) {
	if err := s.CloseWrite(); err != nil {
		logf(LogLevelWarn, "stream: close write: %s", err)
	}
}

// sign produces a base64-encoded Ed25519 signature over body using the libp2p
// identity key. The format matches security.Sign on the desktop side, so the
// node's auth middleware (warpnet/core/middleware/auth.go) verifies it
// against the peer ID extracted from the libp2p connection.
func (c *clientNode) sign(body []byte) (string, error) {
	c.flushEvents()
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.privKey == nil {
		return "", errors.New("private key not set")
	}
	sig, err := c.privKey.Sign(body)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(sig), nil
}

func (c *clientNode) getPeerID() string {
	c.flushEvents()
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.host.ID().String()
}

// IsConnected checks if connected to the desktop node
func (c *clientNode) isConnected() bool {
	c.flushEvents()
	c.mu.RLock()
	defer c.mu.RUnlock()

	if c.desktopPeerID == "" {
		return false
	}

	connectedness := c.host.Network().Connectedness(c.desktopPeerID)
	return connectedness == network.Connected || connectedness == network.Limited
}

// connectedness returns the libp2p Connectedness#String for the paired
// desktop peer. Surface for the Kotlin ConnectionMonitor, which owns the
// reconnect loop; Go only reports the snapshot. Returns "NotConnected"
// when no peer is paired yet.
func (c *clientNode) connectedness() string {
	c.flushEvents()
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.desktopPeerID == "" {
		return network.NotConnected.String()
	}
	return c.host.Network().Connectedness(c.desktopPeerID).String()
}

func (c *clientNode) disconnect() error {
	c.flushEvents()
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.desktopPeerID != "" {
		c.host.ConnManager().Unprotect(c.desktopPeerID, pairedPeerTag)
		if err := c.host.Network().ClosePeer(c.desktopPeerID); err != nil {
			return fmt.Errorf("failed to close peer connection: %w", err)
		}
		c.host.Peerstore().RemovePeer(c.desktopPeerID)
		c.desktopPeerID = ""
	}

	return nil
}

// pause drops all live connections on the libp2p host so the radio can
// go to sleep while the app is backgrounded. The host itself stays
// initialised; resume() re-dials the paired peer.
func (c *clientNode) pause() {
	c.flushEvents()
	c.mu.RLock()
	defer c.mu.RUnlock()
	for _, conn := range c.host.Network().Conns() {
		_ = conn.Close()
	}
}

// resume re-dials the paired desktop peer in the background. Kicked from
// the Android onStart lifecycle callback, which runs on the main thread,
// so the actual host.Connect runs in a goroutine bounded by a 10s
// ceiling — a dead peer can't wedge subsequent lifecycle callbacks.
// Only the paired peer is dialled; iterating every peerstore entry
// would burn dial budget on stale DHT routing-table fillers.
func (c *clientNode) resume() {
	c.flushEvents()
	c.mu.RLock()
	desktopPeerID := c.desktopPeerID
	c.mu.RUnlock()
	if desktopPeerID == "" {
		return
	}
	info := c.host.Peerstore().PeerInfo(desktopPeerID)
	c.clearDialBackoff(desktopPeerID, info.Addrs)
	go func() {
		// Parent off c.ctx so close() / cancel() reliably tears down
		// in-flight resume dials instead of letting them outlive the
		// node.
		ctx, cancel := context.WithTimeout(c.ctx, 10*time.Second)
		defer cancel()
		_ = c.host.Connect(ctx, info)
	}()
}

func (c *clientNode) close() error {
	defer func() { recover() }()
	c.cancel()
	if c.puncher != nil {
		_ = c.puncher.Close()
	}
	_ = c.dht.Close()
	return c.host.Close()
}

// refreshPeerAddrs adds the supplied newline-separated multiaddrs to the
// paired desktop peer's peerstore entry with a permanent TTL. The pair
// handler on the fat node returns its current public addresses on every
// call, so periodically re-pairing keeps the thin client's peerstore in
// sync with the fat node's IP / port changes — handy when the desktop
// moves between networks.
func (c *clientNode) refreshPeerAddrs(addrs string) error {
	c.flushEvents()
	c.mu.RLock()
	peerID := c.desktopPeerID
	c.mu.RUnlock()
	if peerID == "" {
		return fmt.Errorf("no paired peer")
	}
	var maddrs []multiaddr.Multiaddr
	hadInput := false
	for _, line := range strings.Split(addrs, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		hadInput = true
		m, err := multiaddr.NewMultiaddr(line)
		if err != nil {
			continue
		}
		maddrs = append(maddrs, m)
	}
	if hadInput && len(maddrs) == 0 {
		// Non-empty input but every line failed to parse — surface the
		// contract violation instead of silently leaving the peerstore
		// stale.
		return fmt.Errorf("no valid multiaddrs in refresh payload")
	}
	if len(maddrs) == 0 {
		return nil
	}
	c.host.Peerstore().AddAddrs(peerID, maddrs, 8*time.Hour)
	return nil
}
