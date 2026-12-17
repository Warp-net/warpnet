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

package external

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/csv"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Warp-net/warpnet/core/warpnet"
	btdht "github.com/anacrolix/dht/v2"
	"github.com/anacrolix/dht/v2/bep44"
	k_nearest_nodes "github.com/anacrolix/dht/v2/k-nearest-nodes"
	"github.com/anacrolix/dht/v2/krpc"
	"github.com/anacrolix/dht/v2/traversal"
	"github.com/anacrolix/dht/v2/types"
	alog "github.com/anacrolix/log"
	"github.com/anacrolix/torrent/bencode"
	"github.com/hashicorp/golang-lru/v2/expirable"
	ds "github.com/ipfs/go-datastore"
	"github.com/libp2p/go-libp2p/core/network"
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

const (
	boardSlots         = 32
	boardParallelReads = 8
	boardReadInterval  = 30 * time.Minute
	boardRetryInterval = 5 * time.Minute
	boardEnoughPeers   = 10
)

const (
	knockSlots             = 4
	mailboxPollInterval    = 20 * time.Second
	mailboxRefreshInterval = 10 * time.Minute
	mailboxPollNodes       = 3
)

const (
	initiatorWindow   = 90 * time.Second
	responderWindow   = 60 * time.Second
	punchInterval     = 2 * time.Second
	directDialTimeout = 5 * time.Second
	punchReason       = "mainline-punch"
)

const (
	natUnknown   natType = "unknown"
	natPublic    natType = "public"
	natPreserved natType = "preserved"
	natRemapped  natType = "remapped"
	natSymmetric natType = "symmetric"
)

const (
	natProbeNodes   = 8
	natMinVotes     = 2
	natProbeTimeout = 10 * time.Second
)

const (
	maxRecordAddrs = 2
	recordMaxAge   = 2 * time.Hour
)

const (
	traversalAlpha = 5
	maxValueSize   = 1000
)

const (
	eventNATDetected     traceEvent = "nat_detected"
	eventRecordPublished traceEvent = "record_published"
	eventRecordFound     traceEvent = "record_found"
	eventBoardWritten    traceEvent = "board_written"
	eventBoardRead       traceEvent = "board_read"
	eventKnockWritten    traceEvent = "knock_written"
	eventKnockSeen       traceEvent = "knock_seen"
	eventMailboxPolled   traceEvent = "mailbox_polled"
	eventDirectDial      traceEvent = "direct_dial"
	eventPunchStart      traceEvent = "punch_start"
	eventPunchEnd        traceEvent = "punch_end"
	eventTraffic         traceEvent = "traffic"
)

var (
	tableKey = ds.NewKey("/mainline/nodes")

	errNotRunning      = errors.New("mainline: not running")
	errKnockedRecently = errors.New("mainline: peer was knocked recently")
	errWrongRecordPeer = errors.New("mainline: record belongs to another peer")
	errEmptyTable      = errors.New("mainline: no DHT nodes answered the bootstrap")
)

var errNotEnoughVotes = errors.New("mainline: not enough DHT nodes reported the external address")

var (
	errRecordSignature = errors.New("mainline: record signature is invalid")
	errRecordPeer      = errors.New("mainline: record peer ID is invalid")
	errRecordExpired   = errors.New("mainline: record is expired")
)

var (
	errValueNotFound  = errors.New("mainline: value not found")
	errValueTooLarge  = errors.New("mainline: value is larger than 1000 bytes")
	errValueNotStored = errors.New("mainline: no DHT node stored the value")
)

var traceHeader = []string{
	"time", "event", "local", "remote", "local_nat", "remote_nat", "duration_ms", "result", "detail",
}

type mainlineServer interface {
	AddNode(ni krpc.NodeInfo) error
	BootstrapContext(ctx context.Context) (btdht.TraversalStats, error)
	Close()
	Get(ctx context.Context, addr btdht.Addr, target bep44.Target, seq *int64, rl btdht.QueryRateLimiting) btdht.QueryResult
	Nodes() []krpc.NodeInfo
	NumNodes() int
	Put(ctx context.Context, node btdht.Addr, i bep44.Put, token string, rl btdht.QueryRateLimiting) btdht.QueryResult
	Query(ctx context.Context, addr btdht.Addr, q string, input btdht.QueryInput) btdht.QueryResult
	TableMaintainer()
	TraversalNodeFilter(node types.AddrMaybeId) bool
	TraversalStartingNodes() ([]types.AddrMaybeId, error)
}

type countingPacketConn interface {
	net.PacketConn
	traffic() (packetsIn, bytesIn, packetsOut, bytesOut uint64)
}

type traceWriter interface {
	trace(localNAT natType, r traceRow)
	close() error
}

type Mainline struct {
	ctx       context.Context
	cancel    context.CancelFunc
	cfg       config
	handler   func(warpnet.WarpAddrInfo)
	privKey   ed25519.PrivateKey
	boardKey  ed25519.PrivateKey
	isRunning atomic.Bool

	mx       sync.Mutex
	server   mainlineServer
	conn     countingPacketConn
	host     warpnet.P2PNode
	tracer   traceWriter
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

type peerRecord struct {
	ID    []byte   `bencode:"id,omitempty"`
	Addrs []string `bencode:"a"`
	NAT   natType  `bencode:"n"`
	Time  int64    `bencode:"t"`
	Sig   []byte   `bencode:"s,omitempty"`
}

type tracer struct {
	mx     sync.Mutex
	file   *os.File
	writer *csv.Writer
	local  string
}

type mailboxSlot struct {
	nodes     []storageNode
	refreshed time.Time
	seq       *int64
}

type natType string

type externalAddr struct {
	ip  net.IP
	nat natType
}

type storageNode struct {
	addr  krpc.NodeAddr
	token string
}

type storedRecord struct {
	records []peerRecord
	seq     int64
}

type traversalResult struct {
	value   *storedRecord
	closest []storageNode
}

type traceEvent string

type traceRow struct {
	event     traceEvent
	remote    string
	remoteNAT natType
	duration  time.Duration
	result    string
	detail    string
}

func NewMainline(
	ctx context.Context, handler func(warpnet.WarpAddrInfo), privKey ed25519.PrivateKey, opts ...Option,
) *Mainline {
	var cfg config
	for _, opt := range opts {
		opt(&cfg)
	}
	seed := sha256.Sum256([]byte("warpnet/" + cfg.network + "/board"))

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

func newPeerRecord(id warpnet.WarpPeerID, addrs []warpnet.WarpAddress, nat natType, now time.Time) peerRecord {
	r := peerRecord{ID: []byte(id), NAT: nat, Time: now.UnixMilli(), Addrs: []string{}}
	for _, a := range addrs {
		if len(r.Addrs) == maxRecordAddrs {
			break
		}
		r.Addrs = append(r.Addrs, a.String())
	}
	return r
}

func newTracer(path, local string) (*tracer, error) {
	t := &tracer{local: local}
	if path == "" {
		return t, nil
	}
	f, err := os.OpenFile(filepath.Clean(path), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	t.file, t.writer = f, csv.NewWriter(f)
	if st.Size() == 0 {
		_ = t.writer.Write(traceHeader)
		t.writer.Flush()
	}
	return t, nil
}

func (m *Mainline) Start(host warpnet.P2PNode) error {
	if m == nil || host == nil {
		return nil
	}
	if !m.isRunning.CompareAndSwap(false, true) {
		return nil
	}

	port := tcpListenPort(host)
	pc, err := (&net.ListenConfig{}).ListenPacket(m.ctx, "udp4", fmt.Sprintf(":%d", port))
	if err != nil {
		m.isRunning.Store(false)
		return fmt.Errorf("mainline: listen on UDP port %d: %w", port, err)
	}
	conn := &countingConn{PacketConn: pc}

	tr, err := newTracer(m.cfg.traceFile, host.ID().String())
	if err != nil {
		_ = pc.Close()
		m.isRunning.Store(false)
		return fmt.Errorf("mainline: open trace file: %w", err)
	}

	serverConfig := btdht.NewDefaultServerConfig()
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
		serverConfig.StartingNodes = func() ([]btdht.Addr, error) {
			return btdht.ResolveHostPorts(bootstrap)
		}
	}
	server, err := btdht.NewServer(serverConfig)
	if err != nil {
		_ = pc.Close()
		_ = tr.close()
		m.isRunning.Store(false)
		return fmt.Errorf("mainline: start DHT server: %w", err)
	}
	if m.cfg.table != nil {
		var nodes krpc.CompactIPv6NodeInfo
		if b, err := m.cfg.table.Get(m.ctx, tableKey); err == nil && nodes.UnmarshalBinary(b) == nil {
			added := 0
			for _, n := range nodes {
				if server.AddNode(n) == nil {
					added++
				}
			}
			log.Infof("mainline: loaded %d DHT nodes", added)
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
	packetsIn, bytesIn, packetsOut, bytesOut := conn.traffic()
	m.trace(traceRow{
		event:  eventTraffic,
		result: "ok",
		detail: fmt.Sprintf(
			"in_packets=%d in_bytes=%d out_packets=%d out_bytes=%d table_nodes=%d",
			packetsIn, bytesIn, packetsOut, bytesOut,
			server.NumNodes(),
		),
	})
}

func (m *Mainline) saveTable(server mainlineServer) {
	if m.cfg.table == nil || server == nil {
		return
	}
	nodes := server.Nodes()
	if len(nodes) == 0 {
		return
	}
	b, err := krpc.CompactIPv6NodeInfo(nodes).MarshalBinary()
	if err == nil {
		err = m.cfg.table.Put(context.Background(), tableKey, b)
	}
	if err != nil {
		log.Warnf("mainline: save DHT table: %v", err)
	}
}

func (m *Mainline) runBoard(ctx context.Context) {
	for {
		m.readBoard(ctx)
		m.mx.Lock()
		host := m.host
		m.mx.Unlock()
		direct := 0
		for _, id := range host.Network().Peers() {
			if isDirectlyConnected(host, id) {
				direct++
			}
		}
		next := boardReadInterval
		if direct < boardEnoughPeers {
			next = boardRetryInterval
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(next):
		}
	}
}

func (m *Mainline) writeBoard(ctx context.Context, rec peerRecord) error {
	hour := time.Now().Unix() / int64(time.Hour/time.Second)
	slot := boardSlot(warpnet.WarpPeerID(rec.ID), hour)
	return put(ctx, m.server, m.boardKey, m.boardSalt(hour, slot), rec, recordMaxAge)
}

func (m *Mainline) readBoard(ctx context.Context) int {
	m.mx.Lock()
	server, host := m.server, m.host
	m.mx.Unlock()
	self := host.ID()
	pub := publicKeyBytes(m.boardKey.Public().(ed25519.PublicKey))
	hour := time.Now().Unix() / int64(time.Hour/time.Second)

	var (
		mx    sync.Mutex
		wg    sync.WaitGroup
		peers = make(map[warpnet.WarpPeerID]warpnet.WarpAddrInfo)
		sem   = make(chan struct{}, boardParallelReads)
	)
	start := time.Now()
	for _, h := range []int64{hour, hour - 1} {
		for slot := range boardSlots {
			wg.Go(func() {
				select {
				case sem <- struct{}{}:
				case <-ctx.Done():
					return
				}
				defer func() { <-sem }()

				lookupCtx, cancel := context.WithTimeout(ctx, lookupTimeout)
				found := traverse(lookupCtx, server, pub, m.boardSalt(h, slot))
				cancel()
				if found.value == nil {
					return
				}
				for _, rec := range found.value.records {
					id, err := rec.verify(time.Now())
					if err != nil || id == self {
						continue
					}
					mx.Lock()
					peers[id] = rec.addrInfo(id)
					mx.Unlock()
				}
			})
		}
	}
	wg.Wait()

	m.trace(traceRow{
		event: eventBoardRead, duration: time.Since(start), result: "ok",
		detail: fmt.Sprintf("peers=%d", len(peers)),
	})
	if m.handler != nil {
		for _, info := range peers {
			m.handler(info)
		}
	}
	return len(peers)
}

func (m *Mainline) boardSalt(hour int64, slot int) []byte {
	h := sha256.Sum256([]byte(m.cfg.network))
	return fmt.Appendf(nil, "warpnet/board/%x/%d/%d", h[:16], hour, slot)
}

func (m *Mainline) runMailbox(ctx context.Context) {
	ticker := time.NewTicker(mailboxPollInterval)
	defer ticker.Stop()
	for {
		for _, knock := range m.pollMailbox(ctx) {
			go func() {
				if err := m.answerKnock(ctx, knock); err != nil {
					log.Debugf("mainline: answer knock: %v", err)
				}
			}()
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (m *Mainline) writeKnock(ctx context.Context, to warpnet.WarpPeerID) error {
	m.mx.Lock()
	server, host, ext := m.server, m.host, m.external
	m.mx.Unlock()

	rec := newPeerRecord(host.ID(), ownAddrs(host, ext), ext.nat, time.Now())
	rec = rec.sign(m.privKey)
	slot := int(sha256.Sum256([]byte(host.ID()))[0]) % knockSlots
	return put(ctx, server, m.boardKey, m.knockSalt(to, slot), rec, initiatorWindow)
}

func (m *Mainline) pollMailbox(ctx context.Context) []peerRecord {
	m.mx.Lock()
	server, host := m.server, m.host
	m.mx.Unlock()
	if server.NumNodes() < minTableNodes {
		return nil
	}
	self := host.ID()
	pub := publicKeyBytes(m.boardKey.Public().(ed25519.PublicKey))

	var knocks []peerRecord
	for slot := range knockSlots {
		salt := m.knockSalt(self, slot)
		m.mx.Lock()
		st := m.mailbox[slot]
		m.mx.Unlock()

		var (
			value storedRecord
			ok    bool
		)
		if len(st.nodes) == 0 || time.Since(st.refreshed) > mailboxRefreshInterval {
			lookupCtx, cancel := context.WithTimeout(ctx, lookupTimeout)
			found := traverse(lookupCtx, server, pub, salt)
			cancel()
			st.nodes = found.closest[:min(len(found.closest), mailboxPollNodes)]
			if len(st.nodes) == mailboxPollNodes {
				st.refreshed = time.Now()
			}
			if found.value != nil {
				value, ok = *found.value, true
			}
		} else {
			value, ok = getFrom(ctx, server, st.nodes, pub, salt, st.seq)
		}
		if ok {
			st.seq = &value.seq
			knocks = append(knocks, value.records...)
		}
		m.mx.Lock()
		m.mailbox[slot] = st
		m.mx.Unlock()
	}
	return knocks
}

func (m *Mainline) answerKnock(ctx context.Context, knock peerRecord) error {
	id, err := knock.verify(time.Now())
	if err != nil {
		return err
	}
	knockedAt := time.UnixMilli(knock.Time)
	if time.Since(knockedAt) > initiatorWindow {
		return nil
	}
	key := id.String() + "/" + strconv.FormatInt(knock.Time, 10)
	if m.seen.Contains(key) {
		return nil
	}
	m.seen.Add(key, struct{}{})

	info := knock.addrInfo(id)
	m.trace(traceRow{
		event: eventKnockSeen, remote: id.String(), remoteNAT: knock.NAT,
		duration: time.Since(knockedAt), result: "ok", detail: fmt.Sprint(knock.Addrs),
	})
	m.mx.Lock()
	host := m.host
	m.mx.Unlock()
	host.Peerstore().AddAddrs(id, info.Addrs, responderWindow)
	return m.punch(ctx, info, knock.NAT, responderWindow)
}

func (m *Mainline) knockSalt(to warpnet.WarpPeerID, slot int) []byte {
	h := sha256.Sum256([]byte(m.cfg.network + "/" + string(to)))
	return fmt.Appendf(nil, "warpnet/knock/%x/%d", h[:20], slot)
}

func (m *Mainline) punch(ctx context.Context, info warpnet.WarpAddrInfo, remoteNAT natType, window time.Duration) error {
	m.mx.Lock()
	host := m.host
	m.mx.Unlock()

	m.trace(traceRow{event: eventPunchStart, remote: info.ID.String(), remoteNAT: remoteNAT, result: "ok", detail: fmt.Sprint(info.Addrs)})
	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, window)
	defer cancel()

	isClient := host.ID() < info.ID
	attempts := 0
	var lastErr error
	for {
		if isDirectlyConnected(host, info.ID) {
			m.trace(traceRow{
				event: eventPunchEnd, remote: info.ID.String(), remoteNAT: remoteNAT,
				duration: time.Since(start), result: "ok", detail: fmt.Sprintf("attempts=%d", attempts),
			})
			return nil
		}
		attemptStart := time.Now()
		if len(info.Addrs) > 0 {
			attempts++
			dialCtx := network.WithForceDirectDial(ctx, punchReason)
			if attempts%2 == 1 {
				dialCtx = network.WithSimultaneousConnect(dialCtx, isClient, punchReason)
			}
			dialCtx = network.WithDialPeerTimeout(dialCtx, punchInterval)
			_, lastErr = host.Network().DialPeer(dialCtx, info.ID)
		}
		select {
		case <-ctx.Done():
			m.trace(traceRow{
				event: eventPunchEnd, remote: info.ID.String(), remoteNAT: remoteNAT,
				duration: time.Since(start), result: "failed", detail: fmt.Sprintf("attempts=%d last=%v", attempts, lastErr),
			})
			return fmt.Errorf("mainline: punch %s: %w", info.ID, ctx.Err())
		case <-time.After(punchInterval - time.Since(attemptStart)):
		}
	}
}

func (c *countingConn) traffic() (packetsIn, bytesIn, packetsOut, bytesOut uint64) {
	return c.packetsIn.Load(), c.bytesIn.Load(), c.packetsOut.Load(), c.bytesOut.Load()
}

func (r peerRecord) sign(key ed25519.PrivateKey) peerRecord {
	r.Sig = nil
	r.Sig = ed25519.Sign(key, bencode.MustMarshal(r))
	return r
}

func (r peerRecord) verify(now time.Time) (warpnet.WarpPeerID, error) {
	id := warpnet.FromBytesToPeerID(r.ID)
	if id == "" {
		return "", errRecordPeer
	}
	pub := warpnet.FromIDToPubKey(id)
	if len(pub) != ed25519.PublicKeySize {
		return "", errRecordPeer
	}
	sig := r.Sig
	r.Sig = nil
	if !ed25519.Verify(pub, bencode.MustMarshal(r), sig) {
		return "", errRecordSignature
	}
	if now.Sub(time.UnixMilli(r.Time)) > recordMaxAge {
		return "", errRecordExpired
	}
	return id, nil
}

func (r peerRecord) addrInfo(id warpnet.WarpPeerID) warpnet.WarpAddrInfo {
	info := warpnet.WarpAddrInfo{ID: id}
	for _, s := range r.Addrs {
		a, err := warpnet.NewMultiaddr(s)
		if err != nil {
			continue
		}
		info.Addrs = append(info.Addrs, a)
	}
	return info
}

func (t *tracer) trace(localNAT natType, r traceRow) {
	if r.remote == "" {
		log.Infof("mainline: %s: %s, took %s %s", r.event, r.result, r.duration.Round(time.Millisecond), r.detail)
	} else {
		log.Infof(
			"mainline: %s: %s, peer %s (%s), took %s %s",
			r.event, r.result, r.remote, r.remoteNAT, r.duration.Round(time.Millisecond), r.detail,
		)
	}
	t.mx.Lock()
	defer t.mx.Unlock()
	if t.writer == nil {
		return
	}
	_ = t.writer.Write([]string{
		time.Now().UTC().Format(time.RFC3339Nano), string(r.event), t.local, r.remote,
		string(localNAT), string(r.remoteNAT), strconv.FormatInt(r.duration.Milliseconds(), 10), r.result, r.detail,
	})
	t.writer.Flush()
}

func (t *tracer) close() error {
	t.mx.Lock()
	defer t.mx.Unlock()
	if t.file == nil {
		return nil
	}
	t.writer.Flush()
	err := t.file.Close()
	t.file, t.writer = nil, nil
	return err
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

func boardSlot(id warpnet.WarpPeerID, hour int64) int {
	h := sha256.Sum256(append([]byte(id), strconv.FormatInt(hour, 10)...))
	return int(h[0]) % boardSlots
}

func dialDirect(ctx context.Context, host warpnet.P2PNode, id warpnet.WarpPeerID, timeout time.Duration) error {
	ctx = network.WithForceDirectDial(ctx, punchReason)
	ctx = network.WithDialPeerTimeout(ctx, timeout)
	_, err := host.Network().DialPeer(ctx, id)
	return err
}

func detectExternalAddr(ctx context.Context, s mainlineServer, localPort int) (externalAddr, error) {
	ctx, cancel := context.WithTimeout(ctx, natProbeTimeout)
	defer cancel()

	targets := make([]krpc.NodeAddr, 0, natProbeNodes)
	for _, n := range s.Nodes() {
		if len(targets) == natProbeNodes {
			break
		}
		targets = append(targets, n.Addr)
	}

	var (
		mx    sync.Mutex
		wg    sync.WaitGroup
		votes = make(map[string][]int)
	)
	for _, t := range targets {
		wg.Go(func() {
			res := s.Query(ctx, btdht.NewAddr(t.UDP()), "ping", btdht.QueryInput{NumTries: 2})
			if res.ToError() != nil || res.Reply.IP.Port == 0 || res.Reply.IP.IP == nil {
				return
			}
			mx.Lock()
			ip := res.Reply.IP.IP.String()
			votes[ip] = append(votes[ip], res.Reply.IP.Port)
			mx.Unlock()
		})
	}
	wg.Wait()

	var (
		bestIP    string
		bestPorts []int
	)
	for ip, ports := range votes {
		if len(ports) > len(bestPorts) {
			bestIP, bestPorts = ip, ports
		}
	}
	if len(bestPorts) < natMinVotes {
		return externalAddr{nat: natUnknown}, errNotEnoughVotes
	}

	ext := externalAddr{ip: net.ParseIP(bestIP), nat: natPreserved}
	for _, p := range bestPorts {
		if p != bestPorts[0] {
			ext.nat = natSymmetric
			return ext, nil
		}
	}
	if bestPorts[0] != localPort {
		ext.nat = natRemapped
		return ext, nil
	}
	ifaceAddrs, err := net.InterfaceAddrs()
	if err != nil {
		return ext, nil
	}
	for _, a := range ifaceAddrs {
		if ipNet, ok := a.(*net.IPNet); ok && ipNet.IP.Equal(ext.ip) {
			ext.nat = natPublic
		}
	}
	return ext, nil
}

func traverse(ctx context.Context, s mainlineServer, pub [32]byte, salt []byte) traversalResult {
	target := bep44.MakeMutableTarget(pub, salt)

	var (
		mx  sync.Mutex
		res traversalResult
	)
	op := traversal.Start(traversal.OperationInput{
		Alpha:  traversalAlpha,
		Target: target,
		DoQuery: func(ctx context.Context, addr krpc.NodeAddr) traversal.QueryResult {
			reply := s.Get(ctx, btdht.NewAddr(addr.UDP()), target, nil, btdht.QueryRateLimiting{WaitOnRetries: true})
			if v, ok := decodeValue(reply, pub, salt); ok {
				mx.Lock()
				if res.value == nil || v.seq > res.value.seq {
					res.value = &v
				}
				mx.Unlock()
			}
			tqr := reply.TraversalQueryResult(addr)
			tqr.ClosestData, _ = tqr.ClosestData.(string)
			if tqr.ClosestData == nil {
				tqr.ResponseFrom = nil
			}
			return tqr
		},
		NodeFilter: s.TraversalNodeFilter,
	})
	nodes, err := s.TraversalStartingNodes()
	if err == nil {
		op.AddNodes(nodes)
	}
	select {
	case <-op.Stalled():
	case <-ctx.Done():
	}
	op.Stop()
	<-op.Stopped()

	op.Closest().Range(func(elem k_nearest_nodes.Elem) {
		token, _ := elem.Data.(string)
		res.closest = append(res.closest, storageNode{addr: elem.Addr.ToNodeAddr(), token: token})
	})
	return res
}

func getFrom(ctx context.Context, s mainlineServer, nodes []storageNode, pub [32]byte, salt []byte, seq *int64) (storedRecord, bool) {
	target := bep44.MakeMutableTarget(pub, salt)

	var (
		mx    sync.Mutex
		wg    sync.WaitGroup
		best  storedRecord
		found bool
	)
	for _, n := range nodes {
		wg.Go(func() {
			reply := s.Get(ctx, btdht.NewAddr(n.addr.UDP()), target, seq, btdht.QueryRateLimiting{WaitOnRetries: true})
			v, ok := decodeValue(reply, pub, salt)
			if !ok {
				return
			}
			mx.Lock()
			if !found || v.seq > best.seq {
				best, found = v, true
			}
			mx.Unlock()
		})
	}
	wg.Wait()
	return best, found
}

func put(ctx context.Context, s mainlineServer, key ed25519.PrivateKey, salt []byte, rec peerRecord, maxAge time.Duration) error {
	var pub [32]byte
	copy(pub[:], key.Public().(ed25519.PublicKey))

	found := traverse(ctx, s, pub, salt)
	merged, err := mergeRecords(found.value, rec, maxAge)
	if err != nil {
		return err
	}
	if err := store(ctx, s, key, salt, found.closest, merged); err != nil {
		return err
	}
	check, ok := getFrom(ctx, s, found.closest, pub, salt, nil)
	if !ok || hasRecord(check.records, rec) {
		return nil
	}
	merged, err = mergeRecords(&check, rec, maxAge)
	if err != nil {
		return err
	}
	return store(ctx, s, key, salt, found.closest, merged)
}

func store(ctx context.Context, s mainlineServer, key ed25519.PrivateKey, salt []byte, nodes []storageNode, v storedRecord) error {
	var pub [32]byte
	copy(pub[:], key.Public().(ed25519.PublicKey))
	item := bep44.Put{V: v.records, K: &pub, Salt: salt, Seq: v.seq}
	item.Sign(key)

	var (
		wg     sync.WaitGroup
		mx     sync.Mutex
		stored int
	)
	for _, n := range nodes {
		wg.Go(func() {
			if s.Put(ctx, btdht.NewAddr(n.addr.UDP()), item, n.token, btdht.QueryRateLimiting{WaitOnRetries: true}).ToError() != nil {
				return
			}
			mx.Lock()
			stored++
			mx.Unlock()
		})
	}
	wg.Wait()
	if stored == 0 {
		return errValueNotStored
	}
	return nil
}

func mergeRecords(prev *storedRecord, rec peerRecord, maxAge time.Duration) (storedRecord, error) {
	now := time.Now()
	merged := storedRecord{records: []peerRecord{rec}, seq: now.UnixMilli()}
	if len(bencode.MustMarshal(merged.records)) > maxValueSize {
		return storedRecord{}, errValueTooLarge
	}
	if prev == nil {
		return merged, nil
	}
	merged.seq = max(merged.seq, prev.seq+1)

	older := make([]peerRecord, 0, len(prev.records))
	for _, r := range prev.records {
		isExpired := now.Sub(time.UnixMilli(r.Time)) > maxAge
		if string(r.ID) != string(rec.ID) && !isExpired {
			older = append(older, r)
		}
	}
	sort.Slice(older, func(i, j int) bool { return older[i].Time > older[j].Time })
	for _, r := range older {
		merged.records = append(merged.records, r)
		if len(bencode.MustMarshal(merged.records)) > maxValueSize {
			merged.records = merged.records[:len(merged.records)-1]
			break
		}
	}
	return merged, nil
}

func hasRecord(records []peerRecord, rec peerRecord) bool {
	for _, r := range records {
		if string(r.ID) == string(rec.ID) && r.Time == rec.Time {
			return true
		}
	}
	return false
}

func decodeValue(reply btdht.QueryResult, pub [32]byte, salt []byte) (storedRecord, bool) {
	r := reply.Reply.R
	if reply.ToError() != nil || r == nil || r.Seq == nil || len(r.V) == 0 || r.K != pub {
		return storedRecord{}, false
	}
	if !bep44.Verify(pub[:], salt, *r.Seq, r.V, r.Sig[:]) {
		return storedRecord{}, false
	}
	var records []peerRecord
	if err := bencode.Unmarshal(r.V, &records); err != nil || len(records) == 0 {
		return storedRecord{}, false
	}
	return storedRecord{records: records, seq: *r.Seq}, true
}

func isDirectlyConnected(host warpnet.P2PNode, id warpnet.WarpPeerID) bool {
	for _, c := range host.Network().ConnsToPeer(id) {
		if !c.Stat().Limited && !warpnet.IsRelayMultiaddress(c.RemoteMultiaddr()) {
			return true
		}
	}
	return false
}
