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

// Package timeline decides which tweets enter or leave the owner's Home
// timeline: the owner's own, followees' and those followees recommend.
package timeline

import (
	"strings"
	"time"

	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	log "github.com/sirupsen/logrus"
)

const ErrMalformedRecommendation = warpnet.WarpError("timeline: malformed recommendation")

type Storer interface {
	AddTweetToTimeline(userId string, tweet domain.Tweet) error
	DeleteTweetFromTimeline(userID, tweetID string) error
	Exists(userID, tweetID string) (bool, error)
}

type TweetsStorer interface {
	Create(userId string, tweet domain.Tweet) (domain.Tweet, error)
	Delete(userID, tweetID string) error
	Blocklist(tweetId string) error
	IsBlocklisted(tweetId string) bool
}

type FollowsReader interface {
	IsFollowing(ownerId, otherUserId string) bool
}

type MutesReader interface {
	IsMuted(userId string) (bool, error)
}

type UsersReader interface {
	Get(userId string) (domain.User, error)
}

type NodeStreamer interface {
	GenericStream(nodeId string, path stream.WarpRoute, data any) ([]byte, error)
}

type FollowersPublisher interface {
	PublishUpdateToFollowers(ownerId, dest string, bt []byte) error
}

type Timeline struct {
	ownerId   string
	repo      Storer
	tweets    TweetsStorer
	follows   FollowsReader
	mutes     MutesReader
	users     UsersReader
	streamer  NodeStreamer
	publisher FollowersPublisher
	limiter   *limiter
}

func NewTimeline(
	ownerId string,
	repo Storer,
	tweets TweetsStorer,
	follows FollowsReader,
	mutes MutesReader,
	users UsersReader,
	streamer NodeStreamer,
	publisher FollowersPublisher,
) *Timeline {
	return &Timeline{
		ownerId:   ownerId,
		repo:      repo,
		tweets:    tweets,
		follows:   follows,
		mutes:     mutes,
		users:     users,
		streamer:  streamer,
		publisher: publisher,
		limiter:   newLimiter(),
	}
}

// AddTweet stores a followee's tweet. False means the tweet is not for this
// timeline: the owner's own echo or an author the owner does not follow.
func (tl *Timeline) AddTweet(tweet domain.Tweet, isMediaAllowed bool) (domain.Tweet, bool, error) {
	if tweet.UserId == tl.ownerId || !tl.follows.IsFollowing(tl.ownerId, tweet.UserId) {
		return domain.Tweet{}, false, nil
	}
	if !isMediaAllowed && isOnlyVoices(tweet) {
		return domain.Tweet{}, false, nil
	}
	if !isMediaAllowed {
		tweet.ImageKeys = nil
		tweet.VideoKey = nil
		tweet.Voices = nil
	}
	tweet.Recommendation = nil

	stored, err := tl.tweets.Create(tweet.UserId, tweet)
	if err != nil {
		return stored, false, err
	}
	if stored.Id == "" {
		return stored, false, warpnet.WarpError("timeline: empty tweet id")
	}
	if err := tl.repo.AddTweetToTimeline(tl.ownerId, stored); err != nil {
		log.Infof("timeline: adding tweet: %v", err)
	}
	return stored, true, nil
}

// DeleteTweet takes a tweet its author deleted out of the timeline.
func (tl *Timeline) DeleteTweet(authorId, tweetId string) error {
	if authorId == tl.ownerId {
		return nil
	}
	if err := tl.tweets.Delete(authorId, tweetId); err != nil {
		return err
	}
	if err := tl.repo.DeleteTweetFromTimeline(tl.ownerId, tweetId); err != nil {
		log.Errorf("timeline: delete tweet: %v", err)
	}
	return nil
}

// BlockTweet blocklists a tweet moderation failed and takes it out of the timeline.
func (tl *Timeline) BlockTweet(tweetId string) error {
	if err := tl.tweets.Blocklist(tweetId); err != nil {
		return err
	}
	if err := tl.repo.DeleteTweetFromTimeline(tl.ownerId, tweetId); err != nil {
		log.Errorf("timeline: delete blocked tweet: %v", err)
	}
	return nil
}

// ShareTweet points the owner's followers to someone else's tweet the owner
// liked or replied to: only the ids go out, followers fetch the tweet from
// its author.
func (tl *Timeline) ShareTweet(reason domain.RecommendationReason, authorId, tweetId string) error {
	tweetId = strings.TrimPrefix(tweetId, domain.RetweetPrefix)
	if !reason.IsValid() || authorId == "" || tweetId == "" {
		return ErrMalformedRecommendation
	}
	if authorId == tl.ownerId || tl.tweets.IsBlocklisted(tweetId) || !tl.limiter.allowOutgoing(tweetId) {
		return nil
	}

	bt, err := json.Marshal(event.NewTweetEvent{
		Id:             tweetId,
		UserId:         authorId,
		Recommendation: &domain.TweetRecommendation{Reason: reason},
	})
	if err != nil {
		return err
	}
	return tl.publisher.PublishUpdateToFollowers(tl.ownerId, event.PUBLIC_POST_TIMELINE, bt)
}

// IngestTweet takes a followee's recommendation, the ids of a tweet,
// and puts the tweet, fetched from its author's node, into the timeline. Who
// recommended only counts against its quota and is not stored. An unwanted
// recommendation is dropped silently.
func (tl *Timeline) IngestTweet(recommenderId string, ref domain.Tweet, isMediaAllowed bool) error {
	if recommenderId == "" || ref.Id == "" || ref.UserId == "" || ref.Recommendation == nil || !ref.Recommendation.Reason.IsValid() {
		return ErrMalformedRecommendation
	}
	ref.Id = strings.TrimPrefix(ref.Id, domain.RetweetPrefix)

	if !tl.isAllowed(recommenderId, ref) || !tl.limiter.allowIncoming(recommenderId, ref.Id) {
		return nil
	}
	tweet, ok := tl.fetchTweet(ref)
	if !ok {
		return nil
	}
	if !isMediaAllowed && isOnlyVoices(tweet) {
		return nil
	}
	if !isMediaAllowed {
		tweet.ImageKeys = nil
		tweet.VideoKey = nil
		tweet.Voices = nil
	}
	tweet.Recommendation = &domain.TweetRecommendation{Reason: ref.Recommendation.Reason, At: time.Now()}
	return tl.repo.AddTweetToTimeline(tl.ownerId, tweet)
}

func (tl *Timeline) isAllowed(recommenderId string, ref domain.Tweet) bool {
	if ref.UserId == tl.ownerId || recommenderId == tl.ownerId {
		return false
	}
	// Only a followee recommends; a followed author's tweets arrive directly.
	if !tl.follows.IsFollowing(tl.ownerId, recommenderId) || tl.follows.IsFollowing(tl.ownerId, ref.UserId) {
		return false
	}
	if tl.tweets.IsBlocklisted(ref.Id) {
		return false
	}
	for _, userId := range []string{recommenderId, ref.UserId} {
		isMuted, err := tl.mutes.IsMuted(userId)
		if err != nil {
			log.Warnf("timeline: recommendation: %v", err)
			return false
		}
		if isMuted {
			return false
		}
	}
	isPresent, err := tl.repo.Exists(tl.ownerId, ref.Id)
	if err != nil {
		log.Warnf("timeline: recommendation: %v", err)
		return false
	}
	return !isPresent
}

// fetchTweet asks the author's node for the tweet, so the content is
// the author's and the author's node decides who may see it. A blocked
// author's node is refused at the connection.
func (tl *Timeline) fetchTweet(ref domain.Tweet) (domain.Tweet, bool) {
	author, err := tl.users.Get(ref.UserId)
	if err != nil || author.NodeId == "" {
		return domain.Tweet{}, false
	}
	resp, err := tl.streamer.GenericStream(
		author.NodeId,
		event.PUBLIC_GET_TWEET,
		event.GetTweetEvent{UserId: ref.UserId, TweetId: ref.Id},
	)
	if err != nil {
		log.Debugf("timeline: recommendation: fetching %s: %v", ref.Id, err)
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
	if tweet.Id != ref.Id || tweet.UserId != ref.UserId || !tl.isRecommendable(tweet) {
		return domain.Tweet{}, false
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

func isOnlyVoices(tweet domain.Tweet) bool {
	return tweet.Text == "" && len(tweet.Voices) > 0
}
