/*

Warpnet - Decentralized Social Network
Copyright (C) 2025 Vadim Filin, https://github.com/Warp-net,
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

// Copyright 2025 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package internal

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/Warp-net/warpnet/core/warpnet"
	dht "github.com/libp2p/go-libp2p-kad-dht"
	"github.com/libp2p/go-libp2p-kad-dht/records"
	kbucket "github.com/libp2p/go-libp2p-kbucket"
	"github.com/libp2p/go-libp2p/core/discovery"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/protocol"
	"github.com/libp2p/go-libp2p/core/sec"
	drouting "github.com/libp2p/go-libp2p/p2p/discovery/routing"
	log "github.com/sirupsen/logrus"
	"golang.org/x/sync/errgroup"
)

/*
  Distributed Hash Table (DHT) is a distributed hash table used for decentralized
  data storage and lookup in peer-to-peer (P2P) networks. Instead of storing data on a single server,
  DHT distributes it across multiple nodes.

  DHT solves three main tasks:
  1. Routing — enables efficient lookup of nodes storing specific keys.
  2. Data storage — each node is responsible for a portion of the key space.
  3. Key-based lookup — provides fast access to data without a central server.

  DHT is used in BitTorrent, Ethereum, as well as in P2P messengers and other decentralized applications.

  The go-libp2p-kad-dht library is an implementation of Kademlia DHT for libp2p.
  It allows peer-to-peer nodes to exchange data and discover each other without centralized servers.

  Key features of go-libp2p-kad-dht:
  - **Kademlia Algorithm**
    - Implements Kademlia DHT, one of the most widely used algorithms for distributed hash tables.
  - **Node and data lookup in a P2P network**
    - Enables finding nodes and querying them for data by key.
  - **Flexible routing**
    - Optimized for dynamic networks where nodes frequently join and leave.
  - **Support for PubSub**
    - Used in ... and applicable to P2P messengers and decentralized applications.
  - **Key hashing**
    - Distributes the key space across nodes, ensuring balanced load distribution.

  DHT is well-suited for decentralized applications that require distributed search without a single point of failure,
  P2P networks where nodes frequently connect and disconnect, and data exchange between nodes without a central server.

  The go-libp2p-kad-dht library is useful for finding other nodes in a libp2p network,
  implementing decentralized content lookup (as in IPFS), and enabling efficient routing in a distributed network.
*/

type RoutingStorer interface {
	warpnet.WarpBatching
}

type kademliaDHT interface {
	Bootstrap(ctx context.Context) error
	Close() error
	FindPeer(ctx context.Context, id warpnet.WarpPeerID) (warpnet.WarpAddrInfo, error)
	FindProvidersAsync(ctx context.Context, key warpnet.WarpCID, count int) <-chan warpnet.WarpAddrInfo
	GetClosestPeers(ctx context.Context, key string) ([]warpnet.WarpPeerID, error)
	Host() warpnet.P2PNode
	PeerID() warpnet.WarpPeerID
	Ping(ctx context.Context, p warpnet.WarpPeerID) error
	Provide(ctx context.Context, key warpnet.WarpCID, broadcast bool) error
	RefreshRoutingTable() <-chan error
	RoutingTable() *kbucket.RoutingTable
}

type distributedHashTable struct {
	ctx       context.Context
	cfg       dhtConfig
	dht       kademliaDHT
	stopChan  chan struct{}
	closeOnce sync.Once
	// bootstrapped is closed when the goroutine StartRouting launches returns.
	// Close waits on it: go-libp2p-kad-dht is not safe against a Close that
	// lands while Bootstrap or RefreshRoutingTable is still in flight, which is
	// what a node stopped right after starting does.
	bootstrapped chan struct{}
}

// bootstrapDrainTimeout bounds how long Close waits for the bootstrap
// goroutine. A wedged refresh must not hang shutdown.
const (
	bootstrapDrainTimeout = 5 * time.Second
	ratingSweepInterval   = 30 * time.Second
	rendezvousInterval    = 10 * time.Minute
	advertiseRetryDelay   = 30 * time.Second
	protectTag            = "dht"
	punchInterval         = 2 * time.Second
	punchReason           = "mainline-punch"
)

const errEmptyRoutingTable warpnet.WarpError = "dht: routing table is empty"

func defaultNodeRemovedCallback(id warpnet.WarpPeerID) {
	log.Debugln("dht: node removed", id)
}

func defaultNodeAddedCallback(id warpnet.WarpPeerID) {
	log.Debugln("dht: node added", id)
}

func NewDHTable(ctx context.Context, opts ...Option) *distributedHashTable {
	cfg := dhtConfig{}
	for _, opt := range opts {
		opt(&cfg)
	}
	return &distributedHashTable{
		ctx:          ctx,
		cfg:          cfg,
		stopChan:     make(chan struct{}),
		bootstrapped: make(chan struct{}),
	}
}

// isPeerAllowed reports a peer the routing table may hold. A node with no
// ratings holds every peer it finds.
func (d *distributedHashTable) isPeerAllowed(peerID warpnet.WarpPeerID) bool {
	if d == nil || d.cfg.ratings == nil {
		return true
	}
	if !d.cfg.ratings.IsAllowedInDHT(peerID) {
		log.Infof("dht: rating keeps peer %s out of the routing table", peerID)
		return false
	}
	return true
}

func (d *distributedHashTable) StartRouting(n warpnet.P2PNode) (_ warpnet.WarpPeerRouting, err error) {
	if d.cfg.network == "" {
		panic("no network set")
	}
	kad, err := dht.New(
		n,
		dht.RoutingTableFilter(func(_ any, p warpnet.WarpPeerID) bool {
			return d.isPeerAllowed(p) && isDirectlyConnected(n, p)
		}),
		dht.QueryFilter(func(_ any, ai warpnet.WarpAddrInfo) bool {
			return d.isPeerAllowed(ai.ID) && isDirectlyConnected(n, ai.ID)
		}),
		dht.Mode(dht.ModeServer),
		dht.ProtocolPrefix(protocol.ID("/"+d.cfg.network)),
		dht.Datastore(d.cfg.store),
		dht.MaxRecordAge(time.Hour),
		dht.RoutingTableRefreshPeriod(time.Hour),
		dht.RoutingTableRefreshQueryTimeout(time.Minute*5), //nolint:mnd
		dht.BootstrapPeersFunc(func() []warpnet.WarpAddrInfo {
			peers := slices.Clone(d.cfg.bootstrapNodes)
			for _, id := range n.Network().Peers() {
				if isDirectlyConnected(n, id) {
					peers = append(peers, n.Peerstore().PeerInfo(id))
				}
			}
			return peers
		}),
		dht.ProviderDatastore(d.cfg.store),
		dht.ProviderManagerOpts(records.Cache(newLRU())),
		dht.RoutingTableLatencyTolerance(time.Minute),
		dht.BucketSize(50), //nolint:mnd
	)
	if err != nil {
		log.Errorf("dht: new: %v", err)
		return nil, err
	}
	d.dht = kad

	d.dht.RoutingTable().PeerAdded = defaultNodeAddedCallback
	if d.cfg.addCallbacks != nil {
		d.dht.RoutingTable().PeerAdded = func(id peer.ID) {
			if !d.isPeerAllowed(id) {
				return
			}
			log.Infof("dht: peer added: %s", id.String())
			for _, addF := range d.cfg.addCallbacks {
				if addF == nil {
					continue
				}
				addF(id)
			}
		}
	}
	d.dht.RoutingTable().PeerRemoved = defaultNodeRemovedCallback
	if d.cfg.removeCallbacks != nil {
		d.dht.RoutingTable().PeerRemoved = func(id peer.ID) {
			log.Infof("dht: peer removed: %s", id)
			for _, removeF := range d.cfg.removeCallbacks {
				if removeF == nil {
					continue
				}
				removeF(id)
			}
		}
	}

	table := d.dht.RoutingTable()
	added, removed := table.PeerAdded, table.PeerRemoved
	table.PeerAdded = func(id warpnet.WarpPeerID) {
		n.ConnManager().Protect(id, protectTag)
		added(id)
	}
	table.PeerRemoved = func(id warpnet.WarpPeerID) {
		n.ConnManager().Unprotect(id, protectTag)
		removed(id)
	}
	n.Network().Notify(&warpnet.WarpNotifyBundle{DisconnectedF: func(_ warpnet.WarpNetwork, c warpnet.WarpConn) {
		if !isDirectlyConnected(n, c.RemotePeer()) {
			table.RemovePeer(c.RemotePeer())
		}
	}})

	// Signalled here rather than inside bootstrapDHT: this is the one goroutine
	// Close has to wait for, and bootstrapDHT is also called directly.
	go func() {
		defer close(d.bootstrapped)
		d.bootstrapDHT()
	}()
	if d.cfg.ratings != nil {
		go d.sweepRatedPeers()
	}
	go d.startRendezvous(d.bootstrapped)
	log.Infoln("dht: routing started")
	return d.dht, nil
}

// sweepRatedPeers takes out of the routing table, every sweep, the peers
// the rating no longer allows in it: the table's filter is asked only when
// a peer is identified, and a lookup lets in every peer that answers it.
func (d *distributedHashTable) sweepRatedPeers() {
	ticker := time.NewTicker(ratingSweepInterval)
	defer ticker.Stop()
	for {
		select {
		case <-d.ctx.Done():
			return
		case <-d.stopChan:
			return
		case <-ticker.C:
			d.removeDisallowedPeers()
		}
	}
}

// removeDisallowedPeers removes from the routing table every peer the
// rating does not allow in it.
func (d *distributedHashTable) removeDisallowedPeers() {
	table := d.dht.RoutingTable()
	for _, id := range table.ListPeers() {
		if !d.isPeerAllowed(id) {
			table.RemovePeer(id)
		}
	}
}

func (d *distributedHashTable) bootstrapDHT() {
	if d == nil || d.dht == nil {
		return
	}
	ownID := d.dht.Host().ID()

	// force dht to know its bootstrap nodes, force libp2p node to know its external address
	// (in case of local network)
	for _, info := range d.cfg.bootstrapNodes {
		if ownID == info.ID {
			continue
		}
		d.dht.Host().Peerstore().AddAddrs(info.ID, info.Addrs, warpnet.PermanentTTL)
	}

	if err := d.dht.Bootstrap(d.ctx); err != nil {
		log.Errorf("dht: bootstrap: %s", err)
	}

	d.correctPeerIdMismatch(d.cfg.bootstrapNodes)

	<-d.dht.RefreshRoutingTable() //nolint:errcheck
	log.Infoln("dht: bootstrap complete")
}

// rendezvousNamespace returns the discovery namespace for the current network.
func rendezvousNamespace(network string) string {
	return "warpnet/rendezvous/" + network
}

// startRendezvous uses libp2p RoutingDiscovery (backed by the DHT content
// router) to advertise this node and discover peers under a shared
// namespace. This is the standard libp2p approach for DHT-based
// rendezvous point discovery.
func (d *distributedHashTable) startRendezvous(bootstrapped <-chan struct{}) {
	if d == nil || d.dht == nil {
		return
	}

	// Wait for DHT bootstrap to complete before starting.
	select {
	case <-bootstrapped:
	case <-d.ctx.Done():
		return
	case <-d.stopChan:
		return
	}

	rd := drouting.NewRoutingDiscovery(d.dht)
	ns := rendezvousNamespace(d.cfg.network)
	ownID := d.dht.Host().ID()

	advertiseTimer := time.NewTimer(0)
	defer advertiseTimer.Stop()
	findTicker := time.NewTicker(rendezvousInterval)
	defer findTicker.Stop()

	d.findPeers(rd, ns, ownID)

	for {
		select {
		case <-d.ctx.Done():
			return
		case <-d.stopChan:
			return
		case <-advertiseTimer.C:
			ttl, err := d.advertise(rd, ns)
			if err != nil {
				log.Debugf("dht: rendezvous: advertise: %v", err)
				ttl = advertiseRetryDelay
			}
			advertiseTimer.Reset(ttl)
		case <-findTicker.C:
			d.findPeers(rd, ns, ownID)
		}
	}
}

// advertise announces this node as a provider for the rendezvous namespace
// and returns how long the record stands. Provide needs at least one peer
// in the routing table to store the record.
func (d *distributedHashTable) advertise(rd *drouting.RoutingDiscovery, ns string) (time.Duration, error) {
	if d.dht.RoutingTable().Size() == 0 {
		return 0, errEmptyRoutingTable
	}
	ctx, cancel := context.WithTimeout(d.ctx, 60*time.Second) //nolint:mnd
	defer cancel()
	return rd.Advertise(ctx, ns)
}

// findPeers queries the DHT for providers of the rendezvous namespace
// and feeds the ones this node is not connected to into the add-peer
// callbacks.
func (d *distributedHashTable) findPeers(rd *drouting.RoutingDiscovery, ns string, ownID warpnet.WarpPeerID) {
	ctx, cancel := context.WithTimeout(d.ctx, 30*time.Second) //nolint:mnd
	defer cancel()
	ch, err := rd.FindPeers(ctx, ns, discovery.Limit(50)) //nolint:mnd
	if err != nil {
		log.Debugf("dht: rendezvous: find peers: %v", err)
		return
	}
	for pi := range ch {
		if pi.ID == ownID || len(pi.Addrs) == 0 {
			continue
		}
		state := d.dht.Host().Network().Connectedness(pi.ID)
		if state == warpnet.Connected || state == warpnet.Limited || !d.isPeerAllowed(pi.ID) {
			continue
		}
		log.Debugf("dht: rendezvous: found peer %s %v", pi.ID, pi.Addrs)
		d.dht.Host().Peerstore().AddAddrs(pi.ID, pi.Addrs, 8*time.Hour)
		if d.cfg.addCallbacks != nil {
			for _, cb := range d.cfg.addCallbacks {
				if cb != nil {
					cb(pi.ID)
				}
			}
		}
	}
}

func (d *distributedHashTable) correctPeerIdMismatch(bootstrapNodes []warpnet.WarpAddrInfo) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second) //nolint:mnd    // common timeout
	defer cancel()

	g, ctx := errgroup.WithContext(ctx)
	for _, addr := range bootstrapNodes {
		g.Go(func() error {
			localCtx, localCancel := context.WithTimeout(ctx, time.Second) // local timeout
			defer localCancel()

			err := d.dht.Ping(localCtx, addr.ID)
			if err == nil {
				return nil
			}
			var pidErr sec.ErrPeerIDMismatch
			if !errors.As(err, &pidErr) {
				return nil
			}

			d.dht.RoutingTable().RemovePeer(pidErr.Expected)
			d.dht.Host().Peerstore().ClearAddrs(pidErr.Expected)
			d.dht.Host().Peerstore().AddAddrs(pidErr.Actual, addr.Addrs, time.Hour*24) //nolint:mnd
			log.Infof("dht: peer id corrected from %s to %s", pidErr.Expected, pidErr.Actual)
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		log.Errorf("dht: mismatch: waitgroup: %v", err)
	}
}

func (d *distributedHashTable) BootstrapNodes() []warpnet.WarpAddrInfo {
	return d.cfg.bootstrapNodes
}

func (d *distributedHashTable) ClosestPeers() []warpnet.WarpPeerID {
	closest, _ := d.dht.GetClosestPeers(d.ctx, d.dht.PeerID().String())
	return closest
}

func (d *distributedHashTable) FindProvidersAsync(ctx context.Context, key warpnet.WarpCID, count int) (ch <-chan peer.AddrInfo) {
	return d.dht.FindProvidersAsync(ctx, key, count)
}

func (d *distributedHashTable) FindPeer(ctx context.Context, id warpnet.WarpPeerID) (warpnet.WarpAddrInfo, error) {
	return d.dht.FindPeer(ctx, id)
}

func (d *distributedHashTable) Connect(
	ctx context.Context, key ed25519.PublicKey, addrs []string, window time.Duration,
) (warpnet.WarpAddrInfo, error) {
	id, err := warpnet.IDFromPublicKey(key)
	if err != nil {
		return warpnet.WarpAddrInfo{}, err
	}
	info := warpnet.WarpAddrInfo{ID: id}
	for _, s := range addrs {
		if a, err := warpnet.NewMultiaddr(s); err == nil {
			info.Addrs = append(info.Addrs, a)
		}
	}
	host := d.dht.Host()
	host.Peerstore().AddAddrs(id, info.Addrs, window)

	ctx, cancel := context.WithTimeout(ctx, window)
	defer cancel()
	isClient := host.ID() < id
	var lastErr error
	for attempt := 0; ; attempt++ {
		if isDirectlyConnected(host, id) {
			return info, nil
		}
		attemptStart := time.Now()
		if len(info.Addrs) > 0 {
			dialCtx := network.WithForceDirectDial(ctx, punchReason)
			if attempt%2 == 1 {
				dialCtx = network.WithSimultaneousConnect(dialCtx, isClient, punchReason)
			}
			dialCtx = network.WithDialPeerTimeout(dialCtx, punchInterval)
			_, lastErr = host.Network().DialPeer(dialCtx, id)
		}
		select {
		case <-ctx.Done():
			return info, fmt.Errorf("dht: connect %s after %d attempts: %w", id, attempt+1, errors.Join(ctx.Err(), lastErr))
		case <-time.After(punchInterval - time.Since(attemptStart)):
		}
	}
}

func (d *distributedHashTable) OwnAddrs(externalIP net.IP) []string {
	host := d.dht.Host()
	var addrs []warpnet.WarpAddress
	if externalIP.To4() != nil {
		if a, err := warpnet.NewMultiaddr(fmt.Sprintf("/ip4/%s/tcp/%d", externalIP, d.ListenPort())); err == nil {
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
		if !slices.ContainsFunc(addrs, a.Equal) {
			addrs = append(addrs, a)
		}
	}
	own := make([]string, 0, len(addrs))
	for _, a := range addrs {
		own = append(own, a.String())
	}
	return own
}

func (d *distributedHashTable) ListenPort() int {
	for _, a := range d.dht.Host().Network().ListenAddresses() {
		if p, err := a.ValueForProtocol(warpnet.P_TCP); err == nil {
			port, _ := strconv.Atoi(p)
			return port
		}
	}
	return 0
}

func (d *distributedHashTable) AddPeer(id warpnet.WarpPeerID) {
	if d == nil || d.dht == nil || !d.isPeerAllowed(id) || !isDirectlyConnected(d.dht.Host(), id) {
		return
	}
	if _, err := d.dht.RoutingTable().TryAddPeer(id, true, false); err != nil {
		log.Debugf("dht: add peer %s: %v", id, err)
	}
}

func (d *distributedHashTable) Close() {
	if d == nil || d.dht == nil {
		return
	}

	d.closeOnce.Do(func() {
		close(d.stopChan)

		// Let the bootstrap goroutine finish first: tearing the table down
		// underneath an in-flight Bootstrap/RefreshRoutingTable races the
		// library's own refresh manager.
		select {
		case <-d.bootstrapped:
		case <-time.After(bootstrapDrainTimeout):
			log.Warnln("dht: bootstrap still running at close, tearing down anyway")
		}

		log.Infoln("dht: closing...")
		if err := d.dht.Close(); err != nil {
			log.Errorf("dht: close: %s", err.Error())
		}

		log.Infoln("dht: closed")
	})
}

func isDirectlyConnected(host warpnet.P2PNode, id warpnet.WarpPeerID) bool {
	for _, c := range host.Network().ConnsToPeer(id) {
		if !c.Stat().Limited && !warpnet.IsRelayMultiaddress(c.RemoteMultiaddr()) {
			return true
		}
	}
	return false
}
