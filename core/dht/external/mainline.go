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
	"fmt"
	"net"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	btdht "github.com/anacrolix/dht/v2"
	"github.com/anacrolix/dht/v2/bep44"
	"github.com/anacrolix/dht/v2/krpc"
	"github.com/anacrolix/dht/v2/types"
	alog "github.com/anacrolix/log"
	"github.com/hashicorp/golang-lru/v2/expirable"
	log "github.com/sirupsen/logrus"
	"golang.org/x/sync/singleflight"
)

const (
	republishInterval      = 30 * time.Minute
	retryInterval          = time.Minute
	lookupTimeout          = 30 * time.Second
	minTableNodes          = 8
	minBootstrapNodes      = 2
	knockedCapacity        = 1024
	knockRetryAfter        = 10 * time.Minute
	knockTTL               = 90 * time.Second
	notFoundTTL            = 2 * time.Minute
	lookupParallel         = 4
	boardSlots             = 32
	boardParallelReads     = 8
	knockSlots             = 4
	mailboxRefreshInterval = 10 * time.Minute
	mailboxPollNodes       = 3

	errNotRunning      = mainlineError("not running")
	errKnockedRecently = mainlineError("peer was knocked recently")
	errWrongRecordPeer = mainlineError("record belongs to another peer")
	errEmptyTable      = mainlineError("no DHT nodes answered the bootstrap")
	errValueNotFound   = mainlineError("value not found")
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
	notFound *expirable.LRU[string, struct{}]
	flights  singleflight.Group
	lookups  chan struct{}
	// knocking holds a channel per knock that has not reached ready yet
	knocking sync.Map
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
		notFound: expirable.NewLRU[string, struct{}](knockedCapacity, nil, notFoundTTL),
		lookups:  make(chan struct{}, lookupParallel),
	}
}

func (m *mainline) Start() error {
	if m == nil {
		return nil
	}
	m.mx.Lock()
	defer m.mx.Unlock()
	if m.isRunning.Load() {
		return nil
	}

	pc, err := (&net.ListenConfig{}).ListenPacket(m.ctx, "udp4", ":0")
	if err != nil {
		return fmt.Errorf("mainline: listen on UDP: %w", err)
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
	m.cancel, m.server, m.conn = cancel, server, conn
	m.isRunning.Store(true)

	go server.TableMaintainer()
	go m.runPublisher(ctx)

	log.Infof("mainline: started on UDP %s, network %s", conn.LocalAddr(), m.cfg.network)
	return nil
}

func (m *mainline) FindPeer(ctx context.Context, key ed25519.PublicKey) (Peer, error) {
	if m == nil || !m.isRunning.Load() {
		return Peer{}, errNotRunning
	}
	lookupKey := string(key)
	if m.notFound.Contains(lookupKey) {
		return Peer{}, errValueNotFound
	}
	flight := m.flights.DoChan(lookupKey, func() (any, error) {
		select {
		case m.lookups <- struct{}{}:
		case <-m.ctx.Done():
			return Peer{}, m.ctx.Err()
		}
		defer func() { <-m.lookups }()

		m.mx.Lock()
		server := m.server
		m.mx.Unlock()

		lookupCtx, lookupCancel := context.WithTimeout(m.ctx, lookupTimeout)
		found := traverse(lookupCtx, server, publicKeyBytes(key), m.addrSalt())
		lookupCancel()
		if found.value == nil {
			m.notFound.Add(lookupKey, struct{}{})
			return Peer{}, errValueNotFound
		}
		rec := found.value.records[0]
		if err := rec.verify(time.Now()); err != nil {
			return Peer{}, err
		}
		if !bytes.Equal(rec.Key, key) {
			return Peer{}, errWrongRecordPeer
		}
		return rec.peer(m.externalNAT()), nil
	})

	select {
	case res := <-flight:
		p, _ := res.Val.(Peer)
		return p, res.Err
	case <-ctx.Done():
		return Peer{}, ctx.Err()
	}
}

// Knock writes our record into the mailbox of key. ready runs once, as soon as
// our side may dial: after the forecast of our next mapping, before the write.
func (m *mainline) Knock(ctx context.Context, key ed25519.PublicKey, ready func()) error {
	var once sync.Once
	readyOnce := func() {
		if ready != nil {
			once.Do(ready)
		}
	}
	defer readyOnce()
	if m == nil || !m.isRunning.Load() {
		return errNotRunning
	}
	knockedKey := string(key)
	if m.knocked.Contains(knockedKey) {
		// the punch of a knock in flight waits for its forecast
		if pending, ok := m.knocking.Load(knockedKey); ok {
			select {
			case <-pending.(chan struct{}):
			case <-ctx.Done():
			}
		}
		return errKnockedRecently
	}
	m.knocked.Add(knockedKey, struct{}{})
	pending := make(chan struct{})
	m.knocking.Store(knockedKey, pending)
	released := sync.OnceFunc(func() {
		m.knocking.Delete(knockedKey)
		close(pending)
	})
	defer released()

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

	predicted := m.predictAddrs(ctx)
	readyOnce()
	released()

	select {
	case m.lookups <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-m.lookups }()

	return m.writeKnock(ctx, key, predicted)
}

func (m *mainline) predictAddrs(ctx context.Context) []string {
	if m.cfg.predict == nil || m.externalNAT() != natSymmetric {
		return nil
	}
	m.mx.Lock()
	server := m.server
	m.mx.Unlock()
	var nodes []string
	for _, n := range server.Nodes() {
		if n.Addr.IP.To4() != nil {
			nodes = append(nodes, n.Addr.String())
		}
	}
	return m.cfg.predict(ctx, nodes)
}

func (m *mainline) Knocks(ctx context.Context) []Peer {
	if m == nil || !m.isRunning.Load() {
		return nil
	}
	var peers []Peer
	knockBack := m.cfg.predict != nil && m.externalNAT() == natSymmetric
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
		p := knock.peer(m.externalNAT())
		p.KnockBack = knockBack
		peers = append(peers, p)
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
					peers[string(rec.Key)] = rec.peer(m.externalNAT())
					mx.Unlock()
				}
			})
		}
	}
	wg.Wait()

	log.Debugf("mainline: read %d peers from the board in %s", len(peers), time.Since(start).Round(time.Millisecond))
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
	m.writeTrafficLog()
	server.Close()
	m.isRunning.Store(false)
	log.Infoln("mainline: closed")
}

func (m *mainline) runPublisher(ctx context.Context) {
	for {
		next := republishInterval
		if err := m.publish(ctx); err != nil {
			log.Warnf("mainline: publish: %v", err)
			next = retryInterval
		}
		m.writeTrafficLog()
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
		for server.NumNodes() < minBootstrapNodes && time.Now().Before(deadline) {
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
	prev := m.external
	m.external = ext
	m.mx.Unlock()
	if err != nil {
		return err
	}
	if ext.nat != prev.nat || !ext.ip.Equal(prev.ip) {
		log.Infof("mainline: NAT %s, external IP %s, detected in %s", ext.nat, ext.ip, time.Since(start).Round(time.Millisecond))
	}

	rec := newPeerRecord(m.pubKey, m.ownAddrs(ext), ext.nat, time.Now()).sign(m.privKey)

	start = time.Now()
	if err := put(ctx, server, m.privKey, m.addrSalt(), rec, recordMaxAge); err != nil {
		return err
	}
	log.Debugf("mainline: published addresses %v in %s", rec.Addrs, time.Since(start).Round(time.Millisecond))

	start = time.Now()
	if err := m.writeBoard(ctx, rec); err != nil {
		return err
	}
	log.Debugf("mainline: wrote own record to the board in %s", time.Since(start).Round(time.Millisecond))
	return nil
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

func (m *mainline) writeTrafficLog() {
	m.mx.Lock()
	conn, server := m.conn, m.server
	m.mx.Unlock()
	if conn == nil || server == nil {
		return
	}
	packetsIn, bytesIn, packetsOut, bytesOut := conn.traffic()
	log.Debugf(
		"mainline: received %d packets (%d bytes), sent %d packets (%d bytes), %d nodes in the table",
		packetsIn, bytesIn, packetsOut, bytesOut, server.NumNodes(),
	)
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

func (m *mainline) writeKnock(ctx context.Context, to ed25519.PublicKey, predicted []string) error {
	m.mx.Lock()
	server, ext := m.server, m.external
	m.mx.Unlock()

	rec := newPeerRecord(m.pubKey, nil, ext.nat, time.Now())
	addrs := slices.Concat(predicted, m.ownAddrs(ext))
	rec.Addrs = addrs[:min(len(addrs), maxKnockAddrs)]
	rec = rec.sign(m.privKey)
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

func boardSlot(key []byte, hour int64) int {
	h := sha256.Sum256(append(bytes.Clone(key), strconv.FormatInt(hour, 10)...))
	return int(h[0]) % boardSlots
}
