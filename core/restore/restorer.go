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
	"cmp"
	"crypto/ed25519"
	"errors"
	"maps"
	"math/rand/v2"
	"slices"
	"time"

	"github.com/Warp-net/warpnet/core/bridge"
	"github.com/Warp-net/warpnet/core/identity"
	media_meta "github.com/Warp-net/warpnet/core/media-meta"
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

const (
	searchTime       = 2 * time.Minute
	searchRoundDelay = 5 * time.Second
	searchPageLimit  = uint64(100)
	searchPagesLimit = 3
	maxRetryDelay    = 5 * time.Minute
)

const (
	tweetsDeadline = 12 * time.Minute

	// what one peer may take
	tweetsPageLimit = uint64(100)
	peerPagesLimit  = 100
	peerSizeLimit   = 16 << 20
	peerTimeLimit   = 5 * time.Minute
)

const followsDeadline = 19 * time.Minute

const (
	imagesDeadline    = 25 * time.Minute
	slowRequestTime   = 10 * time.Second
	slowRequestsLimit = 3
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

// peerRetry is when to ask again a peer that failed to answer.
type peerRetry struct {
	delay       time.Duration
	nextAttempt time.Time
}

// tweetSource is a peer and how much of its tweets is read.
type tweetSource struct {
	peer         string
	cursor       string
	requestsTime time.Duration
	receivedSize int
	receivedIds  map[string]bool
	isFinished   bool
}

// tweetVersion is a tweet as some of the peers keep it.
type tweetVersion struct {
	tweet       domain.Tweet
	changedAt   time.Time
	signerIndex int // of the signer among the user's NodeIds, -1 with no signature
	peersCount  int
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

// requestUsers asks the online members for the users on nodeIds and keeps the
// answers in peersCopies. It takes the whole search time, because the first
// to answer may all belong to one stranger; with userId already found it is over
// at once.
func (r *Restorer) requestUsers(nodeIds []string, userId string) error {
	// answers about other NodeIds are of no use
	if !slices.Equal(nodeIds, r.searchedNodeIds) {
		r.peersCopies.Purge()
		clear(r.peersRetries)
		r.searchedNodeIds = nodeIds
	}
	copies := slices.Concat(r.peersCopies.Values()...)
	isFound := slices.ContainsFunc(copies, func(u domain.User) bool {
		return u.Id == userId
	})
	if isFound {
		return nil
	}

	deadline := time.Now().Add(searchTime)
	for time.Now().Before(deadline) {
		// in a random order: a peer picks its NodeId, so it must not pick its place
		members, err := r.listOnlineMembers(nodeIds)
		if err != nil {
			return err
		}
		rand.Shuffle(len(members), func(i, j int) { members[i], members[j] = members[j], members[i] }) //nolint:gosec

		for _, member := range members {
			peer := member.NodeId
			isAsked := r.peersCopies.Contains(peer) || time.Now().Before(r.peersRetries[peer].nextAttempt)
			if isAsked || time.Now().After(deadline) {
				continue
			}
			copies, err := r.requestPeerUsers(peer, nodeIds)
			if err != nil {
				// ask again later, each time after a longer pause
				delay := min(max(r.peersRetries[peer].delay, searchRoundDelay)*2, maxRetryDelay)
				r.peersRetries[peer] = peerRetry{delay: delay, nextAttempt: time.Now().Add(delay)}
				log.Debugf("restore: ask %s: %v", peer, err)
				continue
			}
			delete(r.peersRetries, peer)
			r.peersCopies.Add(peer, copies)
		}
		// give discovery time to find more peers
		time.Sleep(searchRoundDelay)
	}
	return nil
}

// requestPeerUsers returns the peer's copies of the users on nodeIds, one per user.
func (r *Restorer) requestPeerUsers(peer string, nodeIds []string) ([]domain.User, error) {
	var copies []domain.User
	for _, nodeId := range slices.Compact(slices.Sorted(slices.Values(nodeIds))) {
		limit, cursor := searchPageLimit, ""
		for range searchPagesLimit {
			var page event.SearchUsersResponse
			request := event.SearchUsersEvent{Query: nodeId, Limit: &limit, Cursor: &cursor}
			if err := r.requestPeer(peer, event.PUBLIC_GET_USERS_SEARCH, request, &page); err != nil {
				return nil, err
			}

			// a name or a bio with the NodeId in it matches the search too
			isFound := false
			for _, u := range page.Users {
				if u.Id == "" || !slices.Contains(u.ListNodeIds(), nodeId) {
					continue
				}
				isFound = true
				if !slices.ContainsFunc(copies, func(known domain.User) bool { return known.Id == u.Id }) {
					copies = append(copies, u)
				}
			}
			if isFound || page.Cursor == "" || page.Cursor == event.EndCursor || page.Cursor == cursor {
				break
			}
			cursor = page.Cursor
		}
	}
	return copies, nil
}

// listOnlineMembers returns the online members this node knows, one per NodeId, without
// our own NodeIds, bridged users and the gateway.
func (r *Restorer) listOnlineMembers(ownNodeIds []string) ([]domain.User, error) {
	var members []domain.User
	listedNodeIds := map[string]bool{}
	limit, cursor := searchPageLimit, ""
	for {
		users, next, err := r.userRepo.List(&limit, &cursor)
		if err != nil {
			return nil, err
		}
		for _, u := range users {
			isOwn := slices.Contains(ownNodeIds, u.NodeId)
			isGateway := u.NodeId == bridge.GatewayNodeID()
			if u.NodeId == "" || u.IsOffline || isOwn || isGateway || bridge.IsBridged(u.Network) || listedNodeIds[u.NodeId] {
				continue
			}
			listedNodeIds[u.NodeId] = true
			members = append(members, u)
		}
		if len(users) == 0 || next == "" || next == event.EndCursor {
			return members, nil
		}
		cursor = next
	}
}

// requestTweets takes the user's tweets from the peers, a page from each in turn. Of
// one tweet the newest signed version stays, or with none the most kept one.
func (r *Restorer) requestTweets(peers []string, user domain.User, start time.Time) (signedTweets, unsignedTweets []domain.Tweet) {
	sources := make([]*tweetSource, 0, len(peers))
	for _, peer := range peers {
		sources = append(sources, &tweetSource{peer: peer, receivedIds: map[string]bool{}})
	}

	// the versions of each tweet by their content
	versionsById := map[string]map[string]*tweetVersion{}
	for range peerPagesLimit {
		for _, source := range sources {
			if source.isFinished || time.Since(start) > tweetsDeadline {
				continue
			}

			// read the next page
			asked, limit := time.Now(), tweetsPageLimit
			var page event.TweetsResponse
			request := event.GetAllTweetsEvent{UserId: user.Id, Limit: &limit, Cursor: &source.cursor}
			err := r.requestPeer(source.peer, event.PUBLIC_GET_TWEETS, request, &page)
			if err != nil {
				log.Debugf("restore: tweets of %s from %s: %v", user.Id, source.peer, err)
				source.isFinished = true
				continue
			}
			source.requestsTime += time.Since(asked)

			for _, tweet := range page.Tweets {
				version := buildTweetVersion(tweet, user)
				content, err := json.Marshal(version.tweet)
				source.receivedSize += len(content)

				// peers keep only the price of a sponsored tweet, so there is nothing to restore
				isOwn := tweet.Id != "" && tweet.UserId == user.Id
				if err != nil || !isOwn || source.receivedIds[tweet.Id] || version.tweet.IsSponsored() {
					continue
				}
				source.receivedIds[tweet.Id] = true

				if versionsById[tweet.Id] == nil {
					versionsById[tweet.Id] = map[string]*tweetVersion{}
				}
				if known, ok := versionsById[tweet.Id][string(content)]; ok {
					known.signerIndex = max(known.signerIndex, version.signerIndex)
					known.peersCount++
					continue
				}
				versionsById[tweet.Id][string(content)] = &version
			}

			// go on until the last page or the peer's limits
			isLast := len(page.Tweets) == 0 || page.Cursor == "" || page.Cursor == event.EndCursor || page.Cursor == source.cursor
			source.isFinished = isLast || source.receivedSize > peerSizeLimit || source.requestsTime > peerTimeLimit
			source.cursor = page.Cursor
		}
	}

	// pick one version of each tweet
	for _, versions := range versionsById {
		sorted := slices.SortedFunc(maps.Values(versions), func(a, b *tweetVersion) int {
			if a.signerIndex < 0 && b.signerIndex < 0 {
				return cmp.Compare(b.peersCount, a.peersCount)
			}
			return cmp.Or(cmp.Compare(b.signerIndex, a.signerIndex), b.changedAt.Compare(a.changedAt))
		})
		best := sorted[0]
		isTied := len(sorted) > 1 && best.peersCount == sorted[1].peersCount
		switch {
		case best.signerIndex >= 0:
			signedTweets = append(signedTweets, best.tweet)
		case !isTied:
			unsignedTweets = append(unsignedTweets, best.tweet)
		}
	}
	return signedTweets, unsignedTweets
}

// restoreFollows asks the members whether their owners and the user follow each
// other. It stores the new followers and returns the followings, which wait for
// the user's word: a member may pass for a friend of the user.
func (r *Restorer) restoreFollows(
	user domain.User, nodeIds []string, start time.Time,
) (followersCount int, followings []domain.User, err error) {
	members, err := r.listOnlineMembers(nodeIds)
	if err != nil {
		return 0, nil, err
	}
	request := event.GetIsFollowingEvent{UserId: user.Id}
	for _, member := range members {
		if time.Since(start) > followsDeadline {
			break
		}
		if member.Id == user.Id {
			continue
		}

		// a member whose owner follows the user is a follower
		var following event.IsFollowingResponse
		if err := r.requestPeer(member.NodeId, event.PUBLIC_POST_IS_FOLLOWING, request, &following); err != nil {
			continue
		}
		if following.IsFollowing {
			err := r.followRepo.Follow(member.Id, user.Id)
			if err != nil && !errors.Is(err, database.ErrAlreadyFollowed) {
				return followersCount, followings, err
			}
			if err == nil {
				followersCount++
			}
		}

		// a member whose owner the user follows is a following
		var follower event.IsFollowerResponse
		if err := r.requestPeer(member.NodeId, event.PUBLIC_POST_IS_FOLLOWER, request, &follower); err != nil {
			continue
		}
		if follower.IsFollower && !r.followRepo.IsFollowing(user.Id, member.Id) {
			followings = append(followings, member)
		}
	}
	return followersCount, followings, nil
}

// restoreImages stores the images of the profile and the tweets this node lacks. A
// copy counts only when one of the user's NodeIds signed it.
func (r *Restorer) restoreImages(peers []string, user domain.User, tweets []domain.Tweet, start time.Time) error {
	keys := []string{user.AvatarKey, user.BackgroundImageKey}
	for _, tweet := range tweets {
		keys = append(keys, tweet.ImageKeys...)
	}

	slowRequests := map[string]int{}
	for _, key := range slices.Compact(slices.Sorted(slices.Values(keys))) {
		if stored, err := r.mediaRepo.GetImage(user.Id, key); key == "" || (err == nil && stored != "") {
			continue
		}
		for _, peer := range peers {
			// leave out a peer that was slow for nothing too often
			if slowRequests[peer] >= slowRequestsLimit || time.Since(start) > imagesDeadline {
				continue
			}
			asked := time.Now()
			var image event.GetImageResponse
			err := r.requestPeer(peer, event.PUBLIC_GET_IMAGE, event.GetImageEvent{UserId: user.Id, Key: key}, &image)
			if err == nil && image.File != "" {
				err = media_meta.VerifyForeignImage(user, key, image.File)
			}
			if err == nil && image.File != "" {
				if _, err := r.mediaRepo.SetImage(user.Id, domain.Base64Image(image.File)); err != nil {
					return err
				}
				break
			}
			if err != nil {
				log.Debugf("restore: image %s from %s: %v", key, peer, err)
			}
			if time.Since(asked) > slowRequestTime {
				slowRequests[peer]++
			}
		}
	}
	return nil
}

// buildTweetVersion returns the tweet as the user signed it, or with no signature as
// the peer tells it, without what the peer adds itself.
func buildTweetVersion(tweet domain.Tweet, user domain.User) tweetVersion {
	version := tweetVersion{tweet: tweet, signerIndex: -1, peersCount: 1}
	nodeIds := user.ListNodeIds()
	record := (*identity.Record)(tweet.SignedRecord)
	signedTweet, err := record.VerifyTweet(nodeIds)
	if err == nil && signedTweet.Id == tweet.Id && signedTweet.UserId == tweet.UserId {
		version.tweet = signedTweet
		for index, nodeId := range nodeIds {
			if nodeId == tweet.SignedRecord.NodeId {
				version.signerIndex = index
			}
		}
	}
	version.changedAt = version.tweet.CreatedAt
	if version.tweet.UpdatedAt != nil {
		version.changedAt = *version.tweet.UpdatedAt
	}
	if version.signerIndex < 0 {
		version.tweet.UpdatedAt = nil
	}
	version.tweet.Username = user.Username
	version.tweet.Network = ""
	version.tweet.Pinned = false
	version.tweet.Moderation = nil
	version.tweet.Recommendation = nil
	version.tweet.SignedRecord = nil
	return version
}
