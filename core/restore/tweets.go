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
	"cmp"
	"maps"
	"slices"
	"time"

	"github.com/Warp-net/warpnet/core/identity"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	log "github.com/sirupsen/logrus"
)

const (
	tweetsDeadline = 12 * time.Minute

	// what one peer may take
	tweetsPageLimit = uint64(100)
	peerPagesLimit  = 100
	peerSizeLimit   = 16 << 20
	peerTimeLimit   = 5 * time.Minute
)

// tweetSource is a peer and how much of its tweets is read.
type tweetSource struct {
	peer         string
	cursor       string
	requestsTime time.Duration
	receivedSize int
	receivedIds  map[string]bool
	isFinished   bool
}

// tweetVersion is a tweet as some of the peers keep it.
type tweetVersion struct {
	tweet       domain.Tweet
	changedAt   time.Time
	signerIndex int // of the signer among the user's NodeIds, -1 with no signature
	peersCount  int
}

// requestTweets takes the user's tweets from the peers, a page from each in turn. Of
// one tweet the newest signed version stays, or with none the most kept one.
func (r *Restorer) requestTweets(peers []string, user domain.User, start time.Time) (signedTweets, unsignedTweets []domain.Tweet) {
	sources := make([]*tweetSource, 0, len(peers))
	for _, peer := range peers {
		sources = append(sources, &tweetSource{peer: peer, receivedIds: map[string]bool{}})
	}

	// the versions of each tweet by their content
	versionsById := map[string]map[string]*tweetVersion{}
	for range peerPagesLimit {
		for _, source := range sources {
			if source.isFinished || time.Since(start) > tweetsDeadline {
				continue
			}

			// read the next page
			asked, limit := time.Now(), tweetsPageLimit
			var page event.TweetsResponse
			request := event.GetAllTweetsEvent{UserId: user.Id, Limit: &limit, Cursor: &source.cursor}
			err := r.requestPeer(source.peer, event.PUBLIC_GET_TWEETS, request, &page)
			if err != nil {
				log.Debugf("restore: tweets of %s from %s: %v", user.Id, source.peer, err)
				source.isFinished = true
				continue
			}
			source.requestsTime += time.Since(asked)

			for _, tweet := range page.Tweets {
				version := buildTweetVersion(tweet, user)
				content, err := json.Marshal(version.tweet)
				source.receivedSize += len(content)

				// peers keep only the price of a sponsored tweet, so there is nothing to restore
				isOwn := tweet.Id != "" && tweet.UserId == user.Id
				if err != nil || !isOwn || source.receivedIds[tweet.Id] || version.tweet.IsSponsored() {
					continue
				}
				source.receivedIds[tweet.Id] = true

				if versionsById[tweet.Id] == nil {
					versionsById[tweet.Id] = map[string]*tweetVersion{}
				}
				if known, ok := versionsById[tweet.Id][string(content)]; ok {
					known.signerIndex = max(known.signerIndex, version.signerIndex)
					known.peersCount++
					continue
				}
				versionsById[tweet.Id][string(content)] = &version
			}

			// go on until the last page or the peer's limits
			isLast := len(page.Tweets) == 0 || page.Cursor == "" || page.Cursor == event.EndCursor || page.Cursor == source.cursor
			source.isFinished = isLast || source.receivedSize > peerSizeLimit || source.requestsTime > peerTimeLimit
			source.cursor = page.Cursor
		}
	}

	// pick one version of each tweet
	for _, versions := range versionsById {
		sorted := slices.SortedFunc(maps.Values(versions), func(a, b *tweetVersion) int {
			if a.signerIndex < 0 && b.signerIndex < 0 {
				return cmp.Compare(b.peersCount, a.peersCount)
			}
			return cmp.Or(cmp.Compare(b.signerIndex, a.signerIndex), b.changedAt.Compare(a.changedAt))
		})
		best := sorted[0]
		isTied := len(sorted) > 1 && best.peersCount == sorted[1].peersCount
		switch {
		case best.signerIndex >= 0:
			signedTweets = append(signedTweets, best.tweet)
		case !isTied:
			unsignedTweets = append(unsignedTweets, best.tweet)
		}
	}
	return signedTweets, unsignedTweets
}

// buildTweetVersion returns the tweet as the user signed it, or with no signature as
// the peer tells it, without what the peer adds itself.
func buildTweetVersion(tweet domain.Tweet, user domain.User) tweetVersion {
	version := tweetVersion{tweet: tweet, signerIndex: -1, peersCount: 1}
	nodeIds := user.ListNodeIds()
	signedTweet, err := identity.VerifyTweet(tweet.SignedRecord, nodeIds)
	if err == nil && signedTweet.Id == tweet.Id && signedTweet.UserId == tweet.UserId {
		version.tweet = signedTweet
		for index, nodeId := range nodeIds {
			if nodeId == tweet.SignedRecord.NodeId {
				version.signerIndex = index
			}
		}
	}
	version.changedAt = version.tweet.CreatedAt
	if version.tweet.UpdatedAt != nil {
		version.changedAt = *version.tweet.UpdatedAt
	}
	if version.signerIndex < 0 {
		version.tweet.UpdatedAt = nil
	}
	version.tweet.Username = user.Username
	version.tweet.Network = ""
	version.tweet.Pinned = false
	version.tweet.Moderation = nil
	version.tweet.Recommendation = nil
	version.tweet.SignedRecord = nil
	return version
}
