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
	"crypto/ed25519"
	"crypto/rand"
	"testing"
	"time"

	"github.com/Warp-net/warpnet/database/local-store"
	"github.com/Warp-net/warpnet/domain"
	"github.com/stretchr/testify/require"
)

func newNodePrivateKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	return key
}

// buildChain gives userId the NodeId of each key in turn, one change per step.
// The changes are not signed: the repo only stores what core/identity accepted.
func buildChain(t *testing.T, userId string, keys ...ed25519.PrivateKey) []domain.NodeIdChange {
	t.Helper()
	var chain []domain.NodeIdChange
	for i := 1; i < len(keys); i++ {
		chain = append(chain, domain.NodeIdChange{
			UserId:   userId,
			From:     nodeIdOf(t, keys[i-1]),
			To:       nodeIdOf(t, keys[i]),
			Seq:      uint64(i),
			IssuedAt: time.Now().UTC(),
		})
	}
	return chain
}

func TestUserRepoUpdateNodeIdMovesTheUserAndItsNodeIndex(t *testing.T) {
	repo := NewUserRepo(newTestDB(t), "testnet")
	k0, k1 := newNodePrivateKey(t), newNodePrivateKey(t)
	n0, n1 := nodeIdOf(t, k0), nodeIdOf(t, k1)
	_, err := repo.Create(domain.User{Id: "user", NodeId: n0, Username: "alice"})
	require.NoError(t, err)

	moved, err := repo.UpdateNodeId("user", n0, domain.User{NodeId: n1, NodeIdChanges: buildChain(t, "user", k0, k1)})
	require.NoError(t, err)
	require.Equal(t, n1, moved.NodeId)
	require.Equal(t, "alice", moved.Username, "only the node and the chain change")

	byNew, err := repo.GetByNodeID(n1)
	require.NoError(t, err)
	require.Equal(t, "user", byNew.Id)
	require.Len(t, byNew.NodeIdChanges, 1)
	_, err = repo.GetByNodeID(n0)
	require.ErrorIs(t, err, domain.ErrUserNotFound, "the old node no longer speaks for the user")
}

func TestUserRepoUpdateNodeIdRefusesAUserThatMovedMeanwhile(t *testing.T) {
	repo := NewUserRepo(newTestDB(t), "testnet")
	k0, k1 := newNodePrivateKey(t), newNodePrivateKey(t)
	_, err := repo.Create(domain.User{Id: "user", NodeId: nodeIdOf(t, k0)})
	require.NoError(t, err)

	_, err = repo.UpdateNodeId("user", nodeIdOf(t, k1), domain.User{NodeId: nodeIdOf(t, k1)})
	require.ErrorIs(t, err, domain.ErrConflict)
	stored, err := repo.Get("user")
	require.NoError(t, err)
	require.Equal(t, nodeIdOf(t, k0), stored.NodeId)
}

func TestUserRepoKeepsAFreezeAndNeverChangesTheNodeIdOnUpdate(t *testing.T) {
	repo := NewUserRepo(newTestDB(t), "testnet")
	k0, k1 := newNodePrivateKey(t), newNodePrivateKey(t)
	n0 := nodeIdOf(t, k0)
	_, err := repo.Create(domain.User{Id: "user", NodeId: n0, Username: "alice"})
	require.NoError(t, err)
	_, err = repo.UpdateNodeId("user", n0, domain.User{NodeId: n0, IsFrozen: true})
	require.NoError(t, err)

	_, err = repo.Update("user", domain.User{NodeId: nodeIdOf(t, k1), NodeIdChanges: buildChain(t, "user", k0, k1)})
	require.ErrorIs(t, err, ErrUserOfAnotherNode, "only UpdateNodeId moves a user")
	updated, err := repo.Update("user", domain.User{Username: "bob"})
	require.NoError(t, err)
	require.True(t, updated.IsFrozen)
	require.Equal(t, n0, updated.NodeId)
	require.Equal(t, "bob", updated.Username)
}

func TestUserRepoCreateKeepsNoNodeIdChangesAndNeverTrustsAFreeze(t *testing.T) {
	repo := NewUserRepo(newTestDB(t), "testnet")
	k0, k1 := newNodePrivateKey(t), newNodePrivateKey(t)
	_, err := repo.Create(domain.User{Id: "user", NodeId: nodeIdOf(t, k1), NodeIdChanges: buildChain(t, "user", k0, k1), IsFrozen: true})
	require.NoError(t, err)
	got, err := repo.Get("user")
	require.NoError(t, err)
	require.False(t, got.IsFrozen, "a peer can't freeze a user in this store")
	require.Empty(t, got.NodeIdChanges, "only a node that knew the user follows its NodeId changes")
}

func TestUserRepoSearchFindsAUserByAnOldNodeId(t *testing.T) {
	repo := NewUserRepo(newTestDB(t), "testnet")
	k0, k1 := newNodePrivateKey(t), newNodePrivateKey(t)
	n0, n1 := nodeIdOf(t, k0), nodeIdOf(t, k1)
	_, err := repo.Create(domain.User{Id: "user", NodeId: n0, Username: "alice"})
	require.NoError(t, err)
	_, err = repo.UpdateNodeId("user", n0, domain.User{NodeId: n1, NodeIdChanges: buildChain(t, "user", k0, k1)})
	require.NoError(t, err)

	for _, nodeId := range []string{n0, n1} {
		found, _, err := repo.Search(nodeId, nil, nil)
		require.NoError(t, err)
		require.Len(t, found, 1, "a restore with an old secret learns the user moved on")
		require.Equal(t, n1, found[0].NodeId)
	}
}

// conflictingTxn is a transaction somebody else has got ahead of.
type conflictingTxn struct{ local_store.WarpTransactioner }

func (conflictingTxn) Commit() error { return local_store.ErrConflict }

func TestCommitUser_ConflictIsToldInTheWordsOfTheDomain(t *testing.T) {
	require.ErrorIs(t, commitUser(conflictingTxn{}), domain.ErrConflict)
}
