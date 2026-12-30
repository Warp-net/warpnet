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

type RestoreStreamer interface {
	GenericStream(nodeId string, path stream.WarpRoute, data any) ([]byte, error)
}

// StreamRestoreHandler brings the account back to an empty device from what
// peers keep. It asks the members the node meets who lives on the NodeIds of
// its keys, takes the profile, tweets and images from the peers that agree, and
// writes the owner last: until then a login goes on restoring.
func StreamRestoreHandler(
	authRepo RestoreAuthStorer,
	userRepo RestoreUserStorer,
	tweetRepo RestoreTweetStorer,
	mediaRepo RestoreMediaStorer,
	streamer RestoreStreamer,
) warpnet.WarpHandlerFunc {
	userIdentity := identity.NewIdentity(userRepo)
	// the account's copies by the peer that sent them, kept across calls so no peer is asked twice
	copies := expirable.NewLRU[string, []domain.User](restoreCopiesSize, nil, restoreCopiesTTL)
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
		// the v2 key of the store key may be the one the account lives on
		derivedKey, err := authRepo.DeriveNodePrivateKey()
		if err != nil {
			return nil, err
		}
		// the current key first, then the old ones, the derived one last
		keys := append(authRepo.ListNodePrivateKeys(), derivedKey)
		// the NodeIds peers may know the account by
		nodeIds, err := identity.ListNodeIds(keys...)
		if err != nil {
			return nil, err
		}

		var (
			chosen    domain.User
			witnesses []string
		)
		// ask again as discovery finds more peers, until the answer is sure or time runs out
		for {
			var peers []string
			limit, cursor := restorePageLimit, ""
			// collect the members not asked yet
			for {
				users, next, err := userRepo.List(&limit, &cursor)
				if err != nil {
					return nil, err
				}
				for _, u := range users {
					isAsked := copies.Contains(u.NodeId)
					isOwn := slices.Contains(nodeIds, u.NodeId)
					// skip offline, own, bridged and gateway nodes and those already asked
					if u.NodeId == "" || u.IsOffline || isAsked || isOwn || bridge.IsBridged(u.Network) || u.NodeId == bridge.GatewayNodeID() {
						continue
					}
					peers = append(peers, u.NodeId)
				}
				// stop at the last page
				if len(users) == 0 || next == "" || next == event.EndCursor {
					break
				}
				cursor = next
			}
			// ask the new peers who lives on our NodeIds
			for peer, found := range requestRestore(streamer, slices.Compact(slices.Sorted(slices.Values(peers))), nodeIds, start.Add(restoreSearchTime)) {
				copies.Add(peer, found)
			}

			// merge the copies so far that peers agree on
			chosen, err = userIdentity.MergeAgreedCopies(nodeIds, slices.Concat(copies.Values()...))
			// the peers whose copy puts the chosen user on one of our NodeIds
			witnesses = slices.DeleteFunc(copies.Keys(), func(peer string) bool {
				found, _ := copies.Peek(peer)
				return err != nil || !slices.ContainsFunc(found, func(u domain.User) bool {
					return u.Id == chosen.Id && slices.Contains(nodeIds, u.NodeId)
				})
			})
			// a chain or two witnesses settle it; a refusal or the deadline ends the search
			isSure := err == nil && (len(chosen.NodeIdChanges) > 0 || len(witnesses) > 1)
			isRefused := err != nil && !errors.Is(err, identity.ErrUnknownNodeId)
			if isSure || isRefused || time.Since(start) > restoreSearchTime {
				break
			}
			// give discovery time to find more peers
			time.Sleep(restoreRetryDelay)
		}
		// no peer knows the account: an empty answer lets the client try again
		if errors.Is(err, identity.ErrUnknownNodeId) {
			log.Infof("restore: %d peers asked, none knows the account yet", copies.Len())
			return event.RestoreResponse{}, nil
		}
		if err != nil {
			return nil, err
		}
		// a match on an old key is a NodeId the account has left
		keyIndex := slices.Index(nodeIds, chosen.NodeId)
		isOldNodeId := keyIndex > 0 && keyIndex < len(keys)-1
		// a user frozen on an old NodeId has a disputed change
		if isOldNodeId && chosen.IsFrozen {
			return nil, identity.ErrNodeIdChangeConflict
		}
		log.Infof("restore: user %s found on %s by %d peers", chosen.Id, chosen.NodeId, len(witnesses))

		// take the user's tweets from the witnesses
		tweets := pullRestoredTweets(streamer, witnesses, chosen.Id, start.Add(restoreTime))
		// store the tweets and collect the images the profile and the tweets use
		imageKeys := []string{chosen.AvatarKey, chosen.BackgroundImageKey}
		for _, t := range tweets {
			if _, err := tweetRepo.Create(chosen.Id, t); err != nil {
				return nil, err
			}
			imageKeys = append(imageKeys, t.ImageKeys...)
		}
		// take each image from the witnesses while time is left
		for _, key := range slices.Compact(slices.Sorted(slices.Values(imageKeys))) {
			if key == "" || time.Since(start) > restoreTime {
				continue
			}
			file := pullRestoredImage(streamer, witnesses, chosen, key)
			if file == "" {
				continue
			}
			if _, err := mediaRepo.SetImage(chosen.Id, domain.Base64Image(file)); err != nil {
				return nil, err
			}
		}

		// store the user
		if _, err = userRepo.Create(chosen); err != nil && !errors.Is(err, database.ErrUserAlreadyExists) {
			return nil, err
		}
		// store the user's NodeId change chain
		if err = authRepo.SetNodeIdChanges(chosen.NodeIdChanges); err != nil {
			return nil, err
		}
		// pin the key the account lives on, unless it is an old one
		if !isOldNodeId {
			if err = authRepo.SetNodePrivateKey(keys[keyIndex]); err != nil {
				return nil, err
			}
		}
		// write the owner last: until then a login goes on restoring
		owner := authRepo.GetOwner()
		owner.UserId, owner.RedundantUserID, owner.CreatedAt = chosen.Id, chosen.Id, chosen.CreatedAt
		if _, err = authRepo.SetOwner(owner); err != nil {
			return nil, err
		}
		log.Infof("restore: user %s restored with %d tweets", chosen.Id, len(tweets))
		// answer with the restored user and how many tweets came back
		return event.RestoreResponse{User: chosen, TweetsCount: len(tweets)}, nil
	}
}

// requestRestore asks the peers one by one for the users on each of nodeIds
// until the deadline. A peer that answers nothing is listed too, so it is not
// asked again.
func requestRestore(streamer RestoreStreamer, peers, nodeIds []string, until time.Time) map[string][]domain.User {
	copies := make(map[string][]domain.User, len(peers))
	// search each NodeId once: the derived key is often the current one
	searched := slices.Compact(slices.Sorted(slices.Values(nodeIds)))
	for _, peer := range peers {
		// leave the rest of the peers to the next round
		if time.Now().After(until) {
			break
		}
		var found []domain.User
		for _, nodeId := range searched {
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
		// record the peer even with nothing found, so it is not asked again
		copies[peer] = found
	}
	return copies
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
