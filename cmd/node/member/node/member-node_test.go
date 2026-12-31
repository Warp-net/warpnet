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

//nolint:all
package node

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"sync"
	"testing"
	"time"

	"github.com/Masterminds/semver/v3"
	"github.com/Warp-net/warpnet/core/mdns"
	"github.com/Warp-net/warpnet/core/middleware"
	corenode "github.com/Warp-net/warpnet/core/node"
	corePubsub "github.com/Warp-net/warpnet/core/pubsub"
	"github.com/Warp-net/warpnet/core/ratelimit"
	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/timeline"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	local_store "github.com/Warp-net/warpnet/database/local-store"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/Warp-net/warpnet/security"
	"github.com/google/uuid"
	"github.com/libp2p/go-libp2p"
	ma "github.com/multiformats/go-multiaddr"
	"github.com/stretchr/testify/require"
)

func testDB(t *testing.T) *local_store.DB {
	t.Helper()
	db, err := local_store.New("", local_store.DefaultOptions().WithInMemory(true))
	require.NoError(t, err)
	key, err := security.DeriveSimpleDatabaseKey("test", "test")
	require.NoError(t, err)
	require.NoError(t, db.Run(key))
	t.Cleanup(db.Close)
	return db
}

func testKeyAndID(t *testing.T) (ed25519.PrivateKey, warpnet.WarpPeerID) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	id, err := warpnet.IDFromPublicKey(pub)
	require.NoError(t, err)
	return priv, id
}

// newTestMemberNode builds the node without starting it: NewMemberNode wires
// every service up, Start is what binds sockets.
func newTestMemberNode(t *testing.T) (*MemberNode, *local_store.DB, *database.AuthRepo) {
	t.Helper()

	db := testDB(t)
	authRepo := database.NewAuthRepo(db, "testnet")
	require.NoError(t, authRepo.Authenticate("test", "test"))
	_, err := authRepo.SetOwner(domain.Owner{UserId: "owner-1", Login: "owner"})
	require.NoError(t, err)

	return newMemberNodeOn(t, db, authRepo), db, authRepo
}

// newMemberNodeOn raises a node over a store that is already unlocked.
func newMemberNodeOn(t *testing.T, db *local_store.DB, authRepo *database.AuthRepo) *MemberNode {
	t.Helper()

	privKey, ownNodeId := testKeyAndID(t)
	psk, err := security.GeneratePSK("testnet", semver.MustParse("0.0.0"))
	require.NoError(t, err)

	m, err := NewMemberNode(context.Background(), privKey, psk, ownNodeId, authRepo, db, nil)
	require.NoError(t, err)
	require.NotNil(t, m)
	require.NotNil(t, m.mdnsService, "NewMemberNode must wire multicast discovery")
	m.mdnsService = noopMDNS{}
	t.Cleanup(m.Stop)
	return m
}

type noopMDNS struct{}

func (noopMDNS) Start(mdns.NodeConnector) {}
func (noopMDNS) Close()                   {}

func TestNewMemberNodeRunsWithNoOwnerWhileARestoreLooksForIt(t *testing.T) {
	db := testDB(t)
	authRepo := database.NewAuthRepo(db, "testnet")
	require.NoError(t, authRepo.Authenticate("test", "test"))

	privKey, ownNodeId := testKeyAndID(t)
	m, err := NewMemberNode(context.Background(), privKey, nil, ownNodeId, authRepo, db, nil)
	require.NoError(t, err)
	t.Cleanup(m.Stop)
	require.Equal(t, ownNodeId.String(), m.ownerId, "peers ask the node for a user that is not there, and store nothing")
}

func TestNewMemberNodeRequiresPrivateKey(t *testing.T) {
	db := testDB(t)
	authRepo := database.NewAuthRepo(db, "testnet")
	require.NoError(t, authRepo.Authenticate("test", "test"))

	_, err := NewMemberNode(context.Background(), nil, nil, "", authRepo, db, nil)
	require.ErrorIs(t, err, corenode.ErrPrivateKeyRequired)
}

func TestNewMemberNodeWiresServices(t *testing.T) {
	m, _, _ := newTestMemberNode(t)

	require.NotNil(t, m.discService)
	require.NotNil(t, m.mdnsService)
	require.NotNil(t, m.pubsubService)
	require.NotNil(t, m.dHashTable)
	require.NotNil(t, m.nodeRepo)
	require.NotNil(t, m.userRepo)
	require.Equal(t, "owner-1", m.ownerId)
	require.NotEmpty(t, m.opts)

	// The mastodon entry account is seeded so the bridge is reachable.
	entry, err := m.userRepo.Get("warpnet@mastodon.social")
	require.NoError(t, err)
	require.Equal(t, "mastodon", entry.Network)
}

func TestNewMemberNodeCarriesFollowings(t *testing.T) {
	db := testDB(t)
	authRepo := database.NewAuthRepo(db, "testnet")
	require.NoError(t, authRepo.Authenticate("test", "test"))
	_, err := authRepo.SetOwner(domain.Owner{UserId: "owner-1"})
	require.NoError(t, err)

	followRepo := database.NewFollowRepo(db)
	require.NoError(t, followRepo.Follow("owner-1", "followed-1"))

	privKey, ownNodeId := testKeyAndID(t)
	psk, err := security.GeneratePSK("testnet", semver.MustParse("0.0.0"))
	require.NoError(t, err)

	m, err := NewMemberNode(context.Background(), privKey, psk, ownNodeId, authRepo, db, nil)
	require.NoError(t, err)
	t.Cleanup(m.Stop)
}

// TestHandlerListsAreComplete builds every per-feature handler list. They are
// pure route tables, so this both covers them and guards against a duplicate
// route silently shadowing another.
func TestHandlerListsAreComplete(t *testing.T) {
	m, db, authRepo := newTestMemberNode(t)

	statsDB := database.NewStatsRepo(db)
	r := &memberRepos{
		timelineRepo:     database.NewTimelineRepo(db),
		tweetRepo:        database.NewTweetRepo(db, nil),
		reactionRepo:     database.NewReactionRepo(db, nil),
		pollRepo:         database.NewPollRepo(db, nil),
		chatRepo:         database.NewChatRepo(db),
		mediaRepo:        database.NewMediaRepo(db),
		notificationRepo: database.NewNotificationsRepo(db),
		settingsRepo:     database.NewSettingsRepo(db),
		bookmarkRepo:     database.NewBookmarkRepo(db),
		blocksRepo:       database.NewBlocksRepo(db),
		mutesRepo:        database.NewMutesRepo(db),
		subsRepo:         database.NewSubscriptionsRepo(db),
		filterRepo:       database.NewFilterRepo(db),
	}
	m.timeline = timeline.NewTimeline(m.ownerId, r.timelineRepo, r.tweetRepo, m.followRepo, r.mutesRepo, m.userRepo, m, m.pubsubService)
	_ = statsDB

	followRepo := database.NewFollowRepo(db)
	userRepo := database.NewUserRepo(db, "testnet")

	lists := map[string][]warpnet.WarpStreamHandler{
		"admin":         m.adminHandlers(authRepo, db, r),
		"tweet":         m.tweetHandlers(authRepo, userRepo, r),
		"engagement":    m.engagementHandlers(userRepo, r),
		"follow":        m.followHandlers(authRepo, userRepo, followRepo),
		"followRequest": m.followRequestHandlers(followRepo),
		"filter":        m.filterHandlers(r),
		"user":          m.userHandlers(authRepo, userRepo, followRepo, r),
		"chat":          m.chatHandlers(authRepo, userRepo, r),
		"media":         m.mediaHandlers(userRepo, r),
		"notification":  m.notificationHandlers(authRepo, r),
		"settings":      m.settingsHandlers(authRepo, r),
		"socialFilter":  m.socialFilterHandlers(authRepo, userRepo, r),
		"bookmarks":     m.bookmarksHandlers(r),
	}

	seen := map[string]string{}
	total := 0
	for group, hs := range lists {
		require.NotEmpty(t, hs, "%s handlers must not be empty", group)
		for _, h := range hs {
			require.NotNil(t, h.Handler, "%s: %s has no handler", group, h.Path)
			if prev, ok := seen[string(h.Path)]; ok {
				t.Fatalf("route %s registered by both %s and %s", h.Path, prev, group)
			}
			seen[string(h.Path)] = group
			total++
		}
	}
	require.Greater(t, total, 50, "the member node exposes the full route table")
}

func TestSetupHandlersRejectsNilNode(t *testing.T) {
	var m *MemberNode
	require.Panics(t, func() { m.setupHandlers(nil, nil, nil, nil, nil, nil) })
}

func TestAccessorsAreNilSafeBeforeStart(t *testing.T) {
	m, _, _ := newTestMemberNode(t)

	// Start has not run, so the libp2p node is absent: every accessor must
	// answer rather than dereference it.
	require.Nil(t, m.Node())
	require.Nil(t, m.Peerstore())
	require.Nil(t, m.Network())
	require.Nil(t, m.Addrs())
	require.NoError(t, m.Connect(warpnet.WarpAddrInfo{}))

	var nilNode *MemberNode
	require.Nil(t, nilNode.Node())
	require.Nil(t, nilNode.Peerstore())
	require.Nil(t, nilNode.Network())
	require.Nil(t, nilNode.Addrs())
	require.NoError(t, nilNode.Connect(warpnet.WarpAddrInfo{}))
	require.NotPanics(t, nilNode.Stop)
}

func TestSetUserOffline(t *testing.T) {
	m, db, _ := newTestMemberNode(t)

	userRepo := database.NewUserRepo(db, "testnet")
	_, err := userRepo.Create(domain.User{Id: "user-1", NodeId: "12D3KooWOfflineNode"})
	require.NoError(t, err)

	// unknown node: nothing to flag, and no panic
	require.NotPanics(t, func() { m.setUserOffline("12D3KooWUnknownNode") })

	m.setUserOffline("12D3KooWOfflineNode")
	got, err := userRepo.Get("user-1")
	require.NoError(t, err)
	require.True(t, got.IsOffline)

	// already offline: the second call is a no-op
	require.NotPanics(t, func() { m.setUserOffline("12D3KooWOfflineNode") })
}

func TestSetUserOfflineWritesOnlyTheStatus(t *testing.T) {
	m, db, _ := newTestMemberNode(t)

	userRepo := database.NewUserRepo(db, "testnet")
	_, err := userRepo.Create(domain.User{
		Id: "user-2", NodeId: "12D3KooWStruckNode", Username: "old", RoundTripTime: 70,
		Moderation: &domain.UserModeration{IsModerated: true, Strikes: 1},
	})
	require.NoError(t, err)

	for range 3 {
		m.setUserOffline("12D3KooWStruckNode")
		_, err = userRepo.Update("user-2", domain.User{IsOffline: false, RoundTripTime: 70})
		require.NoError(t, err)
	}
	_, err = userRepo.Update("user-2", domain.User{Username: "renamed", RoundTripTime: 70})
	require.NoError(t, err)
	m.setUserOffline("12D3KooWStruckNode")

	got, err := userRepo.Get("user-2")
	require.NoError(t, err)
	require.True(t, got.IsOffline)
	require.Equal(t, uint8(1), got.Moderation.Strikes)
	require.Equal(t, int64(70), got.RoundTripTime)
	require.Equal(t, "renamed", got.Username)
}

// TestNodeInfoAliasesAreDecodablePeerIDs pins the wire form of a paired
// device. A peer ID holds the binary multihash, so the stored text has to be
// decoded: converted, it reaches peers base58-encoded twice and every one of
// them drops the whole NodeInfo.
func TestNodeInfoAliasesAreDecodablePeerIDs(t *testing.T) {
	m, db, _ := newTestMemberNode(t)
	aliases := database.NewAliasesRepo(db)

	_, phone := testKeyAndID(t)
	_, tablet := testKeyAndID(t)
	require.NoError(t, aliases.SetAlias(domain.Alias{NodeId: phone.String(), Token: "phone-token"}))
	require.NoError(t, aliases.SetAlias(domain.Alias{NodeId: tablet.String(), Token: "tablet-token"}))
	// a record that is no peer id at all has no business on the wire
	require.NoError(t, aliases.SetAlias(domain.Alias{NodeId: "not-a-peer-id", Token: "junk-token"}))

	info := m.NodeInfo()
	require.ElementsMatch(t, warpnet.AliasIDs{phone, tablet}, info.Aliases)

	// the node is not started, so it carries no id of its own yet
	_, info.ID = testKeyAndID(t)

	data, err := json.Marshal(info)
	require.NoError(t, err)
	require.Contains(t, string(data), phone.String(), "a device goes out as its own peer id text")

	var decoded warpnet.NodeInfo
	require.NoError(t, json.Unmarshal(data, &decoded))
	require.ElementsMatch(t, warpnet.AliasIDs{phone, tablet}, decoded.Aliases)
}

func TestNodeInfoAdvertisesOnlyPairedDevices(t *testing.T) {
	m, db, _ := newTestMemberNode(t)
	aliases := database.NewAliasesRepo(db)

	require.Empty(t, m.NodeInfo().Aliases, "a node with no device paired advertises none")

	_, phone := testKeyAndID(t)
	require.NoError(t, aliases.SetAlias(domain.Alias{NodeId: phone.String(), Token: "phone-token"}))
	require.Equal(t, warpnet.AliasIDs{phone}, m.NodeInfo().Aliases)

	require.NoError(t, aliases.DeleteAlias(phone.String()))
	require.Empty(t, m.NodeInfo().Aliases, "an unpaired device stops being advertised")
}

func TestNewMemberNodeKeepsPairedDevices(t *testing.T) {
	db := testDB(t)
	authRepo := database.NewAuthRepo(db, "testnet")
	require.NoError(t, authRepo.Authenticate("test", "test"))
	_, err := authRepo.SetOwner(domain.Owner{UserId: "owner-1", Login: "owner"})
	require.NoError(t, err)

	aliases := database.NewAliasesRepo(db)
	_, phone := testKeyAndID(t)
	_, tablet := testKeyAndID(t)
	require.NoError(t, aliases.SetAlias(domain.Alias{NodeId: phone.String(), Token: "old-token"}))
	require.NoError(t, aliases.SetAlias(domain.Alias{NodeId: tablet.String(), Token: "old-token"}))

	m := newMemberNodeOn(t, db, authRepo)

	ids, err := aliases.GetNodeIDs()
	require.NoError(t, err)
	require.ElementsMatch(t, []string{phone.String(), tablet.String()}, ids)
	require.Len(t, m.NodeInfo().Aliases, 2)
}

// TestStartBringsUpTheNode exercises the full startup path: libp2p host,
// pubsub, discovery, mDNS, the CRDT stats store and the route table. It binds
// the configured port, so it skips when something else already holds it.
func TestStartBringsUpTheNode(t *testing.T) {
	m, _, _ := newTestMemberNode(t)

	if err := m.Start(); err != nil {
		t.Skipf("cannot bind the configured node port: %v", err)
	}

	info := m.NodeInfo()
	require.Equal(t, warpnet.MemberNode, info.Type)
	require.Equal(t, "owner-1", info.OwnerId)
	require.NotEmpty(t, info.Addresses)

	require.NotNil(t, m.Node())
	require.NotNil(t, m.Peerstore())
	require.NotNil(t, m.Network())
	require.NotNil(t, m.Addrs())

	// priority tuning is a no-op on an unknown peer but must not panic
	_, otherID := testKeyAndID(t)
	require.NotPanics(t, func() {
		m.SetMaxNodePriority(otherID)
		m.SetMinNodePriority(otherID)
		m.SetNodePriority(otherID, warpnet.WarpReachability(0))
	})
}

func TestGenericStreamToAnUnreachablePeerIsOffline(t *testing.T) {
	m, _ := newOwnedMemberNode(t, "owner-1")
	serveStreams(t, m)

	_, otherID := testKeyAndID(t)
	// nothing listens on the discard port
	m.Peerstore().AddAddr(otherID, ma.StringCast("/ip4/127.0.0.1/tcp/9"), time.Hour)
	_, err := m.GenericStream(otherID.String(), "/public/get/info", nil)
	require.ErrorIs(t, err, warpnet.ErrNodeIsOffline)
}

// TestASecondNodeCanBeRaisedAfterAStop walks the desktop logout/login cycle:
// the node goes down and the database closes, then the store reopens and a
// fresh node comes up in the same process. Like TestStartBringsUpTheNode it
// binds the configured port, so it skips when something else holds it - but
// once the first node is up, the second one failing is the bug.
func TestASecondNodeCanBeRaisedAfterAStop(t *testing.T) {
	first, db, authRepo := newTestMemberNode(t)
	if err := first.Start(); err != nil {
		t.Skipf("cannot bind the configured node port: %v", err)
	}

	first.Stop() // logout
	db.Close()

	require.NoError(t, authRepo.Authenticate("test", "test")) // login again

	second := newMemberNodeOn(t, db, authRepo)
	require.NoError(t, second.Start(), "signing in again must raise a node in the same process")
	require.NotEmpty(t, second.NodeInfo().Addresses)
}

// The desktop app stops the node twice: logout (PRIVATE_POST_LOGOUT) stops it,
// then the wails shutdown hook (App.close) stops it again when the window
// closes. A second Stop must be a no-op instead of panicking on an
// already closed channel.
func TestStopIsIdempotent(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	db, err := local_store.New("", local_store.DefaultOptions().WithInMemory(true))
	require.NoError(t, err)
	t.Cleanup(db.Close)

	authRepo := database.NewAuthRepo(db, "test")
	require.NoError(t, authRepo.Authenticate("test", "test"))

	privKey := authRepo.PrivateKey()
	ownNodeId, err := warpnet.IDFromPublicKey(privKey.Public().(ed25519.PublicKey))
	require.NoError(t, err)

	_, err = authRepo.SetOwner(domain.Owner{
		NodeId: ownNodeId.String(),
		UserId: ownNodeId.String(),
		Login:  "test",
	})
	require.NoError(t, err)

	n, err := NewMemberNode(ctx, privKey, nil, ownNodeId, authRepo, db, nil)
	require.NoError(t, err)

	n.Stop()
	n.Stop()
}

type followerGossip struct {
	PubSubProvider

	authorKey ed25519.PrivateKey
	follower  *corePubsub.Gossip
}

func (g followerGossip) PublishUpdateToFollowers(_, dest string, bt []byte) error {
	authorId, err := warpnet.IDFromPublicKey(g.authorKey.Public().(ed25519.PublicKey))
	if err != nil {
		return err
	}
	msg := event.Message{
		Body:        json.RawMessage(bt),
		MessageId:   uuid.New().String(),
		NodeId:      authorId.String(),
		Destination: dest,
		Timestamp:   time.Now().UTC(),
		Version:     "0.0.0",
	}
	msg.Signature = security.Sign(g.authorKey, msg.SigningBytes())
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	return g.follower.SelfPublish(data)
}

func newOwnedMemberNode(t *testing.T, ownerId string) (*MemberNode, *local_store.DB) {
	t.Helper()

	db := testDB(t)
	authRepo := database.NewAuthRepo(db, "testnet")
	require.NoError(t, authRepo.Authenticate("test", "test"))
	_, err := authRepo.SetOwner(domain.Owner{UserId: ownerId, Login: ownerId})
	require.NoError(t, err)
	return newMemberNodeOn(t, db, authRepo), db
}

func serveStreams(t *testing.T, m *MemberNode) {
	t.Helper()

	n, err := corenode.NewWarpNode(
		m.ctx, m.ratings, m.rateLimits,
		warpnet.WarpIdentity(m.privKey), libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"),
	)
	require.NoError(t, err)
	m.node = n
	m.mw = middleware.NewWarpMiddleware(
		n.Node().ID(), m.aliasesRepo, ratelimit.NewStreamLimiter(m.rateLimits, m.ratings),
	)
	n.SetStreamMiddlewares(
		m.mw.LoggingMiddleware,
		m.mw.RateLimiterMiddleware,
		m.mw.AuthMiddleware,
		m.mw.IdempotencyMiddleware,
	)
	m.setupHandlers(m.authRepo, m.userRepo, m.followRepo, database.NewOutboxRepo(m.db), m.db, m.statsDb)
}

func ownerStream(t *testing.T, m *MemberNode, route string, body any) []byte {
	t.Helper()

	bt, err := json.Marshal(body)
	require.NoError(t, err)
	id := m.node.Node().ID()
	msg := event.Message{
		Body:        json.RawMessage(bt),
		MessageId:   uuid.New().String(),
		NodeId:      id.String(),
		Destination: route,
		Timestamp:   time.Now().UTC(),
		Version:     "0.0.0",
	}
	msg.Signature = security.Sign(m.privKey, msg.SigningBytes())
	resp, err := m.SelfStream(id, id, stream.WarpRoute(route), msg)
	require.NoError(t, err)
	return resp
}

func TestADeletedTweetLeavesTheFollowersTimeline(t *testing.T) {
	follower, followerDb := newOwnedMemberNode(t, "follower-1")
	serveStreams(t, follower)
	gossip := corePubsub.NewGossip(follower.ctx, nil)
	require.NoError(t, gossip.Run(follower))
	t.Cleanup(func() { _ = gossip.Close() })

	author, _ := newOwnedMemberNode(t, "author-1")
	author.pubsubService = followerGossip{
		PubSubProvider: author.pubsubService, authorKey: author.privKey, follower: gossip,
	}
	serveStreams(t, author)

	_, err := database.NewUserRepo(followerDb, "testnet").Create(domain.User{
		Id: "author-1", NodeId: author.node.Node().ID().String(),
	})
	require.NoError(t, err)
	require.NoError(t, follower.followRepo.Follow("follower-1", "author-1"))

	var tweet domain.Tweet
	require.NoError(t, json.Unmarshal(ownerStream(t, author, event.PRIVATE_POST_TWEET, event.NewTweetEvent{
		UserId: "author-1", Username: "author-1", Text: "soon deleted",
	}), &tweet))

	timeline := database.NewTimelineRepo(followerDb)
	delivered, _, err := timeline.GetTimeline("follower-1", nil, nil)
	require.NoError(t, err)
	require.Len(t, delivered, 1)
	require.Equal(t, tweet.Id, delivered[0].Id)

	ownerStream(t, author, event.PRIVATE_DELETE_TWEET, event.DeleteTweetEvent{
		UserId: "author-1", TweetId: tweet.Id,
	})

	left, _, err := timeline.GetTimeline("follower-1", nil, nil)
	require.NoError(t, err)
	require.Empty(t, left, "the tweet must leave the follower's timeline")
	_, err = database.NewTweetRepo(followerDb, nil).Get("author-1", tweet.Id)
	require.ErrorIs(t, err, database.ErrTweetNotFound, "the follower must not keep the tweet")
}

// closeOrder is the order Stop closes the services a node holds in.
type closeOrder struct {
	mu     sync.Mutex
	closed []string
}

func (o *closeOrder) add(name string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.closed = append(o.closed, name)
}

type closingPubSub struct {
	PubSubProvider

	order *closeOrder
}

func (p closingPubSub) Close() error {
	p.order.add("pubsub")
	return nil
}

type closingRater struct {
	PeerRater

	order *closeOrder
}

func (r closingRater) Close() error {
	r.order.add("rating")
	return nil
}

// The rating's final flush writes what it still holds into a store that
// broadcasts through the gossip, so the gossip has to outlive it.
func TestStopClosesTheRatingBeforeTheGossip(t *testing.T) {
	order := &closeOrder{}
	m := &MemberNode{pubsubService: closingPubSub{order: order}, rating: closingRater{order: order}}

	m.Stop()

	require.Equal(t, []string{"rating", "pubsub"}, order.closed)
}

type hostCheckingPubSub struct {
	PubSubProvider

	m       *MemberNode
	hadHost *bool
}

func (p hostCheckingPubSub) Close() error {
	*p.hadHost = p.m.Node() != nil
	return p.PubSubProvider.Close()
}

// The gossip publisher reads the host until the gossip closes, and a stopped
// WarpNode hands out a nil host.
func TestStopClosesTheGossipBeforeTheNode(t *testing.T) {
	m, _, _ := newTestMemberNode(t)
	if err := m.Start(); err != nil {
		t.Skipf("cannot bind the configured node port: %v", err)
	}

	var hadHost bool
	m.pubsubService = hostCheckingPubSub{PubSubProvider: m.pubsubService, m: m, hadHost: &hadHost}
	m.Stop()

	require.True(t, hadHost, "the gossip must close while the host is still up")
}

func TestSimpleConnectAfterStopReportsOffline(t *testing.T) {
	m := &MemberNode{ctx: context.Background(), node: &corenode.WarpNode{}}

	require.ErrorIs(t, m.SimpleConnect(warpnet.WarpAddrInfo{}), warpnet.ErrNodeIsOffline)
}
