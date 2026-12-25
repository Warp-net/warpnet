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

	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/json"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/stretchr/testify/require"
)

func newNodeKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	return key
}

// buildChain moves userId through the nodes of keys, one move per step.
func buildChain(t *testing.T, userId string, keys ...ed25519.PrivateKey) []domain.NodeMove {
	t.Helper()
	var chain []domain.NodeMove
	for i := 1; i < len(keys); i++ {
		h, err := newMove(userId, chain, keys[i-1], keys[i])
		require.NoError(t, err)
		chain = append(chain, h)
	}
	return chain
}

func TestMoveChainVerifiesAndListsEveryNode(t *testing.T) {
	keys := []ed25519.PrivateKey{newNodeKey(t), newNodeKey(t), newNodeKey(t), newNodeKey(t)}
	chain := buildChain(t, "user", keys...)
	require.NoError(t, verifyMoves("user", chain))

	u := domain.User{Id: "user", NodeId: nodeIdOf(t, keys[3]), Moves: chain}
	ids := u.ListNodeIds()
	require.Len(t, ids, 4)
	for i, key := range keys {
		require.Equal(t, nodeIdOf(t, key), ids[i])
	}
	require.Equal(t, []string{"solo"}, domain.User{NodeId: "solo"}.ListNodeIds())
}

func TestMoveChainSurvivesAJSONRoundTrip(t *testing.T) {
	chain := buildChain(t, "user", newNodeKey(t), newNodeKey(t), newNodeKey(t))
	data, err := json.Marshal(domain.User{Moves: chain})
	require.NoError(t, err)
	var back domain.User
	require.NoError(t, json.Unmarshal(data, &back))
	require.NoError(t, verifyMoves("user", back.Moves), "nanoseconds and bytes must come back intact")
}

func TestTamperedMovesAreRefused(t *testing.T) {
	k0, k1, k2, intruder := newNodeKey(t), newNodeKey(t), newNodeKey(t), newNodeKey(t)
	valid := buildChain(t, "user", k0, k1, k2)
	cid := peer.ToCid(warpnet.FromStringToPeerID(valid[0].From)).String()

	mutations := map[string]func(c []domain.NodeMove) []domain.NodeMove{
		"another user":      func(c []domain.NodeMove) []domain.NodeMove { c[0].UserId = "mallory"; return c },
		"another from":      func(c []domain.NodeMove) []domain.NodeMove { c[0].From = nodeIdOf(t, intruder); return c },
		"another to":        func(c []domain.NodeMove) []domain.NodeMove { c[1].To = nodeIdOf(t, intruder); return c },
		"skipped seq":       func(c []domain.NodeMove) []domain.NodeMove { c[1].Seq = 3; return c },
		"zero seq":          func(c []domain.NodeMove) []domain.NodeMove { c[0].Seq = 0; return c },
		"wrong prev":        func(c []domain.NodeMove) []domain.NodeMove { c[1].Prev[0] ^= 1; return c },
		"prev on the first": func(c []domain.NodeMove) []domain.NodeMove { c[0].Prev = []byte{1}; return c },
		"a nanosecond later": func(c []domain.NodeMove) []domain.NodeMove {
			c[0].IssuedAt = c[0].IssuedAt.Add(time.Nanosecond)
			return c
		},
		"from signature":     func(c []domain.NodeMove) []domain.NodeMove { c[0].FromSig[0] ^= 1; return c },
		"to signature":       func(c []domain.NodeMove) []domain.NodeMove { c[1].ToSig[0] ^= 1; return c },
		"no to signature":    func(c []domain.NodeMove) []domain.NodeMove { c[0].ToSig = nil; return c },
		"swapped links":      func(c []domain.NodeMove) []domain.NodeMove { return []domain.NodeMove{c[1], c[0]} },
		"first link dropped": func(c []domain.NodeMove) []domain.NodeMove { return c[1:] },
		"link repeated":      func(c []domain.NodeMove) []domain.NodeMove { return append(c, c[1]) },
		"not a node id":      func(c []domain.NodeMove) []domain.NodeMove { c[0].From = "not-a-node"; return c },
		"same node twice": func(c []domain.NodeMove) []domain.NodeMove {
			h, err := newMove("user", nil, k0, k0)
			require.NoError(t, err)
			return []domain.NodeMove{h}
		},
		"node id written as a CID": func(c []domain.NodeMove) []domain.NodeMove { c[0].From = cid; return c },
		"signed by an intruder": func(c []domain.NodeMove) []domain.NodeMove {
			forged, err := newMove("user", nil, intruder, k1)
			require.NoError(t, err)
			forged.From = c[0].From // claims k0's node, signed with the intruder's key
			c[0] = forged
			return c
		},
	}
	for name, mutate := range mutations {
		t.Run(name, func(t *testing.T) {
			var copied []domain.NodeMove
			data, err := json.Marshal(valid)
			require.NoError(t, err)
			require.NoError(t, json.Unmarshal(data, &copied))
			require.ErrorIs(t, verifyMoves("user", mutate(copied)), ErrBadMove)
		})
	}
	require.NoError(t, verifyMoves("user", valid), "the original stays valid")
}

func TestAcceptMovesFollowsOnlyChainsThroughTheKnownNode(t *testing.T) {
	k0, k1, k2, kx, ky := newNodeKey(t), newNodeKey(t), newNodeKey(t), newNodeKey(t), newNodeKey(t)
	n0, n1, n2 := nodeIdOf(t, k0), nodeIdOf(t, k1), nodeIdOf(t, k2)
	toN2 := buildChain(t, "user", k0, k1, k2)
	toN1 := toN2[:1] // the same first link, as an older copy carries it

	stored := domain.User{Id: "user", NodeId: n0}
	chain, err := acceptMoves(stored, domain.User{NodeId: n1, Moves: toN1})
	require.NoError(t, err)
	require.Len(t, chain, 1)

	_, err = acceptMoves(stored, domain.User{NodeId: nodeIdOf(t, ky), Moves: buildChain(t, "user", kx, ky)})
	require.ErrorIs(t, err, ErrBadMove, "a chain of one's own must not claim the user")

	_, err = acceptMoves(stored, domain.User{NodeId: n2, Moves: toN1})
	require.ErrorIs(t, err, ErrBadMove, "the chain must end at the claimed node")

	_, err = acceptMoves(stored, domain.User{NodeId: n1})
	require.ErrorIs(t, err, ErrUserOfAnotherNode, "no chain, no move")

	atN2 := domain.User{Id: "user", NodeId: n2, Moves: toN2}
	_, err = acceptMoves(atN2, domain.User{NodeId: n1, Moves: toN1})
	require.ErrorIs(t, err, ErrUserOfAnotherNode, "an older copy never moves the user back")

	kept, err := acceptMoves(atN2, domain.User{NodeId: n2})
	require.NoError(t, err)
	require.Len(t, kept, 2, "an update without a chain keeps the stored one")

	fork := buildChain(t, "user", k0, newNodeKey(t))
	_, err = acceptMoves(domain.User{Id: "user", NodeId: n1, Moves: toN1}, domain.User{NodeId: fork[0].To, Moves: fork})
	require.ErrorIs(t, err, ErrMoveConflict, "two moves left one node")

	frozen := domain.User{Id: "user", NodeId: n1, Moves: toN1, IsFrozen: true}
	_, err = acceptMoves(frozen, domain.User{NodeId: n2, Moves: toN2})
	require.ErrorIs(t, err, ErrMoveConflict, "a frozen user stays where it is")

	_, err = acceptMoves(domain.User{Id: "user", NodeId: n0}, domain.User{NodeId: n2, Moves: toN2})
	require.NoError(t, err, "a node that missed a step catches up along the chain")
}

func TestUserRepoFollowsAMoveAndReindexesTheNode(t *testing.T) {
	repo := NewUserRepo(newTestDB(t))
	k0, k1 := newNodeKey(t), newNodeKey(t)
	_, err := repo.Create(domain.User{Id: "user", NodeId: nodeIdOf(t, k0), Username: "alice"})
	require.NoError(t, err)

	moved, err := repo.Update("user", domain.User{NodeId: nodeIdOf(t, k1), Moves: buildChain(t, "user", k0, k1)})
	require.NoError(t, err)
	require.Equal(t, nodeIdOf(t, k1), moved.NodeId)

	byNew, err := repo.GetByNodeID(nodeIdOf(t, k1))
	require.NoError(t, err)
	require.Equal(t, "user", byNew.Id)
	require.Len(t, byNew.Moves, 1)
	_, err = repo.GetByNodeID(nodeIdOf(t, k0))
	require.ErrorIs(t, err, ErrUserNotFound, "the old node no longer speaks for the user")
}

func TestUserRepoFreezesAUserWhenTwoMovesRace(t *testing.T) {
	repo := NewUserRepo(newTestDB(t))
	k0, owner, thief := newNodeKey(t), newNodeKey(t), newNodeKey(t)
	_, err := repo.Create(domain.User{Id: "user", NodeId: nodeIdOf(t, k0), Username: "alice"})
	require.NoError(t, err)
	_, err = repo.Update("user", domain.User{NodeId: nodeIdOf(t, owner), Moves: buildChain(t, "user", k0, owner)})
	require.NoError(t, err)

	_, err = repo.Update("user", domain.User{
		NodeId: nodeIdOf(t, thief), Moves: buildChain(t, "user", k0, thief), Username: "mallory",
	})
	require.ErrorIs(t, err, ErrMoveConflict)

	got, err := repo.Get("user")
	require.NoError(t, err)
	require.True(t, got.IsFrozen)
	require.Equal(t, nodeIdOf(t, owner), got.NodeId, "the binding stays where it was")
	require.Equal(t, "alice", got.Username, "nothing from the racing update is applied")

	_, err = repo.Update("user", domain.User{
		NodeId: nodeIdOf(t, newNodeKey(t)), Moves: buildChain(t, "user", k0, owner, newNodeKey(t)),
	})
	require.Error(t, err, "a frozen user never moves again")
	got, err = repo.Get("user")
	require.NoError(t, err)
	require.Equal(t, nodeIdOf(t, owner), got.NodeId)
}

func TestUserRepoRefusesAForgedClaim(t *testing.T) {
	repo := NewUserRepo(newTestDB(t))
	k0, kx, ky := newNodeKey(t), newNodeKey(t), newNodeKey(t)
	_, err := repo.Create(domain.User{Id: "user", NodeId: nodeIdOf(t, k0)})
	require.NoError(t, err)

	_, err = repo.Update("user", domain.User{NodeId: nodeIdOf(t, ky), Moves: buildChain(t, "user", kx, ky)})
	require.ErrorIs(t, err, ErrBadMove)
	_, err = repo.Update("user", domain.User{NodeId: nodeIdOf(t, ky)})
	require.ErrorIs(t, err, ErrUserOfAnotherNode)

	got, err := repo.Get("user")
	require.NoError(t, err)
	require.Equal(t, nodeIdOf(t, k0), got.NodeId)
}

func TestUserRepoCreateChecksTheChainAndNeverTrustsAFreeze(t *testing.T) {
	repo := NewUserRepo(newTestDB(t))
	k0, k1 := newNodeKey(t), newNodeKey(t)
	chain := buildChain(t, "user", k0, k1)

	broken := buildChain(t, "user", k0, k1)
	broken[0].ToSig[0] ^= 1
	_, err := repo.Create(domain.User{Id: "user", NodeId: nodeIdOf(t, k1), Moves: broken})
	require.ErrorIs(t, err, ErrBadMove)

	_, err = repo.Create(domain.User{Id: "user", NodeId: nodeIdOf(t, k1), Moves: chain, IsFrozen: true})
	require.NoError(t, err)
	got, err := repo.Get("user")
	require.NoError(t, err)
	require.False(t, got.IsFrozen, "a peer can't freeze a user in this store")
	require.Len(t, got.Moves, 1)
}
