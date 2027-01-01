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

package voice

import (
	log "github.com/sirupsen/logrus"
)

type FollowsReader interface {
	IsFollowing(ownerId, otherUserId string) bool
}

type BlocksReader interface {
	IsBlocked(blockerId, blockeeId string) (bool, error)
}

// circle tells how the owner is related to other users.
type circle struct {
	ownerId string
	follows FollowsReader
	blocks  BlocksReader
}

func newCircle(ownerId string, follows FollowsReader, blocks BlocksReader) *circle {
	return &circle{ownerId: ownerId, follows: follows, blocks: blocks}
}

func (c *circle) isOwner(userId string) bool {
	return userId == c.ownerId
}

func (c *circle) isFollowed(userId string) bool {
	return !c.isOwner(userId) && c.follows.IsFollowing(c.ownerId, userId)
}

// isNear tells the owner and the followed users from strangers.
func (c *circle) isNear(userId string) bool {
	return c.isOwner(userId) || c.isFollowed(userId)
}

func (c *circle) isBlocked(userId string) bool {
	if c.isOwner(userId) {
		return false
	}
	isBlocked, err := c.blocks.IsBlocked(c.ownerId, userId)
	if err != nil {
		log.Warnf("voices: is %s blocked: %v", userId, err)
	}
	return isBlocked
}
