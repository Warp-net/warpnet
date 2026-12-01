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
	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/domain"
	log "github.com/sirupsen/logrus"
)

type TimelineStorer interface {
	AddTweetToTimeline(userId string, tweet domain.Tweet) error
	DeleteTweetFromTimeline(userID, tweetID string) error
	GetTimeline(userId string, limit *uint64, cursor *string) ([]domain.Tweet, string, error)
	IsInTimeline(userID, tweetID string) (bool, error)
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

type UsersReader interface {
	Get(userId string) (domain.User, error)
}

type BlocksReader interface {
	IsBlocked(blockerId, blockeeId string) (bool, error)
}

type MutesReader interface {
	IsMuted(muterId, muteeId string) (bool, error)
}

type ImageHashesStorer interface {
	SetImageHashes(h domain.TweetImageHashes) error
}

type PeersRatings interface {
	IsMediaAllowed(peerID warpnet.WarpPeerID) bool
}

type NodeStreamer interface {
	GenericStream(nodeId string, path stream.WarpRoute, data any) ([]byte, error)
}

type FollowersPublisher interface {
	PublishUpdateToFollowers(ownerId, dest string, bt []byte) error
}

type Timeline struct {
	ownerId   string
	repo      TimelineStorer
	tweets    TweetsStorer
	follows   FollowsReader
	users     UsersReader
	blocks    BlocksReader
	mutes     MutesReader
	hashes    ImageHashesStorer
	ratings   PeersRatings
	streamer  NodeStreamer
	publisher FollowersPublisher
	limiter   *limiter
}

func NewTimeline(
	ownerId string,
	repo TimelineStorer,
	tweets TweetsStorer,
	follows FollowsReader,
	users UsersReader,
	blocks BlocksReader,
	mutes MutesReader,
	hashes ImageHashesStorer,
	ratings PeersRatings,
	streamer NodeStreamer,
	publisher FollowersPublisher,
) *Timeline {
	return &Timeline{
		ownerId:   ownerId,
		repo:      repo,
		tweets:    tweets,
		follows:   follows,
		users:     users,
		blocks:    blocks,
		mutes:     mutes,
		hashes:    hashes,
		ratings:   ratings,
		streamer:  streamer,
		publisher: publisher,
		limiter:   newLimiter(),
	}
}

func (tl *Timeline) GetTimeline(userId string, limit *uint64, cursor *string) ([]domain.Tweet, string, error) {
	return tl.repo.GetTimeline(userId, limit, cursor)
}

func (tl *Timeline) AddTweetToTimeline(userId string, tweet domain.Tweet) error {
	return tl.repo.AddTweetToTimeline(userId, tweet)
}

func (tl *Timeline) DeleteTweetFromTimeline(userId, tweetId string) error {
	return tl.repo.DeleteTweetFromTimeline(userId, tweetId)
}

// Deliver stores a followee's tweet. False means the tweet is not for this
// timeline: the owner's own echo or an author the owner does not follow.
func (tl *Timeline) Deliver(tweet domain.Tweet, isMediaAllowed bool) (domain.Tweet, bool, error) {
	if tweet.UserId == tl.ownerId || !tl.follows.IsFollowing(tl.ownerId, tweet.UserId) {
		return domain.Tweet{}, false, nil
	}
	if !isMediaAllowed {
		tweet.ImageKeys = nil
		tweet.VideoKey = nil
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
	if stored.IsSponsored() && len(stored.ImageHashes) > 0 {
		hashes := domain.TweetImageHashes{UserId: stored.UserId, TweetId: stored.Id, Hashes: stored.ImageHashes}
		if err := tl.hashes.SetImageHashes(hashes); err != nil {
			log.Errorf("timeline: storing image hashes of %s: %v", stored.Id, err)
		}
	}
	return stored, true, nil
}

// Remove takes a tweet its author deleted out of the timeline.
func (tl *Timeline) Remove(authorId, tweetId string) error {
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

// Block blocklists a tweet moderation failed and takes it out of the timeline.
func (tl *Timeline) Block(tweetId string) error {
	if err := tl.tweets.Blocklist(tweetId); err != nil {
		return err
	}
	if err := tl.repo.DeleteTweetFromTimeline(tl.ownerId, tweetId); err != nil {
		log.Errorf("timeline: delete blocked tweet: %v", err)
	}
	return nil
}
