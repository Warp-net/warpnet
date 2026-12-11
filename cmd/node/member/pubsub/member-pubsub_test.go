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
package pubsub

import (
	"context"
	"errors"
	"fmt"
	"github.com/Warp-net/warpnet/core/rating"
	"testing"
	"time"

	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/libp2p/go-libp2p"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type liveConnector struct {
	host    warpnet.P2PNode
	ownerId string
}

func (c *liveConnector) Node() warpnet.P2PNode { return c.host }

func (c *liveConnector) NodeInfo() warpnet.NodeInfo {
	return warpnet.NodeInfo{ID: c.host.ID(), OwnerId: c.ownerId}
}

func (c *liveConnector) SelfStream(_, _ warpnet.WarpPeerID, path stream.WarpRoute, data any) ([]byte, error) {
	return nil, nil
}

func (c *liveConnector) GenericStream(nodeIdStr string, path stream.WarpRoute, data any) ([]byte, error) {
	return nil, nil
}

func timeoutAfter() <-chan time.Time {
	return time.After(15 * time.Second)
}

func newConnector(t *testing.T, ownerId string) *liveConnector {
	t.Helper()
	h, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = h.Close() })
	return &liveConnector{host: h, ownerId: ownerId}
}

func newRunningPubSub(t *testing.T, ownerId string) (*MemberPubSub, *liveConnector) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	conn := newConnector(t, ownerId)
	ps, err := NewPubSub(ctx, rating.NewPeersRatings(), nil, ownerId, nil, nil)
	require.NoError(t, err)
	ps.Run(conn)
	t.Cleanup(func() { _ = ps.Close() })

	require.True(t, ps.Gossip().IsGossipRunning())
	return ps, conn
}

func TestMemberPubSub_NilAndUnstartedAreInert(t *testing.T) {
	var nilPS *MemberPubSub
	assert.Empty(t, nilPS.OwnerID())
	assert.Empty(t, nilPS.NodeID())
	assert.Nil(t, nilPS.Gossip())

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ps, err := NewPubSub(ctx, rating.NewPeersRatings(), nil, "", nil, nil)
	require.NoError(t, err)
	require.NotNil(t, ps.Gossip())
	assert.False(t, ps.Gossip().IsGossipRunning())

	assert.Error(t, ps.SubscribeUserUpdate("someone"))
	assert.Error(t, ps.UnsubscribeUserUpdate("someone"))
	assert.Error(t, ps.PublishReport(event.ReportEvent{}))
	assert.Error(t, ps.PublishUpdateToFollowers("owner", "/dest", []byte(`{}`)))
}

func TestMemberPubSub_RunIsIdempotent(t *testing.T) {
	ps, conn := newRunningPubSub(t, "owner-1")

	assert.NotPanics(t, func() { ps.Run(conn) })
	assert.True(t, ps.Gossip().IsGossipRunning())

	assert.Equal(t, "owner-1", ps.OwnerID())
	assert.Equal(t, conn.host.ID().String(), ps.NodeID())
}

func TestMemberPubSub_FollowAndUnfollowTopicLifecycle(t *testing.T) {
	ps, _ := newRunningPubSub(t, "owner-1")

	require.NoError(t, ps.SubscribeUserUpdate("author-42"))

	assert.NoError(t, ps.SubscribeUserUpdate("author-42"))

	assert.NoError(t, ps.UnsubscribeUserUpdate("author-42"))

	assert.NoError(t, ps.UnsubscribeUserUpdate("never-followed"))
}

func TestMemberPubSub_CannotFollowSelf(t *testing.T) {
	ps, conn := newRunningPubSub(t, "owner-1")

	err := ps.SubscribeUserUpdate(conn.host.ID().String())
	assert.Error(t, err, "a node must not subscribe to its own update topic")
}

func TestNewPubSub_PrefollowsFollowings(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	t.Run("pages through followings", func(t *testing.T) {
		repo := &pagedFollowings{pages: [][]domain.ID{idRange(20), {"late-1"}}}
		users := &recordedUsers{}
		_, err := NewPubSub(ctx, rating.NewPeersRatings(), nil, "owner-1", repo, users)
		require.NoError(t, err)
		assert.Equal(t, 2, repo.calls)
		assert.Contains(t, users.requested, "late-1")
	})

	t.Run("a lookup failure surfaces", func(t *testing.T) {
		repo := &pagedFollowings{err: errors.New("store down")}
		_, err := NewPubSub(ctx, rating.NewPeersRatings(), nil, "owner-1", repo, &recordedUsers{})
		require.Error(t, err)
	})
}

type recordedUsers struct {
	requested []string
}

func (r *recordedUsers) GetBatch(userIds ...string) ([]domain.User, error) {
	r.requested = append(r.requested, userIds...)
	users := make([]domain.User, 0, len(userIds))
	for _, id := range userIds {
		users = append(users, domain.User{Id: id})
	}
	return users, nil
}

type pagedFollowings struct {
	pages [][]domain.ID
	calls int
	err   error
}

func (p *pagedFollowings) GetFollowings(_ string, _ *uint64, _ *string) ([]domain.ID, string, error) {
	if p.err != nil {
		return nil, "", p.err
	}
	if p.calls >= len(p.pages) {
		return nil, "", nil
	}
	page := p.pages[p.calls]
	p.calls++
	return page, "cursor", nil
}

func idRange(n int) []domain.ID {
	out := make([]domain.ID, 0, n)
	for i := range n {
		out = append(out, fmt.Sprintf("user-%d", i))
	}
	return out
}

func TestMemberPubSub_PublishReportStampsReporterIdentity(t *testing.T) {
	ps, conn := newRunningPubSub(t, "owner-1")

	received := make(chan []byte, 4)
	require.NoError(t, ps.Gossip().SubscribeRaw(event.ReportsTopic, func(data []byte) error {
		select {
		case received <- data:
		default:
		}
		return nil
	}))

	err := ps.PublishReport(event.ReportEvent{
		ReporterID:     "i-am-somebody-else",
		ReporterNodeID: "spoofed-node",
		Reason:         "spam",
	})
	require.NoError(t, err)

	select {
	case raw := <-received:
		assert.Contains(t, string(raw), "owner-1", "the node's own owner id must be stamped in")
		assert.Contains(t, string(raw), conn.host.ID().String())
		assert.NotContains(t, string(raw), "i-am-somebody-else",
			"a spoofed reporter id must be overwritten")
		assert.NotContains(t, string(raw), "spoofed-node")
	case <-timeoutAfter():
		t.Fatal("report was never published")
	}
}

func TestMemberPubSub_PublishUpdateToFollowersAddressesTheOwnerTopic(t *testing.T) {
	ps, conn := newRunningPubSub(t, "owner-1")

	topic := "user-update-owner-1"
	received := make(chan []byte, 4)
	require.NoError(t, ps.Gossip().SubscribeRaw(topic, func(data []byte) error {
		select {
		case received <- data:
		default:
		}
		return nil
	}))

	require.NoError(t, ps.PublishUpdateToFollowers("owner-1", "/public/post/tweet", []byte(`{"text":"hi"}`)))

	select {
	case raw := <-received:
		assert.Contains(t, string(raw), `"text":"hi"`)
		assert.Contains(t, string(raw), "/public/post/tweet", "followers need the destination route")
		assert.Contains(t, string(raw), conn.host.ID().String())
	case <-timeoutAfter():
		t.Fatal("follower update was never published")
	}
}

func TestMemberPubSub_CloseIsIdempotentAndDisablesPublishing(t *testing.T) {
	ps, _ := newRunningPubSub(t, "owner-1")

	require.NoError(t, ps.Close())
	assert.NoError(t, ps.Close())

	assert.Error(t, ps.PublishReport(event.ReportEvent{}))
	assert.Error(t, ps.PublishUpdateToFollowers("owner-1", "/dest", []byte(`{}`)))
	assert.Error(t, ps.SubscribeUserUpdate("author"))
}
