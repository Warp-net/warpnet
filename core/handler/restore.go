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
	"sync"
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
	log "github.com/sirupsen/logrus"
)

const (
	restoreSearchTime  = 2 * time.Minute
	restoreTime        = 4 * time.Minute
	restoreRetryDelay  = 5 * time.Second
	restoreParallelism = 8
	restorePageLimit   = uint64(100)

	errAccountRestored = warpnet.WarpError("the account is already on this node")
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
	List(limit *uint64, cursor *string) ([]domain.User, string, error)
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
	return func(_ []byte, s warpnet.WarpStream) (any, error) {
		if authRepo.GetOwner().UserId != "" {
			return nil, errAccountRestored
		}
		start := time.Now()
		derivedKey, err := authRepo.DeriveNodePrivateKey()
		if err != nil {
			return nil, err
		}
		keys := append(authRepo.ListNodePrivateKeys(), derivedKey)
		nodeIds := make([]string, 0, len(keys))
		for _, key := range keys {
			id, err := warpnet.IDFromPublicKey(key.Public().(ed25519.PublicKey))
			if err != nil {
				return nil, err
			}
			nodeIds = append(nodeIds, id.String())
		}

		copies := map[string][]domain.User{}
		var (
			chosen    domain.User
			witnesses []string
		)
		for {
			var peers []string
			limit, cursor := restorePageLimit, ""
			for {
				users, next, err := userRepo.List(&limit, &cursor)
				if err != nil {
					return nil, err
				}
				for _, u := range users {
					_, isAsked := copies[u.NodeId]
					isOwn := slices.Contains(nodeIds, u.NodeId)
					if u.NodeId == "" || u.IsOffline || isAsked || isOwn || bridge.IsBridged(u.Network) || u.NodeId == bridge.GatewayNodeID() {
						continue
					}
					peers = append(peers, u.NodeId)
				}
				if len(users) == 0 || next == "" || next == event.EndCursor {
					break
				}
				cursor = next
			}
			maps.Copy(copies, askRestorePeers(streamer, slices.Compact(slices.Sorted(slices.Values(peers))), nodeIds))

			chosen, err = identity.ChooseUser(nodeIds, slices.Concat(slices.Collect(maps.Values(copies))...))
			witnesses = witnesses[:0]
			for peer, found := range copies {
				isWitness := slices.ContainsFunc(found, func(u domain.User) bool {
					return u.Id == chosen.Id && slices.Contains(nodeIds, u.NodeId)
				})
				if err == nil && isWitness {
					witnesses = append(witnesses, peer)
				}
			}
			isSure := err == nil && (len(chosen.NodeIdChanges) > 0 || len(witnesses) > 1)
			isRefused := err != nil && !errors.Is(err, identity.ErrUnknownNodeId)
			if isSure || isRefused || time.Since(start) > restoreSearchTime {
				break
			}
			time.Sleep(restoreRetryDelay)
		}
		if errors.Is(err, identity.ErrUnknownNodeId) {
			log.Infof("restore: %d peers asked, none knows the account yet", len(copies))
			return event.RestoreResponse{}, nil
		}
		if err != nil {
			return nil, err
		}
		keyIndex := slices.Index(nodeIds, chosen.NodeId)
		isOldNodeId := keyIndex > 0 && keyIndex < len(keys)-1
		if isOldNodeId && chosen.IsFrozen {
			return nil, identity.ErrNodeIdChangeConflict
		}
		log.Infof("restore: user %s found on %s by %d peers", chosen.Id, chosen.NodeId, len(witnesses))

		tweets := pullRestoredTweets(streamer, witnesses, chosen.Id, start.Add(restoreTime))
		imageKeys := []string{chosen.AvatarKey, chosen.BackgroundImageKey}
		for _, t := range tweets {
			if _, err := tweetRepo.Create(chosen.Id, t); err != nil {
				return nil, err
			}
			imageKeys = append(imageKeys, t.ImageKeys...)
		}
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

		if _, err = userRepo.Create(chosen); err != nil && !errors.Is(err, database.ErrUserAlreadyExists) {
			return nil, err
		}
		if err = authRepo.SetNodeIdChanges(chosen.NodeIdChanges); err != nil {
			return nil, err
		}
		if !isOldNodeId {
			if err = authRepo.SetNodePrivateKey(keys[keyIndex]); err != nil {
				return nil, err
			}
		}
		owner := authRepo.GetOwner()
		owner.UserId, owner.RedundantUserID, owner.CreatedAt = chosen.Id, chosen.Id, chosen.CreatedAt
		if _, err = authRepo.SetOwner(owner); err != nil {
			return nil, err
		}
		log.Infof("restore: user %s restored with %d tweets", chosen.Id, len(tweets))
		return event.RestoreResponse{User: chosen, TweetsCount: len(tweets)}, nil
	}
}

// askRestorePeers asks every peer for the users on each of nodeIds. A peer that
// answers nothing is listed too, so it is not asked again.
func askRestorePeers(streamer RestoreStreamer, peers, nodeIds []string) map[string][]domain.User {
	var (
		mx     sync.Mutex
		wg     sync.WaitGroup
		copies = make(map[string][]domain.User, len(peers))
		slots  = make(chan struct{}, restoreParallelism)
	)
	for _, peer := range peers {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			var found []domain.User
			for _, nodeId := range nodeIds {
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
			mx.Lock()
			copies[peer] = found
			mx.Unlock()
		})
	}
	wg.Wait()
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
		for time.Now().Before(until) {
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
				case t.Id == "" || t.UserId != userId:
				case isKnown && (known.Text != t.Text || !known.CreatedAt.Equal(t.CreatedAt)):
					conflicts[t.Id] = true
				default:
					tweets[t.Id] = t
				}
			}
			if len(page.Tweets) == 0 || page.Cursor == "" || page.Cursor == event.EndCursor || page.Cursor == cursor {
				break
			}
			cursor = page.Cursor
		}
	}
	for id := range conflicts {
		delete(tweets, id)
	}
	return slices.Collect(maps.Values(tweets))
}

// pullRestoredImage asks the peers for the image until one returns a copy
// signed by one of the user's NodeIds.
func pullRestoredImage(streamer RestoreStreamer, peers []string, user domain.User, key string) string {
	for _, peer := range peers {
		resp, err := streamer.GenericStream(peer, event.PUBLIC_GET_IMAGE, event.GetImageEvent{UserId: user.Id, Key: key})
		if err != nil {
			continue
		}
		var img event.GetImageResponse
		if err := json.Unmarshal(resp, &img); err != nil || img.File == "" {
			continue
		}
		if err := media_meta.VerifyForeignImage(user, key, img.File); err != nil {
			log.Warnf("restore: image %s from %s: %v", key, peer, err)
			continue
		}
		return img.File
	}
	return ""
}
