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
	"crypto/ed25519"
	"errors"
	"maps"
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
	restoreSearchTime   = 2 * time.Minute
	restoreTime         = 25 * time.Minute
	restoreRetryDelay   = 5 * time.Second
	restoreRequestDelay = time.Second
	restoreCopiesTTL    = 30 * time.Minute
	restoreCopiesSize   = 4096
	restorePageLimit    = uint64(100)

	errAccountRestored = warpnet.WarpError("the account is already on this node")
	errRestoreRunning  = warpnet.WarpError("a restore is already running on this node")
)

type RestoreAuthStorer interface {
	GetOwner() domain.Owner
	SetOwner(o domain.Owner) (domain.Owner, error)
	SetNodeIdChanges(chain []domain.NodeIdChange) error
	ListNodePrivateKeys() []ed25519.PrivateKey
	DeriveNodePrivateKey() (ed25519.PrivateKey, error)
	SetNodePrivateKey(key ed25519.PrivateKey) error
}

type RestoreUserStorer interface {
	Create(user domain.User) (domain.User, error)
	Get(userId string) (domain.User, error)
	List(limit *uint64, cursor *string) ([]domain.User, string, error)
	UpdateNodeId(userId, oldNodeId string, user domain.User) (domain.User, error)
}

type RestoreTweetStorer interface {
	Create(userId string, tweet domain.Tweet) (domain.Tweet, error)
}

type RestoreMediaStorer interface {
	SetImage(userId string, img domain.Base64Image) (domain.ImageKey, error)
}

type RestoreFollowStorer interface {
	Follow(fromUserId, toUserId string) error
}

type RestoreStreamer interface {
	GenericStream(nodeId string, path stream.WarpRoute, data any) ([]byte, error)
}

// StreamRestoreHandler brings the account back to an empty device from what
// peers keep. It asks the members the node meets who lives on the NodeIds of
// its keys, takes the profile, tweets and images from the peers that agree, asks
// every member about its follows with the user, and writes the owner last:
// until then a login goes on restoring.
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
	var isRestoring atomic.Bool
	return func(_ []byte, s warpnet.WarpStream) (any, error) {
		// an owner with a UserId means the account is already on this node
		if authRepo.GetOwner().UserId != "" {
			return nil, errAccountRestored
		}

		// one restore at a time
		if !isRestoring.CompareAndSwap(false, true) {
			return nil, errRestoreRunning
		}
		defer isRestoring.Store(false)
		start := time.Now()

		// the node private keys the account may live on: the current one, the old ones, and last the one the store key derives
		derivedNodePrivateKey, err := authRepo.DeriveNodePrivateKey()
		if err != nil {
			return nil, err
		}
		nodePrivateKeys := append(authRepo.ListNodePrivateKeys(), derivedNodePrivateKey)
		ownNodeIds, err := identity.ListNodeIds(nodePrivateKeys...)
		if err != nil {
			return nil, err
		}

		// search the peers until the user is certain, the peers refuse, or the search time is over
		var (
			user             domain.User
			peersKeepingUser []string
		)
		for {
			// ask the members not asked yet who lives on our NodeIds
			if err = requestRestore(streamer, userRepo, peersCopies, ownNodeIds, start.Add(restoreSearchTime)); err != nil {
				return nil, err
			}

			// merge the copies peers agree on so far
			user, err = userIdentity.MergeAgreedCopies(ownNodeIds, slices.Concat(peersCopies.Values()...))

			// the peers that keep the merged user on our NodeIds
			peersKeepingUser = slices.DeleteFunc(peersCopies.Keys(), func(peer string) bool {
				found, _ := peersCopies.Peek(peer)
				return err != nil || !slices.ContainsFunc(found, func(u domain.User) bool {
					return u.Id == user.Id && slices.Contains(ownNodeIds, u.NodeId)
				})
			})

			// a chain or two peers make the user certain; a refusal or the end of the search time stops looking
			isCertain := err == nil && (len(user.NodeIdChanges) > 0 || len(peersKeepingUser) > 1)
			isRefused := err != nil && !errors.Is(err, identity.ErrUnknownNodeId)
			if isCertain || isRefused || time.Since(start) > restoreSearchTime {
				break
			}
			// give discovery time to find more peers
			time.Sleep(restoreRetryDelay)
		}

		// no peer knows the account yet: an empty answer lets the client try again
		if errors.Is(err, identity.ErrUnknownNodeId) {
			log.Infof("restore: %d peers asked, none knows the account yet", peersCopies.Len())
			return event.RestoreResponse{}, nil
		}
		// the peers refused the account
		if err != nil {
			return nil, err
		}

		// a NodeId between the current key and the derived one belongs to an old key the account has left
		nodeIdIndex := slices.Index(ownNodeIds, user.NodeId)
		isOldNodeId := nodeIdIndex > 0 && nodeIdIndex < len(ownNodeIds)-1
		// a user frozen on an old NodeId has a disputed change
		if isOldNodeId && user.IsFrozen {
			return nil, identity.ErrNodeIdChangeConflict
		}
		log.Infof("restore: user %s found on %s by %d peers", user.Id, user.NodeId, len(peersKeepingUser))

		// take the user's tweets from the peers that keep it and store them
		tweets := pullRestoredTweets(streamer, peersKeepingUser, user.Id, start.Add(restoreTime))
		for _, t := range tweets {
			if _, err := tweetRepo.Create(user.Id, t); err != nil {
				return nil, err
			}
		}

		// ask every member whether its owner and the user follow each other, and store the follows
		members, err := listRestoreMembers(userRepo, ownNodeIds)
		if err != nil {
			return nil, err
		}
		followersCount, followingsCount, err := pullRestoredFollows(streamer, followRepo, members, user.Id, start.Add(restoreTime))
		if err != nil {
			return nil, err
		}

		// the images the profile and the tweets use
		imageKeys := []string{user.AvatarKey, user.BackgroundImageKey}
		for _, t := range tweets {
			imageKeys = append(imageKeys, t.ImageKeys...)
		}

		// take each image from the peers that keep the user while time is left and store it
		for _, key := range slices.Compact(slices.Sorted(slices.Values(imageKeys))) {
			if key == "" || time.Since(start) > restoreTime {
				continue
			}
			file := pullRestoredImage(streamer, peersKeepingUser, user, key)
			if file == "" {
				continue
			}
			if _, err := mediaRepo.SetImage(user.Id, domain.Base64Image(file)); err != nil {
				return nil, err
			}
		}

		// store the user and its NodeId change chain
		if _, err = userRepo.Create(user); err != nil && !errors.Is(err, database.ErrUserAlreadyExists) {
			return nil, err
		}
		if err = authRepo.SetNodeIdChanges(user.NodeIdChanges); err != nil {
			return nil, err
		}

		// pin the node private key the account lives on, unless it is an old one
		if !isOldNodeId {
			if err = authRepo.SetNodePrivateKey(nodePrivateKeys[nodeIdIndex]); err != nil {
				return nil, err
			}
		}

		// write the owner last: until then a login goes on restoring
		owner := authRepo.GetOwner()
		owner.UserId, owner.RedundantUserID, owner.CreatedAt = user.Id, user.Id, user.CreatedAt
		if _, err = authRepo.SetOwner(owner); err != nil {
			return nil, err
		}
		log.Infof("restore: user %s restored with %d tweets, %d followers and %d followings", user.Id, len(tweets), followersCount, followingsCount)

		// answer with the restored user and how many tweets and follows came back
		return event.RestoreResponse{
			User:            user,
			TweetsCount:     len(tweets),
			FollowersCount:  followersCount,
			FollowingsCount: followingsCount,
		}, nil
	}
}

// requestRestore asks the members not asked yet, one by one until the deadline,
// for the users on each of ownNodeIds, and keeps each answer in peersCopies. A
// peer that answers nothing is kept too, so it is not asked again.
func requestRestore(
	streamer RestoreStreamer,
	userRepo RestoreUserStorer,
	peersCopies *expirable.LRU[string, []domain.User],
	ownNodeIds []string,
	until time.Time,
) error {
	// the members not asked yet
	members, err := listRestoreMembers(userRepo, ownNodeIds)
	if err != nil {
		return err
	}
	var newPeers []string
	for _, member := range members {
		if !peersCopies.Contains(member.NodeId) {
			newPeers = append(newPeers, member.NodeId)
		}
	}

	// search each NodeId once: the derived key is often the current one
	searchedNodeIds := slices.Compact(slices.Sorted(slices.Values(ownNodeIds)))
	for _, peer := range slices.Sorted(slices.Values(newPeers)) {
		// leave the rest of the peers to the next round
		if time.Now().After(until) {
			break
		}
		var found []domain.User
		for _, nodeId := range searchedNodeIds {
			// keep well under the peer's read limit
			time.Sleep(restoreRequestDelay)
			resp, err := streamer.GenericStream(peer, event.PUBLIC_GET_USERS_SEARCH, event.SearchUsersEvent{Query: nodeId})
			if err != nil {
				log.Debugf("restore: ask %s: %v", peer, err)
				continue
			}
			var users event.SearchUsersResponse
			if err := json.Unmarshal(resp, &users); err != nil {
				continue
			}
			found = append(found, users.Users...)
		}
		// keep the peer even with nothing found, so it is not asked again
		peersCopies.Add(peer, found)
	}
	return nil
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
// their owner follows userId and whether userId follows their owner, and stores
// each follow it hears of. A follow carries no signature, so the member's word
// is taken as it is.
func pullRestoredFollows(
	streamer RestoreStreamer,
	followRepo RestoreFollowStorer,
	members []domain.User,
	userId string,
	until time.Time,
) (followersCount, followingsCount int, err error) {
	for _, member := range members {
		// leave the rest of the members when time is over
		if time.Now().After(until) {
			break
		}
		if member.Id == userId {
			continue
		}

		// a member whose owner follows the user is a follower
		time.Sleep(restoreRequestDelay)
		resp, err := streamer.GenericStream(member.NodeId, event.PUBLIC_POST_IS_FOLLOWING, event.GetIsFollowingEvent{UserId: userId})
		var followingAnswer event.IsFollowingResponse
		isMemberFollowingUser := err == nil && json.Unmarshal(resp, &followingAnswer) == nil && followingAnswer.IsFollowing
		if isMemberFollowingUser {
			if err := followRepo.Follow(member.Id, userId); err != nil && !errors.Is(err, database.ErrAlreadyFollowed) {
				return followersCount, followingsCount, err
			}
			followersCount++
		}

		// a member whose owner the user follows is a following
		time.Sleep(restoreRequestDelay)
		resp, err = streamer.GenericStream(member.NodeId, event.PUBLIC_POST_IS_FOLLOWER, event.GetIsFollowingEvent{UserId: userId})
		var followerAnswer event.IsFollowerResponse
		isUserFollowingMember := err == nil && json.Unmarshal(resp, &followerAnswer) == nil && followerAnswer.IsFollower
		if isUserFollowingMember {
			if err := followRepo.Follow(userId, member.Id); err != nil && !errors.Is(err, database.ErrAlreadyFollowed) {
				return followersCount, followingsCount, err
			}
			followingsCount++
		}
	}
	return followersCount, followingsCount, nil
}

// pullRestoredTweets takes userId's tweets from every peer. A tweet two peers
// keep with a different text is dropped: tweets carry no signature.
func pullRestoredTweets(streamer RestoreStreamer, peers []string, userId string, until time.Time) []domain.Tweet {
	tweets := map[string]domain.Tweet{}
	conflicts := map[string]bool{}
	limit := restorePageLimit
	for _, peer := range peers {
		cursor := ""
		// page through the peer's tweets of the user until the deadline
		for time.Now().Before(until) {
			// keep well under the peer's read limit
			time.Sleep(restoreRequestDelay)
			resp, err := streamer.GenericStream(peer, event.PUBLIC_GET_TWEETS, event.GetAllTweetsEvent{UserId: userId, Limit: &limit, Cursor: &cursor})
			if err != nil {
				log.Debugf("restore: tweets of %s from %s: %v", userId, peer, err)
				break
			}
			var page event.TweetsResponse
			if err := json.Unmarshal(resp, &page); err != nil {
				break
			}
			for _, t := range page.Tweets {
				known, isKnown := tweets[t.Id]
				switch {
				// skip a tweet with no id or by another user
				case t.Id == "" || t.UserId != userId:
				// two peers keep the tweet differently
				case isKnown && (known.Text != t.Text || !known.CreatedAt.Equal(t.CreatedAt)):
					conflicts[t.Id] = true
				// keep the tweet by its id
				default:
					tweets[t.Id] = t
				}
			}
			// stop at the last page
			if len(page.Tweets) == 0 || page.Cursor == "" || page.Cursor == event.EndCursor || page.Cursor == cursor {
				break
			}
			cursor = page.Cursor
		}
	}
	// drop the tweets peers disagree on
	for id := range conflicts {
		delete(tweets, id)
	}
	return slices.Collect(maps.Values(tweets))
}

// pullRestoredImage asks the peers for the image until one returns a copy
// signed by one of the user's NodeIds.
func pullRestoredImage(streamer RestoreStreamer, peers []string, user domain.User, key string) string {
	for _, peer := range peers {
		// ask the peer for the image, well under its media limit
		time.Sleep(restoreRequestDelay)
		resp, err := streamer.GenericStream(peer, event.PUBLIC_GET_IMAGE, event.GetImageEvent{UserId: user.Id, Key: key})
		if err != nil {
			continue
		}
		var img event.GetImageResponse
		if err := json.Unmarshal(resp, &img); err != nil || img.File == "" {
			continue
		}
		// keep the copy only if one of the user's NodeIds signed it
		if err := media_meta.VerifyForeignImage(user, key, img.File); err != nil {
			log.Warnf("restore: image %s from %s: %v", key, peer, err)
			continue
		}
		return img.File
	}
	return ""
}
