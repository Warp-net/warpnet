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

	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
)

type DeliveryTweetsStorer interface {
	SetStatus(rootId, tweetId string, status domain.DeliveryStatus) (domain.Tweet, error)
}

type DeliveryTimelineStorer interface {
	AddTweetToTimeline(userId string, tweet domain.Tweet) error
	Exists(userID, tweetID string) (bool, error)
}

type DeliveryChatStorer interface {
	SetMessageStatus(chatId, id string, status domain.DeliveryStatus) error
}

func StreamDeliveryHandler(
	tweetRepo DeliveryTweetsStorer, timelineRepo DeliveryTimelineStorer, chatRepo DeliveryChatStorer,
) warpnet.WarpHandlerFunc {
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		var ev event.DeliveryEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		status := domain.DeliveryStatusExpired
		if ev.IsDelivered {
			status = domain.DeliveryStatusDelivered
		}

		var err error
		switch ev.Path {
		case event.PUBLIC_POST_REPLY:
			var reply domain.Tweet
			if err = json.Unmarshal(ev.Body, &reply); err != nil || reply.ParentId == nil {
				break
			}
			_, err = tweetRepo.SetStatus(*reply.ParentId, reply.Id, status)
		case event.PUBLIC_POST_RETWEET:
			var retweet domain.Tweet
			if err = json.Unmarshal(ev.Body, &retweet); err != nil || retweet.RetweetedBy == nil {
				break
			}
			userId := *retweet.RetweetedBy
			if retweet, err = tweetRepo.SetStatus(userId, retweet.Id, status); err != nil {
				break
			}
			var isInTimeline bool
			if isInTimeline, err = timelineRepo.Exists(userId, retweet.Id); err == nil && isInTimeline {
				err = timelineRepo.AddTweetToTimeline(userId, retweet)
			}
		case event.PUBLIC_POST_MESSAGE:
			var msg domain.ChatMessage
			if err = json.Unmarshal(ev.Body, &msg); err != nil {
				break
			}
			err = chatRepo.SetMessageStatus(msg.ChatId, msg.Id, status)
		}
		if err != nil && !errors.Is(err, database.ErrTweetNotFound) && !errors.Is(err, database.ErrMessageNotFound) {
			return nil, err
		}
		return event.Accepted, nil
	}
}
