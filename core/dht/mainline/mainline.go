/*

Warpnet - Decentralized Social Network
Copyright (C) 2026 Vadim Filin, https://github.com/Warp-net,
<github.com.mecdy@passmail.net>

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program.  If not, see <https://www.gnu.org/licenses/>.

WarpNet is provided “as is” without warranty of any kind, either expressed or implied.
Use at your own risk. The maintainers shall not be liable for any damages or data loss
resulting from the use or misuse of this software.
*/

package mainline

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/anacrolix/dht/v2"
	alog "github.com/anacrolix/log"
	"github.com/hashicorp/golang-lru/v2/expirable"
	log "github.com/sirupsen/logrus"
)

const (
	republishInterval = 30 * time.Minute
	retryInterval     = time.Minute
	lookupTimeout     = 30 * time.Second
	minTableNodes     = 8
	knockedCapacity   = 1024
	knockRetryAfter   = 10 * time.Minute
	knockParallel     = 4
)

var (
	errNotRunning      = errors.New("mainline: not running")
	errKnockedRecently = errors.New("mainline: peer was knocked recently")
	errWrongRecordPeer = errors.New("mainline: record belongs to another peer")
	errEmptyTable      = errors.New("mainline: no DHT nodes answered the bootstrap")
)

type Mainline struct {
	ctx       context.Context
	cancel    context.CancelFunc
	cfg       mainlineConfig
	handler   func(warpnet.WarpAddrInfo)
	privKey   ed25519.PrivateKey
	boardKey  ed25519.PrivateKey
	isRunning atomic.Bool

	mx       sync.Mutex
	server   *dht.Server
	conn     *countingConn
	host     warpnet.P2PNode
	tracer   *tracer
	external externalAddr
	mailbox  [knockSlots]mailboxSlot
	knocked  *expirable.LRU[warpnet.WarpPeerID, struct{}]
	seen     *expirable.LRU[string, struct{}]
	knocks   chan struct{}
}

type countingConn struct {
	net.PacketConn

	packetsIn, bytesIn   atomic.Uint64
	packetsOut, bytesOut atomic.Uint64
}

func NewMainline(
	ctx context.Context, handler func(warpnet.WarpAddrInfo), privKey ed25519.PrivateKey, opts ...Option,
) *Mainline {
	cfg := mainlineConfig{network: "warpnet"}
	for _, opt := range opts {
		opt(&cfg)
	}
	var major uint64
	if cfg.version != nil {
		major = cfg.version.Major()
	}
	seed := sha256.Sum256([]byte("warpnet/" + cfg.network + "/board/" + strconv.FormatUint(major, 10)))

	return &Mainline{
		ctx:      ctx,
		cfg:      cfg,
		handler:  handler,
		privKey:  privKey,
		boardKey: ed25519.NewKeyFromSeed(seed[:]),
		external: externalAddr{nat: natUnknown},
		knocked:  expirable.NewLRU[warpnet.WarpPeerID, struct{}](knockedCapacity, nil, knockRetryAfter),
		seen:     expirable.NewLRU[string, struct{}](knockedCapacity, nil, recordMaxAge),
		knocks:   make(chan struct{}, knockParallel),
	}
}

func (m *Mainline) Start(host warpnet.P2PNode) error {
	if m == nil || host == nil {
		return nil
	}
	if !warpnet.IsRelayDisabled {
		log.Infoln("mainline: disabled, this build connects through relays")
		return nil
	}
	if !m.isRunning.CompareAndSwap(false, true) {
		return nil
	}

	port := m.cfg.port
	if port == 0 {
		port = tcpListenPort(host)
	}
	pc, err := (&net.ListenConfig{}).ListenPacket(m.ctx, "udp4", fmt.Sprintf(":%d", port))
	if err != nil {
		m.isRunning.Store(false)
		return fmt.Errorf("mainline: listen on UDP port %d: %w", port, err)
	}
	conn := &countingConn{PacketConn: pc}

	tr, err := newTracer(m.cfg.traceFile)
	if err != nil {
		_ = pc.Close()
		m.isRunning.Store(false)
		return fmt.Errorf("mainline: open trace file: %w", err)
	}
	tr.local = host.ID().String()

	serverConfig := dht.NewDefaultServerConfig()
	serverConfig.Conn = conn
	serverConfig.Passive = true
	serverConfig.NoSecurity = true
	serverConfig.Logger = alog.Default.WithFilterLevel(alog.Error)
	var bootstrap []string
	for _, hp := range m.cfg.bootstrap {
		if _, _, err := net.SplitHostPort(hp); err == nil {
			bootstrap = append(bootstrap, hp)
		}
	}
	if len(bootstrap) > 0 {
		serverConfig.StartingNodes = func() ([]dht.Addr, error) {
			return dht.ResolveHostPorts(bootstrap)
		}
	}
	server, err := dht.NewServer(serverConfig)
	if err != nil {
		_ = pc.Close()
		_ = tr.close()
		m.isRunning.Store(false)
		return fmt.Errorf("mainline: start DHT server: %w", err)
	}
	if m.cfg.tableFile != "" {
		if added, err := server.AddNodesFromFile(m.cfg.tableFile); err == nil {
			log.Infof("mainline: loaded %d DHT nodes from %s", added, m.cfg.tableFile)
		}
	}

	ctx, cancel := context.WithCancel(m.ctx)
	m.mx.Lock()
	m.cancel, m.server, m.conn, m.host, m.tracer = cancel, server, conn, host, tr
	m.mx.Unlock()

	go server.TableMaintainer()
	go m.runPublisher(ctx)
	go m.runBoard(ctx)
	go m.runMailbox(ctx)

	log.Infof("mainline: started on UDP port %d, network %s", port, m.cfg.network)
	return nil
}

func (m *Mainline) Knock(id warpnet.WarpPeerID) error {
	if m == nil || !m.isRunning.Load() {
		return errNotRunning
	}
	if m.knocked.Contains(id) {
		return errKnockedRecently
	}
	m.knocked.Add(id, struct{}{})

	m.mx.Lock()
	ctx, server, host := m.ctx, m.server, m.host
	m.mx.Unlock()

	deadline := time.Now().Add(lookupTimeout)
	for m.externalNAT() == natUnknown && time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}

	select {
	case m.knocks <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	isReleased := false
	defer func() {
		if !isReleased {
			<-m.knocks
		}
	}()

	pub := publicKeyBytes(warpnet.FromIDToPubKey(id))
	lookupCtx, cancel := context.WithTimeout(ctx, lookupTimeout)
	start := time.Now()
	found := traverse(lookupCtx, server, pub, m.addrSalt())
	cancel()
	if found.value == nil {
		m.trace(traceRow{event: eventRecordFound, remote: id.String(), duration: time.Since(start), result: "not_found"})
		return errValueNotFound
	}
	rec := found.value.records[0]
	recordID, err := rec.verify(time.Now())
	if err != nil {
		return err
	}
	if recordID != id {
		return errWrongRecordPeer
	}
	info := rec.addrInfo(id)
	m.trace(traceRow{
		event: eventRecordFound, remote: id.String(), remoteNAT: rec.NAT,
		duration: time.Since(start), result: "ok", detail: fmt.Sprint(rec.Addrs),
	})

	if len(info.Addrs) > 0 {
		host.Peerstore().AddAddrs(id, info.Addrs, initiatorWindow)
		start = time.Now()
		err := dialDirect(ctx, host, id, directDialTimeout)
		m.trace(traceRow{
			event: eventDirectDial, remote: id.String(), remoteNAT: rec.NAT,
			duration: time.Since(start), result: resultOf(err),
		})
		if err == nil {
			return nil
		}
	}

	start = time.Now()
	err = m.writeKnock(ctx, id)
	m.trace(traceRow{
		event: eventKnockWritten, remote: id.String(), remoteNAT: rec.NAT,
		duration: time.Since(start), result: resultOf(err),
	})
	if err != nil {
		return err
	}
	isReleased = true
	<-m.knocks
	return m.punch(ctx, info, rec.NAT, initiatorWindow)
}

func (m *Mainline) Close() {
	if m == nil || !m.isRunning.Load() {
		return
	}
	m.mx.Lock()
	cancel, server, tr := m.cancel, m.server, m.tracer
	m.mx.Unlock()

	cancel()
	m.saveTable(server)
	m.traceTraffic()
	server.Close()
	if err := tr.close(); err != nil {
		log.Errorf("mainline: close trace file: %v", err)
	}
	m.isRunning.Store(false)
	log.Infoln("mainline: closed")
}

func (m *Mainline) runPublisher(ctx context.Context) {
	for {
		next := republishInterval
		if err := m.publish(ctx); err != nil {
			log.Warnf("mainline: publish: %v", err)
			next = retryInterval
		}
		m.saveTable(m.server)
		m.traceTraffic()
		select {
		case <-ctx.Done():
			return
		case <-time.After(next):
		}
	}
}

func (m *Mainline) publish(ctx context.Context) error {
	m.mx.Lock()
	server, host := m.server, m.host
	m.mx.Unlock()

	if server.NumNodes() < minTableNodes {
		start := time.Now()
		if _, err := server.BootstrapContext(ctx); err != nil {
			log.Debugf("mainline: bootstrap: %v", err)
		}
		deadline := time.Now().Add(lookupTimeout)
		for server.NumNodes() == 0 && time.Now().Before(deadline) {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Second):
			}
		}
		if server.NumNodes() == 0 {
			return errEmptyTable
		}
		log.Infof("mainline: bootstrapped in %s: %d nodes in the table",
			time.Since(start).Round(time.Millisecond), server.NumNodes())
	}

	start := time.Now()
	ext, err := detectExternalAddr(ctx, server, m.conn.LocalAddr().(*net.UDPAddr).Port)
	m.mx.Lock()
	m.external = ext
	m.mx.Unlock()
	m.trace(traceRow{event: eventNATDetected, duration: time.Since(start), result: resultOf(err), detail: ext.ip.String()})
	if err != nil {
		return err
	}

	rec := newPeerRecord(host.ID(), ownAddrs(host, ext), ext.nat, time.Now())
	rec = rec.sign(m.privKey)

	start = time.Now()
	err = put(ctx, server, m.privKey, m.addrSalt(), rec, recordMaxAge)
	m.trace(traceRow{event: eventRecordPublished, duration: time.Since(start), result: resultOf(err), detail: fmt.Sprint(rec.Addrs)})
	if err != nil {
		return err
	}

	start = time.Now()
	err = m.writeBoard(ctx, rec)
	m.trace(traceRow{event: eventBoardWritten, duration: time.Since(start), result: resultOf(err)})
	return err
}

func (m *Mainline) addrSalt() []byte {
	h := sha256.Sum256([]byte(m.cfg.network))
	return fmt.Appendf(nil, "warpnet/addr/%x", h[:16])
}

func (m *Mainline) externalNAT() natType {
	m.mx.Lock()
	defer m.mx.Unlock()
	return m.external.nat
}

func (m *Mainline) trace(r traceRow) {
	m.mx.Lock()
	tr, nat := m.tracer, m.external.nat
	m.mx.Unlock()
	if tr == nil {
		return
	}
	tr.trace(nat, r)
}

func (m *Mainline) traceTraffic() {
	m.mx.Lock()
	conn, server := m.conn, m.server
	m.mx.Unlock()
	if conn == nil || server == nil {
		return
	}
	m.trace(traceRow{
		event:  eventTraffic,
		result: "ok",
		detail: fmt.Sprintf(
			"in_packets=%d in_bytes=%d out_packets=%d out_bytes=%d table_nodes=%d",
			conn.packetsIn.Load(), conn.bytesIn.Load(), conn.packetsOut.Load(), conn.bytesOut.Load(),
			server.NumNodes(),
		),
	})
}

func (m *Mainline) saveTable(server *dht.Server) {
	if m.cfg.tableFile == "" || server == nil {
		return
	}
	nodes := server.Nodes()
	if len(nodes) == 0 {
		return
	}
	tmp := m.cfg.tableFile + ".tmp"
	if err := dht.WriteNodesToFile(nodes, tmp); err != nil {
		log.Warnf("mainline: save DHT table: %v", err)
		return
	}
	if err := os.Rename(tmp, m.cfg.tableFile); err != nil {
		log.Warnf("mainline: save DHT table: %v", err)
	}
}

func (c *countingConn) ReadFrom(b []byte) (int, net.Addr, error) {
	n, addr, err := c.PacketConn.ReadFrom(b)
	if n > 0 {
		c.packetsIn.Add(1)
		c.bytesIn.Add(uint64(n)) //#nosec
	}
	return n, addr, err
}

func (c *countingConn) WriteTo(b []byte, addr net.Addr) (int, error) {
	n, err := c.PacketConn.WriteTo(b, addr)
	if n > 0 {
		c.packetsOut.Add(1)
		c.bytesOut.Add(uint64(n)) //#nosec
	}
	return n, err
}

func tcpListenPort(host warpnet.P2PNode) int {
	for _, a := range host.Network().ListenAddresses() {
		if p, err := a.ValueForProtocol(warpnet.P_TCP); err == nil {
			port, _ := strconv.Atoi(p)
			return port
		}
	}
	return 0
}

func ownAddrs(host warpnet.P2PNode, ext externalAddr) []warpnet.WarpAddress {
	var addrs []warpnet.WarpAddress
	if ext.nat != natUnknown && ext.ip.To4() != nil {
		if a, err := warpnet.NewMultiaddr(fmt.Sprintf("/ip4/%s/tcp/%d", ext.ip, tcpListenPort(host))); err == nil {
			addrs = append(addrs, a)
		}
	}
	for _, a := range host.Addrs() {
		if !warpnet.IsPublicMultiAddress(a) || warpnet.IsRelayMultiaddress(a) {
			continue
		}
		if _, err := a.ValueForProtocol(warpnet.P_IP4); err != nil {
			continue
		}
		isKnown := false
		for _, known := range addrs {
			isKnown = isKnown || known.Equal(a)
		}
		if !isKnown {
			addrs = append(addrs, a)
		}
	}
	return addrs
}

func publicKeyBytes(pub ed25519.PublicKey) (b [32]byte) {
	copy(b[:], pub)
	return b
}

func resultOf(err error) string {
	if err != nil {
		return err.Error()
	}
	return "ok"
}
