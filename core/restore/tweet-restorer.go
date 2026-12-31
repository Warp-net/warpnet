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

	"github.com/Warp-net/warpnet/domain"
	log "github.com/sirupsen/logrus"
)

const peerPagesLimit = 100

type TweetStorer interface {
	Create(userId string, tweet domain.Tweet) (domain.Tweet, error)
	Get(userId, tweetId string) (domain.Tweet, error)
}

type tweetRestorer struct {
	requester *memberRequester
	repo      TweetStorer
}

// request takes the user's tweets from the peers, a page from each in turn.
func (r *tweetRestorer) request(
	user domain.User, peerNodeIds []string, deadline time.Time,
) (signedTweets, unsignedTweets []domain.Tweet) {
	sources := make([]*tweetSource, 0, len(peerNodeIds))
	for _, peerNodeId := range peerNodeIds {
		sources = append(sources, newTweetSource(r.requester, peerNodeId, user.Id))
	}

	versions := tweetVersions{}
	for range peerPagesLimit {
		for _, source := range sources {
			if source.isFinished() || time.Now().After(deadline) {
				continue
			}
			for _, tweet := range source.requestPage() {
				version, err := newTweetVersion(tweet, user)
				if err != nil {
					log.Debugf("restore: tweet %s from %s: %v", tweet.Id, source.peerNodeId, err)
					continue
				}
				source.receivedSize += len(version.content)
				versions.add(version)
			}
		}
	}
	return versions.pickBest()
}

func (r *tweetRestorer) storeMissing(userId string, tweets []domain.Tweet) (int, error) {
	storedCount := 0
	for _, tweet := range tweets {
		if _, err := r.repo.Get(userId, tweet.Id); err == nil {
			continue
		}
		if _, err := r.repo.Create(userId, tweet); err != nil {
			return storedCount, err
		}
		storedCount++
	}
	return storedCount, nil
}

func (r *tweetRestorer) countMissing(userId string, tweets []domain.Tweet) int {
	count := 0
	for _, tweet := range tweets {
		if _, err := r.repo.Get(userId, tweet.Id); err != nil {
			count++
		}
	}
	return count
}
