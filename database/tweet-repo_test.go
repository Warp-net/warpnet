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

//nolint:all
package database

import (
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	ds "github.com/Warp-net/warpnet/database/datastore"
	local_store "github.com/Warp-net/warpnet/database/local-store"
	"github.com/Warp-net/warpnet/domain"
	"github.com/oklog/ulid/v2"
	"github.com/stretchr/testify/suite"
	"go.uber.org/goleak"
)

type TweetRepoTestSuite struct {
	suite.Suite

	db   *local_store.DB
	repo *TweetRepo
}

func (s *TweetRepoTestSuite) SetupSuite() {
	var err error
	s.db, err = local_store.New("", local_store.DefaultOptions().WithInMemory(true))
	s.Require().NoError(err)
	auth := NewAuthRepo(s.db, "test")
	s.Require().NoError(auth.Authenticate("test", "test"))

	s.repo = NewTweetRepo(s.db, nil)
}

func (s *TweetRepoTestSuite) TearDownSuite() {
	s.db.Close()
}

func (s *TweetRepoTestSuite) TestCreateAndGetTweet() {
	userId := ulid.Make().String()
	tweet := domain.Tweet{UserId: userId, Text: "hello world"}

	created, err := s.repo.Create(userId, tweet)
	s.Require().NoError(err)
	s.Equal(tweet.Text, created.Text)

	fetched, err := s.repo.Get(userId, created.Id)
	s.Require().NoError(err)
	s.Equal(created.Id, fetched.Id)
	s.Equal(created.Text, fetched.Text)
}

// TestCreateTweetAndReply covers the unified model end to end: a top-level
// tweet lands in the author's timeline keyspace, while a reply to it is a
// tweet with a parent that lives in the thread index — retrievable via the
// thread APIs, counted against its parent, and kept out of every timeline.
func (s *TweetRepoTestSuite) TestCreateTweetAndReply() {
	author := ulid.Make().String()

	tweet, err := s.repo.Create(author, domain.Tweet{UserId: author, Text: "root tweet"})
	s.Require().NoError(err)
	s.Equal(tweet.Id, tweet.RootId, "top-level tweet is its own root")
	s.False(tweet.IsReply())

	limit := uint64(10)
	list, _, err := s.repo.List(author, &limit, nil)
	s.Require().NoError(err)
	s.Len(list, 1)
	s.Equal(tweet.Id, list[0].Id)

	// A reply is a domain.Tweet with a parent, stored in the thread index.
	replier := ulid.Make().String()
	reply, err := s.repo.AddReply(domain.Tweet{
		UserId:   replier,
		Text:     "a reply",
		RootId:   tweet.Id,
		ParentId: &tweet.Id,
	}, true)
	s.Require().NoError(err)
	s.True(reply.IsReply())
	s.NotEmpty(reply.Id)

	// The reply must not pollute either party's timeline keyspace.
	authorList, _, err := s.repo.List(author, &limit, nil)
	s.Require().NoError(err)
	s.Len(authorList, 1, "reply must stay out of the parent author's timeline")
	replierList, _, err := s.repo.List(replier, &limit, nil)
	s.Require().NoError(err)
	s.Len(replierList, 0, "reply must stay out of the replier's timeline")

	// The reply is retrievable from the thread by id and via the tree.
	gotReply, err := s.repo.GetReply(tweet.Id, reply.Id)
	s.Require().NoError(err)
	s.Equal("a reply", gotReply.Text)

	thread, _, err := s.repo.GetReplies(tweet.Id, &limit, nil)
	s.Require().NoError(err)
	s.Require().Len(thread, 1)
	s.Equal(reply.Id, thread[0].Id)

	// The parent's reply counter incremented.
	count, err := s.repo.RepliesCount(tweet.Id)
	s.Require().NoError(err)
	s.Equal(uint64(1), count)

	// Deleting the reply removes it from the thread and decrements the count.
	_, err = s.repo.DeleteReply(tweet.Id, reply.Id, true)
	s.Require().NoError(err)
	_, err = s.repo.GetReply(tweet.Id, reply.Id)
	s.Error(err)
	count, err = s.repo.RepliesCount(tweet.Id)
	s.Require().NoError(err)
	s.Equal(uint64(0), count)
}

// TestThreadNesting proves replies nest by partitioning on the parent: a
// reply-to-a-reply is stored under its immediate parent, each level is a
// separate scan, the thread RootId is preserved through the chain, and none
// of the replies leak into any author's timeline.
func (s *TweetRepoTestSuite) TestThreadNesting() {
	author := ulid.Make().String()
	replier := ulid.Make().String()

	root, err := s.repo.Create(author, domain.Tweet{UserId: author, Text: "root"})
	s.Require().NoError(err)

	r1, err := s.repo.AddReply(domain.Tweet{
		UserId: replier, Text: "lvl1", RootId: root.Id, ParentId: &root.Id,
	}, true)
	s.Require().NoError(err)

	r2, err := s.repo.AddReply(domain.Tweet{
		UserId: replier, Text: "lvl2", RootId: root.Id, ParentId: &r1.Id,
	}, true)
	s.Require().NoError(err)

	// RootId is preserved through the chain (not rewritten to the reply id).
	s.Equal(root.Id, r1.RootId)
	s.Equal(root.Id, r2.RootId)

	limit := uint64(10)

	// Each level is the direct-replies scan of its parent.
	lvl1, _, err := s.repo.GetReplies(root.Id, &limit, nil)
	s.Require().NoError(err)
	s.Require().Len(lvl1, 1)
	s.Equal(r1.Id, lvl1[0].Id)

	lvl2, _, err := s.repo.GetReplies(r1.Id, &limit, nil)
	s.Require().NoError(err)
	s.Require().Len(lvl2, 1)
	s.Equal(r2.Id, lvl2[0].Id)

	leaf, _, err := s.repo.GetReplies(r2.Id, &limit, nil)
	s.Require().NoError(err)
	s.Len(leaf, 0)

	// Point lookups resolve under the right parent.
	got1, err := s.repo.GetReply(root.Id, r1.Id)
	s.Require().NoError(err)
	s.Equal("lvl1", got1.Text)
	got2, err := s.repo.GetReply(r1.Id, r2.Id)
	s.Require().NoError(err)
	s.Equal("lvl2", got2.Text)

	// Per-parent reply counts.
	c0, _ := s.repo.RepliesCount(root.Id)
	s.Equal(uint64(1), c0)
	c1, _ := s.repo.RepliesCount(r1.Id)
	s.Equal(uint64(1), c1)

	// Nothing leaked into any timeline: only the root tweet is in the
	// author's list, and the replier authored no top-level tweets.
	authorList, _, err := s.repo.List(author, &limit, nil)
	s.Require().NoError(err)
	s.Len(authorList, 1)
	s.Equal(root.Id, authorList[0].Id)
	replierList, _, err := s.repo.List(replier, &limit, nil)
	s.Require().NoError(err)
	s.Len(replierList, 0)

	// Deleting the mid-level reply clears its parent's scan and count.
	_, err = s.repo.DeleteReply(root.Id, r1.Id, true)
	s.Require().NoError(err)
	lvl1, _, err = s.repo.GetReplies(root.Id, &limit, nil)
	s.Require().NoError(err)
	s.Len(lvl1, 0)
	c0, _ = s.repo.RepliesCount(root.Id)
	s.Equal(uint64(0), c0)
}

// TestThreadNestingDeep builds a 10-level deep reply chain (each reply
// answers the previous one) and verifies the storage holds it correctly:
// every level is its parent's single direct reply, every reply keeps the
// original thread RootId, every point lookup resolves under the right parent,
// per-parent counts are 1, and none of the 10 replies leak into a timeline.
func (s *TweetRepoTestSuite) TestThreadNestingDeep() {
	const depth = 10
	author := ulid.Make().String()
	replier := ulid.Make().String()

	root, err := s.repo.Create(author, domain.Tweet{UserId: author, Text: "root"})
	s.Require().NoError(err)

	// Build the chain: chain[0] is the root tweet, chain[i] replies to chain[i-1].
	chain := []domain.Tweet{root}
	for i := 1; i <= depth; i++ {
		parentID := chain[i-1].Id
		r, err := s.repo.AddReply(domain.Tweet{
			UserId:   replier,
			Text:     "lvl" + strconv.Itoa(i),
			RootId:   root.Id,
			ParentId: &parentID,
		}, true)
		s.Require().NoError(err)
		chain = append(chain, r)
	}

	limit := uint64(10)
	for i := 1; i <= depth; i++ {
		parentID := chain[i-1].Id
		reply := chain[i]

		// RootId is preserved at every depth (never rewritten to the reply id).
		s.Equal(root.Id, reply.RootId, "level %d must keep the thread root", i)

		// Each parent has exactly its one direct reply.
		kids, _, err := s.repo.GetReplies(parentID, &limit, nil)
		s.Require().NoError(err)
		s.Require().Len(kids, 1, "level %d parent must have 1 direct reply", i)
		s.Equal(reply.Id, kids[0].Id)

		// Point lookup resolves under the correct parent.
		got, err := s.repo.GetReply(parentID, reply.Id)
		s.Require().NoError(err)
		s.Equal("lvl"+strconv.Itoa(i), got.Text)

		// Per-parent reply count.
		c, err := s.repo.RepliesCount(parentID)
		s.Require().NoError(err)
		s.Equal(uint64(1), c, "level %d parent count", i)
	}

	// The deepest reply has no children.
	leaf, _, err := s.repo.GetReplies(chain[depth].Id, &limit, nil)
	s.Require().NoError(err)
	s.Len(leaf, 0)

	// No reply leaked into a timeline: only the root tweet is in the author's
	// list, and the replier authored no top-level tweets.
	authorList, _, err := s.repo.List(author, &limit, nil)
	s.Require().NoError(err)
	s.Len(authorList, 1)
	s.Equal(root.Id, authorList[0].Id)
	replierList, _, err := s.repo.List(replier, &limit, nil)
	s.Require().NoError(err)
	s.Len(replierList, 0)

	// Deleting a mid-chain reply clears its parent's scan/count; deeper
	// replies remain stored under their own parents.
	mid := depth / 2
	_, err = s.repo.DeleteReply(chain[mid-1].Id, chain[mid].Id, true)
	s.Require().NoError(err)
	gone, _, err := s.repo.GetReplies(chain[mid-1].Id, &limit, nil)
	s.Require().NoError(err)
	s.Len(gone, 0)
	c, err := s.repo.RepliesCount(chain[mid-1].Id)
	s.Require().NoError(err)
	s.Equal(uint64(0), c)
	stillThere, err := s.repo.GetReply(chain[mid].Id, chain[mid+1].Id)
	s.Require().NoError(err)
	s.Equal("lvl"+strconv.Itoa(mid+1), stillThere.Text)
}

func (s *TweetRepoTestSuite) TestPinAndUnpin() {
	userId := ulid.Make().String()
	tweet := domain.Tweet{UserId: userId, Text: "pin me"}

	created, err := s.repo.Create(userId, tweet)
	s.Require().NoError(err)
	s.False(created.Pinned)

	pinned, err := s.repo.Pin(userId, created.Id)
	s.Require().NoError(err)
	s.True(pinned.Pinned)
	s.Equal(created.Id, pinned.Id)

	// Re-pin is a no-op: same state, no error.
	pinned2, err := s.repo.Pin(userId, created.Id)
	s.Require().NoError(err)
	s.True(pinned2.Pinned)

	fetched, err := s.repo.Get(userId, created.Id)
	s.Require().NoError(err)
	s.True(fetched.Pinned)

	unpinned, err := s.repo.Unpin(userId, created.Id)
	s.Require().NoError(err)
	s.False(unpinned.Pinned)

	fetched, err = s.repo.Get(userId, created.Id)
	s.Require().NoError(err)
	s.False(fetched.Pinned)
}

func (s *TweetRepoTestSuite) TestPinEmptyValidation() {
	_, err := s.repo.Pin("", "t")
	s.Error(err)
	_, err = s.repo.Pin("u", "")
	s.Error(err)
	_, err = s.repo.Unpin("", "t")
	s.Error(err)
	_, err = s.repo.Unpin("u", "")
	s.Error(err)
}

func (s *TweetRepoTestSuite) TestPinNonexistent() {
	_, err := s.repo.Pin(ulid.Make().String(), ulid.Make().String())
	s.Error(err)
}

func (s *TweetRepoTestSuite) TestDeleteTweet() {
	userId := ulid.Make().String()
	tweet := domain.Tweet{UserId: userId, Text: "to delete"}

	created, err := s.repo.Create(userId, tweet)
	s.Require().NoError(err)

	err = s.repo.Delete(userId, created.Id)
	s.Require().NoError(err)

	_, err = s.repo.Get(userId, created.Id)
	s.Error(err)
}

func (s *TweetRepoTestSuite) TestTweetsCount() {
	userId := ulid.Make().String()
	tweet := domain.Tweet{UserId: userId, Text: "counted"}

	_, err := s.repo.Create(userId, tweet)
	s.Require().NoError(err)

	count, err := s.repo.TweetsCount(userId)
	s.Require().NoError(err)
	s.Equal(uint64(1), count)
}

// A peer's tweets are cached again on every refresh of their profile.
func (s *TweetRepoTestSuite) TestTweetsCountIgnoresStoringTheSameTweetAgain() {
	userId := ulid.Make().String()
	tweet := domain.Tweet{Id: ulid.Make().String(), UserId: userId, Text: "cached", CreatedAt: time.Now()}

	for range 3 {
		_, err := s.repo.CreateWithTTL(userId, tweet, time.Hour)
		s.Require().NoError(err)
	}

	count, err := s.repo.TweetsCount(userId)
	s.Require().NoError(err)
	s.Equal(uint64(1), count)
	limit := uint64(10)
	list, _, err := s.repo.List(userId, &limit, nil)
	s.Require().NoError(err)
	s.Len(list, 1)
}

func (s *TweetRepoTestSuite) TestListTweets() {
	userId := ulid.Make().String()
	for i := 0; i < 3; i++ {
		_, err := s.repo.Create(userId, domain.Tweet{
			UserId:    userId,
			Text:      "tweet",
			CreatedAt: time.Now().Add(-time.Duration(i) * time.Second),
		})
		s.Require().NoError(err)
	}

	limit := uint64(10)
	tweets, cursor, err := s.repo.List(userId, &limit, nil)
	s.Require().NoError(err)
	s.Len(tweets, 3)
	s.Equal(cursor, "end")
}

func (s *TweetRepoTestSuite) TestRetweetAndRetweeters() {
	original := domain.Tweet{
		UserId:    ulid.Make().String(),
		Text:      "original",
		CreatedAt: time.Now(),
	}
	original, err := s.repo.Create(original.UserId, original)
	s.Require().NoError(err)

	retweeter := ulid.Make().String()
	retweeted := original
	retweeted.RetweetedBy = &retweeter
	retweeted.UserId = retweeter

	_, err = s.repo.NewRetweet(retweeted, true)
	s.Require().NoError(err)

	count, err := s.repo.RetweetsCount(original.Id)
	s.Require().NoError(err)
	s.Equal(uint64(1), count)

	retweeters, _, err := s.repo.Retweeters(original.Id, nil, nil)
	s.Require().NoError(err)
	s.Equal([]string{retweeter}, retweeters)
}

func (s *TweetRepoTestSuite) TestUnRetweet() {
	original := domain.Tweet{
		Id:        "TestUnRetweet",
		UserId:    ulid.Make().String(),
		Text:      "original",
		CreatedAt: time.Now(),
	}
	original, err := s.repo.Create(original.UserId, original)
	s.Require().NoError(err)

	retweeterId := ulid.Make().String()
	retweet := original
	retweet.RetweetedBy = &retweeterId

	created, err := s.repo.NewRetweet(retweet, true)
	s.Require().NoError(err)

	err = s.repo.UnRetweet(retweeterId, created.Id, true)
	s.Require().NoError(err)

	count, err := s.repo.RetweetsCount(original.Id)
	s.Require().NoError(err)
	s.Equal(uint64(0), count)
}

func (s *TweetRepoTestSuite) TestRecordView_IncrementsAndDedupes() {
	tweetId := ulid.Make().String()
	viewerA := ulid.Make().String()
	viewerB := ulid.Make().String()

	count, err := s.repo.RecordView(tweetId, viewerA, true)
	s.Require().NoError(err)
	s.Equal(uint64(1), count)

	// Same viewer within TTL is a no-op.
	count, err = s.repo.RecordView(tweetId, viewerA, true)
	s.Require().NoError(err)
	s.Equal(uint64(1), count)

	// Different viewer increments.
	count, err = s.repo.RecordView(tweetId, viewerB, true)
	s.Require().NoError(err)
	s.Equal(uint64(2), count)

	got, err := s.repo.GetViewsCount(tweetId)
	s.Require().NoError(err)
	s.Equal(uint64(2), got)
}

func (s *TweetRepoTestSuite) TestRecordView_InvalidParams() {
	_, err := s.repo.RecordView("", "viewer", true)
	s.Error(err)

	_, err = s.repo.RecordView("tweet", "", true)
	s.Error(err)
}

func (s *TweetRepoTestSuite) TestGetViewsCount_NotFound() {
	tweetId := ulid.Make().String()
	_, err := s.repo.GetViewsCount(tweetId)
	s.EqualError(err, ErrViewsNotFound.Error())
}

func (s *TweetRepoTestSuite) TestGetViewsCount_EmptyId() {
	_, err := s.repo.GetViewsCount("")
	s.Error(err)
}

func (s *TweetRepoTestSuite) TestRecordView_ConcurrentSafe() {
	tweetId := ulid.Make().String()
	const viewers = 16

	errCh := make(chan error, viewers)
	var wg sync.WaitGroup
	wg.Add(viewers)
	for i := 0; i < viewers; i++ {
		viewerId := ulid.Make().String()
		go func() {
			defer wg.Done()
			if _, err := s.repo.RecordView(tweetId, viewerId, true); err != nil {
				errCh <- err
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		s.Require().NoError(err)
	}

	count, err := s.repo.GetViewsCount(tweetId)
	s.Require().NoError(err)
	s.Equal(uint64(viewers), count)
}

func (s *TweetRepoTestSuite) TestRecordView_DifferentTweetsLockIndependently() {
	// Two different tweets should not block each other on the
	// sharded lock pool; records under each are independent.
	tweetA := ulid.Make().String()
	tweetB := ulid.Make().String()
	viewer := ulid.Make().String()

	a, err := s.repo.RecordView(tweetA, viewer, true)
	s.Require().NoError(err)
	s.Equal(uint64(1), a)

	b, err := s.repo.RecordView(tweetB, viewer, true)
	s.Require().NoError(err)
	s.Equal(uint64(1), b)
}

func (s *TweetRepoTestSuite) TestReplyStatusSurvivesRecache() {
	parentID := ulid.Make().String()
	reply := domain.Tweet{
		Id:        ulid.Make().String(),
		RootId:    parentID,
		ParentId:  &parentID,
		UserId:    "user123",
		Text:      "a reply",
		CreatedAt: time.Now(),
	}
	_, err := s.repo.AddReply(reply, true)
	s.Require().NoError(err)

	updated, err := s.repo.SetStatus(parentID, reply.Id, domain.DeliveryStatusDelivered)
	s.Require().NoError(err)
	s.Equal(domain.DeliveryStatusDelivered, updated.Status)
	s.Nil(updated.UpdatedAt, "a status change is not an edit")

	_, err = s.repo.AddReply(reply, false)
	s.Require().NoError(err)
	got, err := s.repo.GetReply(parentID, reply.Id)
	s.Require().NoError(err)
	s.Equal(domain.DeliveryStatusDelivered, got.Status)

	_, err = s.repo.SetStatus(parentID, ulid.Make().String(), domain.DeliveryStatusDelivered)
	s.ErrorIs(err, ErrTweetNotFound)
}

func (s *TweetRepoTestSuite) TestAddAndGetReply() {
	parentID := ulid.Make().String()
	rootID := ulid.Make().String()
	reply := domain.Tweet{
		Id:        ulid.Make().String(),
		RootId:    rootID,
		ParentId:  &parentID,
		UserId:    "user123",
		Text:      "This is a reply",
		CreatedAt: time.Now(),
	}

	saved, err := s.repo.AddReply(reply, true)
	s.Require().NoError(err)
	s.NotEmpty(saved.Id)

	got, err := s.repo.GetReply(parentID, reply.Id)
	s.Require().NoError(err)
	s.Equal(reply.Text, got.Text)
	s.Equal(reply.UserId, got.UserId)
}

func (s *TweetRepoTestSuite) TestUpdateReply() {
	parentID := ulid.Make().String()
	reply := domain.Tweet{
		Id:        ulid.Make().String(),
		RootId:    parentID,
		ParentId:  &parentID,
		UserId:    "user123",
		Text:      "before",
		CreatedAt: time.Now(),
	}
	_, err := s.repo.AddReply(reply, true)
	s.Require().NoError(err)

	s.ErrorIs(s.repo.Update(domain.Tweet{Id: reply.Id, UserId: reply.UserId, Text: "after"}), ErrTweetNotFound,
		"a reply is not among its author's tweets")
	s.Require().NoError(s.repo.UpdateReply(parentID, domain.Tweet{Id: reply.Id, UserId: reply.UserId, Text: "after"}))

	got, err := s.repo.GetReply(parentID, reply.Id)
	s.Require().NoError(err)
	s.Equal("after", got.Text)
	s.NotNil(got.UpdatedAt)
	replies, _, err := s.repo.GetReplies(parentID, nil, nil)
	s.Require().NoError(err)
	s.Len(replies, 1)
	count, err := s.repo.RepliesCount(parentID)
	s.Require().NoError(err)
	s.Equal(uint64(1), count)
}

func (s *TweetRepoTestSuite) TestRepliesCount() {
	parentID := ulid.Make().String()
	rootID := ulid.Make().String()

	for i := 0; i < 3; i++ {
		reply := domain.Tweet{
			Id:        ulid.Make().String(),
			RootId:    rootID,
			ParentId:  &parentID,
			UserId:    "user123",
			Text:      "reply",
			CreatedAt: time.Now(),
		}
		_, err := s.repo.AddReply(reply, true)
		s.Require().NoError(err)
	}

	count, err := s.repo.RepliesCount(parentID)
	s.Require().NoError(err)
	s.Equal(uint64(3), count)
}

func (s *TweetRepoTestSuite) TestAddReplyCountsOnce() {
	parentID := ulid.Make().String()
	reply := domain.Tweet{
		Id:        ulid.Make().String(),
		RootId:    parentID,
		ParentId:  &parentID,
		UserId:    "user123",
		Text:      "cached twice",
		CreatedAt: time.Now(),
	}
	for i := 0; i < 2; i++ {
		_, err := s.repo.AddReply(reply, false)
		s.Require().NoError(err)
	}

	count, err := s.repo.RepliesCount(parentID)
	s.Require().NoError(err)
	s.Equal(uint64(1), count)
	replies, _, err := s.repo.GetReplies(parentID, nil, nil)
	s.Require().NoError(err)
	s.Len(replies, 1)
}

// fakeTweetStats is an in-memory TweetStatsStorer used to assert that the
// per-tweet counters consult the aggregated CRDT store, not only the local db.
type fakeTweetStats struct {
	mu   sync.Mutex
	vals map[string]uint64
}

func newFakeTweetStats() *fakeTweetStats {
	return &fakeTweetStats{vals: make(map[string]uint64)}
}

func (f *fakeTweetStats) GetAggregatedStat(key ds.Key, _ uint64) (uint64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.vals[key.String()], nil
}

func (f *fakeTweetStats) Increment(key ds.Key) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.vals[key.String()]++
	return nil
}

func (f *fakeTweetStats) Decrement(key ds.Key) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.vals[key.String()] > 0 {
		f.vals[key.String()]--
	}
	return nil
}

// TestRepliesCountReadsAggregatedStat guards the cross-stack reply counter:
// RepliesCount must prefer the aggregated CRDT stat (like likes/retweets/views),
// not only the local per-partition count. Otherwise the frontend reply counter
// reads back stale/zero and stays hidden.
func (s *TweetRepoTestSuite) TestRepliesCountReadsAggregatedStat() {
	stats := newFakeTweetStats()
	repo := NewTweetRepo(s.db, stats)

	parentID := ulid.Make().String()
	rootID := ulid.Make().String()

	for i := 0; i < 3; i++ {
		_, err := repo.AddReply(domain.Tweet{
			Id:        ulid.Make().String(),
			RootId:    rootID,
			ParentId:  &parentID,
			UserId:    "user123",
			Text:      "reply",
			CreatedAt: time.Now(),
		}, true)
		s.Require().NoError(err)
	}

	// Simulate replies aggregated from other nodes via the CRDT that never
	// touched this node's local counter.
	countKey := tweetsCountKey(parentID).DatastoreKey()
	s.Require().NoError(stats.Increment(countKey))
	s.Require().NoError(stats.Increment(countKey))

	// Local count is 3, aggregated CRDT count is 5: RepliesCount must report 5.
	localCount, err := repo.TweetsCount(parentID)
	s.Require().NoError(err)
	s.Equal(uint64(3), localCount)

	count, err := repo.RepliesCount(parentID)
	s.Require().NoError(err)
	s.Equal(uint64(5), count)
}

// TestCountsFallBackToLocalPastNetworkRetention covers a tweet whose day DAG
// was purged: the network reads zero and the local counts must still show.
func (s *TweetRepoTestSuite) TestCountsFallBackToLocalPastNetworkRetention() {
	repo := NewTweetRepo(s.db, newFakeTweetStats())
	parentID := ulid.Make().String()

	_, err := repo.AddReply(domain.Tweet{
		Id: ulid.Make().String(), RootId: parentID, ParentId: &parentID,
		UserId: "user123", Text: "reply", CreatedAt: time.Now(),
	}, false)
	s.Require().NoError(err)
	_, err = repo.RecordView(parentID, "viewer-1", false)
	s.Require().NoError(err)
	_, err = repo.NewRetweet(domain.Tweet{
		Id: parentID, UserId: "author", RetweetedBy: func() *string { v := "retweeter"; return &v }(),
		CreatedAt: time.Now(),
	}, false)
	s.Require().NoError(err)

	replies, err := repo.RepliesCount(parentID)
	s.Require().NoError(err)
	s.EqualValues(1, replies)
	views, err := repo.GetViewsCount(parentID)
	s.Require().NoError(err)
	s.EqualValues(1, views)
	retweets, err := repo.RetweetsCount(parentID)
	s.Require().NoError(err)
	s.EqualValues(1, retweets)
}

type capRecordingStats struct {
	fakeTweetStats
	caps map[string]uint64
}

func (c *capRecordingStats) GetAggregatedStat(key ds.Key, perNodeCap uint64) (uint64, error) {
	c.caps[key.String()] = perNodeCap
	return 0, nil
}

// TestCountsReadWithTheirPerNodeRule pins which rule each tweet counter is
// read with: retweets and views once per node, replies unlimited.
func (s *TweetRepoTestSuite) TestCountsReadWithTheirPerNodeRule() {
	stats := &capRecordingStats{caps: map[string]uint64{}}
	repo := NewTweetRepo(s.db, stats)
	tweetID := ulid.Make().String()

	_, _ = repo.RetweetsCount(tweetID)
	_, _ = repo.RepliesCount(tweetID)
	_, _ = repo.GetViewsCount(tweetID)

	retweets := local_store.NewPrefixBuilder(TweetsNamespace).AddSubPrefix(reTweetsCountSubspace).AddRootID(tweetID).Build()
	views := local_store.NewPrefixBuilder(TweetsNamespace).AddSubPrefix(viewsSubspace).AddRootID(tweetID).Build()
	s.EqualValues(retweetsPerNode, stats.caps[retweets.DatastoreKey().String()])
	s.EqualValues(repliesPerNode, stats.caps[tweetsCountKey(tweetID).DatastoreKey().String()])
	s.EqualValues(viewsPerNode, stats.caps[views.DatastoreKey().String()])
}

func (s *TweetRepoTestSuite) TestRecordView_OnlyTheViewersNodeCountsInTheNetwork() {
	stats := newFakeTweetStats()
	repo := NewTweetRepo(s.db, stats)
	tweetID := ulid.Make().String()
	views := local_store.NewPrefixBuilder(TweetsNamespace).AddSubPrefix(viewsSubspace).AddRootID(tweetID).Build()

	_, err := repo.RecordView(tweetID, "remote-viewer", false)
	s.Require().NoError(err)
	s.Zero(stats.vals[views.DatastoreKey().String()], "a view received from the viewer's node is not counted again")

	_, err = repo.RecordView(tweetID, "own-viewer", true)
	s.Require().NoError(err)
	_, err = repo.RecordView(tweetID, "own-viewer", true)
	s.Require().NoError(err)
	s.EqualValues(1, stats.vals[views.DatastoreKey().String()], "a viewer counts once")

	count, err := repo.GetViewsCount(tweetID)
	s.Require().NoError(err)
	s.EqualValues(2, count, "both views are on this node")
}

func (s *TweetRepoTestSuite) TestCountsTakeTheReplicatedCountWhenItIsLarger() {
	stats := newFakeTweetStats()
	repo := NewTweetRepo(s.db, stats)
	tweetID := ulid.Make().String()
	retweets := local_store.NewPrefixBuilder(TweetsNamespace).AddSubPrefix(reTweetsCountSubspace).AddRootID(tweetID).Build()
	views := local_store.NewPrefixBuilder(TweetsNamespace).AddSubPrefix(viewsSubspace).AddRootID(tweetID).Build()
	stats.vals[retweets.DatastoreKey().String()] = 4
	stats.vals[views.DatastoreKey().String()] = 9

	got, err := repo.RetweetsCount(tweetID)
	s.Require().NoError(err)
	s.EqualValues(4, got, "retweets known only from the network still count")
	got, err = repo.GetViewsCount(tweetID)
	s.Require().NoError(err)
	s.EqualValues(9, got)
}

func (s *TweetRepoTestSuite) TestCountsOfAnUnknownTweetAreNotFound() {
	repo := NewTweetRepo(s.db, newFakeTweetStats())
	tweetID := ulid.Make().String()

	_, err := repo.RetweetsCount(tweetID)
	s.ErrorIs(err, ErrTweetNotFound)
	_, err = repo.GetViewsCount(tweetID)
	s.ErrorIs(err, ErrViewsNotFound)
	replies, err := repo.RepliesCount(tweetID)
	s.Require().NoError(err)
	s.Zero(replies)
}

func (s *TweetRepoTestSuite) TestDeleteReply() {
	parentID := ulid.Make().String()
	rootID := ulid.Make().String()
	replyID := ulid.Make().String()

	reply := domain.Tweet{
		Id:        replyID,
		RootId:    rootID,
		ParentId:  &parentID,
		UserId:    "user123",
		Text:      "to delete",
		CreatedAt: time.Now(),
	}

	_, err := s.repo.AddReply(reply, true)
	s.Require().NoError(err)

	deleted, err := s.repo.DeleteReply(parentID, replyID, true)
	s.Require().NoError(err)
	s.Equal(replyID, deleted.Id)
	s.Require().NotNil(deleted.ParentId)
	s.Equal(parentID, *deleted.ParentId)

	_, err = s.repo.GetReply(parentID, replyID)
	s.Error(err)
}

func (s *TweetRepoTestSuite) TestGetReplies() {
	rootID := ulid.Make().String()
	parentID := ulid.Make().String()

	for i := 0; i < 3; i++ {
		reply := domain.Tweet{
			Id:        ulid.Make().String(),
			RootId:    rootID,
			ParentId:  &parentID,
			UserId:    "user",
			Text:      "child",
			CreatedAt: time.Now().Add(time.Duration(i) * time.Second),
		}
		_, err := s.repo.AddReply(reply, true)
		s.Require().NoError(err)
	}

	limit := uint64(10)
	replies, cursor, err := s.repo.GetReplies(parentID, &limit, nil)
	s.Require().NoError(err)
	s.Len(replies, 3)
	s.Equal(cursor, "end")

	for _, reply := range replies {
		s.Equal("child", reply.Text)
	}
}

func (s *TweetRepoTestSuite) TestGetUserRepliesAcrossThreads() {
	author := ulid.Make().String()
	first, second := ulid.Make().String(), ulid.Make().String()
	now := time.Now()

	older, err := s.repo.AddReply(domain.Tweet{
		Id: ulid.Make().String(), RootId: first, ParentId: &first,
		UserId: author, Text: "older", CreatedAt: now.Add(-time.Minute),
	}, true)
	s.Require().NoError(err)
	newer, err := s.repo.AddReply(domain.Tweet{
		Id: ulid.Make().String(), RootId: second, ParentId: &second,
		UserId: author, Text: "newer", CreatedAt: now,
	}, true)
	s.Require().NoError(err)
	_, err = s.repo.AddReply(domain.Tweet{
		Id: ulid.Make().String(), RootId: first, ParentId: &first,
		UserId: "someone-else", Text: "other", CreatedAt: now,
	}, true)
	s.Require().NoError(err)
	// A thread refresh stores the same reply again.
	_, err = s.repo.AddReply(older, false)
	s.Require().NoError(err)

	limit := uint64(10)
	replies, cursor, err := s.repo.GetUserReplies(author, &limit, nil)
	s.Require().NoError(err)
	s.Equal("end", cursor)
	s.Require().Len(replies, 2)
	s.Equal(newer.Id, replies[0].Id)
	s.Equal(older.Id, replies[1].Id)

	_, err = s.repo.DeleteReply(second, newer.Id, true)
	s.Require().NoError(err)
	replies, _, err = s.repo.GetUserReplies(author, &limit, nil)
	s.Require().NoError(err)
	s.Require().Len(replies, 1)
	s.Equal(older.Id, replies[0].Id)
}

func TestTweetRepoTestSuite(t *testing.T) {
	defer goleak.VerifyNone(t)

	suite.Run(t, new(TweetRepoTestSuite))
}

func (s *TweetRepoTestSuite) TestList_NewestFirst() {
	userId := ulid.Make().String()

	older, err := s.repo.Create(userId, domain.Tweet{
		UserId:    userId,
		Text:      "older",
		CreatedAt: time.Now().Add(-2 * time.Second),
	})
	s.Require().NoError(err)
	newer, err := s.repo.Create(userId, domain.Tweet{UserId: userId, Text: "newer"})
	s.Require().NoError(err)

	limit := uint64(10)
	tweets, _, err := s.repo.List(userId, &limit, nil)
	s.Require().NoError(err)
	// The exact length also proves the fixed lookup keys written by
	// Create are skipped by List.
	s.Require().Len(tweets, 2)
	s.Equal(newer.Id, tweets[0].Id)
	s.Equal(older.Id, tweets[1].Id)
}

func (s *TweetRepoTestSuite) TestRetweeters_Multiple() {
	author := ulid.Make().String()
	src, err := s.repo.Create(author, domain.Tweet{UserId: author, Text: "source"})
	s.Require().NoError(err)

	retweeter1 := ulid.Make().String()
	retweeter2 := ulid.Make().String()

	rt1 := src
	rt1.RetweetedBy = &retweeter1
	_, err = s.repo.NewRetweet(rt1, true)
	s.Require().NoError(err)

	rt2 := src
	rt2.RetweetedBy = &retweeter2
	_, err = s.repo.NewRetweet(rt2, true)
	s.Require().NoError(err)

	limit := uint64(10)
	retweeters, _, err := s.repo.Retweeters(src.Id, &limit, nil)
	s.Require().NoError(err)
	s.Require().Len(retweeters, 2)
	s.ElementsMatch([]string{retweeter1, retweeter2}, retweeters)
}

type TweetRepoLifecycleTestSuite struct {
	suite.Suite

	db   *local_store.DB
	repo *TweetRepo
}

func (s *TweetRepoLifecycleTestSuite) SetupSuite() {
	var err error
	s.db, err = local_store.New("", local_store.DefaultOptions().WithInMemory(true))
	s.Require().NoError(err)
	auth := NewAuthRepo(s.db, "test")
	s.Require().NoError(auth.Authenticate("test", "test"))

	s.repo = NewTweetRepo(s.db, nil)
}

func (s *TweetRepoLifecycleTestSuite) TearDownSuite() {
	s.db.Close()
}

func (s *TweetRepoLifecycleTestSuite) newTweet(userId, text string) domain.Tweet {
	s.T().Helper()
	tweet, err := s.repo.Create(userId, domain.Tweet{UserId: userId, Text: text})
	s.Require().NoError(err)
	return tweet
}

func (s *TweetRepoLifecycleTestSuite) TestCreateFillsMissingFields() {
	userId := ulid.Make().String()

	tweet, err := s.repo.Create(userId, domain.Tweet{UserId: userId, Text: "bare minimum"})
	s.Require().NoError(err)

	s.NotEmpty(tweet.Id, "a tweet without an ID must get one")
	s.Equal(tweet.Id, tweet.RootId, "a top-level tweet roots itself")
	s.False(tweet.CreatedAt.IsZero(), "a tweet without a timestamp must get one")
	s.Equal("warpnet", tweet.Network, "network must default rather than stay blank")
}

func (s *TweetRepoLifecycleTestSuite) TestCreateRejectsEmptyTweet() {
	_, err := s.repo.Create(ulid.Make().String(), domain.Tweet{})
	s.Error(err)
}

func (s *TweetRepoLifecycleTestSuite) TestCreateHonoursSuppliedIDAndIsIdempotentOnRead() {
	userId := ulid.Make().String()
	id := ulid.Make().String()

	created, err := s.repo.Create(userId, domain.Tweet{Id: id, UserId: userId, Text: "gossiped"})
	s.Require().NoError(err)
	s.Equal(id, created.Id)

	_, err = s.repo.Create(userId, domain.Tweet{Id: id, UserId: userId, Text: "gossiped"})
	s.Require().NoError(err)

	got, err := s.repo.Get(userId, id)
	s.Require().NoError(err)
	s.Equal(id, got.Id)
	s.Equal("gossiped", got.Text)
}

func (s *TweetRepoLifecycleTestSuite) TestCreatePreservesExoticText() {
	userId := ulid.Make().String()

	inputs := []string{
		strings.Repeat("я", 5000),
		"<script>alert(1)</script>",
		"line\nbreak\ttab\x00null",
		"🔥🙈👩‍👩‍👧‍👦 zero​width",
		"'; DROP TABLE tweets; --",
		"\\\"escaped\\\" json",
	}

	for _, text := range inputs {
		tweet, err := s.repo.Create(userId, domain.Tweet{UserId: userId, Text: text})
		s.Require().NoError(err)

		got, err := s.repo.Get(userId, tweet.Id)
		s.Require().NoError(err)
		s.Equal(text, got.Text, "text must round trip byte for byte")
	}
}

func (s *TweetRepoLifecycleTestSuite) TestBlocklistIsPerTweetAndDefaultsOpen() {
	userId := ulid.Make().String()
	bad := s.newTweet(userId, "spam")
	good := s.newTweet(userId, "fine")

	s.False(s.repo.IsBlocklisted(bad.Id), "tweets start unmoderated")

	s.Require().NoError(s.repo.Blocklist(bad.Id))
	s.True(s.repo.IsBlocklisted(bad.Id))
	s.False(s.repo.IsBlocklisted(good.Id), "moderating one tweet must not censor another")

	s.Require().NoError(s.repo.Blocklist(bad.Id))
	s.True(s.repo.IsBlocklisted(bad.Id))
}

func (s *TweetRepoLifecycleTestSuite) TestBlocklistIgnoresEmptyIDAndUnknownIsFree() {
	s.NoError(s.repo.Blocklist(""), "an empty ID must be a no-op, not a global block")
	s.False(s.repo.IsBlocklisted(""))
	s.False(s.repo.IsBlocklisted(ulid.Make().String()), "unknown tweets are not moderated")
}

func (s *TweetRepoLifecycleTestSuite) TestUpdateRejectsMissingIdentifiers() {
	s.Error(s.repo.Update(domain.Tweet{UserId: "u"}))
	s.Error(s.repo.Update(domain.Tweet{Id: "t"}))
	s.Error(s.repo.Update(domain.Tweet{}))
}

func (s *TweetRepoLifecycleTestSuite) TestUpdateNonexistentTweetFails() {
	err := s.repo.Update(domain.Tweet{
		Id:     ulid.Make().String(),
		UserId: ulid.Make().String(),
		Text:   "ghost edit",
	})
	s.Error(err, "editing a tweet that was never stored must not create it")
}

func (s *TweetRepoLifecycleTestSuite) TestUpdateRewritesTextAndStampsUpdatedAt() {
	userId := ulid.Make().String()
	tweet := s.newTweet(userId, "original")
	s.Nil(tweet.UpdatedAt)

	s.Require().NoError(s.repo.Update(domain.Tweet{
		Id: tweet.Id, UserId: userId, Text: "edited",
	}))

	got, err := s.repo.Get(userId, tweet.Id)
	s.Require().NoError(err)
	s.Equal("edited", got.Text)
	s.Require().NotNil(got.UpdatedAt, "an edit must be visibly marked as edited")
	s.WithinDuration(time.Now(), *got.UpdatedAt, time.Minute)
	s.Equal(tweet.CreatedAt.Unix(), got.CreatedAt.Unix(), "editing must not rewrite history")
}

func (s *TweetRepoLifecycleTestSuite) TestUpdateWithEmptyTextKeepsOriginal() {
	userId := ulid.Make().String()
	tweet := s.newTweet(userId, "keep me")

	s.Require().NoError(s.repo.Update(domain.Tweet{Id: tweet.Id, UserId: userId, Text: ""}))

	got, err := s.repo.Get(userId, tweet.Id)
	s.Require().NoError(err)
	s.Equal("keep me", got.Text)
}

func (s *TweetRepoLifecycleTestSuite) TestUpdateAttachesModerationVerdictWithoutTouchingText() {
	userId := ulid.Make().String()
	tweet := s.newTweet(userId, "questionable content")

	reason := "hate speech"
	s.Require().NoError(s.repo.Update(domain.Tweet{
		Id:     tweet.Id,
		UserId: userId,
		Moderation: &domain.TweetModeration{
			ModeratorID: domain.ID("moderator-1"),
			Reason:      &reason,
			TimeAt:      time.Now(),
		},
	}))

	got, err := s.repo.Get(userId, tweet.Id)
	s.Require().NoError(err)
	s.Require().NotNil(got.Moderation)
	s.Equal(domain.ID("moderator-1"), got.Moderation.ModeratorID)
	s.Require().NotNil(got.Moderation.Reason)
	s.Equal(reason, *got.Moderation.Reason)
	s.Equal("questionable content", got.Text, "a verdict must not silently rewrite the post")
	s.True(got.IsModerated())
}

func (s *TweetRepoLifecycleTestSuite) TestUpdateCannotCrossUserBoundary() {
	author := ulid.Make().String()
	attacker := ulid.Make().String()
	tweet := s.newTweet(author, "authored by victim")

	err := s.repo.Update(domain.Tweet{Id: tweet.Id, UserId: attacker, Text: "hijacked"})
	s.Error(err, "an attacker's user ID must not resolve the victim's tweet")

	got, err := s.repo.Get(author, tweet.Id)
	s.Require().NoError(err)
	s.Equal("authored by victim", got.Text)
}

func (s *TweetRepoLifecycleTestSuite) TestAppendEditValidatesEveryRequiredField() {
	_, err := s.repo.AppendEdit(domain.TweetEdit{UserId: "u", Text: "t"})
	s.Error(err, "an edit must name the tweet it revises")

	_, err = s.repo.AppendEdit(domain.TweetEdit{OriginalTweetId: "t", Text: "t"})
	s.Error(err, "an edit must name its author")

	_, err = s.repo.AppendEdit(domain.TweetEdit{OriginalTweetId: "t", UserId: "u"})
	s.Error(err, "an empty revision is not an edit")
}

func (s *TweetRepoLifecycleTestSuite) TestAppendEditFillsIdentityAndTimestamp() {
	edit, err := s.repo.AppendEdit(domain.TweetEdit{
		OriginalTweetId: ulid.Make().String(),
		UserId:          ulid.Make().String(),
		Text:            "revision one",
	})
	s.Require().NoError(err)
	s.NotEmpty(edit.Id)
	s.False(edit.EditedAt.IsZero())
}

func (s *TweetRepoLifecycleTestSuite) TestAppendEditKeepsEveryRevision() {
	original := ulid.Make().String()
	userId := ulid.Make().String()

	ids := make(map[string]struct{})
	for i := 0; i < 5; i++ {
		edit, err := s.repo.AppendEdit(domain.TweetEdit{
			OriginalTweetId: original,
			UserId:          userId,
			Text:            "revision",
			EditedAt:        time.Now().Add(time.Duration(i) * time.Second),
		})
		s.Require().NoError(err)
		_, seen := ids[edit.Id]
		s.False(seen, "each revision must get a distinct ID")
		ids[edit.Id] = struct{}{}
	}
	s.Len(ids, 5)
}

func (s *TweetRepoLifecycleTestSuite) TestUnRetweetRejectsEmptyIdentifiers() {
	s.Error(s.repo.UnRetweet("", "tweet", false))
	s.Error(s.repo.UnRetweet("user", "", false))
}

func (s *TweetRepoLifecycleTestSuite) TestUnRetweetNeverUnderflowsCounter() {
	author := ulid.Make().String()
	tweet := s.newTweet(author, "boost me")

	boosters := []string{ulid.Make().String(), ulid.Make().String()}
	for _, b := range boosters {
		booster := b
		_, err := s.repo.NewRetweet(domain.Tweet{
			Id: tweet.Id, UserId: author, Text: tweet.Text, RetweetedBy: &booster,
		}, false)
		s.Require().NoError(err)
	}

	count, err := s.repo.RetweetsCount(tweet.Id)
	s.Require().NoError(err)
	s.Equal(uint64(2), count)

	for i, b := range boosters {
		s.Require().NoError(s.repo.UnRetweet(b, tweet.Id, false))
		count, err = s.repo.RetweetsCount(tweet.Id)
		s.Require().NoError(err)
		s.Equal(uint64(len(boosters)-i-1), count)
	}

	s.Error(s.repo.UnRetweet(ulid.Make().String(), tweet.Id, false))

	count, err = s.repo.RetweetsCount(tweet.Id)
	s.Require().NoError(err)
	s.Equal(uint64(0), count, "counter must clamp at zero, never wrap")
}

func (s *TweetRepoLifecycleTestSuite) TestUnRetweetOfNeverRetweetedTweetIsRejected() {
	author := ulid.Make().String()
	tweet := s.newTweet(author, "nobody boosted this")

	s.Error(s.repo.UnRetweet(ulid.Make().String(), tweet.Id, false))

	_, err := s.repo.RetweetsCount(tweet.Id)
	s.ErrorIs(err, ErrTweetNotFound, "a never-retweeted tweet has no counter at all")
}

func (s *TweetRepoLifecycleTestSuite) TestUnRetweetOfOwnTweetKeepsTheOriginal() {
	author := ulid.Make().String()
	tweet := s.newTweet(author, "boost myself")

	for _, unretweetId := range []string{tweet.Id, domain.RetweetPrefix + tweet.Id} {
		by := author
		retweet, err := s.repo.NewRetweet(domain.Tweet{
			Id: tweet.Id, UserId: author, Text: tweet.Text, RetweetedBy: &by,
		}, false)
		s.Require().NoError(err)

		s.Require().NoError(s.repo.UnRetweet(author, unretweetId, false))

		_, err = s.repo.Get(author, tweet.Id)
		s.Require().NoError(err, "unretweet by %q must keep the original", unretweetId)
		_, err = s.repo.Get(author, retweet.Id)
		s.ErrorIs(err, ErrTweetNotFound)

		count, err := s.repo.RetweetsCount(tweet.Id)
		s.Require().NoError(err)
		s.Equal(uint64(0), count)
		retweeters, _, err := s.repo.Retweeters(tweet.Id, nil, nil)
		s.Require().NoError(err)
		s.Empty(retweeters)
	}
}

func (s *TweetRepoLifecycleTestSuite) TestUnRetweetNeverDeletesAnOriginalThatWasNotRetweeted() {
	author := ulid.Make().String()
	tweet := s.newTweet(author, "never boosted")

	for _, unretweetId := range []string{tweet.Id, domain.RetweetPrefix + tweet.Id} {
		s.Error(s.repo.UnRetweet(author, unretweetId, false))

		got, err := s.repo.Get(author, tweet.Id)
		s.Require().NoError(err, "unretweet by %q must keep the original", unretweetId)
		s.Equal(tweet.Text, got.Text)
	}
}

func (s *TweetRepoLifecycleTestSuite) TestUnRetweetOfOwnTweetKeepsOtherRetweets() {
	author := ulid.Make().String()
	booster := ulid.Make().String()
	tweet := s.newTweet(author, "boosted twice")

	for _, by := range []string{author, booster} {
		retweeter := by
		_, err := s.repo.NewRetweet(domain.Tweet{
			Id: tweet.Id, UserId: author, Text: tweet.Text, RetweetedBy: &retweeter,
		}, false)
		s.Require().NoError(err)
	}

	s.Require().NoError(s.repo.UnRetweet(author, tweet.Id, false))

	count, err := s.repo.RetweetsCount(tweet.Id)
	s.Require().NoError(err)
	s.Equal(uint64(1), count)
	retweeters, _, err := s.repo.Retweeters(tweet.Id, nil, nil)
	s.Require().NoError(err)
	s.Equal([]string{booster}, retweeters)
	_, err = s.repo.Get(booster, tweet.Id)
	s.NoError(err, "the other retweeter's copy must stay")
	_, err = s.repo.Get(author, tweet.Id)
	s.NoError(err, "the original must stay")
}

func (s *TweetRepoLifecycleTestSuite) TestUnRetweetOfForeignTweetAcceptsEitherId() {
	author := ulid.Make().String()
	tweet := s.newTweet(author, "boost me")

	for _, unretweetId := range []string{tweet.Id, domain.RetweetPrefix + tweet.Id} {
		booster := ulid.Make().String()
		_, err := s.repo.NewRetweet(domain.Tweet{
			Id: tweet.Id, UserId: author, Text: tweet.Text, RetweetedBy: &booster,
		}, false)
		s.Require().NoError(err)

		s.Require().NoError(s.repo.UnRetweet(booster, unretweetId, false))

		_, err = s.repo.Get(booster, tweet.Id)
		s.ErrorIs(err, ErrTweetNotFound, "unretweet by %q must drop the booster's copy", unretweetId)
		_, err = s.repo.Get(author, tweet.Id)
		s.NoError(err, "the original must stay")
		count, err := s.repo.RetweetsCount(tweet.Id)
		s.Require().NoError(err)
		s.Equal(uint64(0), count)
	}
}

func (s *TweetRepoLifecycleTestSuite) TestRetweetsCountRejectsEmptyIDAndUnknownTweet() {
	_, err := s.repo.RetweetsCount("")
	s.Error(err)

	_, err = s.repo.RetweetsCount(ulid.Make().String())
	s.ErrorIs(err, ErrTweetNotFound)
}

func (s *TweetRepoLifecycleTestSuite) TestRetweetersRejectsEmptyIDAndListsDistinctBoosters() {
	_, _, err := s.repo.Retweeters("", nil, nil)
	s.Error(err)

	author := ulid.Make().String()
	tweet := s.newTweet(author, "popular")

	boosters := []string{ulid.Make().String(), ulid.Make().String(), ulid.Make().String()}
	for _, b := range boosters {
		booster := b
		_, err := s.repo.NewRetweet(domain.Tweet{
			Id: tweet.Id, UserId: author, Text: tweet.Text, RetweetedBy: &booster,
		}, false)
		s.Require().NoError(err)
	}

	got, _, err := s.repo.Retweeters(tweet.Id, nil, nil)
	s.Require().NoError(err)
	s.Len(got, len(boosters))
	for _, b := range boosters {
		s.Contains(got, b)
	}

	count, err := s.repo.RetweetsCount(tweet.Id)
	s.Require().NoError(err)
	s.Equal(uint64(len(boosters)), count)
}

func (s *TweetRepoLifecycleTestSuite) TestDoubleRetweetDoesNotDuplicateRetweeter() {
	author := ulid.Make().String()
	booster := ulid.Make().String()
	tweet := s.newTweet(author, "double boost")

	for i := 0; i < 2; i++ {
		_, err := s.repo.NewRetweet(domain.Tweet{
			Id: tweet.Id, UserId: author, Text: tweet.Text, RetweetedBy: &booster,
		}, false)
		s.Require().NoError(err)
	}

	got, _, err := s.repo.Retweeters(tweet.Id, nil, nil)
	s.Require().NoError(err)
	s.Len(got, 1, "one user is one retweeter no matter how often they click")

	count, err := s.repo.RetweetsCount(tweet.Id)
	s.Require().NoError(err)
	s.Equal(uint64(1), count, "a repeat retweet must not count")

	s.Require().NoError(s.repo.UnRetweet(booster, tweet.Id, false))
	count, err = s.repo.RetweetsCount(tweet.Id)
	s.Require().NoError(err)
	s.Equal(uint64(0), count, "one unretweet must cancel the retweet")
}

func (s *TweetRepoLifecycleTestSuite) TestDoubleRetweetOfOwnTweetCountsOnce() {
	author := ulid.Make().String()
	tweet := s.newTweet(author, "boost myself twice")

	for i := 0; i < 2; i++ {
		retweet, err := s.repo.NewRetweet(domain.Tweet{
			Id: tweet.Id, UserId: author, Text: tweet.Text, RetweetedBy: &author,
		}, false)
		s.Require().NoError(err)
		s.Equal(domain.RetweetPrefix+tweet.Id, retweet.Id)
	}

	count, err := s.repo.RetweetsCount(tweet.Id)
	s.Require().NoError(err)
	s.Equal(uint64(1), count)
}

func (s *TweetRepoLifecycleTestSuite) TestConcurrentRetweetsBySameUserCountOnce() {
	author := ulid.Make().String()
	booster := ulid.Make().String()
	tweet := s.newTweet(author, "two devices, one user")

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.repo.NewRetweet(domain.Tweet{
				Id: tweet.Id, UserId: author, Text: tweet.Text, RetweetedBy: &booster,
			}, false)
			if err != nil {
				s.ErrorIs(err, local_store.ErrConflict)
			}
		}()
	}
	wg.Wait()

	count, err := s.repo.RetweetsCount(tweet.Id)
	s.Require().NoError(err)
	s.Equal(uint64(1), count)
}

func (s *TweetRepoLifecycleTestSuite) TestUnRetweetOfSelfRetweetAfterSourceIsDeleted() {
	author := ulid.Make().String()
	tweet := s.newTweet(author, "boost, then delete")
	_, err := s.repo.NewRetweet(domain.Tweet{
		Id: tweet.Id, UserId: author, Text: tweet.Text, RetweetedBy: &author,
	}, false)
	s.Require().NoError(err)
	s.Require().NoError(s.repo.Delete(author, tweet.Id))

	s.Require().NoError(s.repo.UnRetweet(author, tweet.Id, false))

	_, err = s.repo.Get(author, domain.RetweetPrefix+tweet.Id)
	s.ErrorIs(err, ErrTweetNotFound)
	count, err := s.repo.RetweetsCount(tweet.Id)
	s.Require().NoError(err)
	s.Equal(uint64(0), count)
}

func (s *TweetRepoLifecycleTestSuite) TestSimultaneousTweetsAreAllStored() {
	author := ulid.Make().String()
	const tweets = 64

	errs := make([]error, tweets)
	var wg sync.WaitGroup
	for i := 0; i < tweets; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = s.repo.Create(author, domain.Tweet{UserId: author, Text: strconv.Itoa(i)})
		}()
	}
	wg.Wait()

	for _, err := range errs {
		s.NoError(err)
	}
	count, err := s.repo.TweetsCount(author)
	s.Require().NoError(err)
	s.Equal(uint64(tweets), count)
}

func (s *TweetRepoLifecycleTestSuite) TestSimultaneousDeletesKeepTheCount() {
	author := ulid.Make().String()
	const tweets = 32

	ids := make([]string, tweets)
	for i := range ids {
		ids[i] = s.newTweet(author, strconv.Itoa(i)).Id
	}

	errs := make([]error, tweets)
	var wg sync.WaitGroup
	for i, id := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = s.repo.Delete(author, id)
		}()
	}
	wg.Wait()

	for _, err := range errs {
		s.NoError(err)
	}
	count, err := s.repo.TweetsCount(author)
	s.Require().NoError(err)
	s.Equal(uint64(0), count)
}

func (s *TweetRepoLifecycleTestSuite) TestSimultaneousRepliesToOneTweetAreAllStored() {
	author := ulid.Make().String()
	parent := s.newTweet(author, "thread").Id
	const replies = 32

	errs := make([]error, replies)
	var wg sync.WaitGroup
	for i := 0; i < replies; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = s.repo.AddReply(domain.Tweet{UserId: author, Text: strconv.Itoa(i), ParentId: &parent}, false)
		}()
	}
	wg.Wait()

	for _, err := range errs {
		s.NoError(err)
	}
	count, err := s.repo.RepliesCount(parent)
	s.Require().NoError(err)
	s.Equal(uint64(replies), count)
}

func (s *TweetRepoLifecycleTestSuite) TestOneTweetDeletedSimultaneouslyCountsOnce() {
	author := ulid.Make().String()
	kept := s.newTweet(author, "stays")
	tweet := s.newTweet(author, "deleted from every device")

	errs := make([]error, 16)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = s.repo.Delete(author, tweet.Id)
		}()
	}
	wg.Wait()

	deleted := 0
	for _, err := range errs {
		if err == nil {
			deleted++
			continue
		}
		s.ErrorIs(err, ErrTweetNotFound)
	}
	s.Equal(1, deleted)

	count, err := s.repo.TweetsCount(author)
	s.Require().NoError(err)
	s.Equal(uint64(1), count)
	_, err = s.repo.Get(author, kept.Id)
	s.NoError(err)
}

func (s *TweetRepoLifecycleTestSuite) TestOneReplyDeletedSimultaneouslyCountsOnce() {
	author := ulid.Make().String()
	parent := s.newTweet(author, "thread").Id
	_, err := s.repo.AddReply(domain.Tweet{UserId: author, Text: "stays", ParentId: &parent}, false)
	s.Require().NoError(err)
	reply, err := s.repo.AddReply(domain.Tweet{UserId: author, Text: "goes", ParentId: &parent}, false)
	s.Require().NoError(err)

	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = s.repo.DeleteReply(parent, reply.Id, false)
		}()
	}
	wg.Wait()

	count, err := s.repo.RepliesCount(parent)
	s.Require().NoError(err)
	s.Equal(uint64(1), count)
}

func (s *TweetRepoLifecycleTestSuite) TestMixedWritesOfOneAuthorKeepTheCount() {
	author := ulid.Make().String()
	parent := s.newTweet(author, "thread").Id
	const workers = 24

	seeded := make([]string, workers)
	for i := range seeded {
		seeded[i] = s.newTweet(author, "to delete").Id
	}

	errs := make(chan error, workers*4)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.repo.Create(author, domain.Tweet{UserId: author, Text: strconv.Itoa(i)})
			errs <- err
			errs <- s.repo.Delete(author, seeded[i])
			_, err = s.repo.AddReply(domain.Tweet{UserId: author, Text: "reply", ParentId: &parent}, false)
			errs <- err
			_, err = s.repo.RecordView(parent, strconv.Itoa(i), false)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)

	for err := range errs {
		s.NoError(err)
	}
	count, err := s.repo.TweetsCount(author)
	s.Require().NoError(err)
	s.Equal(uint64(workers+1), count, "the thread root plus one new tweet per worker")
	replies, err := s.repo.RepliesCount(parent)
	s.Require().NoError(err)
	s.Equal(uint64(workers), replies)
}

func (s *TweetRepoLifecycleTestSuite) TestRepeatRetweetByItsFeedIdCountsOnce() {
	author := ulid.Make().String()
	tweet := s.newTweet(author, "retweeted from the feed entry")

	for _, id := range []string{tweet.Id, domain.RetweetPrefix + tweet.Id} {
		retweet, err := s.repo.NewRetweet(domain.Tweet{
			Id: id, UserId: author, Text: tweet.Text, RetweetedBy: &author,
		}, false)
		s.Require().NoError(err)
		s.Equal(domain.RetweetPrefix+tweet.Id, retweet.Id)
	}

	count, err := s.repo.RetweetsCount(tweet.Id)
	s.Require().NoError(err)
	s.Equal(uint64(1), count)
}

func (s *TweetRepoLifecycleTestSuite) TestStoredCopyIsNotMistakenForARetweet() {
	author := ulid.Make().String()
	booster := ulid.Make().String()
	tweet := s.newTweet(author, "cached under the booster")
	_, err := s.repo.Create(booster, domain.Tweet{Id: tweet.Id, UserId: author, Text: tweet.Text})
	s.Require().NoError(err)

	_, err = s.repo.NewRetweet(domain.Tweet{
		Id: tweet.Id, UserId: author, Text: tweet.Text, RetweetedBy: &booster,
	}, false)
	s.Require().NoError(err)

	count, err := s.repo.RetweetsCount(tweet.Id)
	s.Require().NoError(err)
	s.Equal(uint64(1), count)
}

func (s *TweetRepoLifecycleTestSuite) TestRetweetAgainAfterUnretweetCounts() {
	author := ulid.Make().String()
	booster := ulid.Make().String()
	tweet := s.newTweet(author, "changed my mind")
	retweet := domain.Tweet{Id: tweet.Id, UserId: author, Text: tweet.Text, RetweetedBy: &booster}

	_, err := s.repo.NewRetweet(retweet, false)
	s.Require().NoError(err)
	s.Require().NoError(s.repo.UnRetweet(booster, tweet.Id, false))
	_, err = s.repo.NewRetweet(retweet, false)
	s.Require().NoError(err)

	count, err := s.repo.RetweetsCount(tweet.Id)
	s.Require().NoError(err)
	s.Equal(uint64(1), count)
}

func (s *TweetRepoLifecycleTestSuite) TestQuoteDoesNotBlockPlainRetweet() {
	author := ulid.Make().String()
	booster := ulid.Make().String()
	tweet := s.newTweet(author, "quote, then boost")

	for i := 0; i < 2; i++ {
		_, err := s.repo.NewRetweet(domain.Tweet{
			Id: tweet.Id, UserId: booster, Text: "my take", RetweetedBy: &booster,
			QuotedTweetId: &tweet.Id, QuotedUserId: &author,
		}, false)
		s.Require().NoError(err)
	}
	_, err := s.repo.NewRetweet(domain.Tweet{
		Id: tweet.Id, UserId: author, Text: tweet.Text, RetweetedBy: &booster,
	}, false)
	s.Require().NoError(err)

	_, err = s.repo.Get(booster, tweet.Id)
	s.NoError(err, "the plain retweet must be stored after the quotes")
	count, err := s.repo.RetweetsCount(tweet.Id)
	s.Require().NoError(err)
	s.Equal(uint64(3), count, "every quote and the plain retweet count")
}

func (s *TweetRepoLifecycleTestSuite) TestRetweetWithoutRetweeterIsRejected() {
	author := ulid.Make().String()
	tweet := s.newTweet(author, "orphan boost")

	_, err := s.repo.NewRetweet(domain.Tweet{Id: tweet.Id, UserId: author, Text: tweet.Text}, false)
	s.Error(err, "a retweet with no retweeting user is malformed")
}

func (s *TweetRepoLifecycleTestSuite) TestDeleteRemovesTweetAndReportsSecondAttempt() {
	userId := ulid.Make().String()
	tweet := s.newTweet(userId, "delete me")

	s.Require().NoError(s.repo.Delete(userId, tweet.Id))

	_, err := s.repo.Get(userId, tweet.Id)
	s.ErrorIs(err, ErrTweetNotFound)

	s.Error(s.repo.Delete(userId, tweet.Id))

	_, err = s.repo.Get(userId, tweet.Id)
	s.ErrorIs(err, ErrTweetNotFound)
}

func (s *TweetRepoLifecycleTestSuite) TestGetRejectsEmptyIdentifiers() {
	_, err := s.repo.Get("", ulid.Make().String())
	s.Error(err)
	_, err = s.repo.Get(ulid.Make().String(), "")
	s.Error(err)
	_, err = s.repo.Get("", "")
	s.Error(err)
}

func (s *TweetRepoLifecycleTestSuite) TestRepliesCountAndGetReplyRejectBadInput() {
	_, err := s.repo.RepliesCount("")
	s.Error(err)

	_, err = s.repo.GetReply(ulid.Make().String(), ulid.Make().String())
	s.Error(err, "a reply that was never stored must not resolve")
}

func (s *TweetRepoLifecycleTestSuite) TestReplyToOwnTweetThreadsAndCounts() {
	author := ulid.Make().String()
	replier := ulid.Make().String()
	parent := s.newTweet(author, "thread root")

	reply, err := s.repo.AddReply(domain.Tweet{
		UserId:       replier,
		Text:         "first reply",
		ParentId:     &parent.Id,
		ParentUserId: &author,
	}, false)
	s.Require().NoError(err)
	s.True(reply.IsReply())

	count, err := s.repo.RepliesCount(parent.Id)
	s.Require().NoError(err)
	s.Equal(uint64(1), count)

	got, err := s.repo.GetReply(parent.Id, reply.Id)
	s.Require().NoError(err)
	s.Equal("first reply", got.Text)

	_, err = s.repo.DeleteReply(parent.Id, reply.Id, false)
	s.Require().NoError(err)

	count, err = s.repo.RepliesCount(parent.Id)
	s.Require().NoError(err)
	s.Equal(uint64(0), count)
}

func (s *TweetRepoLifecycleTestSuite) TestTweetsCountTracksCreateAndSurvivesUnknownUser() {
	userId := ulid.Make().String()

	count, err := s.repo.TweetsCount(userId)
	if err == nil {
		s.Equal(uint64(0), count, "a user with no tweets has zero, never garbage")
	}

	for i := 0; i < 3; i++ {
		s.newTweet(userId, "post")
	}

	count, err = s.repo.TweetsCount(userId)
	s.Require().NoError(err)
	s.Equal(uint64(3), count)
}

func (s *TweetRepoLifecycleTestSuite) TestListPaginatesNewestFirstWithoutRepeats() {
	userId := ulid.Make().String()

	total := 5
	for i := 0; i < total; i++ {
		_, err := s.repo.Create(userId, domain.Tweet{
			UserId:    userId,
			Text:      "post",
			CreatedAt: time.Now().Add(time.Duration(i) * time.Second),
		})
		s.Require().NoError(err)
	}

	limit := uint64(2)
	seen := make(map[string]struct{})
	var cursor *string

	for page := 0; page < total; page++ {
		items, next, err := s.repo.List(userId, &limit, cursor)
		s.Require().NoError(err)
		if len(items) == 0 {
			break
		}
		for _, t := range items {
			_, dup := seen[t.Id]
			s.False(dup, "pagination must not replay tweet %s", t.Id)
			seen[t.Id] = struct{}{}
		}
		if next == "" {
			break
		}
		cursor = &next
	}

	s.Len(seen, total, "pagination must reach every tweet exactly once")
}

func TestTweetRepoLifecycleTestSuite(t *testing.T) {
	defer goleak.VerifyNone(t)

	suite.Run(t, new(TweetRepoLifecycleTestSuite))
}
