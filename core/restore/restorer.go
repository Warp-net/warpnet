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
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	log "github.com/sirupsen/logrus"
)

const ErrUnknownCandidate = warpnet.WarpError("no peer knows this user on the account's NodeIds")

const (
	candidatesLimit = 10

	// what the storage says
	userAlreadyExists = "user already exists"
	alreadyFollowed   = "already followed"

	// since the start of a restore
	tweetsTimeLimit  = 12 * time.Minute
	followsTimeLimit = 19 * time.Minute
	imagesTimeLimit  = 25 * time.Minute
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

type UserIdentity interface {
	ListRestoreCandidates(ownNodeIds []string, peersCopies []domain.User) ([]identity.Candidate, error)
}

// Restorer runs one restore at a time.
type Restorer struct {
	authRepo  AuthStorer
	userRepo  UserStorer
	identity  UserIdentity
	requester *memberRequester
	search    *accountSearch
	tweets    *tweetRestorer
	follows   *followRestorer
	images    *imageRestorer
}

func NewRestorer(
	authRepo AuthStorer,
	userRepo UserStorer,
	tweetRepo TweetStorer,
	mediaRepo MediaStorer,
	followRepo FollowStorer,
	streamer NodeStreamer,
) *Restorer {
	requester := &memberRequester{repo: userRepo, streamer: streamer}
	return &Restorer{
		authRepo:  authRepo,
		userRepo:  userRepo,
		identity:  identity.NewIdentity(userRepo),
		requester: requester,
		search:    newAccountSearch(requester),
		tweets:    &tweetRestorer{requester: requester, repo: tweetRepo},
		follows:   &followRestorer{requester: requester, repo: followRepo},
		images:    &imageRestorer{requester: requester, repo: mediaRepo},
	}
}

// FindCandidates asks peers who the account may be. An empty answer means no peer
// knows it yet.
func (r *Restorer) FindCandidates(ev event.RestoreEvent) (event.RestoreResponse, error) {
	nodes, err := r.listPossibleNodes(ev.IsOldAccount)
	if err != nil {
		return event.RestoreResponse{}, err
	}
	nodeIds := nodes.listIds()
	if err := r.search.run(nodeIds); err != nil {
		return event.RestoreResponse{}, err
	}
	candidates, err := r.identity.ListRestoreCandidates(nodeIds, r.search.listCopies())
	if errors.Is(err, identity.ErrUnknownNodeId) {
		log.Infoln("restore: no peer knows the account yet")
		return event.RestoreResponse{}, nil
	}
	if err != nil {
		return event.RestoreResponse{}, err
	}

	var resp event.RestoreResponse
	for _, candidate := range candidates[:min(len(candidates), candidatesLimit)] {
		// on this node's own NodeId there is nobody to ask
		isOnline := false
		if candidate.User.NodeId != nodes[0].id {
			var info warpnet.NodeInfo
			err := r.requester.request(candidate.User.NodeId, event.PUBLIC_GET_INFO, nil, &info)
			isOnline = err == nil
		}
		resp.Candidates = append(resp.Candidates, event.RestoreCandidate{
			User:            candidate.User,
			PeersCount:      candidate.PeersCount,
			IsSigned:        candidate.IsSigned,
			IsProfileSigned: candidate.IsProfileSigned,
			IsOnline:        isOnline,
		})
	}
	return resp, nil
}

// RestoreAccount takes the picked account from peers and makes it the owner of
// this node.
func (r *Restorer) RestoreAccount(ev event.RestoreEvent) (event.RestoreResponse, error) {
	startedAt := time.Now()
	nodes, err := r.listPossibleNodes(ev.IsOldAccount)
	if err != nil {
		return event.RestoreResponse{}, err
	}
	candidate, err := r.findCandidate(ev.UserId, nodes.listIds())
	if err != nil {
		return event.RestoreResponse{}, err
	}
	node := nodes.find(candidate.User.NodeId)
	if node.isReplaced && candidate.User.IsFrozen {
		return event.RestoreResponse{}, identity.ErrNodeIdChangeConflict
	}

	candidate.User.Network = warpnet.WarpnetName

	// an account with a signed profile signs its tweets too, so the unsigned ones need the user's word
	isUnsignedAllowed := ev.IsUnsignedAllowed || !candidate.IsProfileSigned
	resp, err := r.restoreContent(candidate.User, nodes.listIds(), isUnsignedAllowed, startedAt)
	if err != nil {
		return event.RestoreResponse{}, err
	}
	return resp, r.storeAccount(candidate.User, node)
}

// RestoreMissingContent stores the owner's content an earlier restore missed.
func (r *Restorer) RestoreMissingContent(ev event.RestoreEvent) (event.RestoreResponse, error) {
	startedAt := time.Now()
	owner, err := r.userRepo.Get(ev.UserId)
	if err != nil {
		return event.RestoreResponse{}, err
	}
	nodes, err := r.listPossibleNodes(ev.IsOldAccount)
	if err != nil {
		return event.RestoreResponse{}, err
	}
	nodeIds := nodes.listIds()
	if err := r.search.runUnlessKnown(owner.Id, nodeIds); err != nil {
		return event.RestoreResponse{}, err
	}
	return r.restoreContent(owner, nodeIds, ev.IsUnsignedAllowed, startedAt)
}

// listPossibleNodes lists the nodes an old account had only on the user's word: their
// NodeIds make a guess at its password cheap for the peers asked.
func (r *Restorer) listPossibleNodes(isOldAccount bool) (possibleNodes, error) {
	nodePrivateKeys := r.authRepo.ListNodePrivateKeys()
	if !isOldAccount {
		return newPossibleNodes(nodePrivateKeys, nil)
	}
	simpleNodePrivateKeys, err := r.authRepo.ListSimpleNodePrivateKeys()
	if err != nil {
		return nil, err
	}
	return newPossibleNodes(nodePrivateKeys, simpleNodePrivateKeys)
}

func (r *Restorer) findCandidate(userId string, nodeIds []string) (identity.Candidate, error) {
	if err := r.search.runUnlessKnown(userId, nodeIds); err != nil {
		return identity.Candidate{}, err
	}
	candidates, err := r.identity.ListRestoreCandidates(nodeIds, r.search.listCopies())
	if err != nil {
		return identity.Candidate{}, err
	}
	index := slices.IndexFunc(candidates, func(c identity.Candidate) bool { return c.User.Id == userId })
	if index < 0 {
		return identity.Candidate{}, ErrUnknownCandidate
	}
	return candidates[index], nil
}

// restoreContent stores the user's tweets, followers and images this node lacks. The
// followings are only returned: the user confirms them.
func (r *Restorer) restoreContent(
	user domain.User, nodeIds []string, isUnsignedAllowed bool, startedAt time.Time,
) (event.RestoreResponse, error) {
	resp := event.RestoreResponse{User: user}
	peerNodeIds := r.search.listPeerNodeIds(user.Id)

	signedTweets, unsignedTweets := r.tweets.request(user, peerNodeIds, startedAt.Add(tweetsTimeLimit))
	tweets := signedTweets
	if isUnsignedAllowed {
		tweets = slices.Concat(signedTweets, unsignedTweets)
	}
	var err error
	resp.TweetsCount, err = r.tweets.storeMissing(user.Id, tweets)
	if err != nil {
		return resp, err
	}
	resp.SkippedTweetsCount = r.tweets.countMissing(user.Id, unsignedTweets)

	resp.FollowersCount, resp.Followings, err = r.follows.restore(user.Id, nodeIds, startedAt.Add(followsTimeLimit))
	if err != nil {
		return resp, err
	}
	if err := r.images.restore(user, tweets, peerNodeIds, startedAt.Add(imagesTimeLimit)); err != nil {
		return resp, err
	}
	log.Infof(
		"restore: user %s got %d tweets, %d followers and %d followings from %d peers",
		user.Id, resp.TweetsCount, resp.FollowersCount, len(resp.Followings), len(peerNodeIds),
	)
	return resp, nil
}

// storeAccount makes the user the owner of this node.
func (r *Restorer) storeAccount(user domain.User, node possibleNode) error {
	// a peer may have given a record under this UserId meanwhile
	_, err := r.userRepo.Create(user)
	if err != nil && err.Error() == userAlreadyExists {
		if err := r.userRepo.Delete(user.Id); err != nil {
			return err
		}
		_, err = r.userRepo.Create(user)
	}
	if err != nil {
		return err
	}

	// the NodeId changes are kept with the user and for the next login
	if _, err := r.userRepo.UpdateNodeId(user.Id, user.NodeId, user); err != nil {
		return err
	}
	if err := r.authRepo.SetNodeIdChanges(user.NodeIdChanges); err != nil {
		return err
	}
	if !node.isReplaced {
		if err := r.authRepo.SetNodePrivateKey(node.key); err != nil {
			return err
		}
	}

	// the owner is written last: until then a login goes on restoring
	owner := r.authRepo.GetOwner()
	owner.UserId, owner.RedundantUserID, owner.CreatedAt = user.Id, user.Id, user.CreatedAt
	_, err = r.authRepo.SetOwner(owner)
	return err
}
