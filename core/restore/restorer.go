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

// Package restore brings an account back to an empty device from what peers
// keep: it looks for the account, and takes its tweets, follows and images.
package restore

import (
	"crypto/ed25519"
	"errors"
	"slices"
	"time"

	"github.com/Warp-net/warpnet/core/identity"
	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/hashicorp/golang-lru/v2/expirable"
	log "github.com/sirupsen/logrus"
)

const (
	candidatesLimit = 10
	requestDelay    = time.Second
	peersCopiesTTL  = 30 * time.Minute
	peersCopiesSize = 4096

	ErrUnknownCandidate = warpnet.WarpError("no peer knows this user on the account's NodeIds")
)

type AuthStorer interface {
	GetOwner() domain.Owner
	SetOwner(o domain.Owner) (domain.Owner, error)
	SetNodeIdChanges(chain []domain.NodeIdChange) error
	ListNodePrivateKeys() []ed25519.PrivateKey
	ListSimpleNodePrivateKeys() ([]ed25519.PrivateKey, error)
	SetNodePrivateKey(key ed25519.PrivateKey) error
}

type UserStorer interface {
	Create(user domain.User) (domain.User, error)
	Delete(userId string) error
	Get(userId string) (domain.User, error)
	List(limit *uint64, cursor *string) ([]domain.User, string, error)
	UpdateNodeId(userId, oldNodeId string, user domain.User) (domain.User, error)
}

type TweetStorer interface {
	Create(userId string, tweet domain.Tweet) (domain.Tweet, error)
	Get(userId, tweetId string) (domain.Tweet, error)
}

type MediaStorer interface {
	GetImage(userId, key string) (domain.Base64Image, error)
	SetImage(userId string, img domain.Base64Image) (domain.ImageKey, error)
}

type FollowStorer interface {
	Follow(fromUserId, toUserId string) error
	IsFollowing(ownerId, otherUserId string) bool
}

type NodeStreamer interface {
	GenericStream(nodeId string, path stream.WarpRoute, data any) ([]byte, error)
}

type UserIdentity interface {
	ListRestoreCandidates(ownNodeIds []string, peersCopies []domain.User) ([]domain.RestoreCandidate, error)
}

// possibleNode is a node the account may be on: this device has its key.
type possibleNode struct {
	id  string
	key ed25519.PrivateKey
	// isReplaced: a change of the login and password gave the account another node
	isReplaced bool
}

// Restorer runs one restore at a time.
type Restorer struct {
	authRepo   AuthStorer
	userRepo   UserStorer
	tweetRepo  TweetStorer
	mediaRepo  MediaStorer
	followRepo FollowStorer
	streamer   NodeStreamer
	identity   UserIdentity

	// what each peer answered about searchedNodeIds
	peersCopies     *expirable.LRU[string, []domain.User]
	peersRetries    map[string]peerRetry
	searchedNodeIds []string
}

func NewRestorer(
	authRepo AuthStorer,
	userRepo UserStorer,
	tweetRepo TweetStorer,
	mediaRepo MediaStorer,
	followRepo FollowStorer,
	streamer NodeStreamer,
) *Restorer {
	return &Restorer{
		authRepo:     authRepo,
		userRepo:     userRepo,
		tweetRepo:    tweetRepo,
		mediaRepo:    mediaRepo,
		followRepo:   followRepo,
		streamer:     streamer,
		identity:     identity.NewIdentity(userRepo),
		peersCopies:  expirable.NewLRU[string, []domain.User](peersCopiesSize, nil, peersCopiesTTL),
		peersRetries: map[string]peerRetry{},
	}
}

// FindCandidates asks peers who the account may be. An empty answer means no peer
// knows it yet.
func (r *Restorer) FindCandidates(ev event.RestoreEvent) (event.RestoreResponse, error) {
	nodes, nodeIds, err := r.listPossibleNodes(ev.IsOldAccount)
	if err != nil {
		return event.RestoreResponse{}, err
	}
	if err = r.requestUsers(nodeIds, ""); err != nil {
		return event.RestoreResponse{}, err
	}

	copies := slices.Concat(r.peersCopies.Values()...)
	candidates, err := r.identity.ListRestoreCandidates(nodeIds, copies)
	if errors.Is(err, identity.ErrUnknownNodeId) {
		log.Infof("restore: %d peers asked, none knows the account yet", r.peersCopies.Len())
		return event.RestoreResponse{}, nil
	}
	if err != nil {
		return event.RestoreResponse{}, err
	}
	candidates = candidates[:min(len(candidates), candidatesLimit)]

	// ask whether the old device still answers; on this node's own NodeId there is nobody to ask
	for i, candidate := range candidates {
		if candidate.User.NodeId == nodes[0].id {
			continue
		}
		var info warpnet.NodeInfo
		err := r.requestPeer(candidate.User.NodeId, event.PUBLIC_GET_INFO, nil, &info)
		candidates[i].IsOnline = err == nil
	}
	return event.RestoreResponse{Candidates: candidates}, nil
}

// RestoreAccount takes the picked account from peers and makes it the owner of
// this node.
func (r *Restorer) RestoreAccount(ev event.RestoreEvent) (event.RestoreResponse, error) {
	start := time.Now()
	nodes, nodeIds, err := r.listPossibleNodes(ev.IsOldAccount)
	if err != nil {
		return event.RestoreResponse{}, err
	}
	if err = r.requestUsers(nodeIds, ev.UserId); err != nil {
		return event.RestoreResponse{}, err
	}

	// find the picked user and its node
	copies := slices.Concat(r.peersCopies.Values()...)
	candidates, err := r.identity.ListRestoreCandidates(nodeIds, copies)
	if err != nil {
		return event.RestoreResponse{}, err
	}
	picked := slices.IndexFunc(candidates, func(c domain.RestoreCandidate) bool { return c.User.Id == ev.UserId })
	if picked < 0 {
		return event.RestoreResponse{}, ErrUnknownCandidate
	}
	user := candidates[picked].User
	node := nodes[slices.Index(nodeIds, user.NodeId)]
	if node.isReplaced && user.IsFrozen {
		return event.RestoreResponse{}, identity.ErrNodeIdChangeConflict
	}

	// an account with a signed profile signs its tweets too, so the unsigned ones need the user's word
	isUnsignedAllowed := ev.IsUnsignedAllowed || !candidates[picked].IsProfileSigned
	resp, err := r.restoreContent(user, nodeIds, isUnsignedAllowed, start)
	if err != nil {
		return event.RestoreResponse{}, err
	}

	// store the user over a record a peer may have given under its UserId meanwhile
	if _, err = r.userRepo.Create(user); errors.Is(err, database.ErrUserAlreadyExists) {
		if err = r.userRepo.Delete(user.Id); err != nil {
			return event.RestoreResponse{}, err
		}
		_, err = r.userRepo.Create(user)
	}
	if err != nil {
		return event.RestoreResponse{}, err
	}

	// store the NodeId changes, with the user and for the next login
	if _, err = r.userRepo.UpdateNodeId(user.Id, user.NodeId, user); err != nil {
		return event.RestoreResponse{}, err
	}
	if err = r.authRepo.SetNodeIdChanges(user.NodeIdChanges); err != nil {
		return event.RestoreResponse{}, err
	}
	if !node.isReplaced {
		if err = r.authRepo.SetNodePrivateKey(node.key); err != nil {
			return event.RestoreResponse{}, err
		}
	}

	// write the owner last: until then a login goes on restoring
	owner := r.authRepo.GetOwner()
	owner.UserId, owner.RedundantUserID, owner.CreatedAt = user.Id, user.Id, user.CreatedAt
	_, err = r.authRepo.SetOwner(owner)
	return resp, err
}

// RestoreMissingContent stores the owner's content an earlier restore missed.
func (r *Restorer) RestoreMissingContent(ev event.RestoreEvent) (event.RestoreResponse, error) {
	start := time.Now()
	owner, err := r.userRepo.Get(ev.UserId)
	if err != nil {
		return event.RestoreResponse{}, err
	}
	_, nodeIds, err := r.listPossibleNodes(ev.IsOldAccount)
	if err != nil {
		return event.RestoreResponse{}, err
	}
	if err = r.requestUsers(nodeIds, owner.Id); err != nil {
		return event.RestoreResponse{}, err
	}
	return r.restoreContent(owner, nodeIds, ev.IsUnsignedAllowed, start)
}

// restoreContent stores the user's tweets, followers and images this node lacks. The
// followings are only returned: the user confirms them.
func (r *Restorer) restoreContent(
	user domain.User, nodeIds []string, isUnsignedAllowed bool, start time.Time,
) (event.RestoreResponse, error) {
	// the peers that keep the user on our NodeIds
	var peers []string
	for _, peer := range r.peersCopies.Keys() {
		copies, _ := r.peersCopies.Peek(peer)
		isKept := slices.ContainsFunc(copies, func(u domain.User) bool {
			return u.Id == user.Id && slices.Contains(nodeIds, u.NodeId)
		})
		if isKept {
			peers = append(peers, peer)
		}
	}
	resp := event.RestoreResponse{User: user}

	// store the missing tweets and count the unsigned ones left out
	signedTweets, unsignedTweets := r.requestTweets(peers, user, start)
	tweets := signedTweets
	if isUnsignedAllowed {
		tweets = slices.Concat(signedTweets, unsignedTweets)
	}
	for _, tweet := range tweets {
		if _, err := r.tweetRepo.Get(user.Id, tweet.Id); err == nil {
			continue
		}
		if _, err := r.tweetRepo.Create(user.Id, tweet); err != nil {
			return resp, err
		}
		resp.TweetsCount++
	}
	for _, tweet := range unsignedTweets {
		if _, err := r.tweetRepo.Get(user.Id, tweet.Id); err != nil {
			resp.UnsignedTweetsCount++
		}
	}

	var err error
	if resp.FollowersCount, resp.Followings, err = r.restoreFollows(user, nodeIds, start); err != nil {
		return resp, err
	}
	if err = r.restoreImages(peers, user, tweets, start); err != nil {
		return resp, err
	}
	log.Infof(
		"restore: user %s got %d tweets, %d followers and %d followings from %d peers",
		user.Id, resp.TweetsCount, resp.FollowersCount, len(resp.Followings), len(peers),
	)
	return resp, nil
}

// listPossibleNodes returns the nodes the account may be on, the running one first.
// The NodeIds an old account had make a guess at its password cheap for the peers
// asked, so they are listed only on the user's word.
func (r *Restorer) listPossibleNodes(isOldAccount bool) (nodes []possibleNode, nodeIds []string, err error) {
	for i, key := range r.authRepo.ListNodePrivateKeys() {
		nodes = append(nodes, possibleNode{key: key, isReplaced: i > 0})
	}
	if isOldAccount {
		simpleKeys, err := r.authRepo.ListSimpleNodePrivateKeys()
		if err != nil {
			return nil, nil, err
		}
		for _, key := range simpleKeys {
			nodes = append(nodes, possibleNode{key: key})
		}
	}
	for i := range nodes {
		ids, err := identity.ListNodeIds(nodes[i].key)
		if err != nil {
			return nil, nil, err
		}
		nodes[i].id = ids[0]
		nodeIds = append(nodeIds, ids[0])
	}
	return nodes, nodeIds, nil
}

// requestPeer sends a peer one request after a pause that keeps under its limits.
func (r *Restorer) requestPeer(nodeId string, path stream.WarpRoute, request, response any) error {
	time.Sleep(requestDelay)
	data, err := r.streamer.GenericStream(nodeId, path, request)
	if err != nil {
		return err
	}
	var possibleError event.ResponseError
	if err := json.Unmarshal(data, &possibleError); err == nil && possibleError.Code != 0 {
		return possibleError
	}
	return json.Unmarshal(data, response)
}
