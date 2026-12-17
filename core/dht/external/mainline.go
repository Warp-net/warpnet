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
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	btdht "github.com/anacrolix/dht/v2"
	"github.com/anacrolix/dht/v2/bep44"
	k_nearest_nodes "github.com/anacrolix/dht/v2/k-nearest-nodes"
	"github.com/anacrolix/dht/v2/krpc"
	"github.com/anacrolix/dht/v2/traversal"
	"github.com/anacrolix/dht/v2/types"
	alog "github.com/anacrolix/log"
	"github.com/anacrolix/torrent/bencode"
	"github.com/hashicorp/golang-lru/v2/expirable"
	log "github.com/sirupsen/logrus"
)

const (
	republishInterval      = 30 * time.Minute
	retryInterval          = time.Minute
	lookupTimeout          = 30 * time.Second
	minTableNodes          = 8
	knockedCapacity        = 1024
	knockRetryAfter        = 10 * time.Minute
	knockTTL               = 90 * time.Second
	lookupParallel         = 4
	boardSlots             = 32
	boardParallelReads     = 8
	knockSlots             = 4
	mailboxRefreshInterval = 10 * time.Minute
	mailboxPollNodes       = 3
	natProbeNodes          = 8
	natMinVotes            = 2
	natProbeTimeout        = 10 * time.Second
	traversalAlpha         = 5
	maxValueSize           = 1000

	errNotRunning      = mainlineError("not running")
	errKnockedRecently = mainlineError("peer was knocked recently")
	errWrongRecordPeer = mainlineError("record belongs to another peer")
	errEmptyTable      = mainlineError("no DHT nodes answered the bootstrap")
	errNotEnoughVotes  = mainlineError("not enough DHT nodes reported the external address")
	errValueNotFound   = mainlineError("value not found")
	errValueTooLarge   = mainlineError("value is larger than 1000 bytes")
	errValueNotStored  = mainlineError("no DHT node stored the value")
)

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

type mainline struct {
	ctx       context.Context
	cancel    context.CancelFunc
	cfg       config
	privKey   ed25519.PrivateKey
	pubKey    ed25519.PublicKey
	boardKey  ed25519.PrivateKey
	isRunning atomic.Bool

	mx       sync.Mutex
	server   mainlineServer
	conn     countingPacketConn
	external externalAddr
	mailbox  [knockSlots]mailboxSlot
	knocked  *expirable.LRU[string, struct{}]
	seen     *expirable.LRU[string, struct{}]
	lookups  chan struct{}
}

type countingConn struct {
	net.PacketConn

	packetsIn, bytesIn   atomic.Uint64
	packetsOut, bytesOut atomic.Uint64
}

func NewMainline(ctx context.Context, privKey ed25519.PrivateKey, opts ...Option) *mainline {
	var cfg config
	for _, opt := range opts {
		opt(&cfg)
	}
	seed := sha256.Sum256([]byte("warpnet/" + cfg.network + "/board"))

	return &mainline{
		ctx:      ctx,
		cfg:      cfg,
		privKey:  privKey,
		pubKey:   privKey.Public().(ed25519.PublicKey),
		boardKey: ed25519.NewKeyFromSeed(seed[:]),
		external: externalAddr{nat: natUnknown},
		knocked:  expirable.NewLRU[string, struct{}](knockedCapacity, nil, knockRetryAfter),
		seen:     expirable.NewLRU[string, struct{}](knockedCapacity, nil, recordMaxAge),
		lookups:  make(chan struct{}, lookupParallel),
	}
}

func (m *mainline) Start() error {
	if m == nil || !m.isRunning.CompareAndSwap(false, true) {
		return nil
	}

	pc, err := (&net.ListenConfig{}).ListenPacket(m.ctx, "udp4", fmt.Sprintf(":%d", m.cfg.port))
	if err != nil {
		m.isRunning.Store(false)
		return fmt.Errorf("mainline: listen on UDP port %d: %w", m.cfg.port, err)
	}
	conn := &countingConn{PacketConn: pc}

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
		m.isRunning.Store(false)
		return fmt.Errorf("mainline: start DHT server: %w", err)
	}
	var nodes krpc.CompactIPv6NodeInfo
	if len(m.cfg.nodes) > 0 && nodes.UnmarshalBinary(m.cfg.nodes) == nil {
		added := 0
		for _, n := range nodes {
			if server.AddNode(n) == nil {
				added++
			}
		}
		log.Infof("mainline: loaded %d DHT nodes", added)
	}

	ctx, cancel := context.WithCancel(m.ctx)
	m.mx.Lock()
	m.cancel, m.server, m.conn = cancel, server, conn
	m.mx.Unlock()

	go server.TableMaintainer()
	go m.runPublisher(ctx)

	log.Infof("mainline: started on UDP port %d, network %s", m.cfg.port, m.cfg.network)
	return nil
}

func (m *mainline) FindPeer(ctx context.Context, key ed25519.PublicKey) (Peer, error) {
	if m == nil || !m.isRunning.Load() {
		return Peer{}, errNotRunning
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(m.ctx, cancel)()

	select {
	case m.lookups <- struct{}{}:
	case <-ctx.Done():
		return Peer{}, ctx.Err()
	}
	defer func() { <-m.lookups }()

	m.mx.Lock()
	server := m.server
	m.mx.Unlock()

	lookupCtx, lookupCancel := context.WithTimeout(ctx, lookupTimeout)
	start := time.Now()
	found := traverse(lookupCtx, server, publicKeyBytes(key), m.addrSalt())
	lookupCancel()
	if found.value == nil {
		m.trace(traceRow{event: eventRecordFound, remote: keyString(key), duration: time.Since(start), result: "not_found"})
		return Peer{}, errValueNotFound
	}
	rec := found.value.records[0]
	if err := rec.verify(time.Now()); err != nil {
		return Peer{}, err
	}
	if !bytes.Equal(rec.Key, key) {
		return Peer{}, errWrongRecordPeer
	}
	m.trace(traceRow{
		event: eventRecordFound, remote: keyString(key), remoteNAT: rec.NAT,
		duration: time.Since(start), result: "ok", detail: fmt.Sprint(rec.Addrs),
	})
	return rec.peer(), nil
}

func (m *mainline) Knock(ctx context.Context, key ed25519.PublicKey) error {
	if m == nil || !m.isRunning.Load() {
		return errNotRunning
	}
	knockedKey := string(key)
	if m.knocked.Contains(knockedKey) {
		return errKnockedRecently
	}
	m.knocked.Add(knockedKey, struct{}{})

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(m.ctx, cancel)()

	deadline := time.Now().Add(lookupTimeout)
	for m.externalNAT() == natUnknown && time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}

	select {
	case m.lookups <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-m.lookups }()

	start := time.Now()
	err := m.writeKnock(ctx, key)
	m.trace(traceRow{event: eventKnockWritten, remote: keyString(key), duration: time.Since(start), result: resultOf(err)})
	return err
}

func (m *mainline) Knocks(ctx context.Context) []Peer {
	if m == nil || !m.isRunning.Load() {
		return nil
	}
	var peers []Peer
	for _, knock := range m.pollMailbox(ctx) {
		if err := knock.verify(time.Now()); err != nil {
			continue
		}
		knockedAt := time.UnixMilli(knock.Time)
		if time.Since(knockedAt) > knockTTL {
			continue
		}
		seenKey := string(knock.Key) + "/" + strconv.FormatInt(knock.Time, 10)
		if m.seen.Contains(seenKey) {
			continue
		}
		m.seen.Add(seenKey, struct{}{})
		m.trace(traceRow{
			event: eventKnockSeen, remote: keyString(knock.Key), remoteNAT: knock.NAT,
			duration: time.Since(knockedAt), result: "ok", detail: fmt.Sprint(knock.Addrs),
		})
		peers = append(peers, knock.peer())
	}
	return peers
}

func (m *mainline) FindPeers(ctx context.Context) []Peer {
	if m == nil || !m.isRunning.Load() {
		return nil
	}
	m.mx.Lock()
	server := m.server
	m.mx.Unlock()
	pub := publicKeyBytes(m.boardKey.Public().(ed25519.PublicKey))
	hour := time.Now().Unix() / int64(time.Hour/time.Second)

	var (
		mx    sync.Mutex
		wg    sync.WaitGroup
		peers = make(map[string]Peer)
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
					if rec.verify(time.Now()) != nil || bytes.Equal(rec.Key, m.pubKey) {
						continue
					}
					mx.Lock()
					peers[string(rec.Key)] = rec.peer()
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
	found := make([]Peer, 0, len(peers))
	for _, p := range peers {
		found = append(found, p)
	}
	return found
}

func (m *mainline) Nodes() []byte {
	if m == nil || !m.isRunning.Load() {
		return nil
	}
	m.mx.Lock()
	server := m.server
	m.mx.Unlock()
	nodes := server.Nodes()
	if len(nodes) == 0 {
		return nil
	}
	b, err := krpc.CompactIPv6NodeInfo(nodes).MarshalBinary()
	if err != nil {
		log.Warnf("mainline: marshal DHT nodes: %v", err)
		return nil
	}
	return b
}

func (m *mainline) Close() {
	if m == nil || !m.isRunning.Load() {
		return
	}
	m.mx.Lock()
	cancel, server := m.cancel, m.server
	m.mx.Unlock()

	cancel()
	m.traceTraffic()
	server.Close()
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

func (m *mainline) runPublisher(ctx context.Context) {
	for {
		next := republishInterval
		if err := m.publish(ctx); err != nil {
			log.Warnf("mainline: publish: %v", err)
			next = retryInterval
		}
		m.traceTraffic()
		select {
		case <-ctx.Done():
			return
		case <-time.After(next):
		}
	}
}

func (m *mainline) publish(ctx context.Context) error {
	m.mx.Lock()
	server := m.server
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

	rec := newPeerRecord(m.pubKey, m.ownAddrs(ext), ext.nat, time.Now()).sign(m.privKey)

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

func (m *mainline) ownAddrs(ext externalAddr) []string {
	if m.cfg.addrs == nil {
		return []string{}
	}
	var ip net.IP
	if ext.nat != natUnknown {
		ip = ext.ip
	}
	return m.cfg.addrs(ip)
}

func (m *mainline) addrSalt() []byte {
	h := sha256.Sum256([]byte(m.cfg.network))
	return fmt.Appendf(nil, "warpnet/addr/%x", h[:16])
}

func (m *mainline) externalNAT() natType {
	m.mx.Lock()
	defer m.mx.Unlock()
	return m.external.nat
}

func (m *mainline) trace(r traceRow) {
	nat := m.externalNAT()
	if r.remote == "" {
		log.Infof("mainline: %s: %s, nat %s, took %s %s", r.event, r.result, nat, r.duration.Round(time.Millisecond), r.detail)
		return
	}
	log.Infof(
		"mainline: %s: %s, nat %s, peer %s (%s), took %s %s",
		r.event, r.result, nat, r.remote, r.remoteNAT, r.duration.Round(time.Millisecond), r.detail,
	)
}

func (m *mainline) traceTraffic() {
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
			packetsIn, bytesIn, packetsOut, bytesOut, server.NumNodes(),
		),
	})
}

func (m *mainline) writeBoard(ctx context.Context, rec peerRecord) error {
	hour := time.Now().Unix() / int64(time.Hour/time.Second)
	slot := boardSlot(rec.Key, hour)
	return put(ctx, m.server, m.boardKey, m.boardSalt(hour, slot), rec, recordMaxAge)
}

func (m *mainline) boardSalt(hour int64, slot int) []byte {
	h := sha256.Sum256([]byte(m.cfg.network))
	return fmt.Appendf(nil, "warpnet/board/%x/%d/%d", h[:16], hour, slot)
}

func (m *mainline) writeKnock(ctx context.Context, to ed25519.PublicKey) error {
	m.mx.Lock()
	server, ext := m.server, m.external
	m.mx.Unlock()

	rec := newPeerRecord(m.pubKey, m.ownAddrs(ext), ext.nat, time.Now()).sign(m.privKey)
	slot := int(sha256.Sum256(m.pubKey)[0]) % knockSlots
	return put(ctx, server, m.boardKey, m.knockSalt(to, slot), rec, knockTTL)
}

func (m *mainline) pollMailbox(ctx context.Context) []peerRecord {
	m.mx.Lock()
	server := m.server
	m.mx.Unlock()
	if server.NumNodes() < minTableNodes {
		return nil
	}
	pub := publicKeyBytes(m.boardKey.Public().(ed25519.PublicKey))

	var knocks []peerRecord
	for slot := range knockSlots {
		salt := m.knockSalt(m.pubKey, slot)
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

func (m *mainline) knockSalt(to ed25519.PublicKey, slot int) []byte {
	h := sha256.Sum256(append([]byte(m.cfg.network+"/"), to...))
	return fmt.Appendf(nil, "warpnet/knock/%x/%d", h[:20], slot)
}

func (c *countingConn) traffic() (packetsIn, bytesIn, packetsOut, bytesOut uint64) {
	return c.packetsIn.Load(), c.bytesIn.Load(), c.packetsOut.Load(), c.bytesOut.Load()
}

func publicKeyBytes(pub ed25519.PublicKey) (b [32]byte) {
	copy(b[:], pub)
	return b
}

func keyString(key []byte) string {
	return hex.EncodeToString(key[:min(len(key), 8)])
}

func resultOf(err error) string {
	if err != nil {
		return err.Error()
	}
	return "ok"
}

func boardSlot(key []byte, hour int64) int {
	h := sha256.Sum256(append(bytes.Clone(key), strconv.FormatInt(hour, 10)...))
	return int(h[0]) % boardSlots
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
		if string(r.Key) != string(rec.Key) && !isExpired {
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
		if string(r.Key) == string(rec.Key) && r.Time == rec.Time {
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
