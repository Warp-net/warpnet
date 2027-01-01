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
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Warp-net/warpnet/core/bridge"
	"github.com/Warp-net/warpnet/core/identity"
	"github.com/Warp-net/warpnet/core/linked-account"
	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	log "github.com/sirupsen/logrus"
	"golang.org/x/sync/errgroup"
)

const (
	errEmptyUserId      = warpnet.WarpError("empty user id")
	errNodeInfoRejected = warpnet.WarpError("node rejected info request")
	errTooManySearches  = warpnet.WarpError("search users: too many searches at once")

	userSearchWait = 2 * time.Second

	// bridgedUserTTL bounds how long a gateway suggestion stays in the users
	// store, so suggestions cannot pile up there.
	bridgedUserTTL = 24 * time.Hour
)

var recommendedNetworks = []string{
	warpnet.WarpnetName,
	bridge.MastodonNetwork,
	bridge.ThreadsNetwork,
	bridge.NostrNetwork,
}

type UserStreamer interface {
	GenericStream(nodeId string, path stream.WarpRoute, data any) (_ []byte, err error)
	NodeInfo() warpnet.NodeInfo
}

type UserTweetsCounter interface {
	TweetsCount(userID string) (uint64, error)
}

type UserFollowsCounter interface {
	GetFollowersCount(userId string) (uint64, error)
	GetFollowingsCount(userId string) (uint64, error)
	GetFollowers(userId string, limit *uint64, cursor *string) ([]string, string, error)
	GetFollowings(userId string, limit *uint64, cursor *string) ([]string, string, error)
}

type UserFetcher interface {
	Create(user domain.User) (domain.User, error)
	Get(userId string) (user domain.User, err error)
	List(limit *uint64, cursor *string) ([]domain.User, string, error)
	Search(query string, limit *uint64, cursor *string) ([]domain.User, string, error)
	WhoToFollow(network string, limit *uint64, cursor *string) ([]domain.User, string, error)
	Update(userId string, newUser domain.User) (updatedUser domain.User, err error)
	UpdateNodeId(userId, oldNodeId string, user domain.User) (domain.User, error)
	CreateWithTTL(user domain.User, ttl time.Duration) (domain.User, error)
}

type UserAuthStorer interface {
	GetOwner() domain.Owner
	PrivateKey() ed25519.PrivateKey
}

type UserSearchLimiter interface {
	Acquire(ctx context.Context) error
	Release()
}

type UserLinkedChecker interface {
	IsVerified(nodeId string, account domain.LinkedAccount) (bool, error)
}

type WhoToFollowAuthStorer interface {
	GetOwner() domain.Owner
}

type WhoToFollowFollowsLister interface {
	GetFollowings(userId string, limit *uint64, cursor *string) ([]string, string, error)
}

func StreamGetUserHandler(
	tweetRepo UserTweetsCounter,
	followRepo UserFollowsCounter,
	repo UserFetcher,
	authRepo UserAuthStorer,
	streamer UserStreamer,
) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[event.GetUserEvent]()
	userIdentity := identity.NewIdentity(repo)
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		ev := pool.Get()
		defer pool.Release(ev)
		err := json.Unmarshal(buf, ev)
		if err != nil {
			return nil, fmt.Errorf("get user: event unmarshal: %w %s", err, buf)
		}

		if ev.UserId == "" {
			return nil, errEmptyUserId
		}

		owner := authRepo.GetOwner()
		ownerId := owner.UserId
		isMe := ev.UserId == ownerId
		if isMe {
			u, err := repo.Get(ownerId)
			if err != nil {
				return nil, fmt.Errorf("get user: owner %w", err)
			}
			followersCount, err := followRepo.GetFollowersCount(u.Id)
			if err != nil {
				log.Errorf("get user: fetch followers count: %v", err)
			}
			followingsCount, err := followRepo.GetFollowingsCount(u.Id)
			if err != nil {
				log.Errorf("get user: fetch followings count: %v", err)
			}
			tweetsCount, err := tweetRepo.TweetsCount(u.Id)
			if err != nil {
				log.Errorf("get user: fetch tweets count: %v", err)
			}

			u.TweetsCount = int64(tweetsCount)         //nolint:gosec
			u.FollowersCount = int64(followersCount)   //nolint:gosec
			u.FollowingsCount = int64(followingsCount) //nolint:gosec

			signer := identity.NewSigner(authRepo.PrivateKey())
			u.SignedRecord, err = signer.SignProfile(u)
			return u, err
		}

		otherUser, err := repo.Get(ev.UserId)
		if err != nil {
			log.Warnf("get other user from db: %v - %s", err, ev.UserId)
			nodeId := ev.NodeId
			if nodeId == "" && bridge.IsBridgedUserID(ev.UserId) {
				// An author seen only inside another post, such as a repost,
				// comes with no node hint; a bridged one lives on the gateway.
				nodeId = bridge.GatewayNodeID()
			}
			fetchedUser, fetchErr := updateOtherUser(*ev, domain.User{Id: ev.UserId, NodeId: nodeId}, streamer)
			if fetchErr != nil || fetchedUser.Username == "" {
				return nil, fmt.Errorf("get user: other user %w", err)
			}
			// only the user's own node tells its NodeId change key
			if fetchedUser.NodeId != nodeId {
				fetchedUser.NodeIdChangeKey = nil
			}
			_, _ = repo.Create(fetchedUser)
			return fetchedUser, nil
		}
		if otherUser.NodeId == "" {
			return otherUser, fmt.Errorf("get user: node id is not found") //nolint:err113
		}
		if otherUser.NodeId == owner.NodeId {
			return otherUser, nil
		}
		go func(ev event.GetUserEvent) {
			updatedUser, err := updateOtherUser(ev, otherUser, streamer)
			if err != nil {
				return
			}
			// only the user's own node tells its NodeId change key
			if updatedUser.NodeId == otherUser.NodeId {
				_, _ = userIdentity.UpdateNodeId(updatedUser)
			}
			_, _ = repo.Update(updatedUser.Id, updatedUser)
		}(*ev)
		return otherUser, nil
	}
}

func updateOtherUser(ev event.GetUserEvent, user domain.User, streamer UserStreamer) (domain.User, error) {
	if user.NodeId == "" {
		return user, warpnet.ErrEmptyNodeId
	}
	otherUserData, err := streamer.GenericStream(
		user.NodeId,
		event.PUBLIC_GET_USER,
		ev,
	)
	if errors.Is(err, warpnet.ErrNodeIsOffline) {
		return user, err
	}
	if err != nil {
		log.Errorf("get other user from stream: %v %s %s", err, user.Id, user.Username)
		return user, err
	}

	var possibleError event.ResponseError
	if _ = json.Unmarshal(otherUserData, &possibleError); possibleError.Message != "" {
		if !strings.Contains(possibleError.Message, "user not found") {
			log.Errorf(
				"stream: unmarshal other user error response: %v %s %s",
				possibleError, user.Id, user.Username,
			)
		}
		return user, possibleError
	}

	if err = json.Unmarshal(otherUserData, &user); err != nil {
		log.Errorf("stream: get other user: response unmarshal: %v %s", err, otherUserData)
	}
	now := time.Now().UTC()
	user.LastSeen = &now
	user.IsOffline = false
	return user, nil
}

func StreamSearchUsersHandler(userRepo UserFetcher, limiter UserSearchLimiter) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[event.SearchUsersEvent]()
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		ev := pool.Get()
		defer pool.Release(ev)
		if err := json.Unmarshal(buf, ev); err != nil {
			return nil, err
		}
		if ev.Query == "" {
			return nil, warpnet.WarpError("search users: empty query")
		}
		ctx, cancel := context.WithTimeout(context.Background(), userSearchWait)
		defer cancel()
		if err := limiter.Acquire(ctx); err != nil {
			return nil, errTooManySearches
		}
		defer limiter.Release()
		users, cur, err := userRepo.Search(ev.Query, ev.Limit, ev.Cursor)
		if err != nil {
			return nil, err
		}

		return event.SearchUsersResponse{Cursor: cur, Users: slices.DeleteFunc(users, bridge.IsFederatedWarpnet)}, nil
	}
}

func StreamGetUsersHandler(
	userRepo UserFetcher,
	streamer UserStreamer,
) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[event.GetAllUsersEvent]()
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		ev := pool.Get()
		defer pool.Release(ev)
		err := json.Unmarshal(buf, ev)
		if err != nil {
			return nil, err
		}

		if ev.UserId == "" {
			return nil, errEmptyUserId
		}

		users, cursor, err := userRepo.List(ev.Limit, ev.Cursor)
		if err != nil {
			return nil, err
		}
		if len(users) != 0 {
			go refreshUsers(userRepo, *ev, streamer)

			return event.UsersResponse{
				Cursor: cursor,
				Users:  slices.DeleteFunc(users, bridge.IsFederatedWarpnet),
			}, nil
		}

		refreshUsers(userRepo, *ev, streamer)

		users, cursor, _ = userRepo.List(ev.Limit, ev.Cursor)

		return event.UsersResponse{
			Cursor: cursor,
			Users:  slices.DeleteFunc(users, bridge.IsFederatedWarpnet),
		}, nil
	}
}

func refreshUsers(
	userRepo UserFetcher,
	ev event.GetAllUsersEvent,
	streamer UserStreamer,
) {
	ownNodeInfo := streamer.NodeInfo()
	if ownNodeInfo.OwnerId == ev.UserId {
		gatewayNodeId := bridge.GatewayNodeID()
		users, err := requestUsers(streamer, gatewayNodeId, event.PUBLIC_GET_WHOTOFOLLOW, ev)
		if err != nil {
			log.Errorf("get users handler: fediverse users: %v", err)
			return
		}
		storeUsers(userRepo, users, gatewayNodeId, ownNodeInfo)
		return
	}
	otherUser, err := userRepo.Get(ev.UserId)
	if errors.Is(err, database.ErrUserNotFound) {
		return
	}
	if err != nil {
		log.Errorf("get users handler: get user %v", err)
		return
	}
	// The gateway answers with its who-to-follow page, which the owner branch
	// already fetches; asking on behalf of a bridged account only bloats the store.
	if ownNodeInfo.ID.String() == otherUser.NodeId || otherUser.NodeId == bridge.GatewayNodeID() {
		return
	}

	users, err := requestUsers(streamer, otherUser.NodeId, event.PUBLIC_GET_USERS, ev)
	if err != nil {
		log.Errorf("get users handler: %v", err)
		return
	}
	storeUsers(userRepo, users, otherUser.NodeId, ownNodeInfo)
}

func StreamUpdateProfileHandler(authRepo UserAuthStorer, userRepo UserFetcher) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[event.NewUserEvent]()
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		ev := pool.Get()
		defer pool.Release(ev)
		err := json.Unmarshal(buf, ev)
		if err != nil {
			return nil, err
		}
		var sent struct {
			Bio *string `json:"bio"`
		}
		if json.Unmarshal(buf, &sent) == nil && sent.Bio != nil && *sent.Bio == "" {
			ev.IsBioCleared = true
		}

		owner := authRepo.GetOwner()

		updatedUser, err := userRepo.Update(owner.UserId, *ev)
		if err != nil {
			log.Errorln("failed to update profile data", err)
			return nil, err
		}
		return updatedUser, nil
	}
}

func StreamGetUserLinkedHandler(repo UserFetcher, checker UserLinkedChecker) warpnet.WarpHandlerFunc {
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		var ev event.GetUserLinkedEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, fmt.Errorf("get user linked: event unmarshal: %w %s", err, buf)
		}
		if ev.UserId == "" {
			return nil, errEmptyUserId
		}

		user, err := repo.Get(ev.UserId)
		if err != nil {
			return nil, fmt.Errorf("get user linked: %w", err)
		}
		if user.NodeId == "" {
			return nil, warpnet.ErrEmptyNodeId
		}

		account := domain.LinkedAccount{Platform: ev.Platform, Username: ev.Username}
		isVerified, err := checker.IsVerified(user.NodeId, account)
		if err != nil {
			return nil, fmt.Errorf("get user linked: %w", err)
		}
		return event.GetUserLinkedResponse{
			Emoji:      linked_account.BuildCode(user.NodeId, account),
			IsVerified: isVerified,
		}, nil
	}
}

func StreamGetUserStatusHandler(
	repo UserFetcher,
	authRepo UserAuthStorer,
	streamer UserStreamer,
) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[event.GetUserEvent]()
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		ev := pool.Get()
		defer pool.Release(ev)
		if err := json.Unmarshal(buf, ev); err != nil {
			return nil, fmt.Errorf("get user status: event unmarshal: %w %s", err, buf)
		}
		if ev.UserId == "" {
			return nil, errEmptyUserId
		}

		now := time.Now().UTC()
		if ev.UserId == authRepo.GetOwner().UserId {
			return event.UserStatusResponse{UserId: ev.UserId, IsOnline: true, LastSeen: &now}, nil
		}

		user, err := repo.Get(ev.UserId)
		if err != nil {
			return nil, fmt.Errorf("get user status: %w", err)
		}
		if user.NodeId == "" {
			return nil, fmt.Errorf("get user status: node id is not found") //nolint:err113
		}

		start := time.Now()
		ownerId, err := requestNodeOwner(streamer, user.NodeId)
		if err != nil {
			return nil, fmt.Errorf("get user status: %s: %w", user.NodeId, err)
		}

		status := event.UserStatusResponse{UserId: user.Id, IsOnline: ownerId == user.Id, LastSeen: user.LastSeen}
		rtt := user.RoundTripTime
		if status.IsOnline {
			status.LastSeen = &now
			rtt = time.Since(start).Milliseconds()
		}
		if !status.IsOnline && user.IsOffline {
			return status, nil
		}
		_, err = repo.Update(user.Id, domain.User{
			IsOffline: !status.IsOnline, RoundTripTime: rtt, LastSeen: status.LastSeen,
		})
		if err != nil && !errors.Is(err, database.ErrConflict) {
			log.Warnf("get user status: update user %s: %v", user.Id, err)
		}
		return status, nil
	}
}

func requestNodeOwner(streamer UserStreamer, nodeId string) (string, error) {
	ownInfo := streamer.NodeInfo()
	if nodeId == ownInfo.ID.String() {
		return ownInfo.OwnerId, nil
	}

	infoResp, err := streamer.GenericStream(nodeId, event.PUBLIC_GET_INFO, nil)
	if errors.Is(err, warpnet.ErrNodeIsOffline) {
		return "", nil
	}
	if err != nil {
		return "", err
	}

	var possibleError event.ResponseError
	if _ = json.Unmarshal(infoResp, &possibleError); possibleError.Message != "" {
		return "", fmt.Errorf("%w: %s", errNodeInfoRejected, possibleError.Message)
	}
	var info warpnet.NodeInfo
	if err := json.Unmarshal(infoResp, &info); err != nil {
		return "", fmt.Errorf("node info unmarshal: %w", err)
	}
	return info.OwnerId, nil
}

func requestUsers(
	streamer UserStreamer,
	nodeId string,
	path stream.WarpRoute,
	ev event.GetAllUsersEvent,
) ([]domain.User, error) {
	usersDataResp, err := streamer.GenericStream(nodeId, path, ev)
	if err != nil {
		return nil, fmt.Errorf("stream: %w", err)
	}

	var possibleError event.ResponseError
	if _ = json.Unmarshal(usersDataResp, &possibleError); possibleError.Message != "" {
		return nil, fmt.Errorf("error response: %w", possibleError)
	}

	var usersResp event.UsersResponse
	if err := json.Unmarshal(usersDataResp, &usersResp); err != nil {
		return nil, fmt.Errorf("unmarshal users response: %w %s", err, usersDataResp)
	}
	return usersResp.Users, nil
}

func storeUsers(userRepo UserFetcher, users []domain.User, sourceNodeId string, ownNodeInfo warpnet.NodeInfo) {
	selfNodeID := ownNodeInfo.ID.String()
	selfOwnerID := ownNodeInfo.OwnerId
	userIdentity := identity.NewIdentity(userRepo)
	for _, user := range users {
		if user.IsOffline {
			continue
		}
		// Skip records pointing back to this node — persisting them would
		// later route fetches through GenericStream and trigger
		// node.ErrSelfRequest.
		if selfNodeID != "" && user.NodeId == selfNodeID {
			continue
		}
		if selfOwnerID != "" && user.Id == selfOwnerID {
			continue
		}
		if user.NodeId == bridge.GatewayNodeID() || bridge.IsBridgedUserID(user.Id) {
			_, _ = userRepo.CreateWithTTL(user, bridgedUserTTL)
			continue
		}
		if user.NodeId != sourceNodeId {
			user.NodeIdChangeKey = nil
		}
		_, _ = userRepo.Create(user)
		local, err := userRepo.Get(user.Id)
		if err != nil {
			continue
		}
		// Only a signed chain or the user's own node moves its NodeId: a copy
		// gives the NodeId and the changes, nothing else.
		if len(user.NodeIdChanges) > 0 || user.NodeId == sourceNodeId {
			if updated, err := userIdentity.UpdateNodeId(user); err == nil {
				local = updated
			}
		}
		// Only the node's own owner is first-hand; its copies of others may be
		// stale and would roll back a profile this node already refreshed.
		if user.NodeId == sourceNodeId {
			_, _ = userRepo.Update(user.Id, user)
			continue
		}
		if local.IsOffline {
			_, _ = userRepo.Update(user.Id, domain.User{IsOffline: false, RoundTripTime: local.RoundTripTime})
		}
	}
}

func StreamGetWhoToFollowHandler(
	authRepo WhoToFollowAuthStorer,
	userRepo UserFetcher,
	followRepo WhoToFollowFollowsLister,
	streamer UserStreamer,
) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[event.GetWhoToFollowEvent]()
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		ev := pool.Get()
		defer pool.Release(ev)
		err := json.Unmarshal(buf, ev)
		if err != nil {
			return nil, err
		}

		if ev.UserId == "" {
			return nil, warpnet.WarpError("empty user id")
		}

		cursors := ev.Cursors
		if len(cursors) == 0 && ev.Cursor != nil && *ev.Cursor != "" {
			cursors = map[string]string{warpnet.WarpnetName: *ev.Cursor}
		}

		// Bridged accounts reach this node only from the gateway's suggestions.
		if ev.UserId == streamer.NodeInfo().OwnerId && len(cursors) == 0 {
			go refreshUsers(userRepo, ev.GetAllUsersEvent, streamer)
		}

		if len(cursors) == 0 {
			cursors = make(map[string]string, len(recommendedNetworks))
			for _, network := range recommendedNetworks {
				cursors[network] = ""
			}
		}

		followingsLimit := uint64(80) //nolint:mnd    // TODO limit?
		followings, _, err := followRepo.GetFollowings(authRepo.GetOwner().UserId, &followingsLimit, nil)
		if err != nil {
			log.Errorf("get who to follow handler: get followers %v", err)
		}

		followedUsers := map[string]struct{}{}
		for _, followingId := range followings {
			followedUsers[followingId] = struct{}{}
		}

		owner := authRepo.GetOwner()

		profile, err := userRepo.Get(ev.UserId)
		if err != nil {
			log.Errorf("get who to follow handler: get user %v", err)
			profile = domain.User{
				Id:       owner.UserId,
				Username: owner.Login,
				Network:  warpnet.WarpnetName,
				NodeId:   owner.NodeId,
			}
		}

		var (
			g    errgroup.Group
			mx   sync.Mutex
			resp = event.WhoToFollowResponse{
				Networks: make(map[string]event.UsersResponse, len(cursors)),
			}
		)
		for network, cursor := range cursors {
			g.Go(func() error {
				users, next, err := userRepo.WhoToFollow(network, ev.Limit, &cursor)
				if err != nil {
					return err
				}

				whotofollow := make([]domain.User, 0, len(users))
				latestByNode := make(map[string]int, len(users))
				for _, user := range users {
					if user.IsOffline { // exclude offline
						continue
					}
					if bridge.IsFederatedWarpnet(user) {
						continue
					}

					if strings.Contains(user.Id, owner.UserId) || user.NodeId == owner.NodeId { // exclude me
						continue
					}
					// if profile from Warpnet - don't show other network recommendations
					if profile.Id != owner.UserId && profile.Network != user.Network {
						continue
					}
					if _, ok := followedUsers[user.Id]; ok { // exclude already followed
						continue
					}

					if user.NodeId != "" && !bridge.IsBridged(user.Network) {
						if idx, ok := latestByNode[user.NodeId]; ok {
							if user.CreatedAt.After(whotofollow[idx].CreatedAt) {
								whotofollow[idx] = user
							}
							continue
						}
					}

					latestByNode[user.NodeId] = len(whotofollow)

					whotofollow = append(whotofollow, user)
				}

				mx.Lock()
				resp.Networks[network] = event.UsersResponse{Cursor: next, Users: whotofollow}
				mx.Unlock()
				return nil
			})
		}
		if err := g.Wait(); err != nil {
			return nil, err
		}

		resp.UsersResponse = resp.Networks[warpnet.WarpnetName]
		if resp.Users == nil {
			resp.Users = []domain.User{}
		}
		return resp, nil
	}
}
