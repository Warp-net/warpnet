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
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Warp-net/warpnet/core/authorship"
	"github.com/Warp-net/warpnet/core/bridge"
	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	log "github.com/sirupsen/logrus"
)

type FollowNodeStreamer interface {
	GenericStream(nodeId string, path stream.WarpRoute, data any) ([]byte, error)
}

type FollowingAuthStorer interface {
	GetOwner() domain.Owner
}

type FollowingUserStorer interface {
	Get(userId string) (user domain.User, err error)
	List(limit *uint64, cursor *string) ([]domain.User, string, error)
	Create(user domain.User) (domain.User, error)
}

type FollowingBroadcaster interface {
	SubscribeUserUpdate(userId string) (err error)
	UnsubscribeUserUpdate(userId string) (err error)
}

type FollowingStorer interface {
	Follow(fromUserId, toUserId string) error
	Unfollow(fromUserId, toUserId string) error
	GetFollowers(userId string, limit *uint64, cursor *string) ([]string, string, error)
	GetFollowings(userId string, limit *uint64, cursor *string) ([]string, string, error)
	IsFollowing(ownerId, otherUserId string) bool
	IsFollower(ownerId, otherUserId string) bool
	AddFollowRequest(targetUserId, followerId string) error
	RemoveFollowRequest(targetUserId, followerId string) error
	ListFollowRequests(targetUserId string, limit *uint64, cursor *string) ([]string, string, error)
	SetAuthorFollowers(userId string, cursor *string, page []byte) error
	GetAuthorFollowers(userId string, cursor *string) ([]byte, error)
	SetAuthorFollowings(userId string, cursor *string, page []byte) error
	GetAuthorFollowings(userId string, cursor *string) ([]byte, error)
}

type FollowNotifier interface {
	Add(not domain.Notification) error
}

func StreamFollowHandler(
	broadcaster FollowingBroadcaster,
	followRepo FollowingStorer,
	authRepo FollowingAuthStorer,
	userRepo FollowingUserStorer,
	notifyRepo FollowNotifier,
	streamer FollowNodeStreamer,
) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[event.NewFollowEvent]()
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		ev := pool.Get()
		defer pool.Release(ev)
		err := json.Unmarshal(buf, ev)
		if err != nil {
			return nil, err
		}
		if ev.FollowerId == "" || ev.FollowingId == "" {
			return nil, warpnet.WarpError("empty follower or following id")
		}
		if ev.FollowerId == ev.FollowingId {
			return event.Accepted, nil
		}

		owner := authRepo.GetOwner()
		ownerUserId := owner.UserId

		followingUser, err := userRepo.Get(ev.FollowingId)
		if errors.Is(err, database.ErrUserNotFound) {
			return event.Accepted, nil
		}
		if err != nil {
			return nil, err
		}

		isMeFollowed := ownerUserId == ev.FollowingId
		if isMeFollowed { //nolint:nestif
			if s == nil || s.Conn() == nil {
				return nil, warpnet.ErrForeignAuthor
			}
			followerUser, err := authorship.FetchActor(userRepo, streamer, s, ev.FollowerId)
			if err != nil {
				return nil, err
			}
			if err := warpnet.VerifyAuthorship(s, followerUser.NodeId); err != nil {
				return nil, err
			}
			err = followRepo.Follow(ev.FollowerId, ownerUserId)
			if err != nil && !errors.Is(err, database.ErrAlreadyFollowed) {
				return nil, err
			}
			if err == nil {
				if notifyErr := notifyRepo.Add(domain.Notification{
					Type:        domain.NotificationFollowType,
					Text:        followerUser.Username + " started following you",
					RecepientId: ownerUserId,
					ActorId:     ev.FollowerId,
				}); notifyErr != nil {
					log.Errorf("follow handler: adding notification: %v", notifyErr)
				}
			}
			return event.Accepted, nil
		}

		if ev.FollowerId != ownerUserId {
			return nil, warpnet.ErrForeignAuthor
		}
		if err := warpnet.VerifyAuthorship(s, owner.NodeId); err != nil {
			return nil, err
		}

		// I follow someone
		err = followRepo.Follow(ownerUserId, ev.FollowingId)
		isAlreadyFollowed := errors.Is(err, database.ErrAlreadyFollowed)
		if err != nil && !isAlreadyFollowed {
			return nil, err
		}

		if owner.NodeId != followingUser.NodeId {
			go notifyFollowedNode(streamer, followingUser.NodeId, event.PUBLIC_POST_FOLLOW, event.NewFollowEvent{
				FollowingId: ev.FollowingId,
				FollowerId:  ev.FollowerId,
			})
		}
		if isAlreadyFollowed {
			return event.Accepted, nil
		}

		// bridged networks never publish to the gossip topic
		if !bridge.IsBridged(followingUser.Network) {
			if err := broadcaster.SubscribeUserUpdate(ev.FollowingId); err != nil {
				return nil, err
			}
		}

		return event.Accepted, nil
	}
}

func StreamIsFollowingHandler(
	followRepo FollowingStorer,
	authRepo FollowingAuthStorer,
) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[event.GetIsFollowingEvent]()
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		ev := pool.Get()
		defer pool.Release(ev)
		err := json.Unmarshal(buf, ev)
		if err != nil {
			return nil, err
		}
		if ev.UserId == "" {
			return nil, warpnet.WarpError("empty following id")
		}

		ownerUserId := authRepo.GetOwner().UserId

		isFollowing := followRepo.IsFollowing(ownerUserId, ev.UserId)
		return event.IsFollowingResponse{IsFollowing: isFollowing}, nil
	}
}

func StreamIsFollowerHandler(
	followRepo FollowingStorer,
	authRepo FollowingAuthStorer,
) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[event.GetIsFollowingEvent]()
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		ev := pool.Get()
		defer pool.Release(ev)
		err := json.Unmarshal(buf, ev)
		if err != nil {
			return nil, err
		}
		if ev.UserId == "" {
			return nil, warpnet.WarpError("empty follower id")
		}

		ownerUserId := authRepo.GetOwner().UserId

		isFollower := followRepo.IsFollower(ownerUserId, ev.UserId)
		return event.IsFollowerResponse{IsFollower: isFollower}, nil
	}
}

func StreamUnfollowHandler(
	broadcaster FollowingBroadcaster,
	followRepo FollowingStorer,
	authRepo FollowingAuthStorer,
	userRepo FollowingUserStorer,
	streamer FollowNodeStreamer,
) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[event.NewUnfollowEvent]()
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		ev := pool.Get()
		defer pool.Release(ev)
		err := json.Unmarshal(buf, ev)
		if err != nil {
			return nil, err
		}
		if ev.FollowerId == "" || ev.FollowingId == "" {
			return nil, warpnet.WarpError("empty follower or following id")
		}
		if ev.FollowerId == ev.FollowingId {
			return event.Accepted, nil
		}

		owner := authRepo.GetOwner()
		ownerUserId := owner.UserId
		isMeUnfollowed := ownerUserId == ev.FollowingId

		if isMeUnfollowed {
			if _, err := authorship.VerifyActor(userRepo, streamer, s, ev.FollowerId); err != nil {
				return nil, err
			}
			err = followRepo.Unfollow(ev.FollowerId, ev.FollowingId)
			if err != nil {
				return nil, err
			}
			return event.Accepted, nil
		}

		if ev.FollowerId != ownerUserId {
			return nil, warpnet.ErrForeignAuthor
		}
		if err := warpnet.VerifyAuthorship(s, owner.NodeId); err != nil {
			return nil, err
		}

		followingUser, err := userRepo.Get(ev.FollowingId)
		if errors.Is(err, database.ErrUserNotFound) {
			return event.Accepted, nil
		}
		if err != nil {
			return nil, err
		}

		err = followRepo.Unfollow(ownerUserId, ev.FollowingId)
		if err != nil {
			return nil, err
		}

		if !bridge.IsBridged(followingUser.Network) {
			if err := broadcaster.UnsubscribeUserUpdate(ev.FollowingId); err != nil {
				log.Infoln("unfollow unsubscribe:", err)
			}
		}

		if owner.NodeId != followingUser.NodeId {
			go notifyFollowedNode(streamer, followingUser.NodeId, event.PUBLIC_POST_UNFOLLOW, event.NewUnfollowEvent{
				FollowingId: followingUser.Id,
				FollowerId:  ownerUserId,
			})
		}

		return event.Accepted, nil
	}
}

// notifyFollowedNode runs after the local change: the outbox redelivers to an
// offline node, so the owner never waits for the dial.
func notifyFollowedNode(streamer FollowNodeStreamer, nodeId string, route stream.WarpRoute, notice any) {
	resp, err := streamer.GenericStream(nodeId, route, notice)
	if errors.Is(err, warpnet.ErrNodeIsOffline) {
		return
	}
	if err == nil {
		err = validateResponse(resp)
	}
	if err != nil {
		log.Warnf("%s: notify %s: %v", route, nodeId, err)
	}
}

func validateResponse(resp []byte) error {
	if strings.Contains(string(resp), "Accepted") {
		return nil
	}

	var errorResp event.ResponseError
	err := json.Unmarshal(resp, &errorResp)
	if err != nil {
		return fmt.Errorf("followings: validate: unmarshal: %w", err)
	}
	if errorResp.Message != "" {
		return fmt.Errorf("followings: validate: message: %w", errorResp)
	}
	return nil
}

func StreamGetFollowersHandler(
	authRepo FollowingAuthStorer,
	userRepo FollowingUserStorer,
	followRepo FollowingStorer,
	streamer FollowNodeStreamer,
) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[event.GetFollowersEvent]()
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

		owner := authRepo.GetOwner()
		isOwnFollowersRequest := ev.UserId == owner.UserId
		if isOwnFollowersRequest {
			followers, cursor, err := followRepo.GetFollowers(ev.UserId, ev.Limit, ev.Cursor)
			if err != nil {
				return nil, err
			}

			return event.FollowersResponse{
				Cursor:      cursor,
				FollowingId: ev.UserId,
				Followers:   followers,
			}, nil
		}

		user, err := userRepo.Get(ev.UserId)
		if errors.Is(err, database.ErrUserNotFound) {
			followers, cursor, _ := followRepo.GetFollowers(ev.UserId, ev.Limit, ev.Cursor)
			return event.FollowersResponse{
				Cursor:      cursor,
				FollowingId: ev.UserId,
				Followers:   followers,
			}, nil
		}
		if err != nil {
			return nil, err
		}

		if owner.NodeId == user.NodeId {
			return event.FollowersResponse{
				FollowingId: ev.UserId,
			}, nil
		}

		// get someone's followers
		stored, err := followRepo.GetAuthorFollowers(ev.UserId, ev.Cursor)
		if err == nil {
			go refreshFollowersBackground(followRepo, streamer, user.NodeId, *ev)
		} else {
			refreshFollowersBackground(followRepo, streamer, user.NodeId, *ev)
			stored, err = followRepo.GetAuthorFollowers(ev.UserId, ev.Cursor)
		}
		var followersResp event.FollowersResponse
		if err == nil && json.Unmarshal(stored, &followersResp) == nil {
			return followersResp, nil
		}

		followers, cursor, _ := followRepo.GetFollowers(ev.UserId, ev.Limit, ev.Cursor)
		return event.FollowersResponse{
			Cursor:      cursor,
			FollowingId: ev.UserId,
			Followers:   followers,
		}, nil
	}
}

func StreamGetFollowingsHandler(
	authRepo FollowingAuthStorer,
	userRepo FollowingUserStorer,
	followRepo FollowingStorer,
	streamer FollowNodeStreamer,
) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[event.GetFollowingsEvent]()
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

		owner := authRepo.GetOwner()
		isOwnFollowingsRequest := ev.UserId == owner.UserId
		if isOwnFollowingsRequest && ev.IsMutualOnly { // own followings that follow back
			limit := uint64(1000)
			if ev.Limit != nil && *ev.Limit > 0 {
				limit = min(*ev.Limit, limit)
			}
			var cursor string
			if ev.Cursor != nil {
				cursor = *ev.Cursor
			}
			mutuals := make([]string, 0, limit)
			for uint64(len(mutuals)) < limit {
				page, next, err := followRepo.GetFollowings(ev.UserId, &limit, &cursor)
				if err != nil {
					return nil, err
				}
				mutuals = append(mutuals, slices.DeleteFunc(page, func(id string) bool {
					return !followRepo.IsFollower(ev.UserId, id)
				})...)
				cursor = next
				if uint64(len(page)) < limit {
					break
				}
			}
			return event.FollowingsResponse{
				Cursor:       cursor,
				FollowerId:   ev.UserId,
				Followings:   mutuals,
				IsMutualOnly: true,
			}, nil
		}
		if isOwnFollowingsRequest { // get own followings
			followings, cursor, err := followRepo.GetFollowings(ev.UserId, ev.Limit, ev.Cursor)
			if err != nil {
				return nil, err
			}

			return event.FollowingsResponse{
				Cursor:     cursor,
				FollowerId: ev.UserId,
				Followings: followings,
			}, nil
		}

		user, err := userRepo.Get(ev.UserId)
		if errors.Is(err, database.ErrUserNotFound) {
			followings, cursor, _ := followRepo.GetFollowings(ev.UserId, ev.Limit, ev.Cursor)
			return event.FollowingsResponse{
				Cursor:     cursor,
				FollowerId: ev.UserId,
				Followings: followings,
			}, nil
		}
		if err != nil {
			return nil, err
		}

		if owner.NodeId == user.NodeId {
			return event.FollowingsResponse{
				FollowerId: ev.UserId,
			}, nil
		}

		// get someone's followings
		stored, err := followRepo.GetAuthorFollowings(ev.UserId, ev.Cursor)
		if err == nil {
			go refreshFollowingsBackground(followRepo, streamer, user.NodeId, *ev)
		} else {
			refreshFollowingsBackground(followRepo, streamer, user.NodeId, *ev)
			stored, err = followRepo.GetAuthorFollowings(ev.UserId, ev.Cursor)
		}
		var followingsResp event.FollowingsResponse
		if err == nil && json.Unmarshal(stored, &followingsResp) == nil {
			return followingsResp, nil
		}

		followings, cursor, _ := followRepo.GetFollowings(ev.UserId, ev.Limit, ev.Cursor)
		return event.FollowingsResponse{
			Cursor:     cursor,
			FollowerId: ev.UserId,
			Followings: followings,
		}, nil
	}
}

func StreamGetFollowRequestsHandler(repo FollowingStorer) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[event.GetFollowRequestsEvent]()
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		ev := pool.Get()
		defer pool.Release(ev)
		if err := json.Unmarshal(buf, ev); err != nil {
			return nil, err
		}
		if ev.UserId == "" {
			return nil, warpnet.WarpError("follow requests: empty user id")
		}
		ids, cur, err := repo.ListFollowRequests(ev.UserId, ev.Limit, ev.Cursor)
		if err != nil {
			return nil, err
		}
		out := make([]domain.ID, 0, len(ids))
		for _, id := range ids {
			out = append(out, domain.ID(id))
		}
		return event.GetFollowRequestsResponse{FollowerIds: out, Cursor: cur}, nil
	}
}

func StreamAuthorizeFollowRequestHandler(repo FollowingStorer) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[event.FollowRequestActionEvent]()
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		ev := pool.Get()
		defer pool.Release(ev)
		if err := json.Unmarshal(buf, ev); err != nil {
			return nil, err
		}
		if ev.UserId == "" {
			return nil, warpnet.WarpError("authorize follow: empty user id")
		}
		if ev.FollowerId == "" {
			return nil, warpnet.WarpError("authorize follow: empty follower id")
		}
		// Promote the request into a real follow. The follower's identity
		// was vetted on the inbound follow handler; authorization only
		// flips the locked-account gate.
		if err := repo.Follow(ev.FollowerId, ev.UserId); err != nil {
			return nil, err
		}
		if err := repo.RemoveFollowRequest(ev.UserId, ev.FollowerId); err != nil {
			return nil, err
		}
		return event.Accepted, nil
	}
}

func StreamRejectFollowRequestHandler(repo FollowingStorer) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[event.FollowRequestActionEvent]()
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		ev := pool.Get()
		defer pool.Release(ev)
		if err := json.Unmarshal(buf, ev); err != nil {
			return nil, err
		}
		if ev.UserId == "" {
			return nil, warpnet.WarpError("reject follow: empty user id")
		}
		if ev.FollowerId == "" {
			return nil, warpnet.WarpError("reject follow: empty follower id")
		}
		if err := repo.RemoveFollowRequest(ev.UserId, ev.FollowerId); err != nil {
			return nil, err
		}
		return event.Accepted, nil
	}
}

func refreshFollowersBackground(
	followRepo FollowingStorer, streamer FollowNodeStreamer, nodeId string, ev event.GetFollowersEvent,
) {
	page, err := fetchFollows(streamer, nodeId, event.PUBLIC_GET_FOLLOWERS, ev)
	if err != nil {
		return
	}
	if err := followRepo.SetAuthorFollowers(ev.UserId, ev.Cursor, page); err != nil {
		log.Errorf("followers: storing a page of %s: %v", ev.UserId, err)
	}
}

func refreshFollowingsBackground(
	followRepo FollowingStorer, streamer FollowNodeStreamer, nodeId string, ev event.GetFollowingsEvent,
) {
	page, err := fetchFollows(streamer, nodeId, event.PUBLIC_GET_FOLLOWINGS, ev)
	if err != nil {
		return
	}
	if err := followRepo.SetAuthorFollowings(ev.UserId, ev.Cursor, page); err != nil {
		log.Errorf("followings: storing a page of %s: %v", ev.UserId, err)
	}
}

func fetchFollows(streamer FollowNodeStreamer, nodeId string, path stream.WarpRoute, ev any) ([]byte, error) {
	page, err := streamer.GenericStream(nodeId, path, ev)
	if err != nil {
		if !errors.Is(err, warpnet.ErrNodeIsOffline) {
			log.Warnf("%s: stream to node %s: %v", path, nodeId, err)
		}
		return nil, err
	}
	var possibleError event.ResponseError
	if err := json.Unmarshal(page, &possibleError); err != nil {
		return nil, err
	}
	if possibleError.Message != "" {
		log.Warnf("%s: node %s answered: %s", path, nodeId, possibleError.Message)
		return nil, possibleError
	}
	return page, nil
}
