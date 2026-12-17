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

package dht

import (
	"context"
	"crypto/ed25519"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/Warp-net/warpnet/core/dht/mainline"
	"github.com/Warp-net/warpnet/core/warpnet"
	dht "github.com/libp2p/go-libp2p-kad-dht"
	"github.com/libp2p/go-libp2p-kad-dht/records"
	"github.com/libp2p/go-libp2p/core/discovery"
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

type ExternalDHT interface {
	Start(host warpnet.P2PNode) error
	Knock(id warpnet.WarpPeerID) error
	Close()
}

type distributedHashTable struct {
	ctx       context.Context
	cfg       dhtConfig
	internal  *dht.IpfsDHT
	external  ExternalDHT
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
)

const (
	errEmptyRoutingTable warpnet.WarpError = "dht: routing table is empty"
	errNotEd25519Key     warpnet.WarpError = "dht: external needs an ed25519 identity"
)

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
	mode, bootstrapPeers := dht.Mode(dht.ModeAuto), dht.BootstrapPeers(d.cfg.bootstrapNodes...)
	if warpnet.IsRelayDisabled {
		mode = dht.Mode(dht.ModeServer)
		bootstrapPeers = dht.BootstrapPeersFunc(func() []warpnet.WarpAddrInfo {
			peers := slices.Clone(d.cfg.bootstrapNodes)
			for _, id := range n.Network().Peers() {
				if isDirectlyConnected(n, id) {
					peers = append(peers, n.Peerstore().PeerInfo(id))
				}
			}
			return peers
		})
	}
	d.internal, err = dht.New(
		n,
		dht.RoutingTableFilter(func(_ any, p warpnet.WarpPeerID) bool {
			return d.isPeerAllowed(p) && (!warpnet.IsRelayDisabled || isDirectlyConnected(n, p))
		}),
		dht.QueryFilter(func(_ any, ai warpnet.WarpAddrInfo) bool {
			return d.isPeerAllowed(ai.ID) && (!warpnet.IsRelayDisabled || isDirectlyConnected(n, ai.ID))
		}),
		mode,
		dht.ProtocolPrefix(protocol.ID("/"+d.cfg.network)),
		dht.Datastore(d.cfg.store),
		dht.MaxRecordAge(time.Hour),
		dht.RoutingTableRefreshPeriod(time.Hour),
		dht.RoutingTableRefreshQueryTimeout(time.Minute*5), //nolint:mnd
		bootstrapPeers,
		dht.ProviderDatastore(d.cfg.store),
		dht.ProviderManagerOpts(records.Cache(newLRU())),
		dht.RoutingTableLatencyTolerance(time.Minute),
		dht.BucketSize(50), //nolint:mnd
	)
	if err != nil {
		log.Errorf("dht: new: %v", err)
		return nil, err
	}

	d.internal.RoutingTable().PeerAdded = defaultNodeAddedCallback
	if d.cfg.addCallbacks != nil {
		d.internal.RoutingTable().PeerAdded = func(id peer.ID) {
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
	d.internal.RoutingTable().PeerRemoved = defaultNodeRemovedCallback
	if d.cfg.removeCallbacks != nil {
		d.internal.RoutingTable().PeerRemoved = func(id peer.ID) {
			log.Infof("dht: peer removed: %s", id)
			for _, removeF := range d.cfg.removeCallbacks {
				if removeF == nil {
					continue
				}
				removeF(id)
			}
		}
	}

	if warpnet.IsRelayDisabled {
		table := d.internal.RoutingTable()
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
	}

	if d.cfg.external.isEnabled && warpnet.IsRelayDisabled {
		key, err := n.Peerstore().PrivKey(n.ID()).Raw()
		if err != nil || len(key) != ed25519.PrivateKeySize {
			return nil, errNotEd25519Key
		}
		ext := d.cfg.external
		d.external = mainline.NewMainline(
			d.ctx,
			func(info warpnet.WarpAddrInfo) { d.reach(info.ID) },
			ed25519.PrivateKey(key),
			mainline.Network(d.cfg.network, d.cfg.version),
			mainline.Port(ext.port),
			mainline.Bootstrap(ext.bootstrap...),
			mainline.TableFile(ext.tableFile),
			mainline.TraceFile(ext.traceFile),
		)
		if err := d.external.Start(n); err != nil {
			log.Errorf("dht: external: %v", err)
		}
	}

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
	return d, nil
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
	table := d.internal.RoutingTable()
	for _, id := range table.ListPeers() {
		if !d.isPeerAllowed(id) {
			table.RemovePeer(id)
		}
	}
}

func (d *distributedHashTable) bootstrapDHT() {
	if d == nil || d.internal == nil {
		return
	}
	ownID := d.internal.Host().ID()

	// force dht to know its bootstrap nodes, force libp2p node to know its external address
	// (in case of local network)
	for _, info := range d.cfg.bootstrapNodes {
		if ownID == info.ID {
			continue
		}
		d.internal.Host().Peerstore().AddAddrs(info.ID, info.Addrs, warpnet.PermanentTTL)
	}

	if err := d.internal.Bootstrap(d.ctx); err != nil {
		log.Errorf("dht: bootstrap: %s", err)
	}

	d.correctPeerIdMismatch(d.cfg.bootstrapNodes)

	<-d.internal.RefreshRoutingTable() //nolint:errcheck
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
	if d == nil || d.internal == nil {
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

	rd := drouting.NewRoutingDiscovery(d.internal)
	ns := rendezvousNamespace(d.cfg.network)
	ownID := d.internal.Host().ID()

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
	if d.internal.RoutingTable().Size() == 0 {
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
		state := d.internal.Host().Network().Connectedness(pi.ID)
		if state == warpnet.Connected || state == warpnet.Limited || !d.isPeerAllowed(pi.ID) {
			continue
		}
		log.Debugf("dht: rendezvous: found peer %s %v", pi.ID, pi.Addrs)
		d.internal.Host().Peerstore().AddAddrs(pi.ID, pi.Addrs, 8*time.Hour)
		d.reach(pi.ID)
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

			err := d.internal.Ping(localCtx, addr.ID)
			if err == nil {
				return nil
			}
			var pidErr sec.ErrPeerIDMismatch
			if !errors.As(err, &pidErr) {
				return nil
			}

			d.internal.RoutingTable().RemovePeer(pidErr.Expected)
			d.internal.Host().Peerstore().ClearAddrs(pidErr.Expected)
			d.internal.Host().Peerstore().AddAddrs(pidErr.Actual, addr.Addrs, time.Hour*24) //nolint:mnd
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
	closest, _ := d.internal.GetClosestPeers(d.ctx, d.internal.PeerID().String())
	return closest
}

func (d *distributedHashTable) FindProvidersAsync(ctx context.Context, key warpnet.WarpCID, count int) (ch <-chan peer.AddrInfo) {
	providers := d.internal.FindProvidersAsync(ctx, key, count)
	if d.external == nil {
		return providers
	}
	out := make(chan peer.AddrInfo)
	go func() {
		defer close(out)
		for p := range providers {
			d.reach(p.ID)
			select {
			case out <- p:
			case <-ctx.Done():
				return
			}
		}
	}()
	return out
}

func (d *distributedHashTable) FindPeer(ctx context.Context, id warpnet.WarpPeerID) (warpnet.WarpAddrInfo, error) {
	d.reach(id)
	return d.internal.FindPeer(ctx, id)
}

func (d *distributedHashTable) Close() {
	if d == nil || d.internal == nil {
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

		if d.external != nil {
			d.external.Close()
		}
		log.Infoln("dht: closing...")
		if err := d.internal.Close(); err != nil {
			log.Errorf("dht: close: %s", err.Error())
		}

		log.Infoln("dht: closed")
	})
}

func (d *distributedHashTable) reach(id warpnet.WarpPeerID) {
	if d.external == nil || d.internal == nil || isDirectlyConnected(d.internal.Host(), id) {
		return
	}
	go func() {
		if err := d.external.Knock(id); err != nil {
			log.Debugf("dht: external: knock %s: %v", id, err)
		}
	}()
}

func isDirectlyConnected(host warpnet.P2PNode, id warpnet.WarpPeerID) bool {
	for _, c := range host.Network().ConnsToPeer(id) {
		if !c.Stat().Limited && !warpnet.IsRelayMultiaddress(c.RemoteMultiaddr()) {
			return true
		}
	}
	return false
}
