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

package timeline

import (
	"strings"
	"time"

	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	log "github.com/sirupsen/logrus"
)

const ErrMalformedRecommendation = warpnet.WarpError("timeline: malformed recommendation")

// Recommend points the owner's followers to someone else's tweet the owner
// liked or replied to. Best effort: a lost recommendation costs nothing.
func (tl *Timeline) Recommend(reason domain.RecommendationReason, authorId, tweetId string) {
	tweetId = strings.TrimPrefix(tweetId, domain.RetweetPrefix)
	if !reason.IsValid() || authorId == "" || tweetId == "" || authorId == tl.ownerId {
		return
	}
	if !tl.limiter.allowOutgoing(tweetId) {
		return
	}

	bt, err := json.Marshal(event.TimelineRecommendEvent{AuthorId: authorId, TweetId: tweetId, Reason: reason})
	if err != nil {
		log.Errorf("timeline: recommend: %v", err)
		return
	}
	if err := tl.publisher.PublishUpdateToFollowers(tl.ownerId, event.PUBLIC_POST_TIMELINE_RECOMMEND, bt); err != nil {
		log.Warnf("timeline: recommend: publish: %v", err)
	}
}

// AcceptRecommendation puts a followee's recommendation into the timeline,
// fetched from the author's node. Who recommended only counts against its
// quota and is not stored. An unwanted recommendation is dropped silently.
func (tl *Timeline) AcceptRecommendation(recommenderId string, ev event.TimelineRecommendEvent) error {
	if recommenderId == "" || ev.AuthorId == "" || ev.TweetId == "" || !ev.Reason.IsValid() {
		return ErrMalformedRecommendation
	}
	ev.TweetId = strings.TrimPrefix(ev.TweetId, domain.RetweetPrefix)

	if !tl.isWanted(recommenderId, ev) || !tl.limiter.allowIncoming(recommenderId, ev.TweetId) {
		return nil
	}
	tweet, ok := tl.fetchRecommended(ev)
	if !ok {
		return nil
	}
	tweet.Recommendation = &domain.TweetRecommendation{Reason: ev.Reason, At: time.Now()}
	return tl.repo.AddTweetToTimeline(tl.ownerId, tweet)
}

func (tl *Timeline) isWanted(recommenderId string, ev event.TimelineRecommendEvent) bool {
	if ev.AuthorId == tl.ownerId || recommenderId == tl.ownerId {
		return false
	}
	// Only a followee recommends; a followed author's tweets arrive directly.
	if !tl.follows.IsFollowing(tl.ownerId, recommenderId) || tl.follows.IsFollowing(tl.ownerId, ev.AuthorId) {
		return false
	}
	if tl.tweets.IsBlocklisted(ev.TweetId) || tl.isShunned(ev.AuthorId) {
		return false
	}
	isPresent, err := tl.repo.IsInTimeline(tl.ownerId, ev.TweetId)
	if err != nil {
		log.Warnf("timeline: recommendation: %v", err)
		return false
	}
	return !isPresent
}

func (tl *Timeline) isShunned(userId string) bool {
	isBlocked, err := tl.blocks.IsBlocked(tl.ownerId, userId)
	if err != nil || isBlocked {
		return true
	}
	isMuted, err := tl.mutes.IsMuted(tl.ownerId, userId)
	return err != nil || isMuted
}

// fetchRecommended asks the author's node for the tweet, so the content is
// the author's and the author's node decides who may see it.
func (tl *Timeline) fetchRecommended(ev event.TimelineRecommendEvent) (domain.Tweet, bool) {
	author, err := tl.users.Get(ev.AuthorId)
	if err != nil || author.NodeId == "" {
		return domain.Tweet{}, false
	}
	resp, err := tl.streamer.GenericStream(
		author.NodeId,
		event.PUBLIC_GET_TWEET,
		event.GetTweetEvent{UserId: ev.AuthorId, TweetId: ev.TweetId},
	)
	if err != nil {
		log.Debugf("timeline: recommendation: fetching %s: %v", ev.TweetId, err)
		return domain.Tweet{}, false
	}
	var possibleError event.ResponseError
	if _ = json.Unmarshal(resp, &possibleError); possibleError.Message != "" {
		return domain.Tweet{}, false
	}
	var tweet domain.Tweet
	if err := json.Unmarshal(resp, &tweet); err != nil {
		return domain.Tweet{}, false
	}
	if tweet.Id != ev.TweetId || tweet.UserId != ev.AuthorId || !tl.isRecommendable(tweet) {
		return domain.Tweet{}, false
	}
	if !tl.ratings.IsMediaAllowed(warpnet.FromStringToPeerID(author.NodeId)) {
		tweet.ImageKeys = nil
		tweet.VideoKey = nil
	}
	return tweet, true
}

func (tl *Timeline) isRecommendable(tweet domain.Tweet) bool {
	if tweet.IsReply() || tweet.IsSponsored() || tweet.RetweetedBy != nil {
		return false
	}
	if tweet.Moderation != nil && !tweet.Moderation.IsOk {
		return false
	}
	age := time.Since(tweet.CreatedAt)
	return age >= -time.Minute && age <= tl.limiter.quotas.maxAge
}
