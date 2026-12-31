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
	"slices"
	"time"

	"github.com/Warp-net/warpnet/core/identity"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	log "github.com/sirupsen/logrus"
)

const followsDeadline = 19 * time.Minute

// restoreFollows asks the members whether their owners and the user follow each
// other. It stores the new followers and returns the followings, which wait for
// the user's word: a member may pass for a friend of the user.
func (r *Restorer) restoreFollows(
	user domain.User, nodeIds []string, start time.Time,
) (followersCount int, followings []domain.FollowingCandidate, err error) {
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
		if !follower.IsFollower || r.followRepo.IsFollowing(user.Id, member.Id) {
			continue
		}

		// a follow the user signed names the followed node: another node only repeats it
		follow, err := identity.VerifyFollow(follower.SignedRecord, user.ListNodeIds())
		isSigned := err == nil && follow.FollowerId == user.Id && follow.FollowingId == member.Id
		if isSigned && !slices.Contains(member.ListNodeIds(), follow.FollowingNodeId) {
			log.Warnf("restore: node %s shows a follow of another node", member.NodeId)
			continue
		}
		followings = append(followings, domain.FollowingCandidate{User: member, IsSigned: isSigned})
	}
	return followersCount, followings, nil
}
