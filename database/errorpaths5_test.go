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

	local_store "github.com/Warp-net/warpnet/database/local-store"
	"github.com/Warp-net/warpnet/domain"
	"github.com/oklog/ulid/v2"
	"github.com/stretchr/testify/require"
)

func TestUserRepoErrorPaths(t *testing.T) {
	userId := ulid.Make().String()
	nodeId := "12D3KooWTestNodeIdentifier"
	user := func() domain.User {
		return domain.User{Id: userId, Username: "alice", NodeId: nodeId}
	}
	seedUser := func(t *testing.T, s *faultStore) {
		_, err := NewUserRepo(s, "testnet").Create(user())
		require.NoError(t, err)
	}

	userKey := local_store.NewPrefixBuilder(UsersRepoName).
		AddSubPrefix(userSubNamespace).
		AddRootID("None").
		AddRange(local_store.FixedRangeKey).
		AddParentId(userId).
		Build()

	runFaultCases(t, []faultCase{
		{
			name: "CreateWithTTL",
			run: func(s *faultStore) error {
				_, err := NewUserRepo(s, "testnet").Create(user())
				return err
			},
			ops: []faultOp{op("SetWithTTL"), opN("SetWithTTL", 2), opN("SetWithTTL", 3), op("Commit")},
		},
		{
			name: "Update",
			seed: seedUser,
			run: func(s *faultStore) error {
				_, err := NewUserRepo(s, "testnet").Update(userId, domain.User{Bio: "updated"})
				return err
			},
			ops: []faultOp{op("Get"), opN("Get", 2), op("Set"), op("Commit")},
		},
		{
			name: "UpdateMovingTheRow",
			seed: seedUser,
			run: func(s *faultStore) error {
				_, err := NewUserRepo(s, "testnet").Update(userId, domain.User{Network: threadsNetwork})
				return err
			},
			ops: []faultOp{op("Get"), opN("Get", 2), op("Delete"), op("Set"), opN("Set", 2), opN("Set", 3), op("Commit")},
		},
		{
			name: "Delete",
			seed: seedUser,
			run:  func(s *faultStore) error { return NewUserRepo(s, "testnet").Delete(userId) },
			ops: []faultOp{
				op("Get"), opN("Get", 2), op("Delete"), opN("Delete", 2), opN("Delete", 3), op("Commit"),
			},
		},
		{
			name: "List",
			seed: seedUser,
			run: func(s *faultStore) error {
				_, _, err := NewUserRepo(s, "testnet").List(nil, nil)
				return err
			},
			ops: []faultOp{op("List"), op("Commit")},
		},
		{
			name: "Search",
			seed: seedUser,
			run: func(s *faultStore) error {
				_, _, err := NewUserRepo(s, "testnet").Search("alice", nil, nil)
				return err
			},
			ops: []faultOp{op("List")},
		},
		{
			name: "WhoToFollow",
			seed: seedUser,
			run: func(s *faultStore) error {
				_, _, err := NewUserRepo(s, "testnet").WhoToFollow(DefaultWarpnetUserNetwork, nil, nil)
				return err
			},
			ops: []faultOp{op("List")},
		},
		{
			name: "GetBatch",
			seed: seedUser,
			run: func(s *faultStore) error {
				_, err := NewUserRepo(s, "testnet").GetBatch(userId)
				return err
			},
			ops: []faultOp{op("Get"), opN("Get", 2), op("Commit")},
		},
	})

	t.Run("CreateStoreLookupFails", func(t *testing.T) {
		s := newFaultStore(t).arm("db.Get", 1)
		_, err := NewUserRepo(s, "testnet").Create(user())
		// a failed existence probe is indistinguishable from "found"
		require.ErrorIs(t, err, domain.ErrUserAlreadyExists)
	})

	t.Run("CreateTwice", func(t *testing.T) {
		s := newFaultStore(t)
		seedUser(t, s)
		_, err := NewUserRepo(s, "testnet").Create(user())
		require.ErrorIs(t, err, domain.ErrUserAlreadyExists)
	})

	t.Run("CreateWithoutNodeId", func(t *testing.T) {
		s := newFaultStore(t)
		stored, err := NewUserRepo(s, "testnet").Create(domain.User{Id: ulid.Make().String(), Username: "bob"})
		require.NoError(t, err)
		require.Equal(t, DefaultWarpnetUserNetwork, stored.Network)
		require.Equal(t, int64(defaultAverageRTT), stored.RoundTripTime)
	})

	t.Run("Validation", func(t *testing.T) {
		repo := NewUserRepo(newFaultStore(t), "testnet")

		_, err := repo.Create(domain.User{})
		require.Error(t, err)

		_, err = repo.Get("")
		require.ErrorIs(t, err, domain.ErrUserNotFound)
		_, err = repo.Get("absent")
		require.ErrorIs(t, err, domain.ErrUserNotFound)

		_, err = repo.GetByNodeID("")
		require.ErrorIs(t, err, domain.ErrUserNotFound)
		_, err = repo.GetByNodeID("absent")
		require.ErrorIs(t, err, domain.ErrUserNotFound)

		_, _, err = repo.Search("", nil, nil)
		require.Error(t, err)
		_, _, err = repo.Search("   ", nil, nil)
		require.Error(t, err)

		users, err := repo.GetBatch()
		require.NoError(t, err)
		require.Empty(t, users)
	})

	t.Run("GetStoreFails", func(t *testing.T) {
		s := newFaultStore(t)
		seedUser(t, s)
		repo := NewUserRepo(s, "testnet")

		s.arm("db.Get", 1)
		_, err := repo.Get(userId)
		require.ErrorIs(t, err, errFault)

		s.arm("db.Get", 2)
		_, err = repo.Get(userId)
		require.ErrorIs(t, err, errFault)

		s.arm("db.Get", 1)
		_, err = repo.GetByNodeID(nodeId)
		require.ErrorIs(t, err, errFault)

		s.arm("db.Get", 2)
		_, err = repo.GetByNodeID(nodeId)
		require.ErrorIs(t, err, errFault)
	})

	t.Run("CorruptPayload", func(t *testing.T) {
		s := newFaultStore(t)
		seedUser(t, s)

		sortable, err := s.db.Get(userKey)
		require.NoError(t, err)
		require.NoError(t, s.db.Set(local_store.DatabaseKey(sortable), []byte("{not-json")))

		repo := NewUserRepo(s, "testnet")
		_, err = repo.Get(userId)
		require.Error(t, err)
		_, err = repo.GetByNodeID(nodeId)
		require.Error(t, err)
		_, _, err = repo.List(nil, nil)
		require.Error(t, err)
		_, _, err = repo.Search("alice", nil, nil)
		require.Error(t, err)
		_, _, err = repo.WhoToFollow(DefaultWarpnetUserNetwork, nil, nil)
		require.Error(t, err)
		_, err = repo.GetBatch(userId)
		require.Error(t, err)
		_, err = repo.Update(userId, domain.User{Bio: "x"})
		require.Error(t, err)
		require.Error(t, repo.Delete(userId))
	})

	t.Run("DeleteAbsentIsNoop", func(t *testing.T) {
		require.NoError(t, NewUserRepo(newFaultStore(t), "testnet").Delete("absent"))
	})

	t.Run("UpdateAbsent", func(t *testing.T) {
		repo := NewUserRepo(newFaultStore(t), "testnet")
		_, err := repo.Update("absent", domain.User{Bio: "x"})
		require.Error(t, err)
	})

	t.Run("UpdateMergesFields", func(t *testing.T) {
		s := newFaultStore(t)
		seedUser(t, s)
		repo := NewUserRepo(s, "testnet")

		site := "https://example.org"
		reason := "spam"
		updated, err := repo.Update(userId, domain.User{
			Bio:                "new bio",
			Birthdate:          "2000-01-01",
			AvatarKey:          "avatar-key",
			Username:           "alice2",
			BackgroundImageKey: "bg-key",
			Website:            &site,
			NodeId:             nodeId,
			Network:            "warpnet",
			Metadata:           map[string]string{"a": "1"},
			Moderation:         &domain.UserModeration{Strikes: 1, Reason: &reason},
		})
		require.NoError(t, err)
		require.Equal(t, "new bio", updated.Bio)
		require.Equal(t, "alice2", updated.Username)
		require.Equal(t, &site, updated.Website)
		require.Equal(t, map[string]string{"a": "1"}, updated.Metadata)
		require.NotNil(t, updated.UpdatedAt)

		// a second moderation update accumulates strikes on the existing record
		updated, err = repo.Update(userId, domain.User{
			Moderation: &domain.UserModeration{Strikes: 2},
			Metadata:   map[string]string{"b": "2"},
		})
		require.NoError(t, err)
		require.EqualValues(t, 3, updated.Moderation.Strikes)
		require.Equal(t, map[string]string{"a": "1", "b": "2"}, updated.Metadata)
	})

	t.Run("SearchMatchesEveryIndexedField", func(t *testing.T) {
		s := newFaultStore(t)
		repo := NewUserRepo(s, "testnet")

		id := ulid.Make().String()
		_, err := repo.Create(domain.User{Id: id, Username: "Charlie", Bio: "loves GARDENING", NodeId: "12D3NodeXyz"})
		require.NoError(t, err)

		for _, q := range []string{"charlie", "gardening", "12d3nodexyz", id[:6]} {
			hits, _, err := repo.Search(q, nil, nil)
			require.NoError(t, err, q)
			require.NotEmpty(t, hits, q)
		}

		hits, _, err := repo.Search("nobody-matches-this", nil, nil)
		require.NoError(t, err)
		require.Empty(t, hits)
	})

	t.Run("SearchStopsAtLimit", func(t *testing.T) {
		s := newFaultStore(t)
		repo := NewUserRepo(s, "testnet")
		for range 5 {
			_, err := repo.Create(domain.User{Id: ulid.Make().String(), Username: "shared-name"})
			require.NoError(t, err)
		}

		limit := uint64(2)
		hits, _, err := repo.Search("shared-name", &limit, nil)
		require.NoError(t, err)
		require.Len(t, hits, 2)
	})

	t.Run("WhoToFollowSplitsByNetworkAndSkipsOffline", func(t *testing.T) {
		s := newFaultStore(t)
		repo := NewUserRepo(s, "testnet")

		nativeId := ulid.Make().String()
		_, err := repo.Create(domain.User{Id: nativeId, Username: "native"})
		require.NoError(t, err)
		_, err = repo.Create(domain.User{Id: "not-a-ulid", Username: "foreign"})
		require.NoError(t, err)
		_, err = repo.Create(domain.User{Id: ulid.Make().String(), Username: "gone", IsOffline: true})
		require.NoError(t, err)

		limit := uint64(10)
		recommended, cur, err := repo.WhoToFollow(DefaultWarpnetUserNetwork, &limit, nil)
		require.NoError(t, err)
		require.Equal(t, local_store.EndCursor, cur)
		require.Len(t, recommended, 1)
		require.Equal(t, nativeId, recommended[0].Id)

		untagged, _, err := repo.WhoToFollow("", &limit, nil)
		require.NoError(t, err)
		require.Len(t, untagged, 1)
		require.Equal(t, "not-a-ulid", untagged[0].Id)
	})

	t.Run("GetBatchSkipsMissing", func(t *testing.T) {
		s := newFaultStore(t)
		seedUser(t, s)

		users, err := NewUserRepo(s, "testnet").GetBatch(userId, "absent")
		require.NoError(t, err)
		require.Len(t, users, 1)
		require.Equal(t, userId, users[0].Id)
	})
}
