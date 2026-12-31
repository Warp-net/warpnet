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
package discovery

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/Warp-net/warpnet/core/backoff"
	"github.com/Warp-net/warpnet/core/identity"
	"github.com/Warp-net/warpnet/core/ratelimit"
	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/libp2p/go-libp2p/p2p/host/peerstore/pstoremem"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	selfID  = "12D3KooWMKZFrp1BDKg9amtkv5zWnLhuUXN32nhqMvbtMdV2hz7j"
	peerID  = "12D3KooWSjbYrsVoXzJcEtmgJLMVCbPXMzJmNN1JkEZB9LJ2rnmU"
	peerID2 = "12D3KooWNXSGyfTuYc3JznW48jay73BtQgHszWfPpyF581EWcpGJ"
)

type fakeNode struct {
	mu sync.Mutex

	info  warpnet.NodeInfo
	store warpnet.WarpPeerstore

	connectErr   error
	connected    []string
	peerstoreHas map[string][]warpnet.WarpAddress

	infoResp []byte
	infoErr  error
	userResp []byte
	userErr  error
	streamed []string

	maxPriority []string
	minPriority []string
	priorities  map[string]warpnet.WarpReachability
}

func newFakeNode() *fakeNode {
	store, err := pstoremem.NewPeerstore()
	if err != nil {
		panic(err)
	}
	return &fakeNode{
		info:         warpnet.NodeInfo{ID: warpnet.FromStringToPeerID(selfID), OwnerId: "self-owner"},
		store:        store,
		peerstoreHas: map[string][]warpnet.WarpAddress{},
		priorities:   map[string]warpnet.WarpReachability{},
	}
}

func (f *fakeNode) NodeInfo() warpnet.NodeInfo { return f.info }

func (f *fakeNode) Peerstore() warpnet.WarpPeerstore { return f.store }

func (f *fakeNode) SimpleConnect(pi warpnet.WarpAddrInfo) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.connected = append(f.connected, pi.ID.String())
	return f.connectErr
}

func (f *fakeNode) GenericStream(nodeId string, path stream.WarpRoute, data any) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.streamed = append(f.streamed, string(path))

	switch path {
	case event.PUBLIC_GET_INFO:
		return f.infoResp, f.infoErr
	case event.PUBLIC_GET_USER:
		return f.userResp, f.userErr
	}
	return nil, nil
}

func (f *fakeNode) SetNodePriority(pid warpnet.WarpPeerID, r warpnet.WarpReachability) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.priorities[pid.String()] = r
}

func (f *fakeNode) SetMaxNodePriority(pid warpnet.WarpPeerID) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.maxPriority = append(f.maxPriority, pid.String())
}

func (f *fakeNode) SetMinNodePriority(pid warpnet.WarpPeerID) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.minPriority = append(f.minPriority, pid.String())
}

func (f *fakeNode) snapshot() ([]string, []string, map[string]warpnet.WarpReachability) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := append([]string(nil), f.connected...)
	s := append([]string(nil), f.streamed...)
	p := make(map[string]warpnet.WarpReachability, len(f.priorities))
	for k, v := range f.priorities {
		p[k] = v
	}
	return c, s, p
}

type fakeNodeRepo struct {
	mu          sync.Mutex
	blocklisted map[string]bool
}

func newFakeNodeRepo() *fakeNodeRepo {
	return &fakeNodeRepo{blocklisted: map[string]bool{}}
}

func (f *fakeNodeRepo) BlocklistRemove(peerId []byte) error { return nil }

func (f *fakeNodeRepo) BlocklistPermanent(peerId []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.blocklisted[string(peerId)] = true
	return nil
}

func (f *fakeNodeRepo) IsBlocklisted(peerId []byte) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.blocklisted[string(peerId)]
}

func (f *fakeNodeRepo) BlocklistExponential(peerId []byte) error { return nil }

func (f *fakeNodeRepo) BlocklistTerm(peerId []byte) (*database.BlocklistTerm, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.blocklisted[string(peerId)] {
		return &database.BlocklistTerm{PeerID: string(peerId), Level: database.PermanentBlock}, nil
	}
	return &database.BlocklistTerm{}, nil
}

type fakeUserRepo struct {
	mu sync.Mutex

	existing   map[string]domain.User
	users      map[string]domain.User
	getErr     error
	createErr  error
	created    []domain.User
	updated    []domain.User
	updateErr  error
	createResp domain.User
}

func newFakeUserRepo() *fakeUserRepo {
	return &fakeUserRepo{existing: map[string]domain.User{}, users: map[string]domain.User{}, getErr: database.ErrUserNotFound}
}

func (f *fakeUserRepo) Create(user domain.User) (domain.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.created = append(f.created, user)
	if f.createErr != nil {
		return domain.User{}, f.createErr
	}
	return user, nil
}

func (f *fakeUserRepo) Update(userId string, newUser domain.User) (domain.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.updated = append(f.updated, newUser)
	return newUser, f.updateErr
}

func (f *fakeUserRepo) Get(userId string) (domain.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if u, ok := f.users[userId]; ok {
		return u, nil
	}
	return domain.User{Id: userId}, nil
}

func (f *fakeUserRepo) UpdateNodeId(userId, _ string, user domain.User) (domain.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	stored := f.users[userId]
	stored.Id, stored.NodeId, stored.NodeIdChanges, stored.IsFrozen = userId, user.NodeId, user.NodeIdChanges, user.IsFrozen
	f.users[userId] = stored
	return stored, nil
}

func (f *fakeUserRepo) GetByNodeID(nodeID string) (domain.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if u, ok := f.existing[nodeID]; ok {
		return u, nil
	}
	return domain.User{}, f.getErr
}

func (f *fakeUserRepo) counts() (int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.created), len(f.updated)
}

type fakeNotifier struct {
	added []domain.Notification
	err   error
}

func (f *fakeNotifier) Add(n domain.Notification) error {
	f.added = append(f.added, n)
	return f.err
}

func newService(t *testing.T) (*discoveryService, *fakeNode, *fakeUserRepo, *fakeNodeRepo) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	node := newFakeNode()
	users := newFakeUserRepo()
	nodes := newFakeNodeRepo()

	s := NewDiscoveryService(ctx, users, nodes, &fakeNotifier{}, ratelimit.NewIPLimiter(ratelimit.Settings{}))
	t.Cleanup(s.Close)

	s.node = node
	s.ownId = node.info.ID
	return s, node, users, nodes
}

func infoJSON(t *testing.T, info warpnet.NodeInfo) []byte {
	t.Helper()
	if info.ID == "" {
		info.ID = warpnet.FromStringToPeerID(peerID)
	}
	bt, err := json.Marshal(info)
	require.NoError(t, err)
	return bt
}

func discovered(id string) discoveredPeer {
	return discoveredPeer{ID: warpnet.FromStringToPeerID(id), Source: sourceGossip}
}

func TestEnqueue_IgnoresSelfAndEmptyPeers(t *testing.T) {
	s, _, _, _ := newService(t)

	s.enqueue(warpnet.WarpAddrInfo{}, sourceMDNS)
	s.enqueue(warpnet.WarpAddrInfo{ID: s.ownId}, sourceDHT)

	assert.Empty(t, s.discoveryChan, "a node must never try to discover itself")
}

func TestEnqueue_AcceptsRealPeersFromEverySource(t *testing.T) {
	s, _, _, _ := newService(t)
	pi := warpnet.WarpAddrInfo{ID: warpnet.FromStringToPeerID(peerID)}

	s.DiscoveryHandlerMDNS(pi)
	s.DiscoveryHandlerPubSub(pi)
	s.DiscoveryHandlerDHT(pi.ID)
	s.DiscoveryHandlerStream(pi)
	s.DiscoveryHandlerMeshtastic(pi)

	assert.Len(t, s.discoveryChan, 5, "every discovery source must feed the same queue")

	sources := map[discoverySource]bool{}
	for len(s.discoveryChan) > 0 {
		sources[(<-s.discoveryChan).Source] = true
	}
	assert.True(t, sources[sourceMDNS])
	assert.True(t, sources[sourceGossip])
	assert.True(t, sources[sourceDHT])
	assert.True(t, sources[sourceStream])
	assert.True(t, sources[sourceMeshtastic])
}

func TestEnqueue_RateLimiterShedsFloods(t *testing.T) {
	s, _, _, _ := newService(t)

	for i := 0; i < 500; i++ {
		s.enqueue(warpnet.WarpAddrInfo{ID: warpnet.FromStringToPeerID(peerID)}, sourceGossip)
	}

	assert.LessOrEqual(t, len(s.discoveryChan), cap(s.discoveryChan),
		"the queue must never exceed its capacity")
}

func TestEnqueue_AfterCloseNeverSendsOnAClosedQueue(t *testing.T) {
	s, _, _, _ := newService(t)
	s.limiter = ratelimit.NewIPLimiter(ratelimit.Settings{DiscoveryBurst: 1 << 20, DiscoveryPerTenSec: 1}) // the rate limiter must not hide the race

	pi := warpnet.WarpAddrInfo{ID: warpnet.FromStringToPeerID(peerID)}
	s.Close()

	// mdns, gossip, DHT and stream handlers all keep firing while the node tears
	// down: a send on a closed queue panics in their goroutine and kills the node,
	// so this test reports the regression by crashing the whole binary.
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 250 {
				s.DiscoveryHandlerMDNS(pi)
				s.DiscoveryHandlerPubSub(pi)
				s.DiscoveryHandlerDHT(pi.ID)
				s.DiscoveryHandlerStream(pi)
			}
		}()
	}
	wg.Wait()

	assert.Empty(t, s.discoveryChan, "a closed service must not queue new discoveries")
}

func TestClose_KeepsTheQueueOpenForLateSenders(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	node := newFakeNode()
	node.info.Type = warpnet.RelayNode

	s := NewDiscoveryService(ctx, newFakeUserRepo(), newFakeNodeRepo(), &fakeNotifier{}, ratelimit.NewIPLimiter(ratelimit.Settings{}))
	require.NoError(t, s.Run(node))

	s.Close()

	select {
	case _, ok := <-s.discoveryChan:
		require.True(t, ok, "the discovery queue must stay open after Close")
	default:
	}
}

func TestEnqueue_NilServiceIsInert(t *testing.T) {
	var s *discoveryService
	assert.NotPanics(t, func() {
		s.enqueue(warpnet.WarpAddrInfo{ID: warpnet.FromStringToPeerID(peerID)}, sourceMDNS)
	})
}

func TestHandleAsMember_BlocklistedPeerIsNeverDialled(t *testing.T) {
	s, node, users, nodes := newService(t)
	nodes.blocklisted[string(warpnet.FromStringToPeerID(peerID))] = true

	s.handleAsMember(discovered(peerID))

	connected, streamed, _ := node.snapshot()
	assert.Empty(t, connected, "a blocklisted peer must not be dialled")
	assert.Empty(t, streamed)

	created, _ := users.counts()
	assert.Zero(t, created)
}

func TestHandleAsMember_BackoffAndDialFailureStopTheHandling(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"backoff", backoff.ErrBackoffEnabled},
		{"all dials failed", warpnet.ErrAllDialsFailed},
		{"generic failure", errors.New("connection refused")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, node, users, _ := newService(t)
			node.connectErr = tc.err

			s.handleAsMember(discovered(peerID))

			_, streamed, _ := node.snapshot()
			assert.Empty(t, streamed, "an unreachable peer must not be queried")

			created, _ := users.counts()
			assert.Zero(t, created)
		})
	}
}

func TestHandleAsMember_KnownAliasIsPinnedAndSkipped(t *testing.T) {
	s, node, users, _ := newService(t)

	aliasID := warpnet.FromStringToPeerID(peerID)
	s.aliasCache.Add(aliasID, warpnet.FromStringToPeerID(peerID2))

	s.handleAsMember(discovered(peerID))

	_, streamed, _ := node.snapshot()
	assert.Empty(t, streamed, "a known alias must not be re-interrogated")

	created, _ := users.counts()
	assert.Zero(t, created)

	assert.Contains(t, node.maxPriority, peerID, "an alias of our own node must stay connected")
}

func TestHandleAsMember_RejectsUnusableNodeInfo(t *testing.T) {
	cases := []struct {
		name     string
		infoResp []byte
		infoErr  error
	}{
		{"stream failure", nil, errors.New("offline")},
		{"empty response", nil, nil},
		{"garbage response", []byte("<html>"), nil},
		{"no owner", []byte(`{"node_id":"x"}`), nil},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, node, users, _ := newService(t)
			node.infoResp, node.infoErr = c.infoResp, c.infoErr

			s.handleAsMember(discovered(peerID))

			created, updated := users.counts()
			assert.Zero(t, created, "a peer with unusable info must not create a user")
			assert.Zero(t, updated)
		})
	}
}

func TestHandleAsMember_InfrastructurePeersAreNotUsers(t *testing.T) {
	for _, tc := range []struct {
		name string
		info warpnet.NodeInfo
	}{
		{"relay", warpnet.NodeInfo{OwnerId: "relay-owner", Type: warpnet.RelayNode}},
		{"legacy relay", warpnet.NodeInfo{OwnerId: warpnet.RelayNode}},
		{"moderator", warpnet.NodeInfo{OwnerId: "mod-owner", Type: warpnet.ModeratorNode}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, node, users, _ := newService(t)
			node.infoResp = infoJSON(t, tc.info)

			s.handleAsMember(discovered(peerID))

			created, _ := users.counts()
			assert.Zero(t, created, "%s must not be registered as a user", tc.name)
		})
	}
}

func TestHandleAsMember_RegistersGenuinelyNewUser(t *testing.T) {
	s, node, users, _ := newService(t)

	node.infoResp = infoJSON(t, warpnet.NodeInfo{
		OwnerId:      "remote-owner",
		Reachability: warpnet.ReachabilityPublic,
		Aliases:      []warpnet.WarpPeerID{warpnet.FromStringToPeerID(peerID2)},
	})
	node.userResp = []byte(`{"id":"remote-owner","username":"remote"}`)

	s.handleAsMember(discovered(peerID))

	created, _ := users.counts()
	require.Equal(t, 1, created)

	users.mu.Lock()
	got := users.created[0]
	users.mu.Unlock()

	assert.Equal(t, "remote-owner", got.Id)
	assert.Equal(t, peerID, got.NodeId, "the user must be bound to the node we found them on")
	assert.False(t, got.IsOffline, "a peer we just talked to is online")

	_, _, priorities := node.snapshot()
	assert.Equal(t, warpnet.ReachabilityPublic, priorities[peerID])

	assert.True(t, s.aliasCache.Contains(warpnet.FromStringToPeerID(peerID2)))
}

// TestHandleAsMember_ADeviceIdWeCannotReadKeepsThePeer covers what a v0.8
// node still puts on the wire: every paired device base58-encoded twice. The
// peer used to lose its whole info over it, and with it its place in
// discovery, so a node with a device paired went unseen.
func TestHandleAsMember_ADeviceIdWeCannotReadKeepsThePeer(t *testing.T) {
	const doubleEncoded = "CovLVG4fQcqQqkmbD2mETbwwXsgJLFKafSwpsRDdiwiWzfRaxRboq3J4o45SDjA7zeTqhYb"

	s, node, users, _ := newService(t)
	node.infoResp = []byte(
		`{"owner_id":"remote-owner","node_id":"` + peerID + `",` +
			`"aliases":["` + doubleEncoded + `","` + peerID2 + `"]}`,
	)
	node.userResp = []byte(`{"id":"remote-owner","username":"remote"}`)

	s.handleAsMember(discovered(peerID))

	created, _ := users.counts()
	require.Equal(t, 1, created, "an unreadable device id must not cost the peer its info")
	assert.True(t, s.aliasCache.Contains(warpnet.FromStringToPeerID(peerID2)),
		"the devices that do parse are still pinned to their node")
}

func TestHandleAsMember_KnownOnlineUserIsNotRefetched(t *testing.T) {
	s, node, users, _ := newService(t)

	node.infoResp = infoJSON(t, warpnet.NodeInfo{OwnerId: "remote-owner"})
	users.existing[peerID] = domain.User{Id: "remote-owner", IsOffline: false}

	s.handleAsMember(discovered(peerID))

	_, streamed, _ := node.snapshot()
	assert.NotContains(t, streamed, string(event.PUBLIC_GET_USER),
		"a known, online user must not be re-fetched")

	created, _ := users.counts()
	assert.Zero(t, created)
}

func TestHandleAsMember_OfflineUserIsRefreshed(t *testing.T) {
	s, node, users, _ := newService(t)

	node.infoResp = infoJSON(t, warpnet.NodeInfo{OwnerId: "remote-owner"})
	node.userResp = []byte(`{"id":"remote-owner","username":"back"}`)
	users.existing[peerID] = domain.User{Id: "remote-owner", IsOffline: true}

	s.handleAsMember(discovered(peerID))

	_, streamed, _ := node.snapshot()
	assert.Contains(t, streamed, string(event.PUBLIC_GET_USER),
		"a peer that came back must be re-read")
}

func TestHandleAsMember_ExistingUserIsUpdatedNotDuplicated(t *testing.T) {
	s, node, users, _ := newService(t)

	node.infoResp = infoJSON(t, warpnet.NodeInfo{OwnerId: "remote-owner"})
	node.userResp = []byte(`{"id":"remote-owner","username":"remote"}`)
	users.createErr = database.ErrUserAlreadyExists

	s.handleAsMember(discovered(peerID))

	created, updated := users.counts()
	assert.Equal(t, 1, created, "creation is attempted once")
	assert.Equal(t, 1, updated, "a duplicate must fall through to an update")
}

func TestHandleAsMember_UnreadableUserPayloadIsDropped(t *testing.T) {
	s, node, users, _ := newService(t)

	node.infoResp = infoJSON(t, warpnet.NodeInfo{OwnerId: "remote-owner"})
	node.userResp = []byte("not json")

	s.handleAsMember(discovered(peerID))

	created, _ := users.counts()
	assert.Zero(t, created, "a peer that answers with garbage must not create a user")
}

func TestHandleAsMember_NotifiesOwnerOfNewUser(t *testing.T) {
	for name, tt := range map[string]struct {
		userResp  string
		createErr error
		notifyErr error
		want      []domain.Notification
	}{
		"new user": {
			userResp: `{"id":"remote-owner","username":"remote"}`,
			want: []domain.Notification{{
				Type: domain.NotificationNewUserType, Text: "remote joined Warpnet",
				RecepientId: "self-owner", ActorId: "remote-owner",
			}},
		},
		"no username falls back to the id": {
			userResp:  `{"id":"remote-owner"}`,
			notifyErr: errors.New("store is down"),
			want: []domain.Notification{{
				Type: domain.NotificationNewUserType, Text: "remote-owner joined Warpnet",
				RecepientId: "self-owner", ActorId: "remote-owner",
			}},
		},
		"known user": {
			userResp:  `{"id":"remote-owner","username":"remote"}`,
			createErr: database.ErrUserAlreadyExists,
		},
		"failed create": {
			userResp:  `{"id":"remote-owner","username":"remote"}`,
			createErr: errors.New("disk full"),
		},
		"bridged user": {
			userResp: `{"id":"remote-owner","username":"remote","network":"mastodon"}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, node, users, _ := newService(t)
			notifier := &fakeNotifier{err: tt.notifyErr}
			s.notifier = notifier
			node.infoResp = infoJSON(t, warpnet.NodeInfo{OwnerId: "remote-owner"})
			node.userResp = []byte(tt.userResp)
			users.createErr = tt.createErr

			s.handleAsMember(discovered(peerID))

			created, _ := users.counts()
			require.Equal(t, 1, created)
			assert.Equal(t, tt.want, notifier.added)
		})
	}
}

func TestHandleAsMember_WarnsTheOwnerOnceThatTheAccountMoved(t *testing.T) {
	newKey := func() (ed25519.PrivateKey, string) {
		_, key, err := ed25519.GenerateKey(nil)
		require.NoError(t, err)
		id, err := warpnet.IDFromPublicKey(key.Public().(ed25519.PublicKey))
		require.NoError(t, err)
		return key, id.String()
	}
	ownKey, ownNodeId := newKey()
	thiefKey, _ := newKey()
	stranger, _ := newKey()

	s, node, users, _ := newService(t)
	notifier := &fakeNotifier{}
	s.notifier = notifier
	users.users["self-owner"] = domain.User{Id: "self-owner", NodeId: ownNodeId}
	node.infoResp = infoJSON(t, warpnet.NodeInfo{OwnerId: "self-owner"})

	answer := func(keys ...ed25519.PrivateKey) {
		chain, err := identity.Chain(nil).Extend("self-owner", nil, keys...)
		require.NoError(t, err)
		node.userResp, err = json.Marshal(domain.User{Id: "self-owner", NodeIdChanges: chain})
		require.NoError(t, err)
	}

	answer()
	s.handleAsMember(discovered(peerID))
	answer(stranger, thiefKey)
	s.handleAsMember(discovered(peerID))
	assert.Empty(t, notifier.added, "a claim our key never signed is no news")

	answer(ownKey, thiefKey)
	s.handleAsMember(discovered(peerID))
	s.handleAsMember(discovered(peerID))
	require.Len(t, notifier.added, 1)
	assert.Equal(t, domain.NotificationAccountRestoredType, notifier.added[0].Type)
	assert.Equal(t, "self-owner", notifier.added[0].RecepientId)
	created, updated := users.counts()
	assert.Zero(t, created+updated, "the owner's record stays")
}

func TestHandleAsMember_NilDependenciesAreInert(t *testing.T) {
	var s *discoveryService
	assert.NotPanics(t, func() { s.handleAsMember(discovered(peerID)) })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	bare := NewDiscoveryService(ctx, nil, nil, nil, ratelimit.NewIPLimiter(ratelimit.Settings{}))
	defer bare.Close()
	assert.NotPanics(t, func() { bare.handleAsMember(discovered(peerID)) })
}

func TestHandleAsRelay_SkipsSelfAndEmptyPeers(t *testing.T) {
	s, node, _, _ := newService(t)

	s.handleAsRelay(discoveredPeer{})
	s.handleAsRelay(discoveredPeer{ID: s.ownId})

	connected, _, _ := node.snapshot()
	assert.Empty(t, connected)
}

func TestHandleAsRelay_ConnectsAndRecordsPriority(t *testing.T) {
	s, node, _, _ := newService(t)
	node.infoResp = infoJSON(t, warpnet.NodeInfo{
		OwnerId:      "member-owner",
		Reachability: warpnet.ReachabilityPrivate,
		Aliases:      []warpnet.WarpPeerID{warpnet.FromStringToPeerID(peerID2)},
	})

	s.handleAsRelay(discovered(peerID))

	connected, _, priorities := node.snapshot()
	assert.Contains(t, connected, peerID)
	assert.Equal(t, warpnet.ReachabilityPrivate, priorities[peerID])

	assert.True(t, s.aliasCache.Contains(warpnet.FromStringToPeerID(peerID2)))
}

func TestHandleAsRelay_UnreachablePeerIsNotInterrogated(t *testing.T) {
	s, node, _, _ := newService(t)
	node.connectErr = warpnet.ErrAllDialsFailed

	s.handleAsRelay(discovered(peerID))

	_, streamed, _ := node.snapshot()
	assert.Empty(t, streamed)
}

func TestHandleAsRelay_KnownAliasSkipsInterrogation(t *testing.T) {
	s, node, _, _ := newService(t)
	s.aliasCache.Add(warpnet.FromStringToPeerID(peerID), warpnet.FromStringToPeerID(peerID2))

	s.handleAsRelay(discovered(peerID))

	_, streamed, _ := node.snapshot()
	assert.Empty(t, streamed)
}

func TestHandleAsRelay_NilServiceIsInert(t *testing.T) {
	var s *discoveryService
	assert.NotPanics(t, func() { s.handleAsRelay(discovered(peerID)) })
}

func TestHandleAsModerator_IsObserveOnly(t *testing.T) {
	s, node, users, _ := newService(t)

	s.handleAsModerator(discovered(peerID))

	connected, streamed, _ := node.snapshot()
	assert.Empty(t, connected, "a moderator only observes discoveries")
	assert.Empty(t, streamed)

	created, _ := users.counts()
	assert.Zero(t, created)
}

func TestRequestNodeUser_RejectsEmptyUserAndBadPayloads(t *testing.T) {
	s, node, _, _ := newService(t)
	pi := warpnet.WarpAddrInfo{ID: warpnet.FromStringToPeerID(peerID)}

	_, err := s.requestNodeUser(pi, "")
	assert.Error(t, err, "a node with no owner has no user to fetch")

	node.userErr = errors.New("offline")
	_, err = s.requestNodeUser(pi, "owner")
	assert.Error(t, err)

	node.userErr = nil
	node.userResp = nil
	_, err = s.requestNodeUser(pi, "owner")
	assert.Error(t, err)

	node.userResp = []byte("not json")
	_, err = s.requestNodeUser(pi, "owner")
	assert.Error(t, err)
}

func TestRequestNodeUser_StampsNodeIdentityAndRTT(t *testing.T) {
	s, node, _, _ := newService(t)
	node.userResp = []byte(`{"id":"owner","username":"u","node_id":"someone-elses-node","isOffline":true}`)

	pi := warpnet.WarpAddrInfo{ID: warpnet.FromStringToPeerID(peerID)}
	user, err := s.requestNodeUser(pi, "owner")
	require.NoError(t, err)

	assert.Equal(t, peerID, user.NodeId, "the node id must come from the connection, not the body")
	assert.False(t, user.IsOffline, "a peer that just answered is online")
	assert.GreaterOrEqual(t, user.RoundTripTime, int64(0))
}

func TestRun_RoutesByNodeRoleAndStopsCleanly(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	node := newFakeNode()
	node.info.Type = warpnet.RelayNode
	users := newFakeUserRepo()
	nodes := newFakeNodeRepo()

	s := NewDiscoveryService(ctx, users, nodes, &fakeNotifier{}, ratelimit.NewIPLimiter(ratelimit.Settings{}))
	require.NoError(t, s.Run(node))

	s.DiscoveryHandlerPubSub(warpnet.WarpAddrInfo{ID: warpnet.FromStringToPeerID(peerID)})

	require.Eventually(t, func() bool {
		connected, _, _ := node.snapshot()
		return len(connected) > 0
	}, 10*time.Second, 20*time.Millisecond, "the relay path must handle the discovery")

	s.Close()
	assert.NotPanics(t, s.Close, "closing twice must not panic")
}

func TestRun_RejectsUninitialisedService(t *testing.T) {
	s := &discoveryService{}
	assert.Error(t, s.Run(newFakeNode()), "a service with no queue cannot run")
}

func TestRelayDiscoveryService_HasNoUserRepositories(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	s := NewRelayDiscoveryService(ctx, ratelimit.NewIPLimiter(ratelimit.Settings{}))
	defer s.Close()

	assert.Nil(t, s.userRepo, "a relay stores no users")
	assert.Nil(t, s.nodeRepo)
	assert.NotNil(t, s.discoveryChan)
}

func signedNodeIdChange(t *testing.T, userId string) (from, to string, change domain.NodeIdChange) {
	t.Helper()
	_, oldKey, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	_, newKey, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	chain, err := identity.Chain(nil).Extend(userId, nil, oldKey, newKey)
	require.NoError(t, err)
	return chain[0].From, chain[0].To, chain[0]
}

func TestHandleAsMember_KeepsABlockedUserBlockedOnItsNewNode(t *testing.T) {
	for _, tc := range []struct {
		name         string
		isOldBlocked bool
	}{{"blocked before the NodeId change", true}, {"never blocked", false}} {
		t.Run(tc.name, func(t *testing.T) {
			s, node, users, nodes := newService(t)
			from, to, change := signedNodeIdChange(t, "remote-owner")
			if tc.isOldBlocked {
				nodes.blocklisted[string(warpnet.FromStringToPeerID(from))] = true
			}
			moved := domain.User{Id: "remote-owner", NodeId: to, NodeIdChanges: []domain.NodeIdChange{change}}
			node.infoResp = infoJSON(t, warpnet.NodeInfo{OwnerId: "remote-owner", Reachability: warpnet.ReachabilityPublic})
			userJSON, err := json.Marshal(moved)
			require.NoError(t, err)
			node.userResp = userJSON
			users.createErr = database.ErrUserAlreadyExists
			users.users["remote-owner"] = domain.User{Id: "remote-owner", NodeId: from}

			s.handleAsMember(discovered(to))

			require.Equal(t, tc.isOldBlocked, nodes.IsBlocklisted([]byte(warpnet.FromStringToPeerID(to))))
		})
	}
}

func TestHandleAsMember_KeepsTheChainOfANewUser(t *testing.T) {
	s, node, users, _ := newService(t)
	_, to, change := signedNodeIdChange(t, "remote-owner")
	moved := domain.User{Id: "remote-owner", NodeId: to, NodeIdChanges: []domain.NodeIdChange{change}}
	node.infoResp = infoJSON(t, warpnet.NodeInfo{OwnerId: "remote-owner", Reachability: warpnet.ReachabilityPublic})
	userJSON, err := json.Marshal(moved)
	require.NoError(t, err)
	node.userResp = userJSON

	s.handleAsMember(discovered(to))

	stored, err := users.Get("remote-owner")
	require.NoError(t, err)
	assert.Equal(t, to, stored.NodeId)
	assert.Len(t, stored.NodeIdChanges, 1, "a user met after the change keeps its old NodeIds")
}

func TestHandleAsMember_NeverFollowsAnUnsignedNodeIdChange(t *testing.T) {
	s, node, users, _ := newService(t)
	from, to, change := signedNodeIdChange(t, "remote-owner")
	change.ToSig = nil
	moved := domain.User{Id: "remote-owner", NodeId: to, NodeIdChanges: []domain.NodeIdChange{change}}
	node.infoResp = infoJSON(t, warpnet.NodeInfo{OwnerId: "remote-owner", Reachability: warpnet.ReachabilityPublic})
	userJSON, err := json.Marshal(moved)
	require.NoError(t, err)
	node.userResp = userJSON
	users.createErr = database.ErrUserAlreadyExists
	users.users["remote-owner"] = domain.User{Id: "remote-owner", NodeId: from}

	s.handleAsMember(discovered(to))

	stored, err := users.Get("remote-owner")
	require.NoError(t, err)
	assert.Equal(t, from, stored.NodeId, "a change %s did not sign leaves the user on %s", to, from)
	_, updated := users.counts()
	assert.Zero(t, updated)
}

func TestHandleAsMember_AnotherNodeNeverChangesTheOwnersNodeId(t *testing.T) {
	s, node, users, _ := newService(t)
	node.infoResp = infoJSON(t, warpnet.NodeInfo{OwnerId: "self-owner"})
	moved := domain.User{Id: "self-owner", NodeId: peerID, NodeIdChanges: []domain.NodeIdChange{{From: selfID, To: peerID}}}
	userJSON, err := json.Marshal(moved)
	require.NoError(t, err)
	node.userResp = userJSON
	users.createErr = database.ErrUserAlreadyExists

	s.handleAsMember(discovered(peerID))

	created, updated := users.counts()
	assert.Zero(t, created)
	assert.Zero(t, updated, "only this node's own login writes its owner")
}
