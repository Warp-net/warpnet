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
	"slices"
	"time"

	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	log "github.com/sirupsen/logrus"
)

const (
	tweetsPageLimit   = uint64(100)
	receivedSizeLimit = 16 << 20
	requestsTimeLimit = 5 * time.Minute
)

// tweetSource is a peer and how much of the user's tweets it gave.
type tweetSource struct {
	requester    *memberRequester
	peerNodeId   string
	userId       string
	cursor       string
	isStopped    bool
	requestsTime time.Duration
	receivedSize int
	receivedIds  map[string]bool
}

func newTweetSource(requester *memberRequester, peerNodeId, userId string) *tweetSource {
	return &tweetSource{requester: requester, peerNodeId: peerNodeId, userId: userId, receivedIds: map[string]bool{}}
}

func (s *tweetSource) isFinished() bool {
	return s.isStopped || s.receivedSize > receivedSizeLimit || s.requestsTime > requestsTimeLimit
}

// requestPage returns the user's tweets of the next page, each tweet once.
func (s *tweetSource) requestPage() []domain.Tweet {
	askedAt, limit := time.Now(), tweetsPageLimit
	var page event.TweetsResponse
	request := event.GetAllTweetsEvent{UserId: s.userId, Limit: &limit, Cursor: &s.cursor}
	if err := s.requester.request(s.peerNodeId, event.PUBLIC_GET_TWEETS, request, &page); err != nil {
		log.Debugf("restore: tweets of %s from %s: %v", s.userId, s.peerNodeId, err)
		s.isStopped = true
		return nil
	}
	s.requestsTime += time.Since(askedAt)
	s.isStopped = len(page.Tweets) == 0 || page.Cursor == "" || page.Cursor == event.EndCursor || page.Cursor == s.cursor
	s.cursor = page.Cursor

	return slices.DeleteFunc(page.Tweets, func(tweet domain.Tweet) bool {
		if tweet.Id == "" || tweet.UserId != s.userId || s.receivedIds[tweet.Id] {
			return true
		}
		s.receivedIds[tweet.Id] = true
		return false
	})
}
