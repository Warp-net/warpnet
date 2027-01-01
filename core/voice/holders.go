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
	"github.com/Warp-net/warpnet/domain"
)

type HoldersStorer interface {
	ListOthersByAudio(audioKey string) (userIds []string, err error)
	FindVoiceByAudio(userId, audioKey string) (domain.Voice, error)
}

type UserFetcher interface {
	Get(userId string) (domain.User, error)
}

// holders knows whose nodes may have an audio.
type holders struct {
	ownerId string
	repo    HoldersStorer
	users   UserFetcher
}

func newHolders(ownerId string, repo HoldersStorer, users UserFetcher) *holders {
	return &holders{ownerId: ownerId, repo: repo, users: users}
}

// listNodes puts the node of the user first.
func (h *holders) listNodes(userId, audioKey string) ([]string, error) {
	userIds, err := h.repo.ListOthersByAudio(audioKey)
	if err != nil {
		return nil, err
	}
	if userId == h.ownerId {
		userId = h.findSource(audioKey)
	}
	var (
		nodeIds []string
		lastErr error
	)
	for _, id := range append([]string{userId}, userIds...) {
		if id == "" || id == h.ownerId {
			continue
		}
		user, err := h.users.Get(id)
		if err != nil {
			lastErr = err
			continue
		}
		nodeIds = append(nodeIds, user.NodeId)
	}
	if len(nodeIds) == 0 {
		return nil, lastErr
	}
	return nodeIds, nil
}

// findSource tells from whom the owner has copied the audio.
func (h *holders) findSource(audioKey string) (userId string) {
	own, err := h.repo.FindVoiceByAudio(h.ownerId, audioKey)
	if err != nil {
		return ""
	}
	return own.SourceUserId
}
