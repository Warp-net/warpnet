/*

Warpnet - Decentralized Social Network
Copyright (C) 2025 Vadim Filin, https://github.com/Warp-net,
<github.com.mecdy@passmail.net>

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as Published by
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

package pubsub

import (
	"context"
	"fmt"
	"time"

	"github.com/Warp-net/warpnet/core/bridge"
	"github.com/Warp-net/warpnet/core/pubsub"
	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
)

const (
	// prefixes
	userUpdateTopicPrefix = "user-update"
)

type CoreGossip = pubsub.Gossip

type PubsubServerNodeConnector interface {
	Node() warpnet.P2PNode
	NodeInfo() warpnet.NodeInfo
	SelfStream(from, to warpnet.WarpPeerID, path stream.WarpRoute, data any) (_ []byte, err error)
	GenericStream(nodeIdStr string, path stream.WarpRoute, data any) (_ []byte, err error)
}

var NewMemberDiscoveryTopicHandler = pubsub.NewDiscoveryTopicHandler

// MemberPubSub provides pubsub functionality for member nodes
type MemberPubSub struct {
	ctx    context.Context
	pubsub *pubsub.Gossip
}

type PeerBlocklister interface {
	IsBlocklisted(peerId string) bool
}

type FollowingsGetter interface {
	GetFollowings(userId string, limit *uint64, cursor *string) ([]domain.ID, string, error)
}

type UsersGetter interface {
	GetBatch(userIds ...string) (users []domain.User, err error)
}

type peerBlocklist struct {
	blocklist PeerBlocklister
}

func (b peerBlocklist) Add(warpnet.WarpPeerID) bool {
	return false
}

func (b peerBlocklist) Contains(id warpnet.WarpPeerID) bool {
	return b.blocklist.IsBlocklisted(id.String())
}

func NewPubSub(
	ctx context.Context,
	ratings pubsub.PeersRatings,
	blocklist PeerBlocklister,
	ownerId string,
	followRepo FollowingsGetter,
	userRepo UsersGetter,
	handlers ...pubsub.TopicHandler,
) (*MemberPubSub, error) {
	mps := &MemberPubSub{
		ctx: ctx,
	}

	var (
		cursor string
		limit  = uint64(20)
	)
	for followRepo != nil {
		followings, cur, err := followRepo.GetFollowings(ownerId, &limit, &cursor)
		if err != nil {
			return nil, err
		}
		users, err := userRepo.GetBatch(followings...)
		if err != nil {
			return nil, err
		}
		for _, u := range users {
			if u.Id == ownerId || bridge.IsBridged(u.Network) {
				continue
			}
			handlers = append(handlers, pubsub.TopicHandler{
				TopicName: fmt.Sprintf("%s-%s", userUpdateTopicPrefix, u.Id),
			})
		}
		if uint64(len(followings)) < limit {
			break
		}
		cursor = cur
	}

	opts := []pubsub.Option{pubsub.WithTopicHandlers(handlers...)}
	if blocklist != nil {
		opts = append(opts, pubsub.WithBlocklist(peerBlocklist{blocklist: blocklist}))
	}
	mps.pubsub = pubsub.NewGossip(ctx, ratings, opts...)
	return mps, nil
}

func (g *MemberPubSub) Run(node PubsubServerNodeConnector) {
	if g.pubsub.IsGossipRunning() {
		return
	}

	if err := g.pubsub.Run(node); err != nil {
		log.Errorf("pubsub: failed to run: %v", err)
		return
	}
}

func (g *MemberPubSub) OwnerID() string {
	if g == nil || g.pubsub == nil {
		return ""
	}
	return g.pubsub.NodeInfo().OwnerId
}

func (g *MemberPubSub) NodeID() string {
	if g == nil || g.pubsub == nil {
		return ""
	}
	return g.pubsub.NodeInfo().ID.String()
}

// SubscribeUserUpdate - follow someone
func (g *MemberPubSub) SubscribeUserUpdate(userId string) (err error) {
	if g == nil || g.pubsub == nil || !g.pubsub.IsGossipRunning() {
		return warpnet.WarpError("pubsub: service not initialized")
	}
	ownerId := g.pubsub.NodeInfo().ID.String()
	if ownerId == userId {
		return warpnet.WarpError("pubsub: can't subscribe to own user")
	}

	handler := pubsub.TopicHandler{
		TopicName: fmt.Sprintf("%s-%s", userUpdateTopicPrefix, userId),
		Handler:   g.pubsub.SelfPublish,
	}
	return g.pubsub.Subscribe(handler)
}

// UnsubscribeUserUpdate - unfollow someone
func (g *MemberPubSub) UnsubscribeUserUpdate(userId string) (err error) {
	if g == nil || !g.pubsub.IsGossipRunning() {
		return warpnet.WarpError("pubsub: service not initialized")
	}
	topicName := fmt.Sprintf("%s-%s", userUpdateTopicPrefix, userId)
	return g.pubsub.Unsubscribe(topicName)
}

func (g *MemberPubSub) PublishReport(ev event.ReportEvent) (err error) {
	if g == nil || !g.pubsub.IsGossipRunning() {
		return warpnet.WarpError("pubsub: service not initialized")
	}

	// Stamp reporter identity from this node so it can't be spoofed by the body.
	ev.ReporterID = g.OwnerID()
	ev.ReporterNodeID = g.NodeID()

	bt, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	msg := event.Message{
		Body:      json.RawMessage(bt),
		NodeId:    g.NodeID(),
		Timestamp: time.Now(),
		MessageId: uuid.New().String(),
		Version:   "0.0.0",
	}
	return g.pubsub.Publish(msg, event.ReportsTopic)
}

// PublishUpdateToFollowers - Publish for followers
func (g *MemberPubSub) PublishUpdateToFollowers(ownerId, dest string, bt []byte) (err error) {
	if g == nil || !g.pubsub.IsGossipRunning() {
		return warpnet.WarpError("pubsub: service not initialized")
	}
	topicName := fmt.Sprintf("%s-%s", userUpdateTopicPrefix, ownerId)

	body := json.RawMessage(bt)
	msg := event.Message{
		Body:        body,
		NodeId:      g.NodeID(),
		Destination: dest,
		Timestamp:   time.Now(),
		MessageId:   uuid.New().String(),
		Version:     "0.0.0", // TODO manage protocol versions properly
	}

	return g.pubsub.Publish(msg, topicName)
}

func (g *MemberPubSub) Close() (err error) {
	return g.pubsub.Close()
}

// Gossip returns the underlying Gossip instance for CRDT integration
func (g *MemberPubSub) Gossip() *pubsub.Gossip {
	if g == nil {
		return nil
	}
	return g.pubsub
}
