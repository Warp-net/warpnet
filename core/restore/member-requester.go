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
	"time"

	"github.com/Warp-net/warpnet/core/bridge"
	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
)

const (
	membersPageLimit = uint64(100)
	requestDelay     = time.Second
)

type MemberStorer interface {
	List(limit *uint64, cursor *string) ([]domain.User, string, error)
}

type NodeStreamer interface {
	GenericStream(nodeId string, path stream.WarpRoute, data any) ([]byte, error)
}

// memberRequester asks the other nodes this node knows.
type memberRequester struct {
	repo     MemberStorer
	streamer NodeStreamer
}

// listMembers returns the online members this node knows, one per NodeId.
func (r *memberRequester) listMembers(ownNodeIds []string) ([]domain.User, error) {
	var members []domain.User
	skippedNodeIds := map[string]bool{"": true, bridge.GatewayNodeID(): true}
	for _, nodeId := range ownNodeIds {
		skippedNodeIds[nodeId] = true
	}

	var (
		cursor string
		limit  = membersPageLimit
	)
	for {
		users, nextCursor, err := r.repo.List(&limit, &cursor)
		if err != nil {
			return nil, err
		}
		for _, user := range users {
			if user.IsOffline || bridge.IsBridged(user.Network) || skippedNodeIds[user.NodeId] {
				continue
			}
			skippedNodeIds[user.NodeId] = true
			members = append(members, user)
		}
		if len(users) == 0 || nextCursor == "" || nextCursor == event.EndCursor {
			return members, nil
		}
		cursor = nextCursor
	}
}

// request pauses first: a peer limits how often it is asked.
func (r *memberRequester) request(nodeId string, path stream.WarpRoute, request, response any) error {
	time.Sleep(requestDelay)
	data, err := r.streamer.GenericStream(nodeId, path, request)
	if err != nil {
		return err
	}
	var possibleError event.ResponseError
	if _ = json.Unmarshal(data, &possibleError); possibleError.Message != "" {
		return possibleError
	}
	return json.Unmarshal(data, response)
}
