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

// Recommend points the owner's followers to a tweet of someone else the owner
// liked or replied to. Best effort: a lost recommendation costs nothing.
func (s *Service) Recommend(reason domain.RecommendationReason, authorId, tweetId string) {
	if s == nil || s.d.Publisher == nil || !reason.IsValid() {
		return
	}
	tweetId = strings.TrimPrefix(tweetId, domain.RetweetPrefix)
	ownerId := s.d.Owner.GetOwner().UserId
	if ownerId == "" || authorId == "" || tweetId == "" || authorId == ownerId {
		return
	}
	if !s.limiter.allowOutgoing(tweetId) {
		return
	}

	bt, err := json.Marshal(event.TimelineRecommendEvent{AuthorId: authorId, TweetId: tweetId, Reason: reason})
	if err != nil {
		log.Errorf("timeline: recommend: %v", err)
		return
	}
	if err := s.d.Publisher.PublishUpdateToFollowers(ownerId, event.PUBLIC_POST_TIMELINE_RECOMMEND, bt); err != nil {
		log.Warnf("timeline: recommend: publish: %v", err)
	}
}

// AcceptRecommendation puts a tweet a followee recommended into the feed,
// unless the feed has it already, the owner wants nothing from its author,
// or the quotas are spent. The recommender only counts against its quota: the
// feed does not keep who it was. A recommendation that does not make it is
// dropped silently: it is a hint, not a delivery.
func (s *Service) AcceptRecommendation(recommenderId string, ev event.TimelineRecommendEvent) error {
	if recommenderId == "" || ev.AuthorId == "" || ev.TweetId == "" || !ev.Reason.IsValid() {
		return ErrMalformedRecommendation
	}
	ev.TweetId = strings.TrimPrefix(ev.TweetId, domain.RetweetPrefix)

	ownerId := s.d.Owner.GetOwner().UserId
	if !s.isWanted(ownerId, recommenderId, ev) {
		return nil
	}
	if !s.limiter.allowIncoming(recommenderId, ev.TweetId) {
		return nil
	}

	tweet, ok := s.fetchRecommended(ev)
	if !ok {
		return nil
	}
	tweet.Recommendation = &domain.TweetRecommendation{Reason: ev.Reason, At: time.Now()}
	return s.d.Store.AddTweetToTimeline(ownerId, tweet)
}

func (s *Service) isWanted(ownerId, recommenderId string, ev event.TimelineRecommendEvent) bool {
	if ownerId == "" || s.d.Streamer == nil || s.d.Follows == nil {
		return false
	}
	if ev.AuthorId == ownerId || recommenderId == ownerId {
		return false
	}
	// Only a followee recommends; its author's own tweets arrive directly.
	if !s.d.Follows.IsFollowing(ownerId, recommenderId) || s.d.Follows.IsFollowing(ownerId, ev.AuthorId) {
		return false
	}
	if s.d.Tweets.IsBlocklisted(ev.TweetId) {
		return false
	}
	if s.isShunned(ownerId, ev.AuthorId) {
		return false
	}
	present, err := s.d.Store.IsInTimeline(ownerId, ev.TweetId)
	if err != nil {
		log.Warnf("timeline: recommendation: %v", err)
		return false
	}
	return !present
}

func (s *Service) isShunned(ownerId, userId string) bool {
	if s.d.Blocks != nil {
		if blocked, err := s.d.Blocks.IsBlocked(ownerId, userId); err != nil || blocked {
			return true
		}
	}
	if s.d.Mutes != nil {
		if muted, err := s.d.Mutes.IsMuted(ownerId, userId); err != nil || muted {
			return true
		}
	}
	return false
}

// fetchRecommended asks the author's node, not the recommender, for the
// tweet: the content is then the author's, and the author's node decides
// whether this owner may see it.
func (s *Service) fetchRecommended(ev event.TimelineRecommendEvent) (domain.Tweet, bool) {
	author, err := s.d.Users.Get(ev.AuthorId)
	if err != nil || author.NodeId == "" {
		return domain.Tweet{}, false
	}
	resp, err := s.d.Streamer.GenericStream(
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
	if tweet.Id != ev.TweetId || tweet.UserId != ev.AuthorId || !s.isRecommendable(tweet) {
		return domain.Tweet{}, false
	}
	if s.d.Ratings != nil && !s.d.Ratings.IsMediaAllowed(warpnet.FromStringToPeerID(author.NodeId)) {
		tweet.ImageKeys = nil
		tweet.VideoKey = nil
	}
	return tweet, true
}

func (s *Service) isRecommendable(tweet domain.Tweet) bool {
	if tweet.IsReply() || tweet.IsSponsored() || tweet.RetweetedBy != nil {
		return false
	}
	if tweet.Moderation != nil && !tweet.Moderation.IsOk {
		return false
	}
	age := time.Since(tweet.CreatedAt)
	return age >= -time.Minute && age <= s.limiter.limits.MaxTweetAge
}
