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
	"math/big"
	"strings"
	"unicode/utf8"

	"github.com/Warp-net/warpnet/core/voicenote"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	log "github.com/sirupsen/logrus"
)

const (
	timelineTweetByteLimit      = 2048
	timelineSponsoredPriceLimit = 1_000_000_000_000
	timelinePollMinOptions      = 2
	timelinePollMaxOptions      = 4
	timelinePollOptionRuneLimit = 25
)

type TimelineFetcher interface {
	GetTimeline(string, *uint64, *string) ([]domain.Tweet, string, error)
}

type TimelineMutesReader interface {
	IsMuted(userId string) (bool, error)
}

type TimelineUserFetcher interface {
	Get(userId string) (user domain.User, err error)
	GetByNodeID(nodeID string) (user domain.User, err error)
}

type TimelinePeersRatings interface {
	IsMediaAllowed(peerID warpnet.WarpPeerID) bool
}

type TimelineService interface {
	AddTweet(tweet domain.Tweet, isMediaAllowed bool) (domain.Tweet, bool, error)
	DeleteTweet(authorId, tweetId string) error
	BlockTweet(tweetId string) error
	IngestTweet(recommenderId string, ref domain.Tweet, isMediaAllowed bool) error
}

type TimelineImageHashStorer interface {
	SetImageHashes(h domain.TweetImageHashes) error
}

type TimelineRecommender interface {
	ShareTweet(reason domain.RecommendationReason, authorId, tweetId string) error
}

func StreamTimelineHandler(repo TimelineFetcher, mutes TimelineMutesReader) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[event.GetTimelineEvent]()
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		ev := pool.Get()
		defer pool.Release(ev)
		err := json.Unmarshal(buf, ev)
		if err != nil {
			return nil, err
		}
		if ev.UserId == "" {
			return nil, warpnet.WarpError("empty user id")
		}

		var (
			timeline = []domain.Tweet{}
			cursor   string
			next     = ev.Cursor
		)
		for len(timeline) == 0 {
			var page []domain.Tweet
			page, cursor, err = repo.GetTimeline(ev.UserId, ev.Limit, next)
			if err != nil {
				return nil, err
			}
			for _, tweet := range page {
				isMuted, err := isTimelineTweetMuted(mutes, tweet)
				if err != nil {
					return nil, err
				}
				if !isMuted {
					timeline = append(timeline, tweet)
				}
			}
			if len(page) == 0 || cursor == "" || cursor == event.EndCursor {
				break
			}
			next = &cursor
		}
		return event.TweetsResponse{
			Cursor: cursor,
			Tweets: timeline,
			UserId: ev.UserId,
		}, nil
	}
}

func StreamTimelineNewTweetHandler(
	timeline TimelineService,
	userRepo TimelineUserFetcher,
	ratings TimelinePeersRatings,
	copyRepo TimelineImageHashStorer,
) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[event.NewTweetEvent]()
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		ev := pool.Get()
		defer pool.Release(ev)
		if err := json.Unmarshal(buf, ev); err != nil {
			return nil, err
		}

		if ev.Recommendation != nil {
			return ingestTweet(timeline, userRepo, ratings, s, *ev)
		}

		author, _ := userRepo.Get(ev.UserId)
		if err := warpnet.VerifyAuthorship(s, author.NodeId); err != nil {
			return nil, err
		}

		if ev.Moderation != nil && !ev.Moderation.IsOk {
			return nil, timeline.BlockTweet(ev.Id)
		}
		if err := validateTimelineTweet(*ev); err != nil {
			return nil, err
		}

		ev.Voices = voicenote.CleanAttached(ev.UserId, ev.Voices)
		tweet, isAdded, err := timeline.AddTweet(*ev, ratings.IsMediaAllowed(s.Conn().RemotePeer()))
		if err != nil {
			return nil, err
		}
		if !isAdded {
			return event.Accepted, nil
		}
		if tweet.IsSponsored() && len(tweet.ImageHashes) > 0 {
			hashes := domain.TweetImageHashes{UserId: tweet.UserId, TweetId: tweet.Id, Hashes: tweet.ImageHashes}
			if err := copyRepo.SetImageHashes(hashes); err != nil {
				log.Errorf("timeline: storing image hashes of %s: %v", tweet.Id, err)
			}
		}
		return tweet, nil
	}
}

func StreamTimelineDeleteTweetHandler(
	timeline TimelineService,
	userRepo TimelineUserFetcher,
) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[event.DeleteTweetEvent]()
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		ev := pool.Get()
		defer pool.Release(ev)
		if err := json.Unmarshal(buf, ev); err != nil {
			return nil, err
		}

		author, _ := userRepo.Get(ev.UserId)
		if err := warpnet.VerifyAuthorship(s, author.NodeId); err != nil {
			return nil, err
		}

		if err := timeline.DeleteTweet(ev.UserId, ev.TweetId); err != nil {
			return nil, err
		}
		return event.Accepted, nil
	}
}

// ingestTweet takes the ids of a tweet a followee liked or replied
// to. The followee is the gossip publisher's user: the body never names it.
func ingestTweet(
	timeline TimelineService, userRepo TimelineUserFetcher, ratings TimelinePeersRatings, s warpnet.WarpStream, ref domain.Tweet,
) (any, error) {
	if s == nil || s.Conn() == nil {
		return nil, warpnet.ErrForeignAuthor
	}
	recommender, err := userRepo.GetByNodeID(s.Conn().RemotePeer().String())
	if err != nil || recommender.Id == "" {
		return nil, warpnet.ErrForeignAuthor
	}
	if err := timeline.IngestTweet(recommender.Id, ref, ratings.IsMediaAllowed(s.Conn().RemotePeer())); err != nil {
		return nil, err
	}
	return event.Accepted, nil
}

func isTimelineTweetMuted(mutes TimelineMutesReader, tweet domain.Tweet) (bool, error) {
	isMuted, err := mutes.IsMuted(tweet.UserId)
	if err != nil || isMuted || tweet.RetweetedBy == nil {
		return isMuted, err
	}
	return mutes.IsMuted(*tweet.RetweetedBy)
}

func validateTimelineTweet(ev event.NewTweetEvent) error {
	if ev.UserId == "" {
		return warpnet.WarpError("empty user id")
	}
	if ev.Text == "" && !ev.IsSponsored() {
		return warpnet.WarpError("empty tweet text")
	}
	if len(ev.Text) > timelineTweetByteLimit {
		return warpnet.WarpError("tweet text is too long")
	}
	if ev.IsSponsored() {
		if !ev.Price.IsPositive() {
			return warpnet.WarpError("sponsored tweet: price must be positive")
		}
		if ev.Price.Units.Cmp(big.NewInt(timelineSponsoredPriceLimit)) > 0 {
			return warpnet.WarpError("sponsored tweet: price is above 1000000 USDT")
		}
		if ev.Poll != nil {
			return warpnet.WarpError("sponsored tweet: poll is not allowed")
		}
		if len(ev.Voices) > 0 {
			return voicenote.ErrAttachedSponsored
		}
	}
	return validateTimelinePoll(ev.Poll)
}

func validateTimelinePoll(p *domain.Poll) error {
	if p == nil {
		return nil
	}
	if len(p.Options) < timelinePollMinOptions {
		return warpnet.WarpError("poll: too few options")
	}
	if len(p.Options) > timelinePollMaxOptions {
		return warpnet.WarpError("poll: too many options")
	}
	if p.ExpiresAt.IsZero() {
		return warpnet.WarpError("poll: empty expiration time")
	}
	for _, opt := range p.Options {
		if strings.TrimSpace(opt) == "" {
			return warpnet.WarpError("poll: empty option")
		}
		if utf8.RuneCountInString(opt) > timelinePollOptionRuneLimit {
			return warpnet.WarpError("poll: option is too long")
		}
	}
	return nil
}
