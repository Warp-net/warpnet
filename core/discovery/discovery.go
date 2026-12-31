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

package discovery

import (
	"context"
	"errors"
	"fmt"
	"github.com/hashicorp/golang-lru/v2/expirable"
	"math/rand/v2"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Warp-net/warpnet/core/backoff"
	"github.com/Warp-net/warpnet/core/bridge"
	"github.com/Warp-net/warpnet/core/identity"
	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	log "github.com/sirupsen/logrus"
)

type DiscoveryHandler func(warpnet.WarpAddrInfo)

type DiscoveryInfoStorer interface {
	NodeInfo() warpnet.NodeInfo
	Peerstore() warpnet.WarpPeerstore
	SimpleConnect(warpnet.WarpAddrInfo) error
	GenericStream(nodeId string, path stream.WarpRoute, data any) ([]byte, error)
	SetNodePriority(pid warpnet.WarpPeerID, r warpnet.WarpReachability)
	SetMaxNodePriority(pid warpnet.WarpPeerID)
	SetMinNodePriority(pid warpnet.WarpPeerID)
}

type NodeStorer interface {
	BlocklistPermanent(peerId []byte) error
	BlocklistRemove(peerId []byte) error
	IsBlocklisted(peerId []byte) bool
	BlocklistExponential(peerId []byte) error
	BlocklistTerm(peerId []byte) (*database.BlocklistTerm, error)
}

// IPLimiter answers whether the IP a peer is announced at may still be heard.
type IPLimiter interface {
	Allow(addrs []warpnet.WarpAddress) bool
	Close()
}

type UserStorer interface {
	Create(user domain.User) (domain.User, error)
	Get(userId string) (domain.User, error)
	Update(userId string, newUser domain.User) (domain.User, error)
	UpdateNodeId(userId, oldNodeId string, user domain.User) (domain.User, error)
	GetByNodeID(nodeID string) (user domain.User, err error)
}

type UserIdentity interface {
	UpdateNodeId(user domain.User) (domain.User, error)
	IsMovedAway(own, claimed domain.User) bool
}

type Notifier interface {
	Add(n domain.Notification) error
}

type discoverySource string

const (
	sourceStream     = discoverySource("stream")
	sourceGossip     = discoverySource("gossip")
	sourceMDNS       = discoverySource("mdns")
	sourceDHT        = discoverySource("dht")
	sourceMeshtastic = discoverySource("meshtastic")
)

type discoveredPeer struct {
	ID     warpnet.WarpPeerID
	Addrs  []warpnet.WarpAddress
	Source discoverySource
}

type discoveryService struct {
	ctx      context.Context
	node     DiscoveryInfoStorer
	userRepo UserStorer
	identity UserIdentity
	nodeRepo NodeStorer
	notifier Notifier

	ownId   warpnet.WarpPeerID
	limiter IPLimiter

	// channel is needed to collect discoveries while node is setting up
	discoveryChan   chan discoveredPeer
	discoveryTicker *time.Ticker
	stallTimeout    time.Duration
	stopChan        chan struct{}

	aliasCache *expirable.LRU[warpnet.WarpPeerID, warpnet.WarpPeerID]

	// isMoveNotified: the owner knows its account moved to another node
	isMoveNotified atomic.Bool

	events warpnet.PeerEmitter
}

const stallTimeout = time.Minute*30 + time.Second // one sec more than gossip discovery

// relayStallTimeout is shorter: a relay is a discovery crossroads and hears
// from members far more often than one gossip round.
const relayStallTimeout = time.Minute * 5

//goland:noinspection ALL
func NewDiscoveryService(
	ctx context.Context,
	userRepo UserStorer,
	nodeRepo NodeStorer,
	notifier Notifier,
	limiter IPLimiter,
) *discoveryService {
	lru := expirable.NewLRU[warpnet.WarpPeerID, warpnet.WarpPeerID](10, nil, time.Hour*24)
	return &discoveryService{
		ctx:             ctx,
		userRepo:        userRepo,
		identity:        identity.NewIdentity(userRepo),
		nodeRepo:        nodeRepo,
		notifier:        notifier,
		limiter:         limiter,
		discoveryChan:   make(chan discoveredPeer, 128), //nolint:mnd
		discoveryTicker: time.NewTicker(stallTimeout),
		stallTimeout:    stallTimeout,
		stopChan:        make(chan struct{}),
		aliasCache:      lru,
		events:          warpnet.NewPeerEmitter(),
	}
}

func NewRelayDiscoveryService(ctx context.Context, limiter IPLimiter) *discoveryService {
	lru := expirable.NewLRU[warpnet.WarpPeerID, warpnet.WarpPeerID](4096, nil, time.Hour*72)
	return &discoveryService{
		ctx:             ctx,
		limiter:         limiter,
		discoveryChan:   make(chan discoveredPeer, 128), //nolint:mnd
		discoveryTicker: time.NewTicker(relayStallTimeout),
		stallTimeout:    relayStallTimeout,
		stopChan:        make(chan struct{}),
		aliasCache:      lru,
		events:          warpnet.NewPeerEmitter(),
	}
}

// Event is what discovery saw the peers do. The channel is never closed.
func (s *discoveryService) Event() <-chan warpnet.PeerEvent {
	return s.events
}

// emit reports one observation about a peer. How often a peer may turn up
// before that is flooding is the rating's call.
func (s *discoveryService) emit(peerID warpnet.WarpPeerID, t warpnet.PeerEventType) {
	if s == nil || peerID == s.ownId {
		return
	}
	s.events.Emit(warpnet.PeerEvent{PeerID: peerID.String(), Type: t})
}

func (s *discoveryService) Run(n DiscoveryInfoStorer) error {
	if s.discoveryChan == nil {
		return warpnet.WarpError("discovery channel is nil")
	}
	log.Infoln("discovery: service started")

	s.node = n
	s.ownId = s.node.NodeInfo().ID

	asRelay := s.node.NodeInfo().IsRelay()
	asModerator := s.node.NodeInfo().IsModerator()

	go func() {
		for {
			select {
			case <-s.ctx.Done():
				return
			case <-s.stopChan:
				return
			case <-s.discoveryTicker.C:
				log.Warnf("discovery: stalled: no peer discovered in %s", s.stallTimeout)
			case info, ok := <-s.discoveryChan:
				if !ok {
					log.Infoln("discovery: service closed")
					return
				}
				s.discoveryTicker.Reset(s.stallTimeout)

				switch {
				case asRelay:
					s.handleAsRelay(info)
				case asModerator:
					s.handleAsModerator(info)
				default:
					s.handleAsMember(info)
				}
			}
		}
	}()
	return nil
}

func (s *discoveryService) DiscoveryHandlerMDNS(pi warpnet.WarpAddrInfo) {
	s.enqueue(pi, sourceMDNS)
}

func (s *discoveryService) DiscoveryHandlerMeshtastic(pi warpnet.WarpAddrInfo) {
	s.enqueue(pi, sourceMeshtastic)
}

func (s *discoveryService) DiscoveryHandlerDHT(id warpnet.WarpPeerID) {
	info := warpnet.WarpAddrInfo{ID: id}
	s.enqueue(info, sourceDHT)
}

func (s *discoveryService) DiscoveryHandlerStream(pi warpnet.WarpAddrInfo) {
	if s.node != nil && len(s.node.Peerstore().Addrs(pi.ID)) != 0 {
		return // end discovery loop
	}
	s.enqueue(pi, sourceStream)
}

func (s *discoveryService) DiscoveryHandlerPubSub(pi warpnet.WarpAddrInfo) {
	s.enqueue(pi, sourceGossip) // main source
}

func (s *discoveryService) enqueue(pi warpnet.WarpAddrInfo, source discoverySource) {
	if s == nil || s.discoveryChan == nil {
		log.Errorf("discovery: handle new peer found: nil discovery service")
		return
	}
	if s.isStopped() { // mdns, gossip, DHT and stream handlers outlive Close
		return
	}
	log.Debugf("discovery: found peer: %s, source: %s", pi.ID.String(), source)

	if pi.ID == "" || pi.ID == s.ownId {
		return
	}

	s.emit(pi.ID, warpnet.PeerDiscovered)

	if !s.limiter.Allow(pi.Addrs) {
		log.Infof("discovery: source '%s': limited by rate limiter: %s", source, pi.ID.String())
		return
	}

	select {
	case <-s.stopChan:
		return
	case s.discoveryChan <- discoveredPeer{
		ID:     pi.ID,
		Addrs:  pi.Addrs,
		Source: source,
	}:
	default:
		div := cap(s.discoveryChan) / 10
		jitter := rand.IntN(div) //#nosec
		dropMessagesNum := jitter + 1
		log.Warnf("discovery: channel overflow %d, drop %d first messages", cap(s.discoveryChan), dropMessagesNum)
		for range dropMessagesNum {
			<-s.discoveryChan // drop old data
		}
	}
}

// isStopped reports whether Close has already run.
func (s *discoveryService) isStopped() bool {
	select {
	case <-s.stopChan:
		return true
	default:
		return false
	}
}

func (s *discoveryService) handleAsMember(peer discoveredPeer) {
	if s == nil || s.node == nil || s.nodeRepo == nil || s.userRepo == nil {
		log.Errorf("discovery: handle: nil discovery service")
		return
	}

	if s.nodeRepo.IsBlocklisted([]byte(peer.ID)) {
		log.Infof("discovery: source '%s': found blocklisted peer: %s", peer.Source, peer.ID.String())
		return
	}

	pi := warpnet.WarpAddrInfo{ID: peer.ID, Addrs: peer.Addrs}

	err := s.node.SimpleConnect(pi)
	if errors.Is(err, backoff.ErrBackoffEnabled) {
		s.emitDialFailure(pi)
		log.Debugf("discovery: source '%s': connecting is backoffed: %s", peer.Source, pi.ID)
		return
	}
	if err != nil {
		log.Debugf(
			"discovery: source '%s': failed to connect to new peer %s: %v",
			peer.Source, pi.ID.String(), err,
		)
		if errors.Is(err, warpnet.ErrAllDialsFailed) {
			err = warpnet.ErrAllDialsFailed
		}
		log.Warnf(
			"discovery: source '%s': failed to connect to new peer %s: %v",
			peer.Source, pi.ID.String(), err)
		s.emitDialFailure(pi)
		return
	}

	if s.aliasCache.Contains(peer.ID) {
		log.Infof("discovery: source '%s': found alias peer: %s", peer.Source, peer.ID.String())
		s.node.SetMaxNodePriority(pi.ID)
		return
	}

	info, err := s.requestNodeInfo(pi)
	if err != nil {
		log.Warnf(
			"discovery: source '%s': request node %s info: %s",
			peer.Source, pi.ID.String(), err.Error(),
		)
		return
	}

	for _, alias := range info.Aliases {
		s.aliasCache.Add(alias, pi.ID)
	}

	s.node.SetNodePriority(pi.ID, info.Reachability)

	if info.IsRelay() {
		return
	}
	if pi.ID.String() == bridge.GatewayNodeID() {
		return
	}

	if info.IsModerator() {
		return
	}
	// Only this node's own login writes its owner's record: a chain from
	// another node would give the owner that node's NodeId.
	if ownerId := s.node.NodeInfo().OwnerId; ownerId != "" && info.OwnerId == ownerId {
		log.Warnf("discovery: node %s claims this node's owner %s", pi.ID.String(), ownerId)
		s.notifyIfMoved(pi, ownerId)
		return
	}

	existedUser, err := s.userRepo.GetByNodeID(pi.ID.String())
	if !errors.Is(err, database.ErrUserNotFound) && !existedUser.IsOffline {
		return
	}

	user, err := s.requestNodeUser(pi, info.OwnerId)
	if err != nil {
		log.Errorf("discovery: source '%s': request node user: %s", peer.Source, err.Error())
		return
	}
	newUser, err := s.userRepo.Create(user)
	switch {
	case errors.Is(err, database.ErrUserAlreadyExists):
		if _, err := s.identity.UpdateNodeId(user); err != nil {
			log.Warnf("discovery: source '%s': user %s of node %s: %v", peer.Source, user.Id, pi.ID.String(), err)
			return
		}
		updated, err := s.userRepo.Update(user.Id, user)
		if err != nil {
			log.Warnf(
				"discovery: source '%s': update user %s of known peer: %v",
				peer.Source, user.Id, err)
			return
		}
		if updated.NodeId != pi.ID.String() {
			return
		}
		for _, nodeId := range updated.ListNodeIds() {
			term, err := s.nodeRepo.BlocklistTerm([]byte(warpnet.FromStringToPeerID(nodeId)))
			if err != nil || term.Level != database.PermanentBlock {
				continue
			}
			if err := s.nodeRepo.BlocklistPermanent([]byte(pi.ID)); err != nil {
				log.Warnf("discovery: block new NodeId %s: %v", updated.NodeId, err)
			}
			return
		}
		return
	case err != nil:
		log.Errorf(
			"discovery: source '%s': create user %s from new peer: %v, ",
			peer.Source, user.Id, err)
		return
	}
	if _, err := s.identity.UpdateNodeId(user); err != nil {
		log.Warnf("discovery: source '%s': NodeId changes of new user %s: %v", peer.Source, user.Id, err)
	}
	log.Infoln()
	log.Infof(
		"discovery: new user added: id: %s, name: %s, node_id: %s, created_at: %s, RTT: %d, source: %s",
		newUser.Id,
		newUser.Username,
		newUser.NodeId,
		newUser.CreatedAt,
		newUser.RoundTripTime,
		peer.Source,
	)
	log.Infoln()

	if bridge.IsBridged(newUser.Network) {
		return
	}
	name := newUser.Username
	if name == "" {
		name = newUser.Id
	}
	if err := s.notifier.Add(domain.Notification{
		Type:        domain.NotificationNewUserType,
		Text:        name + " joined Warpnet",
		RecepientId: s.node.NodeInfo().OwnerId,
		ActorId:     newUser.Id,
	}); err != nil {
		log.Warnf("discovery: notify new user %s: %v", newUser.Id, err)
	}
}

// notifyIfMoved warns the owner once when the node of pi proves with our own
// key's signature that the account moved to it: whoever did it had the login
// and password or the recovery phrase.
func (s *discoveryService) notifyIfMoved(pi warpnet.WarpAddrInfo, ownerId string) {
	if s.isMoveNotified.Load() {
		return
	}
	own, err := s.userRepo.Get(ownerId)
	if err != nil {
		log.Warnf("discovery: get owner %s: %v", ownerId, err)
		return
	}
	claimed, err := s.requestNodeUser(pi, ownerId)
	if err != nil {
		log.Warnf("discovery: owner's record of node %s: %v", pi.ID.String(), err)
		return
	}
	if !s.identity.IsMovedAway(own, claimed) || !s.isMoveNotified.CompareAndSwap(false, true) {
		return
	}
	if err := s.notifier.Add(domain.Notification{
		Type:        domain.NotificationMovedType,
		Text:        "Your account was restored on another device. If it was not you, someone has your login and password or your recovery phrase: change your login and password on this device now to take the account back",
		RecepientId: ownerId,
	}); err != nil {
		s.isMoveNotified.Store(false)
		log.Warnf("discovery: notify that the account moved: %v", err)
	}
}

func (s *discoveryService) handleAsRelay(peer discoveredPeer) {
	if s == nil || s.node == nil {
		log.Errorf("discovery: relay handle: nil discovery service")
		return
	}

	if peer.ID == "" || peer.ID == s.ownId {
		return
	}

	pi := warpnet.WarpAddrInfo{ID: peer.ID, Addrs: peer.Addrs}

	err := s.node.SimpleConnect(pi)
	if errors.Is(err, backoff.ErrBackoffEnabled) {
		log.Debugf("discovery: source '%s': relay handle: connecting is backoffed: %s", peer.Source, pi.ID)
		return
	}
	if err != nil {
		log.Debugf(
			"discovery: source '%s': relay handle: connect to new peer %s: %v",
			peer.Source, pi.ID.String(), err,
		)
		if errors.Is(err, warpnet.ErrAllDialsFailed) {
			err = warpnet.ErrAllDialsFailed
		}
		log.Warnf(
			"discovery: source '%s': relay handle: connect to new peer %s: %v",
			peer.Source, pi.ID.String(), err,
		)
		s.emitDialFailure(pi)
		return
	}

	if s.aliasCache.Contains(peer.ID) {
		log.Debugf("discovery: source '%s': found alias peer: %s", peer.Source, peer.ID.String())
		return
	}

	info, err := s.requestNodeInfo(pi)
	if err != nil {
		log.Warnf("discovery: source '%s': request node info: %s", peer.Source, err.Error())
		return
	}
	s.node.SetNodePriority(pi.ID, info.Reachability)

	for _, alias := range info.Aliases {
		s.aliasCache.Add(alias, pi.ID)
	}
}

func (s *discoveryService) handleAsModerator(pi discoveredPeer) {
	log.Infof("discovery: id %s, addrs %v, source '%s'", pi.ID.String(), pi.Addrs, pi.Source)
}

func (s *discoveryService) emitDialFailure(pi warpnet.WarpAddrInfo) {
	s.emit(pi.ID, warpnet.PeerDialFailure)
}

const errPeerRejectedInfo = warpnet.WarpError("peer rejected info request")

func (s *discoveryService) requestNodeInfo(pi warpnet.WarpAddrInfo) (info warpnet.NodeInfo, err error) {
	infoResp, err := s.node.GenericStream(pi.ID.String(), event.PUBLIC_GET_INFO, nil)
	if err != nil {
		return info, fmt.Errorf("failed to get info from new peer %s: %w", pi.ID.String(), err)
	}

	if len(infoResp) == 0 {
		err := warpnet.WarpError("no info response from new peer")
		return info, fmt.Errorf("%w: %s", err, pi.ID.String())
	}

	var possibleError event.ResponseError
	if _ = json.Unmarshal(infoResp, &possibleError); possibleError.Message != "" {
		return info, fmt.Errorf("%w: %s: %s", errPeerRejectedInfo, pi.ID.String(), possibleError.Message)
	}
	// back compat: older nodes replied to middleware failures with a bare
	// JSON array of messages instead of event.ResponseError.
	var legacyError []string
	if _ = json.Unmarshal(infoResp, &legacyError); len(legacyError) != 0 {
		return info, fmt.Errorf(
			"%w: %s: %s", errPeerRejectedInfo, pi.ID.String(), strings.Join(legacyError, "; "),
		)
	}

	err = json.Unmarshal(infoResp, &info)
	if err != nil {
		return info, fmt.Errorf("failed to unmarshal info from new peer: %s %w", infoResp, err)
	}
	if info.OwnerId == "" {
		err := warpnet.WarpError("node info has no owner")
		return info, fmt.Errorf("%w: %s", err, pi.ID.String())
	}
	return info, nil
}

func (s *discoveryService) requestNodeUser(pi warpnet.WarpAddrInfo, userId string) (user domain.User, err error) {
	if userId == "" {
		return user, warpnet.WarpError("empty user id")
	}

	getUserEvent := event.GetUserEvent{UserId: userId}

	now := time.Now()
	userResp, err := s.node.GenericStream(pi.ID.String(), event.PUBLIC_GET_USER, getUserEvent)
	if err != nil {
		return user, fmt.Errorf("failed to user data from new peer %s: %w", pi.ID.String(), err)
	}
	elapsed := time.Since(now)

	if len(userResp) == 0 {
		err := warpnet.WarpError("no user response from new peer")
		return user, fmt.Errorf("%w: %s", err, pi.String())
	}

	err = json.Unmarshal(userResp, &user)
	if err != nil {
		return user, fmt.Errorf("failed to unmarshal user from new peer: %w", err)
	}

	user.IsOffline = false
	user.NodeId = pi.ID.String()
	user.RoundTripTime = elapsed.Milliseconds()
	return user, nil
}

func (s *discoveryService) Close() {
	defer func() {
		if r := recover(); r != nil {
			log.Errorf("discovery: close recovered from panic: %v", r)
		}
	}()
	if s.stopChan == nil {
		return
	}
	s.discoveryTicker.Stop()
	s.limiter.Close()
	// discoveryChan is left open on purpose: senders outlive Close and a send on
	// a closed channel panics. The reader exits on stopChan alone.
	close(s.stopChan)
	log.Infoln("discovery: closed")
}
