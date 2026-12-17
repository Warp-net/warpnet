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
	Connect(ctx context.Context, key ed25519.PublicKey, addrs []string, window time.Duration) (warpnet.WarpAddrInfo, error)
	OwnAddrs(externalIP net.IP) []string
	ListenPort() int
	AddPeer(id warpnet.WarpPeerID)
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
	pipelineInterval      = 30 * time.Minute
	pipelineRetryInterval = 5 * time.Minute
	enoughDirectPeers     = 10
	knocksInterval        = 20 * time.Second
	directDialTimeout     = 5 * time.Second
	initiatorWindow       = 90 * time.Second
	responderWindow       = 60 * time.Second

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
	d.external = external.NewMainline(
		d.ctx,
		ed25519.PrivateKey(key),
		external.Network(d.cfg.network),
		external.Port(d.internal.ListenPort()),
		external.Bootstrap(d.cfg.externalBootstrap...),
		external.Nodes(nodes),
		external.Addrs(d.internal.OwnAddrs),
	)
	if err := d.external.Start(); err != nil {
		log.Errorf("dht: external: %v", err)
		return d, nil
	}
	go d.runPipeline()
	go d.runKnocks()
	return d, nil
}

func (d *distributedHashTable) BootstrapNodes() []warpnet.WarpAddrInfo {
	return d.internal.BootstrapNodes()
}

func (d *distributedHashTable) ClosestPeers() []warpnet.WarpPeerID {
	return d.internal.ClosestPeers()
}

func (d *distributedHashTable) FindProvidersAsync(ctx context.Context, key warpnet.WarpCID, count int) <-chan warpnet.WarpAddrInfo {
	providers := d.internal.FindProvidersAsync(ctx, key, count)
	out := make(chan warpnet.WarpAddrInfo)
	go func() {
		defer close(out)
		for p := range providers {
			if !isDirectlyConnected(d.host, p.ID) {
				go func() {
					if _, err := d.findExternal(d.ctx, p.ID); err != nil {
						log.Debugf("dht: external: provider %s: %v", p.ID, err)
					}
				}()
			}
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
	if isDirectlyConnected(d.host, id) {
		return d.host.Peerstore().PeerInfo(id), nil
	}
	info, err := d.findExternal(ctx, id)
	if err == nil {
		return info, nil
	}
	log.Debugf("dht: external: find peer %s: %v", id, err)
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

func (d *distributedHashTable) runPipeline() {
	for {
		for _, p := range d.external.FindPeers(d.ctx) {
			go func() {
				if _, err := d.connect(d.ctx, p); err != nil {
					log.Debugf("dht: external: board peer: %v", err)
				}
			}()
		}
		d.saveExternalNodes()

		direct := 0
		for _, id := range d.host.Network().Peers() {
			if isDirectlyConnected(d.host, id) {
				direct++
			}
		}
		next := pipelineInterval
		if direct < enoughDirectPeers {
			next = pipelineRetryInterval
		}
		select {
		case <-d.ctx.Done():
			return
		case <-time.After(next):
		}
	}
}

func (d *distributedHashTable) runKnocks() {
	ticker := time.NewTicker(knocksInterval)
	defer ticker.Stop()
	for {
		for _, p := range d.external.Knocks(d.ctx) {
			go func() {
				info, err := d.internal.Connect(d.ctx, p.Key, p.Addrs, responderWindow)
				if err != nil {
					log.Debugf("dht: external: answer knock: %v", err)
					return
				}
				d.internal.AddPeer(info.ID)
			}()
		}
		select {
		case <-d.ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (d *distributedHashTable) findExternal(ctx context.Context, id warpnet.WarpPeerID) (warpnet.WarpAddrInfo, error) {
	p, err := d.external.FindPeer(ctx, warpnet.FromIDToPubKey(id))
	if err != nil {
		return warpnet.WarpAddrInfo{}, err
	}
	return d.connect(ctx, p)
}

func (d *distributedHashTable) connect(ctx context.Context, p external.Peer) (warpnet.WarpAddrInfo, error) {
	id, err := warpnet.IDFromPublicKey(p.Key)
	if err != nil {
		return warpnet.WarpAddrInfo{}, err
	}
	if id == d.host.ID() || (d.cfg.ratings != nil && !d.cfg.ratings.IsAllowedInDHT(id)) {
		return warpnet.WarpAddrInfo{}, nil
	}
	info, err := d.internal.Connect(ctx, p.Key, p.Addrs, directDialTimeout)
	if err != nil {
		if err := d.external.Knock(ctx, p.Key); err != nil {
			return warpnet.WarpAddrInfo{}, err
		}
		if info, err = d.internal.Connect(ctx, p.Key, p.Addrs, initiatorWindow); err != nil {
			return warpnet.WarpAddrInfo{}, err
		}
	}
	d.internal.AddPeer(id)
	return info, nil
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
