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
	"time"

	"github.com/Warp-net/warpnet/core/authorship"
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

type FollowNodeStreamer interface {
	GenericStream(nodeId string, path stream.WarpRoute, data any) ([]byte, error)
}

type FollowingAuthStorer interface {
	GetOwner() domain.Owner
	PrivateKey() ed25519.PrivateKey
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
	SetSignedFollow(fromUserId, toUserId string, signed domain.SignedRecord) error
	GetSignedFollow(fromUserId, toUserId string) (*domain.SignedRecord, error)
	AddFollowRequest(targetUserId, followerId string) error
	RemoveFollowRequest(targetUserId, followerId string) error
	ListFollowRequests(targetUserId string, limit *uint64, cursor *string) ([]string, string, error)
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
			if follow, signErr := identity.VerifyFollow(ev.Signed, followerUser.ListNodeIds()); signErr == nil &&
				follow.FollowerId == ev.FollowerId && follow.FollowingId == ownerUserId && follow.FollowingNodeId == owner.NodeId {
				if setErr := followRepo.SetSignedFollow(ev.FollowerId, ownerUserId, *ev.Signed); setErr != nil {
					log.Errorf("follow handler: storing signed follow: %v", setErr)
				}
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
			go notifyFollowedNode(streamer, followingUser.NodeId, event.PUBLIC_POST_FOLLOW, buildFollowEvent(authRepo, followingUser))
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
		if !isFollower {
			return event.IsFollowerResponse{}, nil
		}
		signed, err := followRepo.GetSignedFollow(ev.UserId, ownerUserId)
		if err != nil {
			log.Errorf("is follower: signed follow of %s: %v", ev.UserId, err)
		}
		return event.IsFollowerResponse{IsFollower: true, Signed: signed}, nil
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

// buildFollowEvent returns the owner's follow of followingUser, signed unless the
// user is a bridged one: a bridge keeps no signatures.
func buildFollowEvent(authRepo FollowingAuthStorer, followingUser domain.User) event.NewFollowEvent {
	ownerId := authRepo.GetOwner().UserId
	follow := event.NewFollowEvent{FollowerId: ownerId, FollowingId: followingUser.Id}
	if bridge.IsBridged(followingUser.Network) {
		return follow
	}
	signed, err := identity.SignFollow(authRepo.PrivateKey(), domain.Follow{
		FollowerId:      ownerId,
		FollowingId:     followingUser.Id,
		FollowingNodeId: followingUser.NodeId,
		CreatedAt:       time.Now().UTC(),
	})
	if err != nil {
		log.Errorf("follow handler: sign follow of %s: %v", followingUser.Id, err)
	}
	follow.Signed = signed
	return follow
}

const (
	resendFollowsDelay    = 10 * time.Minute
	resendFollowsInterval = 7 * 24 * time.Hour
	resendFollowPause     = time.Second
)

// ResendSignedFollows sends the owner's follows again, one by one, to the online
// followed nodes: a follow made before signatures, or kept by a node that did
// not know them yet, gets its signature this way. It runs until ctx is done.
func ResendSignedFollows(
	ctx context.Context,
	followRepo FollowingStorer,
	authRepo FollowingAuthStorer,
	userRepo FollowingUserStorer,
	streamer FollowNodeStreamer,
) {
	timer := time.NewTimer(resendFollowsDelay)
	defer timer.Stop()
	pause := time.NewTicker(resendFollowPause)
	defer pause.Stop()
	limit := uint64(100)
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		owner, cursor := authRepo.GetOwner(), ""
		for owner.UserId != "" && cursor != event.EndCursor {
			ids, next, err := followRepo.GetFollowings(owner.UserId, &limit, &cursor)
			if err != nil {
				log.Warnf("resend follows: %v", err)
				break
			}
			for _, id := range ids {
				user, err := userRepo.Get(id)
				if err != nil || user.IsOffline || user.NodeId == "" || user.NodeId == owner.NodeId || bridge.IsBridged(user.Network) {
					continue
				}
				select {
				case <-ctx.Done():
					return
				case <-pause.C:
				}
				notifyFollowedNode(streamer, user.NodeId, event.PUBLIC_POST_FOLLOW, buildFollowEvent(authRepo, user))
			}
			if len(ids) == 0 || next == "" || next == cursor {
				break
			}
			cursor = next
		}
		timer.Reset(resendFollowsInterval)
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
		followersData, err := streamer.GenericStream(user.NodeId, event.PUBLIC_GET_FOLLOWERS, buf)
		if err != nil {
			if !errors.Is(err, warpnet.ErrNodeIsOffline) {
				log.Warnf("followers: stream to node %s: %v", user.NodeId, err)
			}
			followers, cursor, _ := followRepo.GetFollowers(ev.UserId, ev.Limit, ev.Cursor)
			return event.FollowersResponse{
				Cursor:      cursor,
				FollowingId: ev.UserId,
				Followers:   followers,
			}, nil
		}
		var possibleError event.ResponseError
		if _ = json.Unmarshal(followersData, &possibleError); possibleError.Message != "" {
			return nil, fmt.Errorf("unmarshal other followers error response: %w", possibleError)
		}

		var followersResp event.FollowersResponse
		if err := json.Unmarshal(followersData, &followersResp); err != nil {
			return nil, err
		}
		return followersResp, nil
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
		followingsData, err := streamer.GenericStream(user.NodeId, event.PUBLIC_GET_FOLLOWINGS, buf)
		if err != nil {
			if !errors.Is(err, warpnet.ErrNodeIsOffline) {
				log.Warnf("followings: stream to node %s: %v", user.NodeId, err)
			}
			followings, cursor, _ := followRepo.GetFollowings(ev.UserId, ev.Limit, ev.Cursor)
			return event.FollowingsResponse{
				Cursor:     cursor,
				FollowerId: ev.UserId,
				Followings: followings,
			}, nil
		}
		var possibleError event.ResponseError
		if _ = json.Unmarshal(followingsData, &possibleError); possibleError.Message != "" {
			return nil, fmt.Errorf("unmarshal other followings error response: %w", possibleError)
		}

		var followingsResp event.FollowingsResponse
		if err := json.Unmarshal(followingsData, &followingsResp); err != nil {
			return nil, err
		}
		return followingsResp, nil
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
