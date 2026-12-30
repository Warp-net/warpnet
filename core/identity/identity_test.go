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
package identity

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"testing"
	"time"

	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/json"
	"github.com/stretchr/testify/require"
)

// seededNodeId and its CID form come from the key with an all-ones seed.
const (
	seededNodeId    = "12D3KooWK99VoVxNE7XzyBwXEzW7xhK7Gpv85r9F3V3fyKSUKPH5"
	seededNodeIdCID = "bafzaajaiaejcbcui4poxicprsx6vfwznhs5f24wkm4e36hmucin7g5eiag2a6324"
	secp256k1NodeId = "16Uiu2HAkzdQ5Y9SYT91K1ue5SxXwgmajXntfScGnLYeip5hHyWmT"
)

func newNodeKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	return key
}

func nodeIdOf(t *testing.T, key ed25519.PrivateKey) string {
	t.Helper()
	id, err := warpnet.IDFromPublicKey(key.Public().(ed25519.PublicKey))
	require.NoError(t, err)
	return id.String()
}

func signChain(t *testing.T, keys ...ed25519.PrivateKey) Chain {
	t.Helper()
	chain, err := Chain(nil).Extend("user", keys...)
	require.NoError(t, err)
	return chain
}

// sameNodeTwice signs a change that leaves the NodeId where it was.
func sameNodeTwice(t *testing.T, key ed25519.PrivateKey) []domain.NodeIdChange {
	t.Helper()
	chain, err := Chain(nil).Extend("user", key, key)
	require.NoError(t, err)
	return chain
}

func TestExtendSignsEveryKeyAfterTheChainsEnd(t *testing.T) {
	keys := []ed25519.PrivateKey{newNodeKey(t), newNodeKey(t), newNodeKey(t)}
	chain := signChain(t, keys[0], keys[1])

	extended, err := chain.Extend("user", keys...)
	require.NoError(t, err)
	require.Len(t, extended, 2, "only the keys after the one the chain ends on are signed")
	require.NoError(t, extended.Verify("user"))
	require.Equal(t, nodeIdOf(t, keys[2]), extended[1].To)

	same, err := extended.Extend("user", keys...)
	require.NoError(t, err)
	require.Equal(t, extended, same, "a chain that ends on the newest key stays as it is")

	_, err = extended.Extend("user", newNodeKey(t), newNodeKey(t))
	require.ErrorIs(t, err, ErrBadNodeIdChange, "the keys must reach the NodeId the chain ends on")

	nodeIds, err := ListNodeIds(keys...)
	require.NoError(t, err)
	require.Equal(t, []string{nodeIdOf(t, keys[0]), nodeIdOf(t, keys[1]), nodeIdOf(t, keys[2])}, nodeIds)
}

func TestSignedNodeIdChangesVerifyAndListEveryNode(t *testing.T) {
	keys := []ed25519.PrivateKey{newNodeKey(t), newNodeKey(t), newNodeKey(t), newNodeKey(t)}
	chain := signChain(t, keys...)
	require.NoError(t, Chain(chain).Verify("user"))
	for i, change := range chain {
		require.Equal(t, nodeIdOf(t, keys[i]), change.From)
		require.Equal(t, nodeIdOf(t, keys[i+1]), change.To)
		require.Equal(t, uint64(i+1), change.Seq)
	}
	require.Empty(t, chain[0].Prev)
	require.Equal(t, chain.hash(0), chain[1].Prev)
	require.NoError(t, Chain(nil).Verify("user"))

	ids := domain.User{Id: "user", NodeId: nodeIdOf(t, keys[3]), NodeIdChanges: chain}.ListNodeIds()
	require.Len(t, ids, 4)
	for i, key := range keys {
		require.Equal(t, nodeIdOf(t, key), ids[i])
	}
}

func TestNodeIdChangesSurviveAJSONRoundTrip(t *testing.T) {
	chain := signChain(t, newNodeKey(t), newNodeKey(t), newNodeKey(t))
	data, err := json.Marshal(domain.User{NodeIdChanges: chain})
	require.NoError(t, err)
	var back domain.User
	require.NoError(t, json.Unmarshal(data, &back))
	require.NoError(t, Chain(back.NodeIdChanges).Verify("user"), "nanoseconds and bytes must come back intact")
}

func TestBadNodeIdChangesAreRefused(t *testing.T) {
	k0 := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{1}, ed25519.SeedSize))
	k1, k2, intruder := newNodeKey(t), newNodeKey(t), newNodeKey(t)
	valid := []domain.NodeIdChange(signChain(t, k0, k1, k2))
	require.Equal(t, seededNodeId, valid[0].From)

	mutations := map[string]func(c []domain.NodeIdChange) []domain.NodeIdChange{
		"another user":        func(c []domain.NodeIdChange) []domain.NodeIdChange { c[0].UserId = "mallory"; return c },
		"another from":        func(c []domain.NodeIdChange) []domain.NodeIdChange { c[0].From = nodeIdOf(t, intruder); return c },
		"another to":          func(c []domain.NodeIdChange) []domain.NodeIdChange { c[1].To = nodeIdOf(t, intruder); return c },
		"a break":             func(c []domain.NodeIdChange) []domain.NodeIdChange { c[1].From = nodeIdOf(t, intruder); return c },
		"skipped seq":         func(c []domain.NodeIdChange) []domain.NodeIdChange { c[1].Seq = 3; return c },
		"zero seq":            func(c []domain.NodeIdChange) []domain.NodeIdChange { c[0].Seq = 0; return c },
		"wrong prev":          func(c []domain.NodeIdChange) []domain.NodeIdChange { c[1].Prev[0] ^= 1; return c },
		"prev on the first":   func(c []domain.NodeIdChange) []domain.NodeIdChange { c[0].Prev = []byte{1}; return c },
		"from signature":      func(c []domain.NodeIdChange) []domain.NodeIdChange { c[0].FromSig[0] ^= 1; return c },
		"to signature":        func(c []domain.NodeIdChange) []domain.NodeIdChange { c[1].ToSig[0] ^= 1; return c },
		"no to signature":     func(c []domain.NodeIdChange) []domain.NodeIdChange { c[1].ToSig = nil; return c },
		"the NodeId as a CID": func(c []domain.NodeIdChange) []domain.NodeIdChange { c[0].From = seededNodeIdCID; return c },
		"not a NodeId":        func(c []domain.NodeIdChange) []domain.NodeIdChange { c[0].From = "node"; return c },
		"a non-ed25519 key":   func(c []domain.NodeIdChange) []domain.NodeIdChange { c[0].From = secp256k1NodeId; return c },
		"swapped links":       func(c []domain.NodeIdChange) []domain.NodeIdChange { return []domain.NodeIdChange{c[1], c[0]} },
		"first link dropped":  func(c []domain.NodeIdChange) []domain.NodeIdChange { return c[1:] },
		"link repeated":       func(c []domain.NodeIdChange) []domain.NodeIdChange { return append(c, c[1]) },
		"same node twice":     func(c []domain.NodeIdChange) []domain.NodeIdChange { return sameNodeTwice(t, k0) },
		"a nanosecond later": func(c []domain.NodeIdChange) []domain.NodeIdChange {
			c[1].IssuedAt = c[1].IssuedAt.Add(time.Nanosecond)
			return c
		},
		"swapped signatures": func(c []domain.NodeIdChange) []domain.NodeIdChange {
			c[0].FromSig, c[0].ToSig = c[0].ToSig, c[0].FromSig
			return c
		},
		"signed by an intruder": func(c []domain.NodeIdChange) []domain.NodeIdChange {
			forged, err := Chain(nil).Extend("user", intruder, k1)
			require.NoError(t, err)
			forged[0].From = c[0].From
			c[0] = forged[0]
			return c
		},
	}
	for name, mutate := range mutations {
		t.Run(name, func(t *testing.T) {
			var copied []domain.NodeIdChange
			data, err := json.Marshal(valid)
			require.NoError(t, err)
			require.NoError(t, json.Unmarshal(data, &copied))
			require.ErrorIs(t, Chain(mutate(copied)).Verify("user"), ErrBadNodeIdChange)
		})
	}
	require.NoError(t, Chain(valid).Verify("user"), "the original stays valid")
}

func TestUpdateNodeIdOnlyThroughTheKnownNode(t *testing.T) {
	k0, k1, k2, kx, ky := newNodeKey(t), newNodeKey(t), newNodeKey(t), newNodeKey(t), newNodeKey(t)
	n0, n1, n2 := nodeIdOf(t, k0), nodeIdOf(t, k1), nodeIdOf(t, k2)
	toN2 := signChain(t, k0, k1, k2)
	toN1 := toN2[:1] // the same first link, as an older copy carries it

	stored := domain.User{Id: "user", NodeId: n0}
	followed, err := (&Identity{}).applyNodeIdChanges(stored, domain.User{NodeId: n1, NodeIdChanges: toN1})
	require.NoError(t, err)
	require.Equal(t, n1, followed.NodeId)
	require.Len(t, followed.NodeIdChanges, 1)

	_, err = (&Identity{}).applyNodeIdChanges(stored, domain.User{NodeId: nodeIdOf(t, ky), NodeIdChanges: signChain(t, kx, ky)})
	require.ErrorIs(t, err, ErrBadNodeIdChange, "a chain of one's own must not claim the user")

	_, err = (&Identity{}).applyNodeIdChanges(stored, domain.User{NodeId: n2, NodeIdChanges: toN1})
	require.ErrorIs(t, err, ErrBadNodeIdChange, "the chain must end at the claimed node")

	_, err = (&Identity{}).applyNodeIdChanges(stored, domain.User{NodeId: n1})
	require.ErrorIs(t, err, ErrUserOfAnotherNode, "no chain, no NodeId change")

	atN2 := domain.User{Id: "user", NodeId: n2, NodeIdChanges: toN2}
	_, err = (&Identity{}).applyNodeIdChanges(atN2, domain.User{NodeId: n1, NodeIdChanges: toN1})
	require.ErrorIs(t, err, ErrUserOfAnotherNode, "an older copy never brings an old NodeId back")

	kept, err := (&Identity{}).applyNodeIdChanges(atN2, domain.User{NodeId: n2})
	require.NoError(t, err)
	require.Len(t, kept.NodeIdChanges, 2, "an update without a chain keeps the stored one")

	stranger, err := (&Identity{}).applyNodeIdChanges(atN2, domain.User{NodeId: nodeIdOf(t, ky), NodeIdChanges: signChain(t, kx, ky)})
	require.ErrorIs(t, err, ErrBadNodeIdChange, "a chain of one's own keys is another history, not a fork")
	require.False(t, stranger.IsFrozen, "nobody freezes a user without a key the user had")

	fork := signChain(t, k0, newNodeKey(t))
	frozen, err := (&Identity{}).applyNodeIdChanges(domain.User{Id: "user", NodeId: n1, NodeIdChanges: toN1}, domain.User{NodeId: fork[0].To, NodeIdChanges: fork})
	require.ErrorIs(t, err, ErrNodeIdChangeConflict, "two NodeId changes left one NodeId")
	require.True(t, frozen.IsFrozen)
	require.Equal(t, n1, frozen.NodeId, "a frozen user stays where it was")

	_, err = (&Identity{}).applyNodeIdChanges(frozen, domain.User{NodeId: n2, NodeIdChanges: toN2})
	require.ErrorIs(t, err, ErrNodeIdChangeConflict, "a frozen user no longer changes its NodeId")
	_, err = (&Identity{}).applyNodeIdChanges(frozen, domain.User{NodeId: n1})
	require.NoError(t, err, "a frozen user still takes updates from the node it is on")

	caughtUp, err := (&Identity{}).applyNodeIdChanges(domain.User{Id: "user", NodeId: n0}, domain.User{NodeId: n2, NodeIdChanges: toN2})
	require.NoError(t, err, "a node that missed a step catches up along the chain")
	require.Equal(t, n2, caughtUp.NodeId)

	bound, err := (&Identity{}).applyNodeIdChanges(domain.User{Id: "user"}, domain.User{NodeId: n0})
	require.NoError(t, err)
	require.Equal(t, n0, bound.NodeId, "a user with no NodeId takes the first one")
}

type fakeUsers struct {
	stored domain.User
	saved  []domain.User
}

func (f *fakeUsers) Get(string) (domain.User, error) { return f.stored, nil }

func (f *fakeUsers) UpdateNodeId(_, oldNodeId string, user domain.User) (domain.User, error) {
	if oldNodeId != f.stored.NodeId {
		return f.stored, errors.New("moved meanwhile")
	}
	f.stored.NodeId, f.stored.NodeIdChanges, f.stored.IsFrozen = user.NodeId, user.NodeIdChanges, user.IsFrozen
	f.saved = append(f.saved, f.stored)
	return f.stored, nil
}

func TestUpdateNodeIdStoresOnlyWhatChanges(t *testing.T) {
	k0, k1 := newNodeKey(t), newNodeKey(t)
	n0, n1 := nodeIdOf(t, k0), nodeIdOf(t, k1)
	toN1 := signChain(t, k0, k1)

	users := &fakeUsers{stored: domain.User{Id: "user", NodeId: n0, Username: "alice"}}
	same, err := NewIdentity(users).UpdateNodeId(domain.User{Id: "user", NodeId: n0})
	require.NoError(t, err)
	require.Equal(t, n0, same.NodeId)
	require.Empty(t, users.saved, "a record from the same node changes nothing")

	moved, err := NewIdentity(users).UpdateNodeId(domain.User{Id: "user", NodeId: n1, NodeIdChanges: toN1})
	require.NoError(t, err)
	require.Equal(t, n1, moved.NodeId)
	require.Equal(t, "alice", moved.Username, "only the node and the chain change")
	require.Len(t, users.saved, 1)

	fork := signChain(t, k0, newNodeKey(t))
	frozen, err := NewIdentity(users).UpdateNodeId(domain.User{Id: "user", NodeId: fork[0].To, NodeIdChanges: fork})
	require.ErrorIs(t, err, ErrNodeIdChangeConflict)
	require.True(t, frozen.IsFrozen, "the freeze is stored")
	require.Equal(t, n1, frozen.NodeId)
	require.Len(t, users.saved, 2)

	_, err = NewIdentity(users).UpdateNodeId(domain.User{Id: "user", NodeId: n0})
	require.ErrorIs(t, err, ErrNodeIdChangeConflict, "a frozen user no longer changes its NodeId")
	require.Len(t, users.saved, 2, "a refused record stores nothing")
}

func TestUpdateNodeIdKeepsAChainThatArrivesOnTheSameNode(t *testing.T) {
	k0, k1 := newNodeKey(t), newNodeKey(t)
	n1 := nodeIdOf(t, k1)
	users := &fakeUsers{stored: domain.User{Id: "user", NodeId: n1}}

	kept, err := NewIdentity(users).UpdateNodeId(domain.User{Id: "user", NodeId: n1, NodeIdChanges: signChain(t, k0, k1)})
	require.NoError(t, err)
	require.Equal(t, n1, kept.NodeId)
	require.Len(t, kept.NodeIdChanges, 1, "a node that met the user after the change learns its old NodeIds")
	require.Len(t, users.saved, 1)
}

func TestMergeAgreedCopiesTrustsTheSignedCopy(t *testing.T) {
	k0, k1 := newNodeKey(t), newNodeKey(t)
	n0, n1 := nodeIdOf(t, k0), nodeIdOf(t, k1)
	toN1 := signChain(t, k0, k1)
	older, newer := time.Now().Add(-time.Hour), time.Now()

	signed := domain.User{Id: "user", NodeId: n1, NodeIdChanges: toN1, Username: "old name", UpdatedAt: &older}
	fresh := domain.User{Id: "user", NodeId: n1, Username: "alice", UpdatedAt: &newer}
	liar := domain.User{Id: "mallory", NodeId: n1, UpdatedAt: &newer}

	chosen, err := NewIdentity(nil).MergeAgreedCopies([]string{n1}, []domain.User{liar, fresh, signed})
	require.NoError(t, err, "a signed copy outweighs copies with no chain")
	require.Equal(t, "user", chosen.Id)
	require.Equal(t, "alice", chosen.Username, "the profile comes from the copy updated last")
	require.Len(t, chosen.NodeIdChanges, 1, "the chain comes from the longest copy")
	require.Equal(t, n1, chosen.NodeId)

	other := signChain(t, k0, k1)
	other[0].UserId = "mallory"
	_, err = NewIdentity(nil).MergeAgreedCopies([]string{n1}, []domain.User{signed, {Id: "mallory", NodeId: n1, NodeIdChanges: other}})
	require.NoError(t, err, "a chain that does not verify for its user is dropped")

	_, err = NewIdentity(nil).MergeAgreedCopies([]string{n0}, []domain.User{{Id: "user", NodeId: n0, NodeIdChanges: toN1}})
	require.ErrorIs(t, err, ErrUnknownNodeId, "a chain must end at the copy's NodeId")
}

func TestMergeAgreedCopiesNeedsCopiesWithNoChainToAgree(t *testing.T) {
	n0 := nodeIdOf(t, newNodeKey(t))

	chosen, err := NewIdentity(nil).MergeAgreedCopies([]string{n0}, []domain.User{{Id: "user", NodeId: n0}, {Id: "user", NodeId: n0}})
	require.NoError(t, err)
	require.Equal(t, "user", chosen.Id)

	_, err = NewIdentity(nil).MergeAgreedCopies([]string{n0}, []domain.User{{Id: "user", NodeId: n0}, {Id: "mallory", NodeId: n0}})
	require.ErrorIs(t, err, ErrUserConflict)

	_, err = NewIdentity(nil).MergeAgreedCopies([]string{n0}, []domain.User{{Id: "user", NodeId: nodeIdOf(t, newNodeKey(t))}})
	require.ErrorIs(t, err, ErrUnknownNodeId, "a copy on another NodeId says nothing")
	_, err = NewIdentity(nil).MergeAgreedCopies([]string{n0}, nil)
	require.ErrorIs(t, err, ErrUnknownNodeId)
}

func TestMergeAgreedCopiesRefusesAnOldNodeId(t *testing.T) {
	k0, k1, k2 := newNodeKey(t), newNodeKey(t), newNodeKey(t)
	n0, n1, n2 := nodeIdOf(t, k0), nodeIdOf(t, k1), nodeIdOf(t, k2)
	toN2 := signChain(t, k0, k1, k2)

	_, err := NewIdentity(nil).MergeAgreedCopies([]string{n1}, []domain.User{{Id: "user", NodeId: n1}, {Id: "user", NodeId: n2, NodeIdChanges: toN2}})
	require.ErrorIs(t, err, ErrOldNodeId, "a chain that goes on from our NodeId means we are an old one")

	frozen, err := NewIdentity(nil).MergeAgreedCopies([]string{n0, n2}, []domain.User{{Id: "user", NodeId: n2, NodeIdChanges: toN2, IsFrozen: true}})
	require.NoError(t, err, "a NodeId of ours earlier in the chain is fine when the chain ends at ours")
	require.True(t, frozen.IsFrozen)
}
