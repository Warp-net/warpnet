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

package restore

import (
	"errors"
	"time"

	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
)

type FollowStorer interface {
	Follow(fromUserId, toUserId string) error
	IsFollowing(ownerId, otherUserId string) bool
}

type followRestorer struct {
	requester *memberRequester
	repo      FollowStorer
}

// restore asks the members whether their owners and the user follow each other. It
// stores the new followers and returns the followings, which wait for the user's word:
// a member may pass for a friend of the user.
func (r *followRestorer) restore(
	userId string, nodeIds []string, deadline time.Time,
) (followersCount int, followings []domain.User, err error) {
	members, err := r.requester.listMembers(nodeIds)
	if err != nil {
		return 0, nil, err
	}
	request := event.GetIsFollowingEvent{UserId: userId}
	for _, member := range members {
		if member.Id == userId || time.Now().After(deadline) {
			continue
		}

		var followingAnswer event.IsFollowingResponse
		if err := r.requester.request(member.NodeId, event.PUBLIC_POST_IS_FOLLOWING, request, &followingAnswer); err != nil {
			continue
		}
		if followingAnswer.IsFollowing {
			err := r.repo.Follow(member.Id, userId)
			if err != nil && !errors.Is(err, database.ErrAlreadyFollowed) {
				return followersCount, followings, err
			}
			if err == nil {
				followersCount++
			}
		}

		var followerAnswer event.IsFollowerResponse
		if err := r.requester.request(member.NodeId, event.PUBLIC_POST_IS_FOLLOWER, request, &followerAnswer); err != nil {
			continue
		}
		if followerAnswer.IsFollower && !r.repo.IsFollowing(userId, member.Id) {
			followings = append(followings, member)
		}
	}
	return followersCount, followings, nil
}
