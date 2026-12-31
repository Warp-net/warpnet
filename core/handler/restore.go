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

package handler

import (
	"cmp"
	"crypto/ed25519"
	"errors"
	"maps"
	"math/rand/v2"
	"slices"
	"sync/atomic"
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
	restoreSearchTime = 2 * time.Minute
	// each part of a restore ends in time for the next one
	restoreTweetsTime  = 12 * time.Minute
	restoreFollowsTime = 19 * time.Minute
	restoreTime        = 25 * time.Minute

	restoreRetryDelay   = 5 * time.Second
	restoreMaxPauses    = 6 // the pause before asking a failed peer again doubles up to this many times
	restoreRequestDelay = time.Second
	restoreCopiesTTL    = 30 * time.Minute
	restoreCopiesSize   = 4096
	restorePageLimit    = uint64(100)
	restoreCandidates   = 10

	// what one peer may take of a restore
	restoreSearchPages  = 3 // times the NodeIds searched, under the peer's search limit
	restoreTweetPages   = 100
	restoreTweetsSize   = 16 << 20
	restorePeerTime     = 3 * time.Minute
	restoreSlowRequest  = 10 * time.Second
	restoreSlowRequests = 3

	errAccountRestored = warpnet.WarpError("the account is already on this node")
	errRestoreRunning  = warpnet.WarpError("a restore is already running on this node")
	errNoSuchCandidate = warpnet.WarpError("no peer knows this user on the account's NodeIds")
)

type RestoreAuthStorer interface {
	GetOwner() domain.Owner
	SetOwner(o domain.Owner) (domain.Owner, error)
	SetNodeIdChanges(chain []domain.NodeIdChange) error
	ListNodePrivateKeys() []ed25519.PrivateKey
	ListOldDerivedNodePrivateKeys() ([]ed25519.PrivateKey, error)
	SetNodePrivateKey(key ed25519.PrivateKey) error
}

type RestoreUserStorer interface {
	Create(user domain.User) (domain.User, error)
	Delete(userId string) error
	Get(userId string) (domain.User, error)
	List(limit *uint64, cursor *string) ([]domain.User, string, error)
	UpdateNodeId(userId, oldNodeId string, user domain.User) (domain.User, error)
}

type RestoreTweetStorer interface {
	Create(userId string, tweet domain.Tweet) (domain.Tweet, error)
	Get(userId, tweetId string) (domain.Tweet, error)
}

type RestoreMediaStorer interface {
	GetImage(userId, key string) (domain.Base64Image, error)
	SetImage(userId string, img domain.Base64Image) (domain.ImageKey, error)
}

type RestoreFollowStorer interface {
	Follow(fromUserId, toUserId string) error
	IsFollowing(ownerId, otherUserId string) bool
}

type RestoreStreamer interface {
	GenericStream(nodeId string, path stream.WarpRoute, data any) ([]byte, error)
}

// restoreRetry is when to ask a peer again that failed to answer.
type restoreRetry struct {
	failures int
	at       time.Time
}

// StreamRestoreHandler brings the account back to an empty device from what
// peers keep. A call with no UserId asks the members the node meets who lives on
// the NodeIds of its keys and answers with the candidates, for the user to pick
// one: with no NodeId change signed, they are only the peers' word. A call with
// the picked UserId takes the tweets and images from the peers that keep it,
// asks every member about its follows with the user, and writes the owner last:
// until then a login goes on restoring. The followings are only answered: the
// user confirms them. On a node that has the account already, a call with the
// owner's UserId brings what is still missing.
func StreamRestoreHandler(
	authRepo RestoreAuthStorer,
	userRepo RestoreUserStorer,
	tweetRepo RestoreTweetStorer,
	mediaRepo RestoreMediaStorer,
	followRepo RestoreFollowStorer,
	streamer RestoreStreamer,
) warpnet.WarpHandlerFunc {
	userIdentity := identity.NewIdentity(userRepo)
	// what each peer answered, kept across calls so no peer is asked twice during a restore
	peersCopies := expirable.NewLRU[string, []domain.User](restoreCopiesSize, nil, restoreCopiesTTL)
	retries := map[string]restoreRetry{}
	var searchedNodeIds []string
	var isRestoring atomic.Bool
	return func(buf []byte, _ warpnet.WarpStream) (any, error) {
		var ev event.RestoreEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}

		// an owner with a UserId means the account is already on this node: only more of its data can come
		ownerId := authRepo.GetOwner().UserId
		if ownerId != "" && ev.UserId != ownerId {
			return nil, errAccountRestored
		}

		// one restore at a time
		if !isRestoring.CompareAndSwap(false, true) {
			return nil, errRestoreRunning
		}
		defer isRestoring.Store(false)
		start := time.Now()

		// the node private keys the account may live on: the current one, the old ones, and for an old account
		// the ones its login and password gave then. Asking for those tells peers a NodeId that is cheap to
		// check a guess against, so it is the user's word that the account is an old one
		storedKeys := authRepo.ListNodePrivateKeys()
		var oldDerivedKeys []ed25519.PrivateKey
		if ev.IsOldAccount {
			var err error
			if oldDerivedKeys, err = authRepo.ListOldDerivedNodePrivateKeys(); err != nil {
				return nil, err
			}
		}
		nodePrivateKeys := slices.Concat(storedKeys, oldDerivedKeys)
		ownNodeIds, err := identity.ListNodeIds(nodePrivateKeys...)
		if err != nil {
			return nil, err
		}

		// what the peers answered about other NodeIds says nothing about these
		if !slices.Equal(ownNodeIds, searchedNodeIds) {
			peersCopies.Purge()
			clear(retries)
			searchedNodeIds = ownNodeIds
		}

		// search for the whole search time: the first peers to answer may all be one liar's
		isFound := slices.ContainsFunc(slices.Concat(peersCopies.Values()...), func(u domain.User) bool { return u.Id == ev.UserId })
		for !isFound && time.Since(start) < restoreSearchTime {
			// ask the members not asked yet who lives on our NodeIds
			if err = requestRestore(streamer, userRepo, peersCopies, retries, ownNodeIds, start.Add(restoreSearchTime)); err != nil {
				return nil, err
			}
			// give discovery time to find more peers
			time.Sleep(restoreRetryDelay)
		}

		// the owner this node has, or the users the peers' copies merge into
		var (
			user       domain.User
			candidates []domain.RestoreCandidate
			// a signed profile means the account signs its tweets too, so one with
			// no signature may be forged
			isUnsignedAllowed = ev.IsUnsignedAllowed
		)
		if ownerId != "" {
			user, err = userRepo.Get(ownerId)
		} else {
			candidates, err = userIdentity.ListRestoreCandidates(ownNodeIds, slices.Concat(peersCopies.Values()...))
		}
		// no peer knows the account yet: an empty answer lets the client try again
		if errors.Is(err, identity.ErrUnknownNodeId) {
			log.Infof("restore: %d peers asked, none knows the account yet", peersCopies.Len())
			return event.RestoreResponse{}, nil
		}
		if err != nil {
			return nil, err
		}

		// let the user pick, and tell which candidate's old device still answers
		if ev.UserId == "" {
			candidates = candidates[:min(len(candidates), restoreCandidates)]
			markOnlineCandidates(streamer, candidates, ownNodeIds[0])
			log.Infof("restore: %d candidates found by %d peers", len(candidates), peersCopies.Len())
			return event.RestoreResponse{Candidates: candidates}, nil
		}
		if ownerId == "" {
			picked := slices.IndexFunc(candidates, func(c domain.RestoreCandidate) bool { return c.User.Id == ev.UserId })
			if picked < 0 {
				return nil, errNoSuchCandidate
			}
			user = candidates[picked].User
			isUnsignedAllowed = isUnsignedAllowed || !candidates[picked].IsProfileSigned
		}

		// a NodeId between the current key and the old account's belongs to an old key the account has left
		nodeIdIndex := slices.Index(ownNodeIds, user.NodeId)
		isOldNodeId := nodeIdIndex > 0 && nodeIdIndex < len(storedKeys)
		// a user frozen on an old NodeId has a disputed change
		if isOldNodeId && user.IsFrozen {
			return nil, identity.ErrNodeIdChangeConflict
		}

		// the peers that keep the user on our NodeIds
		peersKeepingUser := slices.DeleteFunc(peersCopies.Keys(), func(peer string) bool {
			found, _ := peersCopies.Peek(peer)
			return !slices.ContainsFunc(found, func(u domain.User) bool {
				return u.Id == user.Id && slices.Contains(ownNodeIds, u.NodeId)
			})
		})
		log.Infof("restore: user %s is on %s, %d peers keep it", user.Id, user.NodeId, len(peersKeepingUser))

		// take the user's tweets from the peers that keep it and store the missing ones
		tweets, unsignedTweets := pullRestoredTweets(streamer, peersKeepingUser, user, start.Add(restoreTweetsTime))
		if isUnsignedAllowed {
			tweets, unsignedTweets = append(tweets, unsignedTweets...), nil
		}
		unsignedTweets = slices.DeleteFunc(unsignedTweets, func(t domain.Tweet) bool {
			_, err := tweetRepo.Get(user.Id, t.Id)
			return err == nil
		})
		tweetsCount := 0
		for _, t := range tweets {
			if _, err := tweetRepo.Get(user.Id, t.Id); err == nil {
				continue
			}
			if _, err := tweetRepo.Create(user.Id, t); err != nil {
				return nil, err
			}
			tweetsCount++
		}

		// ask every member whether its owner and the user follow each other
		members, err := listRestoreMembers(userRepo, ownNodeIds)
		if err != nil {
			return nil, err
		}
		followersCount, followings, err := pullRestoredFollows(streamer, followRepo, members, user, start.Add(restoreFollowsTime))
		if err != nil {
			return nil, err
		}

		// take each missing image the profile and the tweets use
		if err = restoreImages(streamer, mediaRepo, peersKeepingUser, user, tweets, start.Add(restoreTime)); err != nil {
			return nil, err
		}

		resp := event.RestoreResponse{
			User:                user,
			TweetsCount:         tweetsCount,
			UnsignedTweetsCount: len(unsignedTweets),
			FollowersCount:      followersCount,
			Followings:          followings,
		}
		log.Infof("restore: user %s got %d tweets, %d followers and %d followings", user.Id, tweetsCount, followersCount, len(followings))
		if ownerId != "" {
			return resp, nil
		}

		// pin the node private key the account lives on, unless it is an old one
		var nodePrivateKey ed25519.PrivateKey
		if !isOldNodeId {
			nodePrivateKey = nodePrivateKeys[nodeIdIndex]
		}
		if err = storeRestoredOwner(authRepo, userRepo, user, nodePrivateKey); err != nil {
			return nil, err
		}
		return resp, nil
	}
}

// markOnlineCandidates tells which candidate's old device still answers. The
// one on ownNodeId can't be told: that NodeId is this node.
func markOnlineCandidates(streamer RestoreStreamer, candidates []domain.RestoreCandidate, ownNodeId string) {
	for i, c := range candidates {
		if c.User.NodeId == ownNodeId {
			continue
		}
		var info warpnet.NodeInfo
		candidates[i].IsOnline = askRestorePeer(streamer, c.User.NodeId, event.PUBLIC_GET_INFO, nil, &info) == nil
	}
}

// storeRestoredOwner makes user the owner of this node, on nodePrivateKey when
// it is given.
func storeRestoredOwner(
	authRepo RestoreAuthStorer, userRepo RestoreUserStorer, user domain.User, nodePrivateKey ed25519.PrivateKey,
) error {
	// store the user over a record a peer may have given under the same UserId while the search ran
	_, err := userRepo.Create(user)
	if errors.Is(err, database.ErrUserAlreadyExists) {
		if err = userRepo.Delete(user.Id); err == nil {
			_, err = userRepo.Create(user)
		}
	}
	if err != nil {
		return err
	}
	// a new record keeps no chain and no cancel key: only this call stores them
	if _, err = userRepo.UpdateNodeId(user.Id, user.NodeId, user); err != nil {
		return err
	}
	if err = authRepo.SetNodeIdChanges(user.NodeIdChanges); err != nil {
		return err
	}
	if nodePrivateKey != nil {
		if err = authRepo.SetNodePrivateKey(nodePrivateKey); err != nil {
			return err
		}
	}

	// write the owner last: until then a login goes on restoring
	owner := authRepo.GetOwner()
	owner.UserId, owner.RedundantUserID, owner.CreatedAt = user.Id, user.Id, user.CreatedAt
	_, err = authRepo.SetOwner(owner)
	return err
}

// askRestorePeer sends one paced request to a peer and reads its answer. An
// error the peer answers with, such as its rate limit, is an error too.
func askRestorePeer(streamer RestoreStreamer, peer string, path stream.WarpRoute, request, response any) error {
	// keep well under the peer's limits
	time.Sleep(restoreRequestDelay)
	data, err := streamer.GenericStream(peer, path, request)
	if err != nil {
		return err
	}
	var peerErr event.ResponseError
	if err := json.Unmarshal(data, &peerErr); err == nil && peerErr.Code != 0 {
		return peerErr
	}
	return json.Unmarshal(data, response)
}

// requestRestore asks the members not asked yet, one by one until the deadline,
// for the users on each of ownNodeIds, and keeps each answer in peersCopies. A
// peer that knows nobody is kept too, so it is not asked again; one that failed
// to answer is asked again after a growing pause.
func requestRestore(
	streamer RestoreStreamer,
	userRepo RestoreUserStorer,
	peersCopies *expirable.LRU[string, []domain.User],
	retries map[string]restoreRetry,
	ownNodeIds []string,
	until time.Time,
) error {
	members, err := listRestoreMembers(userRepo, ownNodeIds)
	if err != nil {
		return err
	}
	// in a random order: a peer picks its NodeId, so it must not pick its place
	rand.Shuffle(len(members), func(i, j int) { members[i], members[j] = members[j], members[i] }) //nolint:gosec

	// search each NodeId once: the derived key is often the current one
	searchedNodeIds := slices.Compact(slices.Sorted(slices.Values(ownNodeIds)))
	for _, member := range members {
		// leave the rest of the peers to the next round
		if time.Now().After(until) {
			break
		}
		peer := member.NodeId
		if peersCopies.Contains(peer) || time.Now().Before(retries[peer].at) {
			continue
		}
		var found []domain.User
		for _, nodeId := range searchedNodeIds {
			var users []domain.User
			if users, err = searchRestorePeer(streamer, peer, nodeId); err != nil {
				break
			}
			// one copy of a user per peer: a repeated one is not a second voice
			for _, u := range users {
				if !slices.ContainsFunc(found, func(known domain.User) bool { return known.Id == u.Id }) {
					found = append(found, u)
				}
			}
		}
		if err != nil {
			retry := retries[peer]
			retry.failures = min(retry.failures+1, restoreMaxPauses)
			retry.at = time.Now().Add(restoreRetryDelay << retry.failures)
			retries[peer] = retry
			log.Debugf("restore: ask %s: %v", peer, err)
			continue
		}
		delete(retries, peer)
		peersCopies.Add(peer, found)
	}
	return nil
}

// searchRestorePeer returns the users the peer keeps who live on nodeId or
// lived there. The search also finds a NodeId in names and profile texts, so
// it goes on to the next pages past such users.
func searchRestorePeer(streamer RestoreStreamer, peer, nodeId string) ([]domain.User, error) {
	limit, cursor := restorePageLimit, ""
	for range restoreSearchPages {
		var page event.SearchUsersResponse
		request := event.SearchUsersEvent{Query: nodeId, Limit: &limit, Cursor: &cursor}
		if err := askRestorePeer(streamer, peer, event.PUBLIC_GET_USERS_SEARCH, request, &page); err != nil {
			return nil, err
		}
		found := slices.DeleteFunc(page.Users, func(u domain.User) bool {
			return u.Id == "" || !slices.Contains(u.ListNodeIds(), nodeId)
		})
		if len(found) > 0 || page.Cursor == "" || page.Cursor == event.EndCursor || page.Cursor == cursor {
			return found, nil
		}
		cursor = page.Cursor
	}
	return nil, nil
}

// listRestoreMembers returns the online members the node knows, one per NodeId,
// without our own NodeIds, bridged users and the gateway.
func listRestoreMembers(userRepo RestoreUserStorer, ownNodeIds []string) ([]domain.User, error) {
	var members []domain.User
	listedNodeIds := map[string]bool{}
	limit, cursor := restorePageLimit, ""
	for {
		users, next, err := userRepo.List(&limit, &cursor)
		if err != nil {
			return nil, err
		}
		for _, u := range users {
			isOwn := slices.Contains(ownNodeIds, u.NodeId)
			if u.NodeId == "" || u.IsOffline || isOwn || listedNodeIds[u.NodeId] || bridge.IsBridged(u.Network) || u.NodeId == bridge.GatewayNodeID() {
				continue
			}
			listedNodeIds[u.NodeId] = true
			members = append(members, u)
		}
		// stop at the last page
		if len(users) == 0 || next == "" || next == event.EndCursor {
			break
		}
		cursor = next
	}
	return members, nil
}

// pullRestoredFollows asks the members one by one until the deadline whether
// their owner follows userId and whether userId follows their owner. It stores
// the new followers and returns the new followings. A follow carries no
// signature of the member's, and a member may claim to be a friend of the user,
// so a following waits for the user's word: messages and trust go by it. A
// following the user signed for this very node is marked as such; one signed for
// another node is a stranger's claim and is left out.
func pullRestoredFollows(
	streamer RestoreStreamer,
	followRepo RestoreFollowStorer,
	members []domain.User,
	user domain.User,
	until time.Time,
) (followersCount int, followings []domain.RestoredFollowing, err error) {
	userId := user.Id
	for _, member := range members {
		// leave the rest of the members when time is over
		if time.Now().After(until) {
			break
		}
		if member.Id == userId {
			continue
		}

		// a member whose owner follows the user is a follower
		var following event.IsFollowingResponse
		request := event.GetIsFollowingEvent{UserId: userId}
		if err := askRestorePeer(streamer, member.NodeId, event.PUBLIC_POST_IS_FOLLOWING, request, &following); err != nil {
			continue
		}
		if following.IsFollowing {
			err := followRepo.Follow(member.Id, userId)
			if err != nil && !errors.Is(err, database.ErrAlreadyFollowed) {
				return followersCount, followings, err
			}
			if err == nil {
				followersCount++
			}
		}

		// a member whose owner the user follows is a following
		var follower event.IsFollowerResponse
		if err := askRestorePeer(streamer, member.NodeId, event.PUBLIC_POST_IS_FOLLOWER, request, &follower); err != nil {
			continue
		}
		if !follower.IsFollower || followRepo.IsFollowing(userId, member.Id) {
			continue
		}
		follow, err := identity.VerifyFollow(follower.Signed, user.ListNodeIds())
		isSigned := err == nil && follow.FollowerId == userId && follow.FollowingId == member.Id
		if isSigned && !slices.Contains(member.ListNodeIds(), follow.FollowingNodeId) {
			log.Warnf("restore: node %s shows a follow of another node", member.NodeId)
			continue
		}
		followings = append(followings, domain.RestoredFollowing{User: member, IsSigned: isSigned})
	}
	return followersCount, followings, nil
}

// tweetVersion is a tweet as some peers keep it, and how many of them do.
type tweetVersion struct {
	tweet      domain.Tweet
	peersCount int
	// signerPlace is the place of the NodeId that signed the tweet among the
	// user's NodeIds, oldest first, or -1 with no signature
	signerPlace int
}

// newTweetVersion returns a peer's copy of a tweet as the user signed it, or
// with no signature as the peer tells it.
func newTweetVersion(t domain.Tweet, user domain.User) tweetVersion {
	nodeIds := user.ListNodeIds()
	signed, err := identity.VerifyTweet(t.Signed, nodeIds)
	isSigned := err == nil && signed.Id == t.Id && signed.UserId == t.UserId
	version := tweetVersion{tweet: t, signerPlace: -1}
	if isSigned {
		version.tweet = signed
		for place, nodeId := range nodeIds { // the last one: a NodeId may come back
			if nodeId == t.Signed.NodeId {
				version.signerPlace = place
			}
		}
	}
	// what the keeping peer adds to a tweet is not the author's
	version.tweet.Username, version.tweet.Network, version.tweet.Signed = user.Username, "", nil
	version.tweet.Moderation, version.tweet.Recommendation = nil, nil
	return version
}

// pickTweetVersion returns the version of one tweet to restore: the newest signed
// one, or with none the one most peers keep. False means there is no such one.
func pickTweetVersion(versions map[string]*tweetVersion) (*tweetVersion, bool) {
	sorted := slices.SortedFunc(maps.Values(versions), func(a, b *tweetVersion) int {
		if a.signerPlace < 0 && b.signerPlace < 0 {
			return cmp.Compare(b.peersCount, a.peersCount)
		}
		return cmp.Or(cmp.Compare(b.signerPlace, a.signerPlace), b.changedAt().Compare(a.changedAt()))
	})
	isPicked := len(sorted) == 1 || sorted[0].signerPlace >= 0 || sorted[0].peersCount > sorted[1].peersCount
	return sorted[0], isPicked
}

func (v *tweetVersion) changedAt() time.Time {
	if v.tweet.UpdatedAt != nil {
		return *v.tweet.UpdatedAt
	}
	return v.tweet.CreatedAt
}

// pullRestoredTweets takes user's tweets from the peers, a page from each in
// turn, so no peer takes the time of the others. Of a tweet peers keep
// differently the newest signed version stays. The tweets nobody signed come
// apart, each in the version most peers keep.
func pullRestoredTweets(
	streamer RestoreStreamer, peers []string, user domain.User, until time.Time,
) (signedTweets, unsignedTweets []domain.Tweet) {
	type source struct {
		peer, cursor string
		spent        time.Duration
		size         int
		seen         map[string]bool
	}
	var sources []*source
	for _, peer := range peers {
		sources = append(sources, &source{peer: peer, seen: map[string]bool{}})
	}

	versions := map[string]map[string]*tweetVersion{}
	limit := restorePageLimit
	for range restoreTweetPages {
		var unfinished []*source
		for _, src := range sources {
			if time.Now().After(until) {
				break
			}
			var page event.TweetsResponse
			asked := time.Now()
			request := event.GetAllTweetsEvent{UserId: user.Id, Limit: &limit, Cursor: &src.cursor}
			if err := askRestorePeer(streamer, src.peer, event.PUBLIC_GET_TWEETS, request, &page); err != nil {
				log.Debugf("restore: tweets of %s from %s: %v", user.Id, src.peer, err)
				continue
			}
			src.spent += time.Since(asked) - restoreRequestDelay

			for _, t := range page.Tweets {
				version := newTweetVersion(t, user)
				kept := version.tweet
				if version.signerPlace < 0 {
					kept.Pinned, kept.UpdatedAt = false, nil
				}
				content, err := json.Marshal(kept)
				src.size += len(content)
				// skip a tweet with no id, by another user, or told twice by the
				// peer, and a sponsored one: peers keep only its price
				if err != nil || t.Id == "" || t.UserId != user.Id || src.seen[t.Id] || kept.IsSponsored() {
					continue
				}
				src.seen[t.Id] = true
				if versions[t.Id] == nil {
					versions[t.Id] = map[string]*tweetVersion{}
				}
				known := versions[t.Id][string(content)]
				if known == nil {
					versions[t.Id][string(content)] = &version
					known = &version
				}
				known.signerPlace = max(known.signerPlace, version.signerPlace)
				known.peersCount++
			}

			isLast := len(page.Tweets) == 0 || page.Cursor == "" || page.Cursor == event.EndCursor || page.Cursor == src.cursor
			if !isLast && src.size < restoreTweetsSize && src.spent < restorePeerTime {
				src.cursor = page.Cursor
				unfinished = append(unfinished, src)
			}
		}
		sources = unfinished
	}

	for _, known := range versions {
		version, isPicked := pickTweetVersion(known)
		switch {
		case !isPicked:
		case version.signerPlace < 0:
			unsignedTweets = append(unsignedTweets, version.tweet)
		default:
			signedTweets = append(signedTweets, version.tweet)
		}
	}
	return signedTweets, unsignedTweets
}

// restoreImages stores the images of the user's profile and tweets that this
// node lacks, from the peers that keep the user, until the deadline.
func restoreImages(
	streamer RestoreStreamer,
	mediaRepo RestoreMediaStorer,
	peers []string,
	user domain.User,
	tweets []domain.Tweet,
	until time.Time,
) error {
	imageKeys := []string{user.AvatarKey, user.BackgroundImageKey}
	for _, t := range tweets {
		imageKeys = append(imageKeys, t.ImageKeys...)
	}
	slowRequests := map[string]int{}
	for _, key := range slices.Compact(slices.Sorted(slices.Values(imageKeys))) {
		if key == "" || time.Now().After(until) {
			continue
		}
		if stored, err := mediaRepo.GetImage(user.Id, key); err == nil && stored != "" {
			continue
		}
		file := pullRestoredImage(streamer, peers, slowRequests, user, key)
		if file == "" {
			continue
		}
		if _, err := mediaRepo.SetImage(user.Id, domain.Base64Image(file)); err != nil {
			return err
		}
	}
	return nil
}

// pullRestoredImage asks the peers for the image until one returns a copy
// signed by one of the user's NodeIds. A peer that was slow for nothing too
// many times, as slowRequests counts, is not asked.
func pullRestoredImage(streamer RestoreStreamer, peers []string, slowRequests map[string]int, user domain.User, key string) string {
	for _, peer := range peers {
		if slowRequests[peer] >= restoreSlowRequests {
			continue
		}
		var img event.GetImageResponse
		asked := time.Now()
		err := askRestorePeer(streamer, peer, event.PUBLIC_GET_IMAGE, event.GetImageEvent{UserId: user.Id, Key: key}, &img)
		if err == nil && img.File != "" {
			// keep the copy only if one of the user's NodeIds signed it
			if err = media_meta.VerifyForeignImage(user, key, img.File); err == nil {
				return img.File
			}
			log.Warnf("restore: image %s from %s: %v", key, peer, err)
		}
		if time.Since(asked) > restoreSlowRequest {
			slowRequests[peer]++
		}
	}
	return ""
}
