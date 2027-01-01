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
	"github.com/Warp-net/warpnet/core/authorship"
	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
)

type MentionActorFetcher interface {
	Get(userId string) (user domain.User, err error)
	Create(user domain.User) (domain.User, error)
}

type MentionStreamer interface {
	GenericStream(nodeId string, path stream.WarpRoute, data any) (_ []byte, err error)
	NodeInfo() warpnet.NodeInfo
}

type MentionNotifier interface {
	Add(not domain.Notification) error
}

func StreamMentionHandler(
	userRepo MentionActorFetcher,
	notifyRepo MentionNotifier,
	streamer MentionStreamer,
) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[event.MentionEvent]()
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		ev := pool.Get()
		defer pool.Release(ev)
		if err := json.Unmarshal(buf, ev); err != nil {
			return nil, err
		}
		if ev.UserId == "" {
			return nil, warpnet.WarpError("mention: empty user id")
		}
		if ev.TweetId == "" {
			return nil, warpnet.WarpError("mention: empty tweet id")
		}

		author, err := authorship.VerifyActor(userRepo, streamer, s, ev.UserId)
		if err != nil {
			return nil, err
		}
		ownerId := streamer.NodeInfo().OwnerId
		if ev.UserId == ownerId {
			return event.Accepted, nil
		}

		if err := notifyRepo.Add(domain.Notification{
			Type:        domain.NotificationMentionType,
			Text:        author.Username + " mentioned you",
			RecepientId: ownerId,
			ActorId:     ev.UserId,
			TweetId:     ev.TweetId,
			ParentId:    ev.ParentId,
		}); err != nil {
			return nil, err
		}
		return event.Accepted, nil
	}
}
