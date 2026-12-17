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
	"net"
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
	Nodes() []byte
	Close()
}

type distributedHashTable struct {
	ctx      context.Context
	cancel   context.CancelFunc
	cfg      dhtConfig
	host     warpnet.P2PNode
	internal internalDHT
	external externalDHT
}

const (
	boardInterval      = 30 * time.Minute
	boardRetryInterval = 5 * time.Minute
	enoughDirectPeers  = 10
	mailboxInterval    = 20 * time.Second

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
		ctx:    ctx,
		cancel: cancel,
		cfg:    cfg,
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

	var nodes []byte
	if d.cfg.store != nil {
		nodes, _ = d.cfg.store.Get(d.ctx, externalNodesKey)
	}
	mainline := external.NewMainline(
		d.ctx,
		ed25519.PrivateKey(key),
		external.Network(d.cfg.network),
		external.Bootstrap(d.cfg.externalBootstrap...),
		external.Nodes(nodes),
		external.Addrs(func(externalIP net.IP) []string {
			return warpnet.CollectPublicAddrs(n, externalIP)
		}),
	)
	if err := mainline.Start(); err != nil {
		log.Errorf("dht: external: %v", err)
		return d, nil
	}
	d.external = mainline
	if len(d.cfg.knockCallbacks) > 0 {
		go d.readBoard()
		go d.readMailbox()
	}
	return d, nil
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
	if isDirectlyConnected(d.host, id) {
		return d.host.Peerstore().PeerInfo(id), nil
	}
	if d.external != nil {
		p, err := d.external.FindPeer(ctx, warpnet.FromIDToPubKey(id))
		if err == nil {
			return warpnet.AddrInfoFromPublicKey(p.Key, p.Addrs)
		}
		log.Debugf("dht: external: find peer %s: %v", id, err)
	}
	return d.internal.FindPeer(ctx, id)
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

func (d *distributedHashTable) readBoard() {
	for {
		for _, p := range d.convertPeers(d.external.FindPeers(d.ctx)) {
			if isDirectlyConnected(d.host, p.ID) {
				continue
			}
			go func() {
				if err := d.external.Knock(d.ctx, warpnet.FromIDToPubKey(p.ID)); err != nil {
					log.Debugf("dht: external: knock %s: %v", p.ID, err)
				}
				d.notifyKnock(p)
			}()
		}
		d.saveExternalNodes()

		direct := 0
		for _, id := range d.host.Network().Peers() {
			if isDirectlyConnected(d.host, id) {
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
			d.notifyKnock(p)
		}
		select {
		case <-d.ctx.Done():
			return
		case <-ticker.C:
		}
	}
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

func isDirectlyConnected(host warpnet.P2PNode, id warpnet.WarpPeerID) bool {
	for _, c := range host.Network().ConnsToPeer(id) {
		if !c.Stat().Limited && !warpnet.IsRelayMultiaddress(c.RemoteMultiaddr()) {
			return true
		}
	}
	return false
}
