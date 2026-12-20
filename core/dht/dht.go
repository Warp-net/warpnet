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

package dht

import (
	"context"
	"crypto/ed25519"
	"net/netip"
	"time"

	"github.com/Warp-net/warpnet/core/dht/external"
	"github.com/Warp-net/warpnet/core/dht/internal"
	"github.com/Warp-net/warpnet/core/warpnet"
	ds "github.com/ipfs/go-datastore"
	log "github.com/sirupsen/logrus"
)

type RoutingStorer interface {
	warpnet.WarpBatching
}

type internalDHT interface {
	StartRouting(n warpnet.P2PNode) (warpnet.WarpPeerRouting, error)
	BootstrapNodes() []warpnet.WarpAddrInfo
	ClosestPeers() []warpnet.WarpPeerID
	FindProvidersAsync(ctx context.Context, key warpnet.WarpCID, count int) <-chan warpnet.WarpAddrInfo
	FindPeer(ctx context.Context, id warpnet.WarpPeerID) (warpnet.WarpAddrInfo, error)
	Close()
}

type externalDHT interface {
	Start() error
	FindPeers(ctx context.Context) []external.Peer
	FindPeer(ctx context.Context, key ed25519.PublicKey) (external.Peer, error)
	Knock(ctx context.Context, key ed25519.PublicKey) error
	Knocks(ctx context.Context) []external.Peer
	AddrsChanged() bool
	Nodes() []byte
	Close()
}

type routingHost interface {
	ID() warpnet.WarpPeerID
	Network() warpnet.WarpNetwork
	Peerstore() warpnet.WarpPeerstore
}

type distributedHashTable struct {
	ctx      context.Context
	cancel   context.CancelFunc
	cfg      dhtConfig
	host     routingHost
	internal internalDHT
	external externalDHT
	observer *external.AddrObserver
}

const (
	boardInterval         = 30 * time.Minute
	boardRetryInterval    = 5 * time.Minute
	enoughDirectPeers     = 10
	mailboxInterval       = 20 * time.Second
	externalRetryInterval = time.Minute

	errNotEd25519Key warpnet.WarpError = "dht: external needs an ed25519 identity"
)

var externalNodesKey = ds.NewKey("/MAINLINE/NODES")

func NewDHTable(ctx context.Context, opts ...Option) *distributedHashTable {
	cfg := dhtConfig{}
	for _, opt := range opts {
		opt(&cfg)
	}
	ctx, cancel := context.WithCancel(ctx)
	return &distributedHashTable{
		ctx:      ctx,
		cancel:   cancel,
		cfg:      cfg,
		observer: external.NewAddrObserver(cfg.externalBootstrap...),
		internal: internal.NewDHTable(
			ctx,
			internal.RoutingStore(cfg.store),
			internal.Ratings(cfg.ratings),
			internal.AddPeerCallbacks(cfg.addCallbacks...),
			internal.RemovePeerCallbacks(cfg.removeCallbacks...),
			internal.BootstrapNodes(cfg.bootstrapNodes...),
			internal.Network(cfg.network),
		),
	}
}

func (d *distributedHashTable) StartRouting(n warpnet.P2PNode) (warpnet.WarpPeerRouting, error) {
	key, err := n.Peerstore().PrivKey(n.ID()).Raw()
	if err != nil || len(key) != ed25519.PrivateKeySize {
		return nil, errNotEd25519Key
	}
	d.host = n
	if _, err := d.internal.StartRouting(n); err != nil {
		return nil, err
	}
	if len(d.cfg.knockCallbacks) == 0 {
		return d, nil
	}

	var nodes []byte
	if d.cfg.store != nil {
		nodes, _ = d.cfg.store.Get(d.ctx, externalNodesKey)
	}
	d.external = external.NewMainline(
		d.ctx,
		ed25519.PrivateKey(key),
		external.Network(d.cfg.network),
		external.Bootstrap(d.cfg.externalBootstrap...),
		external.Nodes(nodes),
		external.Addrs(func() []string {
			return warpnet.CollectPublicAddrs(n)
		}),
	)
	go d.runExternal()
	return d, nil
}

// ObserveTargets is up to n Mainline nodes to ask which address a request comes from.
func (d *distributedHashTable) ObserveTargets(n int) []string {
	return d.observer.Targets(n)
}

// ObserveAddr asks a Mainline node which address a request comes from, sending
// it from a socket of its own.
func (d *distributedHashTable) ObserveAddr(ctx context.Context, target string) (local, observed netip.AddrPort, err error) {
	return d.observer.ObserveAddr(ctx, target)
}

func (d *distributedHashTable) BootstrapNodes() []warpnet.WarpAddrInfo {
	return d.internal.BootstrapNodes()
}

func (d *distributedHashTable) ClosestPeers() []warpnet.WarpPeerID {
	return d.internal.ClosestPeers()
}

func (d *distributedHashTable) FindProvidersAsync(ctx context.Context, key warpnet.WarpCID, count int) <-chan warpnet.WarpAddrInfo {
	return d.internal.FindProvidersAsync(ctx, key, count)
}

func (d *distributedHashTable) FindPeer(ctx context.Context, id warpnet.WarpPeerID) (warpnet.WarpAddrInfo, error) {
	if warpnet.IsDirectlyConnected(d.host.Network(), id) {
		return d.host.Peerstore().PeerInfo(id), nil
	}
	info, err := d.internal.FindPeer(ctx, id)
	if err == nil || d.external == nil {
		return info, err
	}
	p, extErr := d.external.FindPeer(ctx, warpnet.FromIDToPubKey(id))
	if extErr != nil {
		log.Debugf("dht: external: find peer %s: %v", id, extErr)
		return info, err
	}
	found, extErr := warpnet.AddrInfoFromPublicKey(p.Key, p.Addrs)
	if extErr != nil {
		return info, err
	}
	// the puncher dials the peer; the knock makes the peer dial back
	log.Debugf("dht: external: found peer %s at %v, knocking", id, found.Addrs)
	go d.knock(found)
	return info, err
}

func (d *distributedHashTable) Close() {
	if d == nil {
		return
	}
	d.cancel()
	if d.external != nil {
		d.saveExternalNodes()
		d.external.Close()
	}
	d.internal.Close()
}

func (d *distributedHashTable) runExternal() {
	for {
		err := d.external.Start()
		if err == nil {
			break
		}
		log.Errorf("dht: external: %v", err)
		select {
		case <-d.ctx.Done():
			return
		case <-time.After(externalRetryInterval):
		}
	}
	go d.readBoard()
	d.readMailbox()
}

func (d *distributedHashTable) readBoard() {
	for {
		for _, p := range d.convertPeers(d.external.FindPeers(d.ctx)) {
			if !warpnet.IsDirectlyConnected(d.host.Network(), p.ID) {
				go d.knock(p)
			}
		}
		d.saveExternalNodes()

		direct := 0
		for _, id := range d.host.Network().Peers() {
			if warpnet.IsDirectlyConnected(d.host.Network(), id) {
				direct++
			}
		}
		next := boardInterval
		if direct < enoughDirectPeers {
			next = boardRetryInterval
		}
		select {
		case <-d.ctx.Done():
			return
		case <-time.After(next):
		}
	}
}

func (d *distributedHashTable) readMailbox() {
	ticker := time.NewTicker(mailboxInterval)
	defer ticker.Stop()
	for {
		for _, p := range d.convertPeers(d.external.Knocks(d.ctx)) {
			log.Debugf("dht: external: knock from peer %s at %v", p.ID, p.Addrs)
			go d.answer(p)
		}
		select {
		case <-d.ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (d *distributedHashTable) knock(p warpnet.WarpAddrInfo) {
	// subscribers go first: the knock carries the addresses they leave on the host
	d.notifyKnock(p)
	if err := d.external.Knock(d.ctx, warpnet.FromIDToPubKey(p.ID)); err != nil {
		log.Debugf("dht: external: knock %s: %v", p.ID, err)
		return
	}
	log.Debugf("dht: external: knocked on peer %s", p.ID)
}

// answer hands the knocking peer to the subscribers and knocks back when the
// host advertises more than our record carries, as it does after a subscriber
// added addresses for this peer.
func (d *distributedHashTable) answer(p warpnet.WarpAddrInfo) {
	d.notifyKnock(p)
	if !d.external.AddrsChanged() {
		return
	}
	if err := d.external.Knock(d.ctx, warpnet.FromIDToPubKey(p.ID)); err != nil {
		log.Debugf("dht: external: knock back %s: %v", p.ID, err)
		return
	}
	log.Debugf("dht: external: knocked back on peer %s", p.ID)
}

func (d *distributedHashTable) notifyKnock(p warpnet.WarpAddrInfo) {
	for _, knockF := range d.cfg.knockCallbacks {
		if knockF != nil {
			knockF(p)
		}
	}
}

func (d *distributedHashTable) convertPeers(peers []external.Peer) []warpnet.WarpAddrInfo {
	infos := make([]warpnet.WarpAddrInfo, 0, len(peers))
	for _, p := range peers {
		info, err := warpnet.AddrInfoFromPublicKey(p.Key, p.Addrs)
		if err != nil || info.ID == d.host.ID() {
			continue
		}
		if d.cfg.ratings != nil && !d.cfg.ratings.IsAllowedInDHT(info.ID) {
			continue
		}
		infos = append(infos, info)
	}
	return infos
}

func (d *distributedHashTable) saveExternalNodes() {
	nodes := d.external.Nodes()
	if d.cfg.store == nil || len(nodes) == 0 {
		return
	}
	if err := d.cfg.store.Put(context.Background(), externalNodesKey, nodes); err != nil {
		log.Warnf("dht: external: save nodes: %v", err)
	}
}
