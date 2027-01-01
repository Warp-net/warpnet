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
	"testing"
	"time"

	"github.com/Warp-net/warpnet/database/local-store"
	"github.com/Warp-net/warpnet/domain"
	"github.com/oklog/ulid/v2"
	"github.com/stretchr/testify/suite"
)

type TimelineRepoTestSuite struct {
	suite.Suite

	db   *local_store.DB
	repo *TimelineRepo
}

func (s *TimelineRepoTestSuite) SetupSuite() {
	s.db = newTestDB(s.T())
	s.repo = NewTimelineRepo(s.db)
}

func (s *TimelineRepoTestSuite) TestSetModeration_HidesTheTweetInItsPlace() {
	userId := ulid.Make().String()
	now := time.Now()
	for i, id := range []string{"new", "hidden", "old"} {
		s.Require().NoError(s.repo.AddTweetToTimeline(userId, domain.Tweet{
			Id: id, UserId: "author", Text: id, CreatedAt: now.Add(-time.Duration(i) * time.Minute),
		}))
	}
	reason := "Hate"
	moderation := domain.TweetModeration{IsOk: domain.FAIL, Reason: &reason}

	s.Require().NoError(s.repo.SetModeration(userId, "hidden", moderation))
	s.Require().NoError(s.repo.SetModeration(userId, "absent", moderation))
	s.Require().Error(s.repo.SetModeration("", "hidden", moderation))

	tweets, _, err := s.repo.GetTimeline(userId, nil, nil)
	s.Require().NoError(err)
	s.Require().Len(tweets, 3)
	s.Equal("hidden", tweets[1].Id)
	s.Equal("hidden", tweets[1].Text)
	s.Require().NotNil(tweets[1].Moderation)
	s.Equal(reason, *tweets[1].Moderation.Reason)
	s.Nil(tweets[0].Moderation)
	s.Nil(tweets[2].Moderation)
}

func (s *TimelineRepoTestSuite) TestAddAndGetTimeline() {
	userID := ulid.Make().String()

	tweet := domain.Tweet{
		Id:        ulid.Make().String(),
		UserId:    userID,
		Text:      "Hello timeline",
		CreatedAt: time.Now(),
	}

	err := s.repo.AddTweetToTimeline(userID, tweet)
	s.Require().NoError(err)

	limit := uint64(10)
	timeline, cursor, err := s.repo.GetTimeline(userID, &limit, nil)
	s.Require().NoError(err)
	s.Len(timeline, 1)
	s.Equal(cursor, "end")
	s.Equal(tweet.Text, timeline[0].Text)
	s.Equal(tweet.Id, timeline[0].Id)
}

func (s *TimelineRepoTestSuite) TestDeleteTweetFromTimeline() {
	userID := ulid.Make().String()

	tweet := domain.Tweet{
		Id:        ulid.Make().String(),
		UserId:    userID,
		Text:      "To be deleted",
		CreatedAt: time.Now(),
	}

	err := s.repo.AddTweetToTimeline(userID, tweet)
	s.Require().NoError(err)

	err = s.repo.DeleteTweetFromTimeline(userID, tweet.Id)
	s.Require().NoError(err)

	limit := uint64(10)
	timeline, _, err := s.repo.GetTimeline(userID, &limit, nil)
	s.Require().NoError(err)
	s.Len(timeline, 0)
}

func (s *TimelineRepoTestSuite) TestTweetAddedAgainKeepsOneRow() {
	userID := ulid.Make().String()
	retweetedBy := userID
	tweet := domain.Tweet{Id: ulid.Make().String(), UserId: "author", CreatedAt: time.Now().Add(-time.Hour)}
	s.Require().NoError(s.repo.AddTweetToTimeline(userID, tweet))
	s.Require().NoError(s.repo.AddTweetToTimeline(userID, tweet))

	tweet.CreatedAt = time.Now()
	tweet.RetweetedBy = &retweetedBy
	s.Require().NoError(s.repo.AddTweetToTimeline(userID, tweet))

	timeline, _, err := s.repo.GetTimeline(userID, nil, nil)
	s.Require().NoError(err)
	s.Require().Len(timeline, 1)
	s.NotNil(timeline[0].RetweetedBy)

	s.Require().NoError(s.repo.DeleteTweetFromTimeline(userID, tweet.Id))
	timeline, _, err = s.repo.GetTimeline(userID, nil, nil)
	s.Require().NoError(err)
	s.Empty(timeline)
}

func (s *TimelineRepoTestSuite) TestExists() {
	userID := ulid.Make().String()
	tweet := domain.Tweet{Id: ulid.Make().String(), UserId: userID, Text: "present", CreatedAt: time.Now()}

	ok, err := s.repo.Exists(userID, tweet.Id)
	s.Require().NoError(err)
	s.False(ok)

	s.Require().NoError(s.repo.AddTweetToTimeline(userID, tweet))
	ok, err = s.repo.Exists(userID, tweet.Id)
	s.Require().NoError(err)
	s.True(ok)

	s.Require().NoError(s.repo.DeleteTweetFromTimeline(userID, tweet.Id))
	ok, err = s.repo.Exists(userID, tweet.Id)
	s.Require().NoError(err)
	s.False(ok)
}

func (s *TimelineRepoTestSuite) TestMultipleTweetsOrder() {
	userID := ulid.Make().String()

	for i := 0; i < 3; i++ {
		t := domain.Tweet{
			Id:        ulid.Make().String(),
			UserId:    userID,
			Text:      "tweet",
			CreatedAt: time.Now().Add(time.Duration(-i) * time.Second),
		}
		s.Require().NoError(s.repo.AddTweetToTimeline(userID, t))
	}

	limit := uint64(10)
	timeline, _, err := s.repo.GetTimeline(userID, &limit, nil)
	s.Require().NoError(err)
	s.Len(timeline, 3)

	// ensure order: newest to oldest
	s.True(timeline[0].CreatedAt.After(timeline[1].CreatedAt) || timeline[0].CreatedAt.Equal(timeline[1].CreatedAt))
	s.True(timeline[1].CreatedAt.After(timeline[2].CreatedAt) || timeline[1].CreatedAt.Equal(timeline[2].CreatedAt))
}

func TestTimelineRepoTestSuite(t *testing.T) {
	suite.Run(t, new(TimelineRepoTestSuite))
}
