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

package node

import (
	"context"
	"crypto/ed25519"
	"fmt"
	"sync/atomic"

	"github.com/Masterminds/semver/v3"
	"github.com/Warp-net/warpnet/config"
	"github.com/Warp-net/warpnet/core/crdt/broadcast"
	ratingdb "github.com/Warp-net/warpnet/core/crdt/rating"
	"github.com/Warp-net/warpnet/core/dht"
	"github.com/Warp-net/warpnet/core/handler"
	"github.com/Warp-net/warpnet/core/middleware"
	"github.com/Warp-net/warpnet/core/node"
	"github.com/Warp-net/warpnet/core/ratelimit"
	"github.com/Warp-net/warpnet/core/rating"
	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/warpnet"
	ds "github.com/Warp-net/warpnet/database/datastore"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/security"
	"github.com/ipfs/go-datastore"
	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/p2p/host/peerstore/pstoremem"
	log "github.com/sirupsen/logrus"
)

// PeersRatings is how this node rates its peers: the engine writes it,
// and this node's modules read what follows from it.
type PeersRatings interface {
	Rate(peerID warpnet.WarpPeerID, tier rating.Tier)
	ConnTag(peerID warpnet.WarpPeerID) int
	GossipScore(peerID warpnet.WarpPeerID) float64
	RateMultiplier(peerID warpnet.WarpPeerID) float64
	IsAllowedInDHT(peerID warpnet.WarpPeerID) bool
}

// PeerRater listens to what the modules saw the peers do and rates them.
type PeerRater interface {
	Listen(sources ...<-chan warpnet.PeerEvent)
	View(peerID warpnet.WarpPeerID) (domain.NodeRating, error)
	Own() (domain.NodeRating, error)
	Close() error
}

// RatingProvider is the local storage the rating replica is built on.
type RatingProvider interface {
	Get(ctx context.Context, key ds.Key) ([]byte, error)
	Has(ctx context.Context, key ds.Key) (bool, error)
	GetSize(ctx context.Context, key ds.Key) (int, error)
	Query(ctx context.Context, q ds.Query) (ds.Results, error)
	Put(ctx context.Context, key ds.Key, value []byte) error
	Delete(ctx context.Context, key ds.Key) error
	Sync(ctx context.Context, prefix ds.Key) error
	Close() error
}

// RatingStorer is the replicated record store the rating engine writes to.
type RatingStorer interface {
	Put(recs ...domain.RatingRecord) error
	List(peerID string) ([]domain.RatingRecord, error)
	PeerIDs() ([]string, error)
	DeleteExpired(dimension string, beforeBucket int64) error
	OnPut(hook func(domain.RatingRecord))
	OnDelete(hook func(domain.RatingRecord))
	Close() error
}

type DistributedHashTableDiscoverer interface {
	FindProvidersAsync(ctx context.Context, key warpnet.WarpCID, count int) (ch <-chan warpnet.WarpAddrInfo)
	ClosestPeers() []warpnet.WarpPeerID
	Close()
}

type ModeratorNode struct {
	ctx context.Context

	node    *node.WarpNode
	options []libp2p.Option
	mw      *middleware.WarpMiddleware

	dHashTable DistributedHashTableDiscoverer

	ratingStore RatingProvider
	ratingDb    RatingStorer
	rating      PeerRater
	ratings     PeersRatings

	memoryStoreCloseF func() error

	version *semver.Version
	psk     security.PSK
	privKey ed25519.PrivateKey

	isClosed *atomic.Bool
}

func NewModeratorNode(
	ctx context.Context,
	privKey ed25519.PrivateKey,
	psk security.PSK,
	ownNodeId warpnet.WarpPeerID,
	ratings PeersRatings,
) (_ *ModeratorNode, err error) {
	memoryStore, err := pstoremem.NewPeerstore()
	if err != nil {
		return nil, fmt.Errorf("moderator: fail creating memory peerstore: %w", err)
	}
	// the DHT's provider GC sweeps the store without the provider manager's lock
	mapStore := ds.MutexWrap(datastore.NewMapDatastore())
	// The rating CRDT owns its whole namespace, so it cannot share the
	// datastore the DHT keeps its records in.
	ratingStore := datastore.NewMapDatastore()

	closeF := func() error {
		_ = memoryStore.Close()
		_ = ratingStore.Close()
		return mapStore.Close()
	}

	infos, err := config.Config().Node.AddrInfos()
	if err != nil {
		return nil, err
	}

	dHashTable := dht.NewDHTable(
		ctx,
		dht.RoutingStore(mapStore),
		dht.Ratings(ratings),
		dht.BootstrapNodes(infos...),
		dht.Network(config.Config().Node.Network),
	)

	opts := []libp2p.Option{ //nolint:prealloc
		warpnet.WarpIdentity(privKey),
		libp2p.Peerstore(memoryStore),
		libp2p.PrivateNetwork(warpnet.PSK(psk)),
		libp2p.ListenAddrStrings(
			[]string{
				fmt.Sprintf("/ip6/%s/tcp/%s", config.Config().Node.HostV6, config.Config().Node.Port),
				fmt.Sprintf("/ip4/%s/tcp/%s", config.Config().Node.HostV4, config.Config().Node.Port),
			}...,
		),
		libp2p.Routing(dHashTable.StartRouting),
		warpnet.EnableAutoRelayWithPeerSource(dHashTable.RelayPeerSource, infos, ownNodeId),
	}

	opts = append(opts, warpnet.CommonOptions...)

	mn := &ModeratorNode{
		ctx:               ctx,
		dHashTable:        dHashTable,
		ratingStore:       ratingStore,
		ratings:           ratings,
		memoryStoreCloseF: closeF,
		psk:               psk,
		privKey:           privKey,
		version:           config.Config().Version,
		options:           opts,
		isClosed:          new(atomic.Bool),
	}

	return mn, nil
}

func (mn *ModeratorNode) Start() (err error) {
	if mn == nil {
		panic("moderator: nil node")
	}

	mn.node, err = node.NewWarpNode(mn.ctx, mn.ratings, ratelimit.Settings{}, mn.options...)
	if err != nil {
		return fmt.Errorf("node: failed to init node: %w", err)
	}

	mn.mw = middleware.NewWarpMiddleware(
		mn.node.Node().ID(), nil, ratelimit.NewStreamLimiter(ratelimit.Settings{}, mn.ratings),
	)
	mn.node.SetStreamMiddlewares(
		mn.mw.LoggingMiddleware,
		mn.mw.RateLimiterMiddleware,
		mn.mw.AuthMiddleware,
		mn.mw.IdempotencyMiddleware,
	)

	//nolint:govet
	mn.node.SetStreamHandlers(
		warpnet.WarpStreamHandler{ //nolint:govet
			event.PUBLIC_GET_INFO,
			handler.StreamGetInfoHandler(mn, nil),
		},
	)

	nodeInfo := mn.NodeInfo()

	println()
	fmt.Printf(
		"\033[1mMODERATOR NODE STARTED WITH ID %s AND ADDRESSES %v\033[0m\n",
		nodeInfo.ID.String(), nodeInfo.Addresses,
	)
	println()
	return nil
}

// StartRating rates the peers this node can judge. The process starts it:
// the records ride the pubsub, and a moderator's standing comes from the
// audit, neither of which the node owns.
func (mn *ModeratorNode) StartRating(gossip broadcast.GossipPubSuber, audit <-chan warpnet.PeerEvent) error {
	broadcaster, err := broadcast.NewGossip(mn.ctx, gossip, ratingdb.GossipTopic)
	if err != nil {
		return fmt.Errorf("moderator: failed to start rating gossip broadcaster: %w", err)
	}
	mn.ratingDb, err = ratingdb.New(
		mn.ctx, broadcaster, mn.ratingStore, mn.node.Node(), mn.dHashTable, rating.VerifyRecord, rating.DimensionNames(),
	)
	if err != nil {
		return fmt.Errorf("moderator: failed to initialize rating store: %w", err)
	}
	mn.rating, err = rating.NewEngine(
		mn.ctx, mn.ratingDb, mn.node.Node().Network(), mn.privKey, warpnet.ModeratorNode,
		rating.WithRatings(mn.ratings),
	)
	if err != nil {
		return fmt.Errorf("moderator: failed to start rating engine: %w", err)
	}

	mn.rating.Listen(mn.node.Event(), mn.mw.Event(), audit)
	return nil
}

// SetStreamHandlers registers additional routes after the node is up. The
// moderator uses it for routes whose handler needs the engine, which only
// exists once the moderator itself is running.
func (mn *ModeratorNode) SetStreamHandlers(handlers ...warpnet.WarpStreamHandler) {
	mn.node.SetStreamHandlers(handlers...)
}

func (mn *ModeratorNode) ID() warpnet.WarpPeerID {
	return mn.node.Node().ID()
}

func (mn *ModeratorNode) ClosestPeers() []warpnet.WarpPeerID {
	return mn.dHashTable.ClosestPeers()
}

func (mn *ModeratorNode) Node() warpnet.P2PNode {
	return mn.node.Node()
}

func (mn *ModeratorNode) NodeInfo() warpnet.NodeInfo {
	baseInfo := mn.node.BaseNodeInfo()
	baseInfo.OwnerId = "None"
	baseInfo.Type = warpnet.ModeratorNode
	return baseInfo
}

func (mn *ModeratorNode) GenericStream(nodeIdStr string, path stream.WarpRoute, data any) (_ []byte, err error) {
	nodeId := warpnet.FromStringToPeerID(nodeIdStr)
	if nodeId == "" {
		return nil, fmt.Errorf("moderator: stream: %w: %s", warpnet.ErrMalformedNodeId, nodeIdStr)
	}
	return mn.node.Stream(nodeId, path, data)
}

func (mn *ModeratorNode) SelfStream(_, _ warpnet.WarpPeerID, _ stream.WarpRoute, _ any) (_ []byte, err error) {
	return nil, warpnet.ErrNotImplemented
}

func (mn *ModeratorNode) Stop() {
	defer func() { _ = recover() }()
	if mn == nil {
		return
	}
	mn.isClosed.Store(true)

	if mn.rating != nil {
		_ = mn.rating.Close()
	}
	if mn.ratingDb != nil {
		_ = mn.ratingDb.Close()
	}
	if mn.dHashTable != nil {
		mn.dHashTable.Close()
	}

	if mn.memoryStoreCloseF != nil {
		if err := mn.memoryStoreCloseF(); err != nil {
			log.Errorf("moderator: failed to close memory store: %v", err)
		}
	}
	if mn.mw != nil {
		mn.mw.Close()
	}

	mn.node.StopNode()
}
