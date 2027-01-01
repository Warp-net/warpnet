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
	"fmt"
	"strings"
	"testing"
	"time"

	local_store "github.com/Warp-net/warpnet/database/local-store"
	"github.com/Warp-net/warpnet/domain"
	"github.com/google/uuid"
	"github.com/oklog/ulid/v2"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

type UserRepoTestSuite struct {
	suite.Suite

	db   *local_store.DB
	repo *UserRepo
}

func (s *UserRepoTestSuite) SetupSuite() {
	s.db = newTestDB(s.T())
	s.repo = NewUserRepo(s.db, "testnet")
}

func (s *UserRepoTestSuite) TestCreateAndGetUser() {
	user := domain.User{
		Id:        "user1",
		Username:  "testuser",
		CreatedAt: time.Now(),
	}
	created, err := s.repo.Create(user)
	s.Require().NoError(err)
	s.Equal(user.Id, created.Id)

	fetched, err := s.repo.Get(user.Id)
	s.Require().NoError(err)
	s.Equal(user.Id, fetched.Id)
	s.Equal(user.Username, fetched.Username)
}

func (s *UserRepoTestSuite) TestUpdateUser() {
	user := domain.User{
		Id:        "user2",
		Username:  "initial",
		CreatedAt: time.Now(),
	}
	_, err := s.repo.Create(user)
	s.Require().NoError(err)

	updated, err := s.repo.Update(user.Id, domain.User{
		Username: "updated",
	})
	s.Require().NoError(err)
	s.Equal("updated", updated.Username)
}

func (s *UserRepoTestSuite) TestDeleteUser() {
	user := domain.User{
		Id:        "user3",
		Username:  "todelete",
		CreatedAt: time.Now(),
	}
	_, err := s.repo.Create(user)
	s.Require().NoError(err)

	err = s.repo.Delete(user.Id)
	s.Require().NoError(err)

	_, err = s.repo.Get(user.Id)
	s.Equal(domain.ErrUserNotFound, err)
}

func (s *UserRepoTestSuite) TestGetByNodeID() {
	user := domain.User{
		Id:        "user4",
		NodeId:    "node123",
		Username:  "nodeuser",
		CreatedAt: time.Now(),
	}
	_, err := s.repo.Create(user)
	s.Require().NoError(err)

	found, err := s.repo.GetByNodeID("node123")
	s.Require().NoError(err)
	s.Equal("user4", found.Id)
}

func (s *UserRepoTestSuite) TestListAndGetBatch() {
	users := []domain.User{
		{Id: "list1", Username: "a"},
		{Id: "list2", Username: "b"},
		{Id: "list3", Username: "c"},
	}
	for _, u := range users {
		u.CreatedAt = time.Now()
		_, err := s.repo.Create(u)
		s.Require().NoError(err)
	}

	limit := uint64(10)
	all, _, err := s.repo.List(&limit, nil)
	s.Require().NoError(err)
	s.GreaterOrEqual(len(all), 3)

	usersBatch, err := s.repo.GetBatch("list1", "list2")
	s.Require().NoError(err)
	s.Len(usersBatch, 2)
}

func (s *UserRepoTestSuite) TestSearch() {
	u1 := domain.User{Id: "u-alice", Username: "alice", Bio: "loves cats"}
	u2 := domain.User{Id: "u-bob", Username: "bob", Bio: "rust enthusiast"}
	u3 := domain.User{Id: "u-carol", Username: "carol", Bio: "alice's friend"}

	_, err := s.repo.Create(u1)
	s.Require().NoError(err)
	_, err = s.repo.Create(u2)
	s.Require().NoError(err)
	_, err = s.repo.Create(u3)
	s.Require().NoError(err)

	limit := uint64(50)
	hits, _, err := s.repo.Search("alice", &limit, nil)
	s.Require().NoError(err)
	// Matches by username (u1) and by bio (u3).
	ids := map[string]bool{}
	for _, u := range hits {
		ids[u.Id] = true
	}
	s.True(ids["u-alice"], "should match by username")
	s.True(ids["u-carol"], "should match by bio substring")
	s.False(ids["u-bob"], "should not match unrelated user")
}

func (s *UserRepoTestSuite) TestSearch_AWholeNodeIdFindsOnlyItsUser() {
	const nodeId = "12D3KooWK99VoVxNE7XzyBwXEzW7xhK7Gpv85r9F3V3fyKSUKPH5"
	for i := range 25 {
		_, err := s.repo.Create(domain.User{Id: fmt.Sprintf("a-decoy-%d", i), Username: nodeId, Bio: "see " + nodeId})
		s.Require().NoError(err)
	}
	_, err := s.repo.Create(domain.User{Id: "z-victim", Username: "victim", NodeId: nodeId})
	s.Require().NoError(err)

	hits, _, err := s.repo.Search(nodeId, nil, nil)
	s.Require().NoError(err)
	s.Require().Len(hits, 1)
	s.Equal("z-victim", hits[0].Id)
}

func (s *UserRepoTestSuite) TestAnUpdateNeverChangesTheNodeIdChangeKey() {
	key := []byte("NodeId change key")
	_, err := s.repo.Create(domain.User{Id: "u-change", NodeId: "node-change"})
	s.Require().NoError(err)
	_, err = s.repo.Update("u-change", domain.User{NodeIdChangeKey: key})
	s.Require().NoError(err)
	stored, err := s.repo.Get("u-change")
	s.Require().NoError(err)
	s.Empty(stored.NodeIdChangeKey)

	_, err = s.repo.UpdateNodeId("u-change", "node-change", domain.User{NodeId: "node-change", NodeIdChangeKey: key})
	s.Require().NoError(err)
	stored, err = s.repo.Get("u-change")
	s.Require().NoError(err)
	s.Equal(key, stored.NodeIdChangeKey)

	_, err = s.repo.Create(domain.User{Id: "u-met", NodeId: "node-met", NodeIdChangeKey: key})
	s.Require().NoError(err)
	stored, err = s.repo.Get("u-met")
	s.Require().NoError(err)
	s.Equal(key, stored.NodeIdChangeKey, "the first record brings it")
}

func (s *UserRepoTestSuite) TestASignedProfileOfAnySizeIsNotKept() {
	small, huge := &domain.SignedRecord{Body: "small"}, &domain.SignedRecord{Body: strings.Repeat("x", maxSignedProfileSize+1)}
	_, err := s.repo.Create(domain.User{Id: "u-signed", SignedRecord: huge})
	s.Require().NoError(err)
	stored, err := s.repo.Get("u-signed")
	s.Require().NoError(err)
	s.Nil(stored.SignedRecord)

	_, err = s.repo.Update("u-signed", domain.User{SignedRecord: small})
	s.Require().NoError(err)
	_, err = s.repo.Update("u-signed", domain.User{SignedRecord: huge})
	s.Require().NoError(err)
	stored, err = s.repo.Get("u-signed")
	s.Require().NoError(err)
	s.Equal(small, stored.SignedRecord, "the last good one stays")
}

func (s *UserRepoTestSuite) TestSearch_CaseInsensitive() {
	_, err := s.repo.Create(domain.User{Id: "u-mixed", Username: "MixedCase"})
	s.Require().NoError(err)

	hits, _, err := s.repo.Search("MIXED", nil, nil)
	s.Require().NoError(err)
	found := false
	for _, u := range hits {
		if u.Id == "u-mixed" {
			found = true
			break
		}
	}
	s.True(found, "search should be case-insensitive")
}

func (s *UserRepoTestSuite) TestSearch_PagesReturnEveryMatch() {
	want := map[string]bool{}
	for i := range 5 {
		id := fmt.Sprintf("u-paged-%d", i)
		_, err := s.repo.Create(domain.User{Id: id, Username: "paged"})
		s.Require().NoError(err)
		want[id] = true
	}

	limit := uint64(2)
	cursor := ""
	got := map[string]bool{}
	for range 10 {
		hits, next, err := s.repo.Search("paged", &limit, &cursor)
		s.Require().NoError(err)
		for _, u := range hits {
			s.False(got[u.Id], "duplicate hit %s", u.Id)
			got[u.Id] = true
		}
		if next == local_store.EndCursor {
			break
		}
		cursor = next
	}
	s.Equal(want, got)
}

func (s *UserRepoTestSuite) TestSearch_EmptyQuery() {
	_, _, err := s.repo.Search("", nil, nil)
	s.Error(err)
}

// TestSearch_FindsUserBeyondFirstPage guards the regression where Search
// only scanned a single `limit`-sized page: a discovered user that sorts
// after that page (many non-matching users ahead of it) became invisible to
// search and the new-message picker. Search must scan the whole prefix.
func (s *UserRepoTestSuite) TestSearch_FindsUserBeyondFirstPage() {
	// Enough non-matching users to push the target well past a 20-wide page.
	for i := 0; i < 40; i++ {
		_, err := s.repo.Create(domain.User{
			Id:       fmt.Sprintf("beyond-noise-%03d", i),
			Username: fmt.Sprintf("beyondnoise%03d", i),
		})
		s.Require().NoError(err)
	}
	// Id sorts last within the shared RTT range, so it lands after the noise.
	_, err := s.repo.Create(domain.User{Id: "zzzz-beyond-target", Username: "beyondtargetuser"})
	s.Require().NoError(err)

	limit := uint64(20)
	hits, _, err := s.repo.Search("beyondtargetuser", &limit, nil)
	s.Require().NoError(err)

	found := false
	for _, u := range hits {
		if u.Id == "zzzz-beyond-target" {
			found = true
			break
		}
	}
	s.True(found, "Search must scan past the first page to find a discovered user")
}

// TestWhoToFollow_SurfacesBuriedNativePeer guards two regressions at once:
//   - a warpnet-native (ULID) peer that sorts behind a wall of other accounts
//     (as Mastodon accounts do in production) must still be recommended, not
//     dropped because it fell outside the first page;
//   - a peer with an avatar but no tweets yet must not be filtered out.
func (s *UserRepoTestSuite) TestWhoToFollow_SurfacesBuriedNativePeer() {
	// 30 non-native users (no avatar, no tweets) whose ids sort BEFORE the
	// native ULID ("0000-*" < "01ARZ..."), pushing the native past a single
	// 20-wide page. None are gated out for missing avatar/tweets.
	for i := 0; i < 30; i++ {
		_, err := s.repo.Create(domain.User{
			Id:       fmt.Sprintf("0000-wtf-noise-%03d", i),
			Username: fmt.Sprintf("wtfnoise%03d", i),
		})
		s.Require().NoError(err)
	}
	// Native peer with an avatar but zero tweets.
	const nativeID = "01ARZ3NDEKTSV4RRFFQ69G5FAV"
	_, err := s.repo.Create(domain.User{
		Id:          nativeID,
		Username:    "freshpeer",
		AvatarKey:   "image/jpeg,BBBB",
		TweetsCount: 0,
	})
	s.Require().NoError(err)

	// Native peer with neither avatar nor tweets — a just-joined peer must
	// still be recommendable (warpnet peers aren't gated on avatar).
	const barePeerID = "01ARZ3NDEKTSV4RRFFQ69G5FB0"
	_, err = s.repo.Create(domain.User{Id: barePeerID, Username: "barepeer"})
	s.Require().NoError(err)

	limit := uint64(20)
	recs, _, err := s.repo.WhoToFollow(DefaultWarpnetUserNetwork, &limit, nil)
	s.Require().NoError(err)

	got := map[string]bool{}
	for _, u := range recs {
		got[u.Id] = true
	}
	s.True(got[nativeID], "WhoToFollow must surface a native peer past the first page with no tweets")
	s.True(got[barePeerID], "WhoToFollow must surface a native peer with no avatar and no tweets")

	untagged, _, err := s.repo.WhoToFollow("", &limit, nil)
	s.Require().NoError(err)
	nonNativeNoAvatar := false
	for _, u := range untagged {
		if strings.HasPrefix(u.Id, "0000-wtf-noise-") {
			nonNativeNoAvatar = true
		}
	}
	s.True(nonNativeNoAvatar, "WhoToFollow must not gate non-native users on missing avatar/tweets")
}

func (s *UserRepoTestSuite) TestUpdateRefreshesCounts() {
	_, err := s.repo.Create(domain.User{
		Id: "counts@m.example", Username: "counts", NodeId: "gw",
		FollowersCount: 7, FollowingsCount: 12, TweetsCount: 7,
	})
	s.Require().NoError(err)

	// A refresh from the user's own node carries the current numbers.
	_, err = s.repo.Update("counts@m.example", domain.User{
		Id: "counts@m.example", FollowersCount: 8, FollowingsCount: 38, TweetsCount: 23,
	})
	s.Require().NoError(err)
	got, err := s.repo.Get("counts@m.example")
	s.Require().NoError(err)
	s.Equal(int64(8), got.FollowersCount)
	s.Equal(int64(38), got.FollowingsCount)
	s.Equal(int64(23), got.TweetsCount)

	// A partial update — a profile edit — carries no counts and must not wipe them.
	_, err = s.repo.Update("counts@m.example", domain.User{Id: "counts@m.example", Username: "renamed"})
	s.Require().NoError(err)
	got, err = s.repo.Get("counts@m.example")
	s.Require().NoError(err)
	s.Equal("renamed", got.Username)
	s.Equal(int64(8), got.FollowersCount)
	s.Equal(int64(38), got.FollowingsCount)
	s.Equal(int64(23), got.TweetsCount)
}

// Each test gets its own store: the shared suite database carries users from
// every other test, which would decide which ones get picked.
func newWhoToFollowRepo(t *testing.T) *UserRepo {
	t.Helper()
	return NewUserRepo(newTestDB(t), "testnet")
}

// idPrefix decides where the accounts land in the keyspace, which is scan order.
func seedNetwork(t *testing.T, repo *UserRepo, network, idPrefix, host string, n int) {
	t.Helper()
	for i := range n {
		_, err := repo.Create(domain.User{
			Id:       fmt.Sprintf("%s%02d@%s", idPrefix, i, host),
			Username: fmt.Sprintf("%s%02d", idPrefix, i),
			NodeId:   "gateway",
			Network:  network,
		})
		require.NoError(t, err)
	}
}

// Counts by the grouped network, not the raw tag: CreateWithTTL marshals before
// defaulting Network, so a native row is stored with an empty one.
func networkCounts(users []domain.User) map[string]int {
	out := map[string]int{}
	for _, u := range users {
		out[resolveNetwork(u, "testnet")]++
	}
	return out
}

func TestWhoToFollowFindsTheOnlyAccountOfANetwork(t *testing.T) {
	repo := newWhoToFollowRepo(t)
	for i := range 12 {
		_, cerr := repo.Create(domain.User{
			Id:       fmt.Sprintf("aaa%02d@mastodon.social", i),
			Username: fmt.Sprintf("aaa%02d", i),
			NodeId:   "gateway", Network: "mastodon",
		})
		require.NoError(t, cerr)
	}
	_, err := repo.Create(domain.User{
		Id: "engineer_of_your_ass@threads.net", Username: "Vadim",
		NodeId: "gateway", Network: "threads",
	})
	require.NoError(t, err)

	limit := uint64(10)
	users, cur, err := repo.WhoToFollow("threads", &limit, nil)
	require.NoError(t, err)
	require.Len(t, users, 1)
	require.Equal(t, "engineer_of_your_ass@threads.net", users[0].Id)
	require.Equal(t, local_store.EndCursor, cur)
}

func TestWhoToFollowListsAnyNumberOfNetworks(t *testing.T) {
	repo := newWhoToFollowRepo(t)
	seeded := []struct {
		network, prefix, host string
		n                     int
	}{
		{"mastodon", "aaa", "mastodon.social", 20},
		{"threads", "bbb", "threads.net", 1},
		{"bluesky", "ccc", "bsky.example", 7},
		{"nostr", "ddd", "nostr.example", 3},
	}
	for _, sd := range seeded {
		seedNetwork(t, repo, sd.network, sd.prefix, sd.host, sd.n)
	}

	limit := uint64(10)
	for _, sd := range seeded {
		users, _, err := repo.WhoToFollow(sd.network, &limit, nil)
		require.NoError(t, err)
		require.Len(t, users, min(sd.n, int(limit)), sd.network)
		require.Equal(t, map[string]int{sd.network: len(users)}, networkCounts(users))
	}
}

func TestWhoToFollowPagesOneNetwork(t *testing.T) {
	repo := newWhoToFollowRepo(t)
	seedNetwork(t, repo, "mastodon", "aaa", "mastodon.social", 5)
	seedNetwork(t, repo, "threads", "bbb", "threads.net", 5)

	limit := uint64(2)
	seen := map[string]struct{}{}
	cursor := ""
	for range 5 {
		users, next, err := repo.WhoToFollow("mastodon", &limit, &cursor)
		require.NoError(t, err)
		for _, u := range users {
			require.Equal(t, "mastodon", u.Network)
			require.NotContains(t, seen, u.Id)
			seen[u.Id] = struct{}{}
		}
		cursor = next
		if next == local_store.EndCursor {
			break
		}
	}
	require.Len(t, seen, 5)
	require.Equal(t, local_store.EndCursor, cursor)
}

func TestWhoToFollowKeepsUntaggedRowsInTheirOwnBucket(t *testing.T) {
	repo := newWhoToFollowRepo(t)
	seedNetwork(t, repo, "mastodon", "aaa", "mastodon.social", 9)
	seedNetwork(t, repo, "", "bbb", "legacy.example", 2)

	limit := uint64(4)
	users, _, err := repo.WhoToFollow("", &limit, nil)
	require.NoError(t, err)
	require.Equal(t, map[string]int{"": 2}, networkCounts(users))
}

func TestWhoToFollowFoldsNativeTagsIntoWarpnet(t *testing.T) {
	repo := newWhoToFollowRepo(t)
	for _, tag := range []string{"", "warpnet", "testnet", "mainnet"} {
		_, err := repo.Create(domain.User{
			Id: ulid.Make().String(), Username: "peer", NodeId: "node-" + uuid.NewString(), Network: tag,
		})
		require.NoError(t, err)
	}
	seedNetwork(t, repo, "threads", "zzz", "threads.net", 1)

	limit := uint64(10)
	users, _, err := repo.WhoToFollow(DefaultWarpnetUserNetwork, &limit, nil)
	require.NoError(t, err)
	require.Len(t, users, 4)
}

func TestUserRepoTestSuite(t *testing.T) {

	suite.Run(t, new(UserRepoTestSuite))
}

func (s *UserRepoTestSuite) TestList_NoFixedKeyLeak() {
	fresh := []domain.User{
		{Id: "leakcheck1", Username: "x", CreatedAt: time.Now()},
		{Id: "leakcheck2", Username: "y", CreatedAt: time.Now()},
		{Id: "leakcheck3", Username: "z", CreatedAt: time.Now()},
	}
	for _, u := range fresh {
		_, err := s.repo.Create(u)
		s.Require().NoError(err)
	}

	limit := uint64(100)
	all, _, err := s.repo.List(&limit, nil)
	s.Require().NoError(err)

	seen := map[string]int{}
	for _, u := range all {
		seen[u.Id]++
	}
	// Each user appears exactly once: the fixed lookup keys written by
	// Create are skipped by List, so no duplicates and no decode leaks.
	s.Equal(1, seen["leakcheck1"])
	s.Equal(1, seen["leakcheck2"])
	s.Equal(1, seen["leakcheck3"])
}

func (s *UserRepoTestSuite) createUser(u domain.User) domain.User {
	s.T().Helper()
	if u.Id == "" {
		u.Id = uuid.New().String()
	}
	created, err := s.repo.Create(u)
	s.Require().NoError(err)
	return created
}

func (s *UserRepoTestSuite) TestUpdateOfUnknownUserFails() {
	_, err := s.repo.Update(uuid.New().String(), domain.User{Username: "ghost"})
	s.Error(err, "updating a profile that was never created must not create it")
}

func (s *UserRepoTestSuite) TestPartialUpdateKeepsUntouchedFields() {
	site := "https://example.org"
	original := s.createUser(domain.User{
		Username:           "alice",
		Bio:                "original bio",
		Birthdate:          "1990-01-01",
		AvatarKey:          "avatar-1",
		BackgroundImageKey: "bg-1",
		Website:            &site,
		NodeId:             "node-1",
		Network:            "warpnet",
	})

	updated, err := s.repo.Update(original.Id, domain.User{Bio: "new bio"})
	s.Require().NoError(err)

	s.Equal("new bio", updated.Bio)
	s.Equal("alice", updated.Username, "an unset username must not blank the profile")
	s.Equal("1990-01-01", updated.Birthdate)
	s.Equal("avatar-1", updated.AvatarKey)
	s.Equal("bg-1", updated.BackgroundImageKey)
	s.Require().NotNil(updated.Website)
	s.Equal(site, *updated.Website)
	s.Equal("node-1", updated.NodeId)
	s.Require().NotNil(updated.UpdatedAt)
}

func (s *UserRepoTestSuite) TestUpdatePersistsAndIsReadableBack() {
	original := s.createUser(domain.User{Username: "bob", Bio: "before"})

	_, err := s.repo.Update(original.Id, domain.User{Bio: "after"})
	s.Require().NoError(err)

	got, err := s.repo.Get(original.Id)
	s.Require().NoError(err)
	s.Equal("after", got.Bio)
	s.Equal("bob", got.Username)
}

func (s *UserRepoTestSuite) TestUpdateClearsBioOnlyWhenAsked() {
	original := s.createUser(domain.User{Username: "eve", Bio: "before"})

	_, err := s.repo.Update(original.Id, domain.User{Username: "eve2"})
	s.Require().NoError(err)
	got, err := s.repo.Get(original.Id)
	s.Require().NoError(err)
	s.Equal("before", got.Bio)

	_, err = s.repo.Update(original.Id, domain.User{IsBioCleared: true})
	s.Require().NoError(err)
	got, err = s.repo.Get(original.Id)
	s.Require().NoError(err)
	s.Empty(got.Bio)
}

func (s *UserRepoTestSuite) TestModerationStrikesAccumulate() {
	original := s.createUser(domain.User{Username: "dave"})

	reason := "spam"
	updated, err := s.repo.Update(original.Id, domain.User{
		Moderation: &domain.UserModeration{IsModerated: true, Strikes: 1, Reason: &reason},
	})
	s.Require().NoError(err)
	s.Require().NotNil(updated.Moderation)
	s.Equal(uint8(1), updated.Moderation.Strikes)

	updated, err = s.repo.Update(original.Id, domain.User{
		Moderation: &domain.UserModeration{IsModerated: true, Strikes: 2},
	})
	s.Require().NoError(err)
	s.Equal(uint8(3), updated.Moderation.Strikes, "strikes must add up, not overwrite")

	updated, err = s.repo.Update(original.Id, domain.User{Bio: "unrelated change"})
	s.Require().NoError(err)
	s.Require().NotNil(updated.Moderation)
	s.Equal(uint8(3), updated.Moderation.Strikes)
	s.True(updated.Moderation.IsModerated)
}

func (s *UserRepoTestSuite) TestMetadataMergesInsteadOfReplacing() {
	original := s.createUser(domain.User{
		Username: "erin",
		Metadata: map[string]string{"pronouns": "they/them"},
	})

	updated, err := s.repo.Update(original.Id, domain.User{
		Metadata: map[string]string{"location": "Berlin"},
	})
	s.Require().NoError(err)
	s.Equal("they/them", updated.Metadata["pronouns"], "existing metadata must survive")
	s.Equal("Berlin", updated.Metadata["location"])

	updated, err = s.repo.Update(original.Id, domain.User{
		Metadata: map[string]string{"location": "Lisbon"},
	})
	s.Require().NoError(err)
	s.Equal("Lisbon", updated.Metadata["location"])
	s.Len(updated.Metadata, 2)
}

func (s *UserRepoTestSuite) TestLivenessFieldsAlwaysFollowTheLatestUpdate() {
	original := s.createUser(domain.User{Username: "frank"})

	updated, err := s.repo.Update(original.Id, domain.User{IsOffline: true, RoundTripTime: 500})
	s.Require().NoError(err)
	s.True(updated.IsOffline)
	s.Equal(int64(500), updated.RoundTripTime)

	updated, err = s.repo.Update(original.Id, domain.User{IsOffline: false, RoundTripTime: 20})
	s.Require().NoError(err)
	s.False(updated.IsOffline, "a peer coming back online must be reflected")
	s.Equal(int64(20), updated.RoundTripTime)
}

func (s *UserRepoTestSuite) TestUpdateKeepsLastSeenUntilANewOneArrives() {
	original := s.createUser(domain.User{Username: "henry"})
	seen := time.Date(2026, 10, 9, 12, 0, 0, 0, time.UTC)

	updated, err := s.repo.Update(original.Id, domain.User{LastSeen: &seen})
	s.Require().NoError(err)
	s.Require().NotNil(updated.LastSeen)
	s.True(seen.Equal(*updated.LastSeen))

	updated, err = s.repo.Update(original.Id, domain.User{IsOffline: true})
	s.Require().NoError(err)
	s.Require().NotNil(updated.LastSeen, "an offline update must not erase when the user was last seen")
	s.True(seen.Equal(*updated.LastSeen))

	got, err := s.repo.Get(original.Id)
	s.Require().NoError(err)
	s.Require().NotNil(got.LastSeen)
	s.True(seen.Equal(*got.LastSeen))
}

func (s *UserRepoTestSuite) TestUpdateBindsUnboundUserToNode() {
	original := s.createUser(domain.User{Username: "grace"})

	_, err := s.repo.Update(original.Id, domain.User{NodeId: "node-1"})
	s.Require().NoError(err)

	got, err := s.repo.GetByNodeID("node-1")
	s.Require().NoError(err)
	s.Equal(original.Id, got.Id)
}

func (s *UserRepoTestSuite) TestUpdateRefusesRebindingToAnotherNode() {
	original := s.createUser(domain.User{Username: "grace", NodeId: "node-old"})

	_, err := s.repo.Update(original.Id, domain.User{NodeId: "node-new", Username: "impostor"})
	s.Require().ErrorIs(err, ErrUserOfAnotherNode)

	got, err := s.repo.Get(original.Id)
	s.Require().NoError(err)
	s.Equal("node-old", got.NodeId)
	s.Equal("grace", got.Username, "a refused claim must not touch the profile")
	_, err = s.repo.GetByNodeID("node-new")
	s.Require().ErrorIs(err, domain.ErrUserNotFound)
}

func (s *UserRepoTestSuite) TestUpdateHandlesExoticProfileText() {
	original := s.createUser(domain.User{Username: "heidi"})

	longText := strings.Repeat("я", 3000)
	updated, err := s.repo.Update(original.Id, domain.User{
		Bio:      longText,
		Username: `<script>alert(1)</script>`,
	})
	s.Require().NoError(err)
	s.Equal(longText, updated.Bio)
	s.Equal(`<script>alert(1)</script>`, updated.Username, "escaping is the client's job, storage must be verbatim")
}

func TestUserUpdateLinkedAccounts(t *testing.T) {
	repo := newWhoToFollowRepo(t)
	_, err := repo.Create(domain.User{Id: "u1", Username: "jane", NodeId: "node-1"})
	require.NoError(t, err)

	linked := []domain.LinkedAccount{{Platform: "boosty", Username: "jane"}}
	got, err := repo.Update("u1", domain.User{LinkedAccounts: linked})
	require.NoError(t, err)
	require.Equal(t, linked, got.LinkedAccounts)

	got, err = repo.Update("u1", domain.User{Bio: "hi"})
	require.NoError(t, err)
	require.Equal(t, linked, got.LinkedAccounts)

	got, err = repo.Update("u1", domain.User{LinkedAccounts: []domain.LinkedAccount{}})
	require.NoError(t, err)
	require.Empty(t, got.LinkedAccounts)

	stored, err := repo.Get("u1")
	require.NoError(t, err)
	require.Empty(t, stored.LinkedAccounts)
}
