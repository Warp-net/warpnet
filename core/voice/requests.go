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
	"errors"
	"strings"

	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
)

const (
	unknownRouteText = "protocols not supported"

	ErrOwnerOffline warpnet.WarpError = "The owner of this voice message is offline, please try again later"
	ErrOldVersion   warpnet.WarpError = "The owner of this voice message has an old version of Warpnet without voices"
	ErrRateLimited  warpnet.WarpError = "voices: the peer asks to slow down"
)

type UsersReader interface {
	Get(userId string) (domain.User, error)
}

type NodeStreamer interface {
	GenericStream(nodeId string, path stream.WarpRoute, data any) ([]byte, error)
	IsRouteUnknown(nodeId string, path stream.WarpRoute) bool
}

func (l *Library) request(userId string, path stream.WarpRoute, request, response any) error {
	user, err := l.users.Get(userId)
	if err != nil {
		return err
	}
	return l.nodes.Request(user.NodeId, path, request, response)
}

// Requester asks other nodes and tells apart the reasons they do not answer.
type Requester struct {
	streamer NodeStreamer
}

func NewRequester(streamer NodeStreamer) *Requester {
	return &Requester{streamer: streamer}
}

func (r *Requester) Request(nodeId string, path stream.WarpRoute, request, response any) error {
	if r.streamer.IsRouteUnknown(nodeId, path) {
		return ErrOldVersion
	}
	answer, err := r.streamer.GenericStream(nodeId, path, request)
	if errors.Is(err, warpnet.ErrNodeIsOffline) {
		return ErrOwnerOffline
	}
	if err != nil && strings.Contains(err.Error(), unknownRouteText) {
		return ErrOldVersion
	}
	if err != nil {
		return err
	}
	if stream.IsRateLimited(answer) {
		return ErrRateLimited
	}
	var refusal event.ResponseError
	if err := json.Unmarshal(answer, &refusal); err == nil && refusal.Code != 0 {
		return refusal
	}
	return json.Unmarshal(answer, response)
}
