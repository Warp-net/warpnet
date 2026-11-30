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

// Package timeline decides which tweets enter or leave the owner's Home feed:
// the owner's own, those of followees, and those followees recommend by
// liking or replying.
package timeline

import (
	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/domain"
	log "github.com/sirupsen/logrus"
)

type Store interface {
	AddTweetToTimeline(userId string, tweet domain.Tweet) error
	DeleteTweetFromTimeline(userID, tweetID string) error
	GetTimeline(userId string, limit *uint64, cursor *string) ([]domain.Tweet, string, error)
	IsInTimeline(userID, tweetID string) (bool, error)
}

type TweetStore interface {
	Create(userId string, tweet domain.Tweet) (domain.Tweet, error)
	Delete(userID, tweetID string) error
	Blocklist(tweetId string) error
	IsBlocklisted(tweetId string) bool
}

type OwnerProvider interface {
	GetOwner() domain.Owner
}

type FollowChecker interface {
	IsFollowing(ownerId, userId string) bool
}

type UserFetcher interface {
	Get(userId string) (domain.User, error)
}

type BlockChecker interface {
	IsBlocked(blockerId, blockeeId string) (bool, error)
}

type MuteChecker interface {
	IsMuted(muterId, muteeId string) (bool, error)
}

type ImageHashStorer interface {
	SetImageHashes(h domain.TweetImageHashes) error
}

type PeersRatings interface {
	IsMediaAllowed(peerID warpnet.WarpPeerID) bool
}

type Streamer interface {
	GenericStream(nodeId string, path stream.WarpRoute, data any) ([]byte, error)
}

type Publisher interface {
	PublishUpdateToFollowers(ownerId, dest string, bt []byte) error
}

// Deps are what the service reads and writes. Blocks, Mutes, Ratings,
// Streamer and Publisher may be nil: without a Publisher the owner recommends
// nothing, without a Streamer the owner takes no recommendation.
type Deps struct {
	Store     Store
	Tweets    TweetStore
	Owner     OwnerProvider
	Follows   FollowChecker
	Users     UserFetcher
	Blocks    BlockChecker
	Mutes     MuteChecker
	Hashes    ImageHashStorer
	Ratings   PeersRatings
	Streamer  Streamer
	Publisher Publisher
	Limits    Limits
}

type Service struct {
	d       Deps
	limiter *limiter
}

func New(d Deps) *Service {
	return &Service{d: d, limiter: newLimiter(d.Limits.withDefaults())}
}

func (s *Service) Close() {
	if s == nil {
		return
	}
	s.limiter.close()
}

func (s *Service) GetTimeline(userId string, limit *uint64, cursor *string) ([]domain.Tweet, string, error) {
	return s.d.Store.GetTimeline(userId, limit, cursor)
}

// AddTweetToTimeline puts a tweet the owner acted on (wrote, retweeted,
// edited) into the feed as is.
func (s *Service) AddTweetToTimeline(userId string, tweet domain.Tweet) error {
	return s.d.Store.AddTweetToTimeline(userId, tweet)
}

func (s *Service) DeleteTweetFromTimeline(userId, tweetId string) error {
	return s.d.Store.DeleteTweetFromTimeline(userId, tweetId)
}

// Deliver stores a tweet a followee published. It reports false when the
// tweet is not for this feed: the owner's own echo or an author the owner
// does not follow (an unsolicited push).
func (s *Service) Deliver(tweet domain.Tweet, mediaAllowed bool) (domain.Tweet, bool, error) {
	owner := s.d.Owner.GetOwner()
	if owner.UserId == tweet.UserId {
		return domain.Tweet{}, false, nil
	}
	if s.d.Follows == nil || !s.d.Follows.IsFollowing(owner.UserId, tweet.UserId) {
		return domain.Tweet{}, false, nil
	}
	if !mediaAllowed {
		tweet.ImageKeys = nil
		tweet.VideoKey = nil
	}
	tweet.Recommendation = nil

	stored, err := s.d.Tweets.Create(tweet.UserId, tweet)
	if err != nil {
		return stored, false, err
	}
	if stored.Id == "" {
		return stored, false, warpnet.WarpError("timeline: empty tweet id")
	}
	if err := s.d.Store.AddTweetToTimeline(owner.UserId, stored); err != nil {
		log.Infof("timeline: adding tweet: %v", err)
	}
	if stored.IsSponsored() && len(stored.ImageHashes) > 0 && s.d.Hashes != nil {
		hashes := domain.TweetImageHashes{UserId: stored.UserId, TweetId: stored.Id, Hashes: stored.ImageHashes}
		if err := s.d.Hashes.SetImageHashes(hashes); err != nil {
			log.Errorf("timeline: storing image hashes of %s: %v", stored.Id, err)
		}
	}
	return stored, true, nil
}

// Remove takes a tweet its author deleted out of the feed.
func (s *Service) Remove(authorId, tweetId string) error {
	owner := s.d.Owner.GetOwner()
	if owner.UserId == authorId {
		return nil
	}
	if err := s.d.Tweets.Delete(authorId, tweetId); err != nil {
		return err
	}
	if err := s.d.Store.DeleteTweetFromTimeline(owner.UserId, tweetId); err != nil {
		log.Errorf("timeline: delete tweet: %v", err)
	}
	return nil
}

// Block bars a tweet moderation failed from ever entering the feed and takes
// out a copy already there.
func (s *Service) Block(tweetId string) error {
	if err := s.d.Tweets.Blocklist(tweetId); err != nil {
		return err
	}
	if ownerId := s.d.Owner.GetOwner().UserId; ownerId != "" {
		if err := s.d.Store.DeleteTweetFromTimeline(ownerId, tweetId); err != nil {
			log.Errorf("timeline: delete blocked tweet: %v", err)
		}
	}
	return nil
}
