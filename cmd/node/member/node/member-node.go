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
	"errors"
	"fmt"
	"slices"

	memberPubSub "github.com/Warp-net/warpnet/cmd/node/member/pubsub"
	"github.com/Warp-net/warpnet/config"
	"github.com/Warp-net/warpnet/core/bridge"
	"github.com/Warp-net/warpnet/core/crdt/broadcast"
	ratingdb "github.com/Warp-net/warpnet/core/crdt/rating"
	"github.com/Warp-net/warpnet/core/crdt/stats"
	"github.com/Warp-net/warpnet/core/dht"
	"github.com/Warp-net/warpnet/core/discovery"
	"github.com/Warp-net/warpnet/core/handler"
	"github.com/Warp-net/warpnet/core/holepunch"
	"github.com/Warp-net/warpnet/core/linked-account"
	"github.com/Warp-net/warpnet/core/mdns"
	"github.com/Warp-net/warpnet/core/meshrelay"
	"github.com/Warp-net/warpnet/core/middleware"
	"github.com/Warp-net/warpnet/core/node"
	"github.com/Warp-net/warpnet/core/notifications"
	"github.com/Warp-net/warpnet/core/ratelimit"
	"github.com/Warp-net/warpnet/core/rating"
	"github.com/Warp-net/warpnet/core/restore"
	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/timeline"
	"github.com/Warp-net/warpnet/core/trust"
	"github.com/Warp-net/warpnet/core/video"
	"github.com/Warp-net/warpnet/core/voicenote"
	"github.com/Warp-net/warpnet/core/wallet"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/security"
	log "github.com/sirupsen/logrus"
)

type MemberNode struct {
	ctx context.Context

	node *node.WarpNode
	opts []warpnet.WarpOption
	mw   *middleware.WarpMiddleware

	discService      DiscoveryHandler
	mdnsService      MDNSStarterCloser
	meshRelay        MeshRelayStarterCloser
	holePuncher      HolePunchRunCloser
	pubsubService    PubSubProvider
	dHashTable       DistributedHashTableCloser
	nodeRepo         NodeProvider
	statsRepo        StatsProvider
	ratingRepo       RatingProvider
	authRepo         AuthProvider
	userRepo         UserProvider
	aliasesRepo      AliasesProvider
	followRepo       FollowStorer
	notifier         notifications.Notifier
	db               Storer
	statsDb          StatsStorer
	ratingDb         RatingStorer
	rating           PeerRater
	ratings          PeersRatings
	trustCircle      TrustCircle
	timeline         Timeline
	voices           VoiceLibrary
	voiceSearch      VoiceSearcher
	events           warpnet.PeerEmitter
	privKey          ed25519.PrivateKey
	walletClient     WalletProvider
	walletRepo       WalletAddressProvider
	videoEditor      VideoEditor
	ownerId, network string
	rateLimits       ratelimit.Settings
}

func NewMemberNode(
	ctx context.Context,
	privKey ed25519.PrivateKey,
	psk security.PSK,
	ownNodeId warpnet.WarpPeerID,
	authRepo AuthProvider,
	db Storer,
	bootstrapNodes []warpnet.WarpAddrInfo,
) (_ *MemberNode, err error) {
	if len(privKey) == 0 {
		return nil, node.ErrPrivateKeyRequired
	}
	nodeRepo := database.NewNodeRepo(db)
	store, err := warpnet.NewPeerstore(ctx, nodeRepo)
	if err != nil {
		return nil, err
	}

	statsRepo := database.NewStatsRepo(db)
	ratingRepo := database.NewRatingRepo(db)
	followRepo := database.NewFollowRepo(db)
	aliasesRepo := database.NewAliasesRepo(db)
	ownerId := authRepo.GetOwner().UserId
	if ownerId == "" {
		ownerId = ownNodeId.String()
	}

	// Apply the owner's configured ActivityPub gateway id (empty falls back to
	// the built-in default) before seeding the entry user and starting discovery.
	if gw, err := database.NewSettingsRepo(db).GetGatewaySettings(); err == nil {
		bridge.SetGatewayNodeID(gw.NodeID)
	}

	rateLimits, _ := database.NewSettingsRepo(db).GetRateLimitSettings()

	networkSettings, err := database.NewSettingsRepo(db).GetNetworkSettings()
	if err != nil {
		return nil, err
	}
	if networkSettings.HostV4 == "" {
		networkSettings.HostV4 = config.Config().Node.HostV4
	}
	if networkSettings.HostV6 == "" {
		networkSettings.HostV6 = config.Config().Node.HostV6
	}
	if networkSettings.Port == "" {
		networkSettings.Port = config.Config().Node.Port
	}
	walletSettings, err := database.NewSettingsRepo(db).GetWalletSettings()
	if err != nil {
		return nil, err
	}
	if walletSettings.Endpoint == "" {
		walletSettings.Endpoint = config.Config().Wallet.Endpoint
	}
	if walletSettings.BinaryPath == "" {
		walletSettings.BinaryPath = config.Config().Wallet.BinaryPath
	}
	meshtasticSettings, err := database.NewSettingsRepo(db).GetMeshtasticSettings()
	if err != nil {
		return nil, err
	}
	if meshtasticSettings.Device == "" {
		meshtasticSettings.Device = config.Config().Node.MeshRelay.Device
	}
	if meshtasticSettings.Channel == 0 {
		meshtasticSettings.Channel = config.Config().Node.MeshRelay.Channel
	}

	userRepo := database.NewUserRepo(db, config.Config().Node.Network)
	bridge.SeedEntryUser(userRepo)

	notifier := notifications.New(
		notifications.NewStoreChannel(database.NewNotificationsRepo(db)),
		notifications.NewEmailChannel(database.NewSettingsRepo(db), notifications.NewSMTPMailer()),
	)

	ratings := rating.NewPeersRatings()
	discService := discovery.NewDiscoveryService(ctx, userRepo, nodeRepo, notifier, ratelimit.NewIPLimiter(rateLimits))
	mdnsService := mdns.NewMulticastDNS(ctx, discService.DiscoveryHandlerMDNS)
	meshRelay := meshrelay.NewMeshRelay(
		ctx, discService.DiscoveryHandlerMeshtastic,
		meshtasticSettings.Device, meshtasticSettings.Channel,
	)

	pubsubService, err := memberPubSub.NewPubSub(
		ctx, ratings, nodeRepo, ownerId, followRepo, userRepo,
		memberPubSub.NewMemberDiscoveryTopicHandler(discService.DiscoveryHandlerPubSub),
	)
	if err != nil {
		return nil, err
	}

	holePuncher := holepunch.NewHolePuncher(ctx,
		holepunch.ProbeNAT(networkSettings.Port, dht.ObserveAddr, dht.MainlineBootstrapNodes()...),
		holepunch.PredictPorts(),
	)

	warpNetwork := config.Config().Node.Network

	dHashTable := dht.NewDHTable(
		ctx,
		dht.RoutingStore(nodeRepo),
		dht.Ratings(ratings),
		dht.AddPeerCallbacks(discService.DiscoveryHandlerDHT),
		dht.KnockCallbacks(holePuncher.HolePunchHandler),
		dht.BootstrapNodes(bootstrapNodes...),
		dht.Network(warpNetwork),
	)

	opts := []warpnet.WarpOption{ //nolint:prealloc
		warpnet.WarpIdentity(privKey),
		warpnet.NewWarpPeerstoreOption(store),
		warpnet.NewWarpPrivateNetworkOption(warpnet.PSK(psk)),
		warpnet.NewListenAddrStringsOption(
			fmt.Sprintf("/ip6/%s/tcp/%s", networkSettings.HostV6, networkSettings.Port),
			fmt.Sprintf("/ip4/%s/tcp/%s", networkSettings.HostV4, networkSettings.Port),
		),
		warpnet.NewRoutingOption(dHashTable.StartRouting),
		node.NewAutoRelayOption(bootstrapNodes, ownNodeId),
		node.NewBlocklistOption(nodeRepo),
		warpnet.NewAddrsFactoryOption(holePuncher.AddrsFactory),
		warpnet.NewHolePunchFilterOption(holePuncher),
	}

	opts = append(opts, warpnet.CommonOptions...)

	walletConfig := wallet.DefaultConfig(
		warpNetwork, walletSettings.BinaryPath, walletSettings.Endpoint,
	)
	walletConfig.Headers = walletSettings.Headers
	walletConfig.Enabled = walletSettings.Enabled
	walletClient := wallet.New(walletConfig)
	walletRepo := database.NewWalletRepo(db)

	mn := &MemberNode{
		ctx:           ctx,
		opts:          opts,
		discService:   discService,
		mdnsService:   mdnsService,
		meshRelay:     meshRelay,
		holePuncher:   holePuncher,
		pubsubService: pubsubService,
		dHashTable:    dHashTable,
		nodeRepo:      nodeRepo,
		ratings:       ratings,
		events:        warpnet.NewPeerEmitter(),
		statsRepo:     statsRepo,
		ratingRepo:    ratingRepo,
		userRepo:      userRepo,
		followRepo:    followRepo,
		aliasesRepo:   aliasesRepo,
		authRepo:      authRepo,
		notifier:      notifier,
		db:            db,
		privKey:       privKey,
		walletClient:  walletClient,
		walletRepo:    walletRepo,
		videoEditor:   video.NewFFmpeg(ratelimit.NewSemaphore(1)),
		ownerId:       ownerId,
		network:       warpNetwork,
		rateLimits:    rateLimits,
	}

	return mn, nil
}

func (m *MemberNode) Start() (err error) {
	m.node, err = node.NewWarpNode(
		m.ctx,
		m.ratings,
		m.rateLimits,
		m.opts...,
	)
	if err != nil {
		return fmt.Errorf("member: failed to start node: %w", err)
	}

	outboxRepo := database.NewOutboxRepo(m.db)
	m.node.SetOutbox(outboxRepo)

	// Discovery first: the gossip listener feeds DiscoveryHandlerPubSub, which
	// reads the fields discService.Run sets. Starting pubsub first races them.
	if err := m.discService.Run(m); err != nil {
		return err
	}
	m.pubsubService.Run(m)

	m.mdnsService.Start(m)
	m.meshRelay.Start(m)
	m.holePuncher.Run(m)

	nodeInfo := m.NodeInfo()

	crdtBroadcaster, err := broadcast.NewGossip(m.ctx, m.pubsubService.Gossip(), stats.GossipTopic)
	if err != nil {
		return fmt.Errorf("member: failed to start crdt gossip broadcaster: %w", err)
	}
	m.statsDb, err = stats.New(
		m.ctx, crdtBroadcaster, m.statsRepo, m.node.Node(), m.dHashTable,
	)
	if err != nil {
		return fmt.Errorf("member: failed to initialize stats store: %w", err)
	}

	ratingBroadcaster, err := broadcast.NewGossip(m.ctx, m.pubsubService.Gossip(), ratingdb.GossipTopic)
	if err != nil {
		return fmt.Errorf("member: failed to start rating gossip broadcaster: %w", err)
	}
	m.ratingDb, err = ratingdb.New(
		m.ctx, ratingBroadcaster, m.ratingRepo, m.node.Node(), m.dHashTable, rating.VerifyRecord, rating.DimensionNames(),
	)
	if err != nil {
		return fmt.Errorf("member: failed to initialize rating store: %w", err)
	}

	m.rating, err = rating.NewEngine(
		m.ctx, m.ratingDb, m.node.Node().Network(), m.privKey, warpnet.MemberNode,
		rating.WithRatings(m.ratings),
	)
	if err != nil {
		return fmt.Errorf("member: failed to start rating engine: %w", err)
	}

	m.mw = middleware.NewWarpMiddleware(
		m.node.Node().ID(), m.aliasesRepo, ratelimit.NewStreamLimiter(m.rateLimits, m.ratings),
	)
	m.node.SetStreamMiddlewares(
		m.mw.LoggingMiddleware,
		m.mw.RateLimiterMiddleware,
		m.mw.AuthMiddleware,
		m.mw.IdempotencyMiddleware,
	)

	m.rating.Listen(m.node.Event(), m.mw.Event(), m.discService.Event(), m.events)

	m.trustCircle = trust.NewCircle(m.ownerId, m.followRepo, m.userRepo, m)
	m.trustCircle.Start()

	m.setupHandlers(m.authRepo, m.userRepo, m.followRepo, outboxRepo, m.db, m.statsDb)
	m.voices.Start()
	if err := m.startVoiceSearch(); err != nil {
		return fmt.Errorf("member: failed to start voice search: %w", err)
	}

	for _, addr := range m.dHashTable.BootstrapNodes() {
		m.SetMaxNodePriority(addr.ID)
	}

	println()
	fmt.Printf(
		"\033[1mNODE STARTED WITH ID %s AND ADDRESSES %v\033[0m\n",
		nodeInfo.ID.String(), nodeInfo.Addresses,
	)
	println()

	return nil
}

func (m *MemberNode) startVoiceSearch() error {
	m.voiceSearch.Start()
	gossip := m.pubsubService.Gossip()
	if err := gossip.SetValidator(event.VoiceDigestsTopic, m.voiceSearch.IsDigestWanted); err != nil {
		return err
	}
	return gossip.SubscribeRaw(event.VoiceDigestsTopic, m.voiceSearch.AddDigest)
}

func (m *MemberNode) Connect(p warpnet.WarpAddrInfo) error {
	if m == nil || m.node == nil {
		return nil
	}

	return m.node.Connect(p)
}

func (m *MemberNode) NodeInfo() warpnet.NodeInfo {
	bi := m.node.BaseNodeInfo()
	bi.OwnerId = m.ownerId
	bi.Network = m.network
	bi.Type = warpnet.MemberNode

	// Devices are persisted under the fat node's own libp2p peer ID by the
	// pair handler (s.Conn().LocalPeer()), not under the owner's user ID,
	// so look them up with the same key here.
	ownerPeerId := bi.ID.String()
	aliases, err := m.aliasesRepo.GetAliases()
	if err != nil {
		log.Infof("member: failed to get devices for owner %s: %s", ownerPeerId, err)
	}
	for _, alias := range aliases {
		// A peer ID holds the binary multihash, so the stored text has to be
		// decoded: converting it encodes the text a second time on the wire.
		id := warpnet.FromStringToPeerID(alias.NodeId)
		if id == "" {
			log.Infof("member: device %s has no valid node id", alias.ID)
			continue
		}
		bi.Aliases = append(bi.Aliases, id)
	}
	return bi
}

func (m *MemberNode) Event() <-chan warpnet.PeerEvent {
	if m.events == nil {
		m.events = warpnet.NewPeerEmitter()
		return m.events
	}
	return m.events
}

func (m *MemberNode) SetNodePriority(pid warpnet.WarpPeerID, r warpnet.WarpReachability) {
	m.node.Prioritizer().SetPriority(pid, r)
}

func (m *MemberNode) SetMaxNodePriority(pid warpnet.WarpPeerID) {
	m.node.Prioritizer().SetMaxPriority(pid)
}

func (m *MemberNode) SetMinNodePriority(pid warpnet.WarpPeerID) {
	m.node.Prioritizer().SetMinPriority(pid)
}

func (m *MemberNode) SelfStream(
	from, to warpnet.WarpPeerID, path stream.WarpRoute, data any,
) (_ []byte, err error) {
	if m == nil || m.node == nil {
		return nil, nil
	}
	return m.node.SelfStream(from, to, path, data)
}

type streamNodeID = string

func (m *MemberNode) GenericStream(nodeIdStr streamNodeID, path stream.WarpRoute, data any) (_ []byte, err error) {
	if m == nil {
		return nil, nil
	}
	if nodeIdStr == "" {
		return nil, fmt.Errorf("member: stream: %w", warpnet.ErrEmptyNodeId)
	}

	nodeId := warpnet.FromStringToPeerID(nodeIdStr)
	if nodeId == "" {
		return nil, fmt.Errorf("member: stream: %w: %s", warpnet.ErrMalformedNodeId, nodeIdStr)
	}

	bt, err := m.node.Stream(nodeId, path, data)
	if errors.Is(err, warpnet.ErrNodeIsOffline) {
		m.setUserOffline(nodeIdStr)
	}
	return bt, err
}

func (m *MemberNode) IsRouteUnknown(nodeIdStr streamNodeID, path stream.WarpRoute) bool {
	host, nodeId := m.node.Node(), warpnet.FromStringToPeerID(nodeIdStr)
	connectedness := host.Network().Connectedness(nodeId)
	if connectedness != warpnet.Connected && connectedness != warpnet.Limited {
		return false
	}
	protocols, err := host.Peerstore().GetProtocols(nodeId)
	return err == nil && len(protocols) > 0 && !slices.Contains(protocols, path.ProtocolID())
}

func (m *MemberNode) setUserOffline(nodeIdStr streamNodeID) {
	if m == nil {
		return
	}
	u, err := m.userRepo.GetByNodeID(nodeIdStr)
	if errors.Is(err, database.ErrUserNotFound) {
		return
	}
	if err != nil {
		log.Warningf("member: stream: failed to get user: %v", err)
		return
	}
	if u.IsOffline {
		return
	}
	_, err = m.userRepo.Update(u.Id, domain.User{IsOffline: true, RoundTripTime: u.RoundTripTime})
	// The flag is monotonic: a commit conflict means a concurrent
	// stream failure already stored the same thing — not an error.
	if err != nil && !errors.Is(err, database.ErrConflict) {
		log.Warningf("member: stream: failed to set user offline: %v", err)
	}
}

// memberRepos bundles every repo the member node's handlers need.
// Built once in setupHandlers and threaded through the per-feature
// handler-list builders below so the registration func itself stays
// small (golangci-lint maintidx).
type memberRepos struct {
	timelineRepo     TimelineProvider
	tweetRepo        TweetsProvider
	reactionRepo     ReactionsProvider
	pollRepo         PollProvider
	chatRepo         ChatProvider
	mediaRepo        MediaProvider
	chatMediaRepo    MediaProvider
	copyRepo         MediaProvider
	notificationRepo NotificationProvider
	settingsRepo     SettingsProvider
	bookmarkRepo     BookmarkProvider
	blocksRepo       BlocksProvider
	mutesRepo        MutesProvider
	subsRepo         SubscriptionProvider
	filterRepo       FilterProvider
	orderRepo        OrderProvider
	outboxRepo       DeliveryProvider
	voiceRepo        VoiceProvider
}

func (m *MemberNode) setupHandlers(
	authRepo AuthProvider,
	userRepo UserProvider,
	followRepo FollowStorer,
	outboxRepo DeliveryProvider,
	db Storer,
	statsDB StatsStorer,
) {
	if m == nil {
		panic("member: setup handlers: nil node")
	}

	r := &memberRepos{
		timelineRepo:     database.NewTimelineRepo(db),
		tweetRepo:        database.NewTweetRepo(db, statsDB),
		reactionRepo:     database.NewReactionRepo(db, statsDB),
		pollRepo:         database.NewPollRepo(db, statsDB),
		chatRepo:         database.NewChatRepo(db),
		mediaRepo:        database.NewMediaRepo(db),
		chatMediaRepo:    database.NewChatMediaRepo(db),
		copyRepo:         database.NewSponsoredMediaRepo(db),
		notificationRepo: database.NewNotificationsRepo(db),
		settingsRepo:     database.NewSettingsRepo(db),
		bookmarkRepo:     database.NewBookmarkRepo(db),
		blocksRepo:       database.NewBlocksRepo(db),
		mutesRepo:        database.NewMutesRepo(db),
		subsRepo:         database.NewSubscriptionsRepo(db),
		filterRepo:       database.NewFilterRepo(db),
		orderRepo:        database.NewOrderRepo(db),
		outboxRepo:       outboxRepo,
		voiceRepo:        database.NewVoiceRepo(db),
	}
	m.timeline = timeline.NewTimeline(m.ownerId, r.timelineRepo, r.tweetRepo, followRepo, r.mutesRepo, userRepo, m, m.pubsubService)
	freeSpace := func() (uint64, error) { return voicenote.FreeSpace(db.Path()) }
	m.voiceSearch = voicenote.NewSearcher(
		m.ownerId, m.node.Node().ID().String(), r.voiceRepo, userRepo, followRepo, m.trustCircle, r.blocksRepo,
		m, m.node.Node().Network(), m.pubsubService.Gossip(),
	)
	m.voices = voicenote.NewLibrary(
		m.ownerId, m.node.Node().ID().String(), r.voiceRepo, userRepo, followRepo, m, m.pubsubService, freeSpace, m.voiceSearch,
	)

	hs := make([]warpnet.WarpStreamHandler, 0, 80)
	hs = append(hs, m.adminHandlers(authRepo, db, r)...)
	hs = append(hs, m.tweetHandlers(authRepo, userRepo, r)...)
	hs = append(hs, m.engagementHandlers(userRepo, r)...)
	hs = append(hs, m.followHandlers(authRepo, userRepo, followRepo)...)
	hs = append(hs, m.followRequestHandlers(followRepo)...)
	hs = append(hs, m.filterHandlers(r)...)
	hs = append(hs, m.userHandlers(authRepo, userRepo, followRepo, r)...)
	hs = append(hs, m.chatHandlers(authRepo, userRepo, r)...)
	hs = append(hs, m.mediaHandlers(userRepo, r)...)
	hs = append(hs, m.voiceHandlers(authRepo, userRepo, r)...)
	hs = append(hs, m.notificationHandlers(authRepo, r)...)
	hs = append(hs, m.settingsHandlers(authRepo, r)...)
	hs = append(hs, m.socialFilterHandlers(authRepo, userRepo, r)...)
	hs = append(hs, m.bookmarksHandlers(r)...)
	hs = append(hs, m.walletHandlers(authRepo, userRepo, r)...)
	hs = append(hs, m.sponsoredHandlers(authRepo, userRepo, r)...)

	m.node.SetStreamHandlers(hs...)
}

//nolint:govet
func (m *MemberNode) adminHandlers(
	authRepo AuthProvider,
	db Storer,
	r *memberRepos,
) []warpnet.WarpStreamHandler {
	return []warpnet.WarpStreamHandler{
		{
			event.PRIVATE_POST_PAIR,
			handler.StreamNodesPairingHandler(authRepo, m.aliasesRepo, m),
		},
		{
			event.PRIVATE_GET_DEVICES,
			handler.StreamGetDevicesHandler(m.aliasesRepo),
		},
		{
			event.PRIVATE_DELETE_DEVICE,
			handler.StreamDeleteDeviceHandler(m.aliasesRepo),
		},
		{
			event.PUBLIC_GET_INFO,
			handler.StreamGetInfoHandler(m, m.discService.DiscoveryHandlerStream),
		},
		{
			event.PUBLIC_POST_RELAY_REFUSE_RESERVATION,
			handler.StreamRefuseReservationHandler(m.node),
		},
		{
			event.PRIVATE_GET_STATS,
			handler.StreamGetStatsHandler(m, db),
		},
		{
			event.PRIVATE_GET_RATING,
			handler.StreamGetOwnRatingHandler(m.rating),
		},
		{
			event.PUBLIC_GET_RATING,
			handler.StreamGetRatingHandler(m.rating),
		},
		{
			event.PUBLIC_POST_MODERATION_RESULT,
			handler.StreamModerationResultHandler(
				m.notifier, r.tweetRepo, m.userRepo, r.timelineRepo, authRepo, m.events,
			),
		},
		{
			event.PUBLIC_POST_REPORT,
			handler.StreamReportHandler(m.pubsubService, authRepo),
		},
	}
}

//nolint:govet
func (m *MemberNode) tweetHandlers(
	authRepo AuthProvider,
	userRepo UserProvider,
	r *memberRepos,
) []warpnet.WarpStreamHandler {
	return []warpnet.WarpStreamHandler{
		{
			event.PRIVATE_GET_TIMELINE,
			handler.StreamTimelineHandler(r.timelineRepo, r.mutesRepo),
		},
		{
			event.PRIVATE_GET_DELIVERY,
			handler.StreamGetDeliveryHandler(r.outboxRepo),
		},
		{
			event.PRIVATE_POST_TWEET,
			handler.StreamNewTweetHandler(m.pubsubService, authRepo, r.tweetRepo, r.timelineRepo, m.followRepo, userRepo, m.notifier, m, m.timeline),
		},
		{
			event.PUBLIC_POST_MENTION,
			handler.StreamMentionHandler(userRepo, m.notifier, m),
		},
		{
			event.PUBLIC_POST_REPLY,
			handler.StreamNewReplyHandler(r.tweetRepo, userRepo, m.notifier, m, m.ratings),
		},
		{
			event.PUBLIC_POST_REPLY_EDIT,
			handler.StreamEditReplyHandler(r.tweetRepo, userRepo, m),
		},
		{
			event.PUBLIC_DELETE_REPLY,
			handler.StreamDeleteReplyHandler(r.tweetRepo, userRepo, m),
		},
		{
			event.PRIVATE_POST_IMPORT_TWITTER_TWEET,
			handler.StreamImportTweetHandler(m, m.privKey, r.tweetRepo, r.mediaRepo, userRepo),
		},
		{
			event.PRIVATE_DELETE_TWEET,
			handler.StreamDeleteTweetHandler(m.pubsubService, authRepo, r.tweetRepo, r.timelineRepo, r.reactionRepo, r.mediaRepo, m, userRepo),
		},
		{
			event.PUBLIC_POST_TIMELINE,
			handler.StreamTimelineNewTweetHandler(m.timeline, userRepo, m.ratings, r.copyRepo),
		},
		{
			event.PUBLIC_DELETE_TIMELINE,
			handler.StreamTimelineDeleteTweetHandler(m.timeline, userRepo),
		},
		{
			event.PUBLIC_GET_TWEETS,
			handler.StreamGetTweetsHandler(r.tweetRepo, userRepo, m, r.copyRepo, authRepo),
		},
		{
			event.PUBLIC_GET_REPLIES,
			handler.StreamGetUserRepliesHandler(r.tweetRepo, userRepo, m),
		},
		{
			event.PUBLIC_GET_TWEET,
			handler.StreamGetTweetHandler(r.tweetRepo, authRepo, userRepo, m),
		},
		{
			event.PUBLIC_GET_TWEET_STATS,
			handler.StreamGetTweetStatsHandler(r.tweetRepo, authRepo, r.reactionRepo, r.tweetRepo, r.tweetRepo, userRepo, m),
		},
		{
			event.PRIVATE_POST_TWEET_EDIT,
			handler.StreamEditTweetHandler(r.tweetRepo, r.timelineRepo, userRepo, m),
		},
		{
			event.PUBLIC_POST_PIN,
			handler.StreamPinTweetHandler(r.tweetRepo, userRepo),
		},
		{
			event.PUBLIC_POST_UNPIN,
			handler.StreamUnpinTweetHandler(r.tweetRepo, userRepo),
		},
		{
			event.PUBLIC_POST_RETWEET,
			handler.StreamNewReTweetHandler(userRepo, r.tweetRepo, r.timelineRepo, m.notifier, m),
		},
		{
			event.PUBLIC_POST_UNRETWEET,
			handler.StreamUnretweetHandler(r.tweetRepo, userRepo, r.timelineRepo, m, m.followRepo),
		},
	}
}

//nolint:govet
func (m *MemberNode) engagementHandlers(
	userRepo UserProvider,
	r *memberRepos,
) []warpnet.WarpStreamHandler {
	return []warpnet.WarpStreamHandler{
		{
			event.PUBLIC_POST_REACT,
			handler.StreamReactionHandler(r.reactionRepo, userRepo, m.notifier, m, m.timeline),
		},
		{
			event.PUBLIC_POST_UNREACT,
			handler.StreamUnreactionHandler(r.reactionRepo, userRepo, m),
		},
		{
			event.PUBLIC_POST_VIEW,
			handler.StreamViewHandler(r.tweetRepo, userRepo, m),
		},
		{
			event.PUBLIC_GET_TWEET_REACTORS,
			handler.StreamGetTweetReactorsHandler(r.reactionRepo, userRepo, m),
		},
		{
			event.PUBLIC_GET_TWEET_RETWEETERS,
			handler.StreamGetTweetRetweetersHandler(r.tweetRepo, userRepo, m),
		},
		{
			event.PRIVATE_GET_REACTIONS,
			handler.StreamGetReactionsHandler(r.reactionRepo),
		},
		{
			event.PUBLIC_POST_POLL_VOTE,
			handler.StreamPollVoteHandler(r.pollRepo, r.tweetRepo, userRepo, m),
		},
		{
			event.PUBLIC_GET_POLL,
			handler.StreamGetPollHandler(r.pollRepo, r.tweetRepo, userRepo, m),
		},
	}
}

//nolint:govet
func (m *MemberNode) followHandlers(
	authRepo AuthProvider,
	userRepo UserProvider,
	followRepo FollowStorer,
) []warpnet.WarpStreamHandler {
	return []warpnet.WarpStreamHandler{
		{
			event.PUBLIC_POST_FOLLOW,
			handler.StreamFollowHandler(m.pubsubService, followRepo, authRepo, userRepo, m.notifier, m),
		},
		{
			event.PUBLIC_POST_IS_FOLLOWING,
			handler.StreamIsFollowingHandler(followRepo, authRepo),
		},
		{
			event.PUBLIC_POST_IS_FOLLOWER,
			handler.StreamIsFollowerHandler(followRepo, authRepo),
		},
		{
			event.PUBLIC_POST_UNFOLLOW,
			handler.StreamUnfollowHandler(m.pubsubService, followRepo, authRepo, userRepo, m),
		},
		{
			event.PUBLIC_GET_FOLLOWERS,
			handler.StreamGetFollowersHandler(authRepo, userRepo, followRepo, m),
		},
		{
			event.PUBLIC_GET_FOLLOWINGS,
			handler.StreamGetFollowingsHandler(authRepo, userRepo, followRepo, m),
		},
		{
			event.PRIVATE_GET_TRUST,
			handler.StreamGetTrustHandler(m.trustCircle),
		},
	}
}

//nolint:govet
func (m *MemberNode) followRequestHandlers(
	followRepo FollowStorer,
) []warpnet.WarpStreamHandler {
	return []warpnet.WarpStreamHandler{
		{
			event.PRIVATE_GET_FOLLOW_REQUESTS,
			handler.StreamGetFollowRequestsHandler(followRepo),
		},
		{
			event.PRIVATE_POST_FOLLOW_REQUEST_AUTHORIZE,
			handler.StreamAuthorizeFollowRequestHandler(followRepo),
		},
		{
			event.PRIVATE_POST_FOLLOW_REQUEST_REJECT,
			handler.StreamRejectFollowRequestHandler(followRepo),
		},
	}
}

//nolint:govet
func (m *MemberNode) filterHandlers(r *memberRepos) []warpnet.WarpStreamHandler {
	return []warpnet.WarpStreamHandler{
		{
			event.PRIVATE_GET_SETTINGS_FILTER,
			handler.StreamGetFilterHandler(r.filterRepo),
		},
		{
			event.PRIVATE_GET_SETTINGS_FILTERS,
			handler.StreamGetFiltersHandler(r.filterRepo),
		},
		{
			event.PRIVATE_POST_SETTINGS_FILTER,
			handler.StreamNewFilterHandler(r.filterRepo),
		},
		{
			event.PRIVATE_POST_SETTINGS_FILTER_UPDATE,
			handler.StreamUpdateFilterHandler(r.filterRepo),
		},
		{
			event.PRIVATE_DELETE_SETTINGS_FILTER,
			handler.StreamDeleteFilterHandler(r.filterRepo),
		},
		{
			event.PRIVATE_POST_SETTINGS_FILTER_KEYWORD,
			handler.StreamAddFilterKeywordHandler(r.filterRepo),
		},
		{
			event.PRIVATE_POST_SETTINGS_FILTER_KEYWORD_UPDATE,
			handler.StreamUpdateFilterKeywordHandler(r.filterRepo),
		},
		{
			event.PRIVATE_DELETE_SETTINGS_FILTER_KEYWORD,
			handler.StreamDeleteFilterKeywordHandler(r.filterRepo),
		},
	}
}

//nolint:govet
func (m *MemberNode) sponsoredHandlers(
	authRepo AuthProvider,
	userRepo UserProvider,
	r *memberRepos,
) []warpnet.WarpStreamHandler {
	firstNodePrivateKey := authRepo.GetFirstNodePrivateKey() // the wallet derives from it, so a new login keeps the wallet
	//nolint:govet
	return []warpnet.WarpStreamHandler{
		{
			event.PRIVATE_POST_SPONSORED_TWEET,
			handler.StreamNewSponsoredTweetHandler(m.pubsubService, authRepo, r.tweetRepo, r.timelineRepo, r.mediaRepo, r.copyRepo, m.walletClient),
		},
		{
			event.PUBLIC_GET_SPONSORED_TWEET,
			handler.StreamGetSponsoredTweetHandler(authRepo, m.privKey, r.tweetRepo, r.orderRepo, r.mediaRepo, r.copyRepo, userRepo, m, m.videoEditor),
		},
		{
			event.PRIVATE_POST_SPONSORED_ORDER,
			handler.StreamNewOrderHandler(authRepo, firstNodePrivateKey, m.walletClient, r.orderRepo, userRepo, m),
		},
		{
			event.PRIVATE_GET_SPONSORED_QUOTE,
			handler.StreamGetOrderQuoteHandler(authRepo, firstNodePrivateKey, m.walletClient, userRepo, m),
		},
		{
			event.PUBLIC_POST_SPONSORED_ORDER,
			handler.StreamVerifyOrderHandler(authRepo, firstNodePrivateKey, m.walletClient, r.tweetRepo, r.orderRepo, userRepo, m.notifier, m, r.settingsRepo),
		},
		{
			event.PRIVATE_GET_SPONSORED_BUYER,
			handler.StreamGetCopyBuyerHandler(authRepo, authRepo.ListNodePrivateKeys(), r.tweetRepo, r.orderRepo, r.mediaRepo, r.copyRepo, m.videoEditor),
		},
		{
			event.PRIVATE_GET_SPONSORED_ORDERS,
			handler.StreamGetOrdersHandler(authRepo, r.orderRepo),
		},
		{
			event.PUBLIC_GET_SPONSORED_IMAGE,
			handler.StreamGetSponsoredImageHandler(m, m.privKey, r.mediaRepo, r.copyRepo, userRepo),
		},
		{
			event.PUBLIC_GET_SPONSORED_VIDEO,
			handler.StreamGetSponsoredVideoHandler(m, m.privKey, r.mediaRepo, r.copyRepo, userRepo),
		},
	}
}

func (m *MemberNode) walletHandlers(authRepo AuthProvider, userRepo UserProvider, r *memberRepos) []warpnet.WarpStreamHandler {
	firstNodePrivateKey := authRepo.GetFirstNodePrivateKey() // the wallet derives from it, so a new login keeps the wallet
	//nolint:govet
	return []warpnet.WarpStreamHandler{
		{
			event.PRIVATE_GET_WALLET,
			handler.StreamGetWalletHandler(authRepo, firstNodePrivateKey, m.walletClient),
		},
		{
			event.PRIVATE_GET_WALLET_ADDRESS,
			handler.StreamGetOwnWalletAddressHandler(authRepo, firstNodePrivateKey, m.walletClient),
		},
		{
			event.PRIVATE_GET_WALLET_HISTORY,
			handler.StreamGetWalletHistoryHandler(authRepo, firstNodePrivateKey, m.walletClient),
		},
		{
			event.PRIVATE_GET_WALLET_KEY,
			handler.StreamGetWalletKeyHandler(authRepo, firstNodePrivateKey, m.walletClient),
		},
		{
			event.PRIVATE_POST_WALLET_SEND,
			handler.StreamWalletSendHandler(authRepo, firstNodePrivateKey, m.walletClient),
		},
		{
			event.PRIVATE_POST_WALLET_STAKE,
			handler.StreamWalletStakeHandler(authRepo, firstNodePrivateKey, m.walletClient),
		},
		{
			event.PRIVATE_POST_WALLET_UNSTAKE,
			handler.StreamWalletUnstakeHandler(authRepo, firstNodePrivateKey, m.walletClient),
		},
		{
			event.PRIVATE_POST_WALLET_WITHDRAW,
			handler.StreamWalletWithdrawHandler(authRepo, firstNodePrivateKey, m.walletClient),
		},
		{
			event.PRIVATE_GET_WALLET_CONTACTS,
			handler.StreamGetWalletContactsHandler(
				authRepo, m.privKey, m.walletClient, m.walletRepo, m.followRepo, m.userRepo, m,
			),
		},
		{
			event.PUBLIC_GET_WALLET_ADDRESS,
			handler.StreamGetWalletAddressHandler(authRepo, firstNodePrivateKey, m.walletClient, r.orderRepo, userRepo, r.settingsRepo),
		},
	}
}

//nolint:govet
func (m *MemberNode) settingsHandlers(authRepo AuthProvider, r *memberRepos) []warpnet.WarpStreamHandler {
	networkDefaults := domain.NetworkSettings{
		HostV4:    config.Config().Node.HostV4,
		HostV6:    config.Config().Node.HostV6,
		Port:      config.Config().Node.Port,
		Bootstrap: config.Config().Node.Bootstrap,
	}
	walletDefaults := domain.WalletSettings{
		Endpoint:   config.Config().Wallet.Endpoint,
		BinaryPath: config.Config().Wallet.BinaryPath,
	}
	meshtasticDefaults := domain.MeshtasticSettings{
		Device:  config.Config().Node.MeshRelay.Device,
		Channel: config.Config().Node.MeshRelay.Channel,
	}
	return []warpnet.WarpStreamHandler{
		{
			event.PRIVATE_GET_SETTINGS_NOTIFICATION,
			handler.StreamGetNotificationSettingsHandler(r.settingsRepo, authRepo),
		},
		{
			event.PRIVATE_POST_SETTINGS_NOTIFICATION,
			handler.StreamUpdateNotificationSettingsHandler(r.settingsRepo, authRepo),
		},
		{
			event.PRIVATE_GET_SETTINGS_GATEWAY,
			handler.StreamGetGatewaySettingsHandler(r.settingsRepo),
		},
		{
			event.PRIVATE_POST_SETTINGS_GATEWAY,
			handler.StreamUpdateGatewaySettingsHandler(r.settingsRepo),
		},
		{
			event.PRIVATE_GET_SETTINGS_RATELIMIT,
			handler.StreamGetRateLimitSettingsHandler(r.settingsRepo),
		},
		{
			event.PRIVATE_GET_SETTINGS_SPONSORED,
			handler.StreamGetSponsoredSettingsHandler(r.settingsRepo),
		},
		{
			event.PRIVATE_POST_SETTINGS_SPONSORED,
			handler.StreamUpdateSponsoredSettingsHandler(r.settingsRepo),
		},
		{
			event.PRIVATE_POST_SETTINGS_RATELIMIT,
			handler.StreamUpdateRateLimitSettingsHandler(r.settingsRepo),
		},
		{
			event.PRIVATE_GET_SETTINGS_NETWORK,
			handler.StreamGetNetworkSettingsHandler(r.settingsRepo, networkDefaults),
		},
		{
			event.PRIVATE_POST_SETTINGS_NETWORK,
			handler.StreamUpdateNetworkSettingsHandler(r.settingsRepo),
		},
		{
			event.PRIVATE_GET_SETTINGS_WALLET,
			handler.StreamGetWalletSettingsHandler(r.settingsRepo, walletDefaults),
		},
		{
			event.PRIVATE_POST_SETTINGS_WALLET,
			handler.StreamUpdateWalletSettingsHandler(r.settingsRepo, m.walletClient),
		},
		{
			event.PRIVATE_GET_SETTINGS_MESHTASTIC,
			handler.StreamGetMeshtasticSettingsHandler(r.settingsRepo, meshtasticDefaults),
		},
		{
			event.PRIVATE_POST_SETTINGS_MESHTASTIC,
			handler.StreamUpdateMeshtasticSettingsHandler(r.settingsRepo),
		},
		{
			event.PRIVATE_GET_SETTINGS_RECOVERY,
			handler.StreamGetRecoveryPhraseHandler(authRepo),
		},
	}
}

//nolint:govet
func (m *MemberNode) userHandlers(
	authRepo AuthProvider,
	userRepo UserProvider,
	followRepo FollowStorer,
	r *memberRepos,
) []warpnet.WarpStreamHandler {
	restorer := restore.NewRestorer(authRepo, userRepo, r.tweetRepo, r.mediaRepo, followRepo, m)
	return []warpnet.WarpStreamHandler{
		{
			event.PUBLIC_GET_USER,
			handler.StreamGetUserHandler(r.tweetRepo, followRepo, userRepo, authRepo, m),
		},
		{
			event.PRIVATE_GET_USER_STATUS,
			handler.StreamGetUserStatusHandler(userRepo, authRepo, m),
		},
		{
			event.PRIVATE_GET_USER_LINKED,
			handler.StreamGetUserLinkedHandler(userRepo, linked_account.NewChecker()),
		},
		{
			event.PUBLIC_GET_USERS,
			handler.StreamGetUsersHandler(userRepo, m),
		},
		{
			event.PUBLIC_GET_USERS_SEARCH,
			handler.StreamSearchUsersHandler(userRepo, ratelimit.NewSemaphore(2)),
		},
		{
			event.PRIVATE_POST_RESTORE,
			handler.StreamRestoreHandler(authRepo, restorer),
		},
		{
			event.PUBLIC_GET_WHOTOFOLLOW,
			handler.StreamGetWhoToFollowHandler(authRepo, userRepo, followRepo, m),
		},
		{
			event.PRIVATE_POST_USER,
			handler.StreamUpdateProfileHandler(authRepo, userRepo),
		},
		{
			event.PRIVATE_POST_SUBSCRIBE_USER,
			handler.StreamSubscribeUserHandler(r.subsRepo),
		},
		{
			event.PRIVATE_POST_UNSUBSCRIBE_USER,
			handler.StreamUnsubscribeUserHandler(r.subsRepo),
		},
	}
}

//nolint:govet
func (m *MemberNode) chatHandlers(
	authRepo AuthProvider,
	userRepo UserProvider,
	r *memberRepos,
) []warpnet.WarpStreamHandler {
	return []warpnet.WarpStreamHandler{
		{
			event.PUBLIC_POST_CHAT,
			handler.StreamCreateChatHandler(r.chatRepo, userRepo, m),
		},
		{
			event.PRIVATE_DELETE_CHAT,
			handler.StreamDeleteChatHandler(r.chatRepo, authRepo),
		},
		{
			event.PRIVATE_GET_CHATS,
			handler.StreamGetUserChatsHandler(r.chatRepo, authRepo),
		},
		{
			event.PUBLIC_POST_MESSAGE,
			handler.StreamNewMessageHandler(r.chatRepo, userRepo, m.notifier, m),
		},
		{
			event.PRIVATE_DELETE_MESSAGE,
			handler.StreamDeleteMessageHandler(r.chatRepo, authRepo),
		},
		{
			event.PRIVATE_GET_MESSAGE,
			handler.StreamGetMessageHandler(r.chatRepo, authRepo),
		},
		{
			event.PRIVATE_GET_MESSAGES,
			handler.StreamGetMessagesHandler(r.chatRepo, authRepo),
		},
		{
			event.PRIVATE_GET_CHAT,
			handler.StreamGetUserChatHandler(r.chatRepo, authRepo),
		},
	}
}

//nolint:govet
func (m *MemberNode) mediaHandlers(
	userRepo UserProvider,
	r *memberRepos,
) []warpnet.WarpStreamHandler {
	return []warpnet.WarpStreamHandler{
		{
			event.PRIVATE_POST_UPLOAD_IMAGE,
			handler.StreamUploadImageHandler(m, m.privKey, r.mediaRepo, userRepo, r.copyRepo),
		},
		{
			event.PUBLIC_GET_IMAGE,
			handler.StreamGetImageHandler(m, r.mediaRepo, userRepo, r.copyRepo),
		},
		{
			event.PRIVATE_POST_UPLOAD_VIDEO,
			handler.StreamUploadVideoHandler(m, m.privKey, r.mediaRepo, userRepo),
		},
		{
			event.PUBLIC_GET_VIDEO,
			handler.StreamGetVideoHandler(m, r.mediaRepo, userRepo),
		},
		{
			event.PRIVATE_POST_UPLOAD_CHAT_IMAGE,
			handler.StreamUploadImageHandler(m, m.privKey, r.chatMediaRepo, userRepo, r.copyRepo),
		},
		{
			event.PUBLIC_GET_CHAT_IMAGE,
			handler.StreamGetChatImageHandler(m, r.chatMediaRepo, r.chatRepo, userRepo),
		},
		{
			event.PRIVATE_POST_UPLOAD_CHAT_VIDEO,
			handler.StreamUploadVideoHandler(m, m.privKey, r.chatMediaRepo, userRepo),
		},
		{
			event.PUBLIC_GET_CHAT_VIDEO,
			handler.StreamGetChatVideoHandler(m, r.chatMediaRepo, r.chatRepo, userRepo),
		},
	}
}

//nolint:govet
func (m *MemberNode) voiceHandlers(authRepo AuthProvider, userRepo UserProvider, r *memberRepos) []warpnet.WarpStreamHandler {
	return []warpnet.WarpStreamHandler{
		{
			event.PRIVATE_POST_UPLOAD_VOICE,
			handler.StreamUploadVoiceHandler(m.voices),
		},
		{
			event.PRIVATE_POST_VOICE_EDIT,
			handler.StreamEditVoiceHandler(authRepo, r.voiceRepo),
		},
		{
			event.PRIVATE_POST_VOICE_MOVE,
			handler.StreamMoveVoiceHandler(authRepo, r.voiceRepo),
		},
		{
			event.PRIVATE_DELETE_VOICE,
			handler.StreamDeleteVoiceHandler(authRepo, r.voiceRepo),
		},
		{
			event.PRIVATE_POST_VOICE_COPY,
			handler.StreamCopyVoiceHandler(m.voices),
		},
		{
			event.PUBLIC_GET_VOICES,
			handler.StreamGetVoicesHandler(m, r.voiceRepo, m.voices),
		},
		{
			event.PUBLIC_GET_VOICE,
			handler.StreamGetVoiceHandler(m, r.voiceRepo, m.voices),
		},
		{
			event.PUBLIC_GET_VOICE_SOUND,
			handler.StreamGetVoiceSoundHandler(m, r.voiceRepo, m.voices),
		},
		{
			event.PRIVATE_POST_VOICE_ALBUM,
			handler.StreamRenameAlbumHandler(authRepo, r.voiceRepo),
		},
		{
			event.PRIVATE_DELETE_VOICE_ALBUM,
			handler.StreamDeleteAlbumHandler(authRepo, r.voiceRepo),
		},
		{
			event.PUBLIC_POST_VOICE_UPDATE,
			handler.StreamVoiceUpdateHandler(userRepo, m.voices),
		},
		{
			event.PRIVATE_GET_VOICE_UPDATES,
			handler.StreamGetVoiceUpdatesHandler(m.voices),
		},
		{
			event.PRIVATE_POST_VOICE_STATUS,
			handler.StreamSetVoiceStatusHandler(m.voices),
		},
		{
			event.PRIVATE_GET_VOICE_SEARCH,
			handler.StreamSearchVoicesHandler(m.voiceSearch),
		},
		{
			event.PUBLIC_GET_VOICE_SEARCH,
			handler.StreamSearchOwnVoicesHandler(m.voiceSearch),
		},
		{
			event.PUBLIC_GET_VOICE_DIGESTS,
			handler.StreamGetVoiceDigestsHandler(m.voiceSearch),
		},
		{
			event.PUBLIC_GET_VOICE_STATUS,
			handler.StreamGetVoiceStatusHandler(m, m.voices),
		},
	}
}

//nolint:govet
func (m *MemberNode) notificationHandlers(
	authRepo AuthProvider,
	r *memberRepos,
) []warpnet.WarpStreamHandler {
	return []warpnet.WarpStreamHandler{
		{
			event.PRIVATE_GET_NOTIFICATIONS,
			handler.StreamGetNotificationsHandler(r.notificationRepo, authRepo),
		},
		{
			event.PRIVATE_GET_PUSHES,
			handler.StreamGetPushesHandler(r.notificationRepo, authRepo),
		},
		{
			event.PRIVATE_GET_NOTIFICATION,
			handler.StreamGetNotificationHandler(r.notificationRepo, authRepo),
		},
		{
			event.PRIVATE_POST_NOTIFICATION_READ,
			handler.StreamMarkNotificationReadHandler(r.notificationRepo, authRepo),
		},
		{
			event.PRIVATE_POST_NOTIFICATIONS_READ,
			handler.StreamMarkAllNotificationsReadHandler(r.notificationRepo, authRepo),
		},
	}
}

//nolint:govet
func (m *MemberNode) socialFilterHandlers(
	authRepo AuthProvider,
	userRepo UserProvider,
	r *memberRepos,
) []warpnet.WarpStreamHandler {
	return []warpnet.WarpStreamHandler{
		{
			event.PRIVATE_POST_SETTINGS_BLOCK,
			handler.StreamBlockHandler(r.blocksRepo, userRepo, m.nodeRepo),
		},
		{
			event.PRIVATE_POST_SETTINGS_UNBLOCK,
			handler.StreamUnblockHandler(r.blocksRepo, userRepo, m.nodeRepo),
		},
		{
			event.PRIVATE_GET_SETTINGS_BLOCKS,
			handler.StreamGetBlocksHandler(r.blocksRepo),
		},
		{
			event.PRIVATE_POST_SETTINGS_MUTE,
			handler.StreamMuteHandler(r.mutesRepo, authRepo),
		},
		{
			event.PRIVATE_POST_SETTINGS_UNMUTE,
			handler.StreamUnmuteHandler(r.mutesRepo),
		},
		{
			event.PRIVATE_GET_SETTINGS_MUTES,
			handler.StreamGetMutesHandler(r.mutesRepo),
		},
	}
}

//nolint:govet
func (m *MemberNode) bookmarksHandlers(r *memberRepos) []warpnet.WarpStreamHandler {
	return []warpnet.WarpStreamHandler{
		{
			event.PRIVATE_POST_BOOKMARK,
			handler.StreamBookmarkHandler(r.bookmarkRepo),
		},
		{
			event.PRIVATE_POST_UNBOOKMARK,
			handler.StreamUnbookmarkHandler(r.bookmarkRepo),
		},
		{
			event.PRIVATE_GET_BOOKMARKS,
			handler.StreamGetBookmarksHandler(r.bookmarkRepo),
		},
	}
}

func (m *MemberNode) SetStreamHandlers(hs ...warpnet.WarpStreamHandler) {
	m.node.SetStreamHandlers(hs...)
}

func (m *MemberNode) Node() warpnet.P2PNode {
	if m == nil || m.node == nil {
		return nil
	}
	return m.node.Node()
}

func (m *MemberNode) Peerstore() warpnet.WarpPeerstore {
	if m == nil || m.node == nil {
		return nil
	}
	return m.node.Node().Peerstore()
}

func (m *MemberNode) Network() warpnet.WarpNetwork {
	if m == nil || m.node == nil {
		return nil
	}
	return m.node.Node().Network()
}

func (m *MemberNode) Addrs() []warpnet.WarpAddress {
	if m == nil || m.node == nil {
		return nil
	}
	return m.node.Node().Addrs()
}

func (m *MemberNode) SimpleConnect(info warpnet.WarpAddrInfo) error {
	host := m.node.Node()
	if host == nil { // stopped while discovery still delivers peers
		return warpnet.ErrNodeIsOffline
	}
	return host.Connect(m.ctx, info)
}

func (m *MemberNode) Stop() {
	if m == nil {
		return
	}
	if m.rating != nil {
		_ = m.rating.Close()
	}
	if m.pubsubService != nil {
		if err := m.pubsubService.Close(); err != nil {
			log.Errorf("member: failed to close pubsub: %v", err)
		}
	}
	if m.voices != nil {
		m.voices.Close()
	}
	if m.voiceSearch != nil {
		m.voiceSearch.Close()
	}
	m.node.StopNode()

	if m.trustCircle != nil {
		m.trustCircle.Close()
	}
	if m.walletClient != nil {
		m.walletClient.Close()
	}
	if m.discService != nil {
		m.discService.Close()
	}
	if m.mdnsService != nil {
		m.mdnsService.Close()
	}
	if m.meshRelay != nil {
		m.meshRelay.Close()
	}
	if m.holePuncher != nil {
		m.holePuncher.Close()
	}
	if m.dHashTable != nil {
		m.dHashTable.Close()
	}
	if m.ratingDb != nil {
		_ = m.ratingDb.Close()
	}
	if m.statsDb != nil {
		_ = m.statsDb.Close()
	}
	if m.nodeRepo != nil {
		if err := m.nodeRepo.Close(); err != nil {
			log.Errorf("member: failed to close node repo: %v", err)
		}
	}
	if m.mw != nil {
		m.mw.Close()
	}
}
