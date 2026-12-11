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

package delivery

import (
	"errors"

	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
)

type TweetsStorer interface {
	SetStatus(rootId, tweetId, status string) (domain.Tweet, error)
}

type TimelineStorer interface {
	AddTweetToTimeline(userId string, tweet domain.Tweet) error
	Exists(userID, tweetID string) (bool, error)
}

type ChatStorer interface {
	SetMessageStatus(chatId, id, status string) error
}

type Tracker struct {
	tweetRepo    TweetsStorer
	timelineRepo TimelineStorer
	chatRepo     ChatStorer
}

func NewTracker(tweetRepo TweetsStorer, timelineRepo TimelineStorer, chatRepo ChatStorer) *Tracker {
	return &Tracker{tweetRepo: tweetRepo, timelineRepo: timelineRepo, chatRepo: chatRepo}
}

func (t *Tracker) SetStatus(route stream.WarpRoute, payload []byte, status string) (err error) {
	switch route {
	case event.PUBLIC_POST_REPLY:
		var reply domain.Tweet
		if err = json.Unmarshal(payload, &reply); err != nil || reply.ParentId == nil {
			return err
		}
		_, err = t.tweetRepo.SetStatus(*reply.ParentId, reply.Id, status)
	case event.PUBLIC_POST_RETWEET:
		var retweet domain.Tweet
		if err = json.Unmarshal(payload, &retweet); err != nil || retweet.RetweetedBy == nil {
			return err
		}
		userId := *retweet.RetweetedBy
		if retweet, err = t.tweetRepo.SetStatus(userId, retweet.Id, status); err != nil {
			break
		}
		var isInTimeline bool
		if isInTimeline, err = t.timelineRepo.Exists(userId, retweet.Id); err == nil && isInTimeline {
			err = t.timelineRepo.AddTweetToTimeline(userId, retweet)
		}
	case event.PUBLIC_POST_MESSAGE:
		var msg domain.ChatMessage
		if err = json.Unmarshal(payload, &msg); err != nil {
			return err
		}
		err = t.chatRepo.SetMessageStatus(msg.ChatId, msg.Id, status)
	}
	if errors.Is(err, database.ErrTweetNotFound) || errors.Is(err, database.ErrMessageNotFound) {
		return nil
	}
	return err
}
