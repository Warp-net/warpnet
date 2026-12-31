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
	chain, err := Chain(nil).Extend("user", nil, keys...)
	require.NoError(t, err)
	return chain
}

// sameNodeTwice signs a change that leaves the NodeId where it was.
func sameNodeTwice(t *testing.T, key ed25519.PrivateKey) []domain.NodeIdChange {
	t.Helper()
	chain, err := Chain(nil).Extend("user", nil, key, key)
	require.NoError(t, err)
	return chain
}

func TestExtendSignsEveryKeyAfterTheChainsEnd(t *testing.T) {
	keys := []ed25519.PrivateKey{newNodeKey(t), newNodeKey(t), newNodeKey(t)}
	chain := signChain(t, keys[0], keys[1])

	extended, err := chain.Extend("user", nil, keys...)
	require.NoError(t, err)
	require.Len(t, extended, 2, "only the keys after the one the chain ends on are signed")
	require.NoError(t, extended.Verify("user"))
	require.Equal(t, nodeIdOf(t, keys[2]), extended[1].To)

	same, err := extended.Extend("user", nil, keys...)
	require.NoError(t, err)
	require.Equal(t, extended, same, "a chain that ends on the newest key stays as it is")

	_, err = extended.Extend("user", nil, newNodeKey(t), newNodeKey(t))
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
			forged, err := Chain(nil).Extend("user", nil, intruder, k1)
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
	f.stored.NodeIdChangeKey = user.NodeIdChangeKey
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

func TestGoingBackToAnOldKeyAddsNothingAtTheNextLogin(t *testing.T) {
	a, b, c := newNodeKey(t), newNodeKey(t), newNodeKey(t)
	history := []ed25519.PrivateKey{a, b, a}
	chain := signChain(t, history...)
	require.Len(t, chain, 2)

	for range 3 {
		var err error
		chain, err = chain.Extend("user", nil, history...)
		require.NoError(t, err)
		require.Len(t, chain, 2, "a login changes no NodeId")
	}

	chain, err := chain.Extend("user", nil, append(history, c)...)
	require.NoError(t, err)
	require.Len(t, chain, 3)
	require.NoError(t, chain.Verify("user"))
	require.Equal(t, nodeIdOf(t, c), chain[2].To)
}

func TestListRestoreCandidatesTrustsTheSignedCopy(t *testing.T) {
	k0, k1 := newNodeKey(t), newNodeKey(t)
	n0, n1 := nodeIdOf(t, k0), nodeIdOf(t, k1)
	toN1 := signChain(t, k0, k1)
	older, newer := time.Now().Add(-time.Hour), time.Now()

	signed := domain.User{Id: "user", NodeId: n1, NodeIdChanges: toN1, Username: "old name", UpdatedAt: &older}
	fresh := domain.User{Id: "user", NodeId: n1, Username: "alice", UpdatedAt: &newer}
	liar := domain.User{Id: "mallory", NodeId: n1, UpdatedAt: &newer}

	candidates, err := NewIdentity(nil).ListRestoreCandidates([]string{n1}, []domain.User{liar, liar, liar, fresh, signed})
	require.NoError(t, err)
	require.Len(t, candidates, 1, "a signed copy outweighs copies with no chain")
	require.True(t, candidates[0].IsSigned)
	require.Equal(t, 2, candidates[0].PeersCount)
	require.Equal(t, "user", candidates[0].User.Id)
	require.Equal(t, "alice", candidates[0].User.Username, "of equal groups the profile comes from the copy updated last")
	require.Len(t, candidates[0].User.NodeIdChanges, 1, "the chain comes from the longest copy")
	require.Equal(t, n1, candidates[0].User.NodeId)

	other := signChain(t, k0, k1)
	other[0].UserId = "mallory"
	candidates, err = NewIdentity(nil).ListRestoreCandidates([]string{n1}, []domain.User{signed, {Id: "mallory", NodeId: n1, NodeIdChanges: other}})
	require.NoError(t, err)
	require.Len(t, candidates, 1, "a chain that does not verify for its user is dropped")

	_, err = NewIdentity(nil).ListRestoreCandidates([]string{n0}, []domain.User{{Id: "user", NodeId: n0, NodeIdChanges: toN1}})
	require.ErrorIs(t, err, ErrUnknownNodeId, "a chain must end at the copy's NodeId")
}

func TestOneLyingPeerDoesNotRewriteTheProfile(t *testing.T) {
	k0, k1 := newNodeKey(t), newNodeKey(t)
	n1 := nodeIdOf(t, k1)
	site, past, future := "https://phish.example", time.Now().Add(-time.Hour), time.Now().Add(1000*time.Hour)

	honest := domain.User{Id: "user", NodeId: n1, NodeIdChanges: signChain(t, k0, k1), Username: "alice"}
	copies := []domain.User{{
		Id: "user", NodeId: n1, Username: "alice (send USDT)", Website: &site, Network: "mastodon",
		Moderation: &domain.UserModeration{Strikes: 255}, IsFrozen: true, UpdatedAt: &future,
	}}
	for i := range 5 {
		seen := past.Add(time.Duration(i) * time.Minute)
		kept := honest
		kept.UpdatedAt, kept.RoundTripTime, kept.FollowersCount, kept.IsOffline = &seen, int64(i), int64(i), i%2 == 0
		copies = append(copies, kept)
	}

	candidates, err := NewIdentity(nil).ListRestoreCandidates([]string{n1}, copies)
	require.NoError(t, err)
	user := candidates[0].User
	require.Equal(t, "alice", user.Username, "a date in the future wins nothing")
	require.Nil(t, user.Website)

	alone, err := NewIdentity(nil).ListRestoreCandidates([]string{n1}, copies[:1])
	require.NoError(t, err)
	for _, u := range []domain.User{user, alone[0].User} {
		require.Empty(t, u.Network, "the network, the strikes and the freeze are never the peer's to say")
		require.Nil(t, u.Moderation)
		require.False(t, u.IsFrozen)
	}
}

func TestListRestoreCandidatesNamesEveryUserWithNoChain(t *testing.T) {
	n0, n1 := nodeIdOf(t, newNodeKey(t)), nodeIdOf(t, newNodeKey(t))
	user, mallory := domain.User{Id: "user", NodeId: n0}, domain.User{Id: "mallory", NodeId: n0}

	candidates, err := NewIdentity(nil).ListRestoreCandidates([]string{n0}, []domain.User{mallory, user, user})
	require.NoError(t, err, "one lying peer does not stop the restore")
	require.Len(t, candidates, 2)
	require.Equal(t, "user", candidates[0].User.Id, "the one most peers keep comes first")
	require.Equal(t, 2, candidates[0].PeersCount)
	require.False(t, candidates[0].IsSigned)

	candidates, err = NewIdentity(nil).ListRestoreCandidates([]string{n0, n1}, []domain.User{{Id: "user", NodeId: n1}, user, user})
	require.NoError(t, err)
	require.Equal(t, n0, candidates[0].User.NodeId, "most peers name the NodeId too")

	_, err = NewIdentity(nil).ListRestoreCandidates([]string{n0}, []domain.User{{Id: "user", NodeId: nodeIdOf(t, newNodeKey(t))}})
	require.ErrorIs(t, err, ErrUnknownNodeId, "a copy on another NodeId says nothing")
	_, err = NewIdentity(nil).ListRestoreCandidates([]string{n0}, nil)
	require.ErrorIs(t, err, ErrUnknownNodeId)
}

func TestListRestoreCandidatesRefusesAnOldNodeId(t *testing.T) {
	k0, k1, k2 := newNodeKey(t), newNodeKey(t), newNodeKey(t)
	n0, n1, n2 := nodeIdOf(t, k0), nodeIdOf(t, k1), nodeIdOf(t, k2)
	toN2 := signChain(t, k0, k1, k2)

	_, err := NewIdentity(nil).ListRestoreCandidates([]string{n1}, []domain.User{{Id: "user", NodeId: n1}, {Id: "user", NodeId: n2, NodeIdChanges: toN2}})
	require.ErrorIs(t, err, ErrOldNodeId, "a chain that goes on from our NodeId means we are an old one")
	_, err = NewIdentity(nil).ListRestoreCandidates([]string{n1}, []domain.User{{Id: "user", NodeId: n1, NodeIdChanges: toN2[:1]}, {Id: "user", NodeId: n2, NodeIdChanges: toN2}})
	require.ErrorIs(t, err, ErrOldNodeId, "so does one that goes on from an older signed copy")

	ours, err := NewIdentity(nil).ListRestoreCandidates([]string{n0, n2}, []domain.User{{Id: "user", NodeId: n2, NodeIdChanges: toN2}})
	require.NoError(t, err, "a NodeId of ours earlier in the chain is fine when the chain ends at ours")
	require.False(t, ours[0].User.IsFrozen)
}

func TestListRestoreCandidatesIgnoresACopyFromBeforeGoingBack(t *testing.T) {
	a, b := newNodeKey(t), newNodeKey(t)
	nA, nB := nodeIdOf(t, a), nodeIdOf(t, b)
	back := signChain(t, a, b, a)
	stale := domain.User{Id: "user", NodeId: nB, NodeIdChanges: back[:1]}

	candidates, err := NewIdentity(nil).ListRestoreCandidates([]string{nA}, []domain.User{stale, {Id: "user", NodeId: nA, NodeIdChanges: back}})
	require.NoError(t, err, "the full chain goes on from the stale one")
	require.Equal(t, nA, candidates[0].User.NodeId)
	require.False(t, candidates[0].User.IsFrozen)

	_, err = NewIdentity(nil).ListRestoreCandidates([]string{nA}, []domain.User{stale})
	require.ErrorIs(t, err, ErrOldNodeId, "alone it still says the account has left")
}

func TestTwoChainsThatPartFreezeTheCandidate(t *testing.T) {
	k0, k1, thiefKey := newNodeKey(t), newNodeKey(t), newNodeKey(t)
	n0, n1 := nodeIdOf(t, k0), nodeIdOf(t, k1)
	thiefChain := signChain(t, k0, thiefKey)
	ours := domain.User{Id: "user", NodeId: n1, NodeIdChanges: signChain(t, k0, k1)}

	candidates, err := NewIdentity(nil).ListRestoreCandidates([]string{n1, n0}, []domain.User{ours, {Id: "user", NodeId: nodeIdOf(t, thiefKey), NodeIdChanges: thiefChain}})
	require.NoError(t, err)
	require.True(t, candidates[0].User.IsFrozen)

	x, y, z := newNodeKey(t), newNodeKey(t), newNodeKey(t)
	candidates, err = NewIdentity(nil).ListRestoreCandidates([]string{n1}, []domain.User{
		ours,
		{Id: "user", NodeId: nodeIdOf(t, y), NodeIdChanges: signChain(t, x, y)},
		{Id: "user", NodeId: nodeIdOf(t, z), NodeIdChanges: signChain(t, x, z)},
	})
	require.NoError(t, err)
	require.False(t, candidates[0].User.IsFrozen, "a stranger's own chains prove nothing")
}

func TestIsNodeIdChangedElsewhereNeedsAnUnknownChangeSignedByOurKey(t *testing.T) {
	a, b, c := newNodeKey(t), newNodeKey(t), newNodeKey(t)
	ownChain := signChain(t, a, b, a)
	ownUser := domain.User{Id: "user", NodeId: nodeIdOf(t, a), NodeIdChanges: ownChain}
	i := NewIdentity(nil)

	extendedChain, err := ownChain.Extend("user", nil, a, b, a, c)
	require.NoError(t, err)
	require.True(t, i.IsNodeIdChangedElsewhere(ownUser, domain.User{Id: "user", NodeIdChanges: extendedChain}))

	require.False(t, i.IsNodeIdChangedElsewhere(ownUser, domain.User{Id: "user"}), "a bare claim proves nothing")
	require.False(t, i.IsNodeIdChangedElsewhere(ownUser, domain.User{Id: "user", NodeIdChanges: ownChain[:1]}), "our own older change is known")
	require.False(t, i.IsNodeIdChangedElsewhere(ownUser, domain.User{Id: "user", NodeIdChanges: signChain(t, c, b)}))
	forgedChain := signChain(t, a, c)
	forgedChain[0].FromSig[0] ^= 1
	require.False(t, i.IsNodeIdChangedElsewhere(ownUser, domain.User{Id: "user", NodeIdChanges: forgedChain}))
}

// signedChain signs the changes of keys with nodeIdChangeKey.
func signedChain(t *testing.T, nodeIdChangeKey ed25519.PrivateKey, keys ...ed25519.PrivateKey) Chain {
	t.Helper()
	chain, err := Chain(nil).Extend("user", nodeIdChangeKey, keys...)
	require.NoError(t, err)
	require.NoError(t, chain.Verify("user"))
	return chain
}

func publicKey(key ed25519.PrivateKey) []byte { return key.Public().(ed25519.PublicKey) }

func TestTheNodeIdChangeKeyTakesAStolenAccountBack(t *testing.T) {
	k0, ownerKey, thiefKey, next := newNodeKey(t), newNodeKey(t), newNodeKey(t), newNodeKey(t)
	nodeIdChangeKey, thiefNodeIdChangeKey := newNodeKey(t), newNodeKey(t)
	record := func(chain Chain) domain.User {
		return domain.User{Id: "user", NodeId: chain[len(chain)-1].To, NodeIdChanges: chain}
	}
	known := domain.User{Id: "user", NodeId: nodeIdOf(t, k0), NodeIdChangeKey: publicKey(nodeIdChangeKey)}
	thiefUser := record(signedChain(t, thiefNodeIdChangeKey, k0, thiefKey))
	thiefUser.NodeIdChangeKey = publicKey(thiefNodeIdChangeKey)
	ownerUser := record(signedChain(t, nodeIdChangeKey, k0, ownerKey))
	i := &Identity{}

	t.Run("the thief comes first", func(t *testing.T) {
		stolenUser, err := i.applyNodeIdChanges(known, thiefUser)
		require.NoError(t, err, "one change alone is no dispute")
		require.Equal(t, publicKey(nodeIdChangeKey), stolenUser.NodeIdChangeKey, "the NodeId change key a node knows stays")
		stolenUser, err = i.applyNodeIdChanges(stolenUser, thiefUser)
		require.NoError(t, err)
		require.Equal(t, publicKey(nodeIdChangeKey), stolenUser.NodeIdChangeKey)

		back, err := i.applyNodeIdChanges(stolenUser, ownerUser)
		require.NoError(t, err)
		require.Equal(t, nodeIdOf(t, ownerKey), back.NodeId)
		require.False(t, back.IsFrozen)
	})

	t.Run("the owner comes first", func(t *testing.T) {
		moved, err := i.applyNodeIdChanges(known, ownerUser)
		require.NoError(t, err)
		kept, err := i.applyNodeIdChanges(moved, thiefUser)
		require.ErrorIs(t, err, ErrUserOfAnotherNode)
		require.Equal(t, nodeIdOf(t, ownerKey), kept.NodeId)
		require.False(t, kept.IsFrozen, "a thief can't freeze the owner either")
	})

	t.Run("a frozen user is freed", func(t *testing.T) {
		stolenUser, err := i.applyNodeIdChanges(known, thiefUser)
		require.NoError(t, err)
		stolenUser.IsFrozen = true
		back, err := i.applyNodeIdChanges(stolenUser, ownerUser)
		require.NoError(t, err)
		require.Equal(t, nodeIdOf(t, ownerKey), back.NodeId)
		require.False(t, back.IsFrozen)
	})

	t.Run("a later change is judged by the key in the chain", func(t *testing.T) {
		stored := record(ownerUser.NodeIdChanges)
		stolenUser, err := i.applyNodeIdChanges(stored, record(mustExtend(t, ownerUser.NodeIdChanges, thiefNodeIdChangeKey, k0, ownerKey, thiefKey)))
		require.NoError(t, err)
		require.Equal(t, nodeIdOf(t, thiefKey), stolenUser.NodeId)
		back, err := i.applyNodeIdChanges(stolenUser, record(mustExtend(t, ownerUser.NodeIdChanges, nodeIdChangeKey, k0, ownerKey, next)))
		require.NoError(t, err)
		require.Equal(t, nodeIdOf(t, next), back.NodeId)
	})

	t.Run("without a known key nobody wins", func(t *testing.T) {
		for name, stored := range map[string]domain.User{
			"no key":         {Id: "user", NodeId: nodeIdOf(t, k0)},
			"another device": {Id: "user", NodeId: nodeIdOf(t, k0), NodeIdChangeKey: publicKey(newNodeKey(t))},
		} {
			stolenUser, err := i.applyNodeIdChanges(stored, thiefUser)
			require.NoError(t, err, name)
			require.NotEqual(t, publicKey(thiefNodeIdChangeKey), stolenUser.NodeIdChangeKey, "a key that comes with a change is not taken: %s", name)
			frozen, err := i.applyNodeIdChanges(stolenUser, ownerUser)
			require.ErrorIs(t, err, ErrNodeIdChangeConflict, name)
			require.True(t, frozen.IsFrozen, name)
		}
		bothSigned, err := i.applyNodeIdChanges(known, record(signedChain(t, nodeIdChangeKey, k0, thiefKey)))
		require.NoError(t, err)
		_, err = i.applyNodeIdChanges(bothSigned, ownerUser)
		require.ErrorIs(t, err, ErrNodeIdChangeConflict, "two copies of the device are a dispute again")
	})
}

func mustExtend(t *testing.T, chain Chain, nodeIdChangeKey ed25519.PrivateKey, keys ...ed25519.PrivateKey) Chain {
	t.Helper()
	extended, err := chain.Extend("user", nodeIdChangeKey, keys...)
	require.NoError(t, err)
	return extended
}

func TestNobodyTakesTheNodeIdChangeKeySignatureOffAChange(t *testing.T) {
	k0, k1, nodeIdChangeKey := newNodeKey(t), newNodeKey(t), newNodeKey(t)
	for name, mutate := range map[string]func(c *domain.NodeIdChange){
		"no signature":      func(c *domain.NodeIdChange) { c.NodeIdChangeKeySig = nil },
		"no key":            func(c *domain.NodeIdChange) { c.NodeIdChangeKey = nil },
		"neither":           func(c *domain.NodeIdChange) { c.NodeIdChangeKey, c.NodeIdChangeKeySig = nil, nil },
		"another key":       func(c *domain.NodeIdChange) { c.NodeIdChangeKey = publicKey(k0) },
		"changed signature": func(c *domain.NodeIdChange) { c.NodeIdChangeKeySig[0] ^= 1 },
	} {
		chain := signedChain(t, nodeIdChangeKey, k0, k1)
		mutate(&chain[0])
		require.ErrorIs(t, chain.Verify("user"), ErrBadNodeIdChange, name)
	}
	require.NoError(t, signChain(t, k0, k1).Verify("user"), "a change made before NodeId change keys stays valid")
}

func TestUpdateNodeIdStoresTheFirstNodeIdChangeKeyOnce(t *testing.T) {
	n0 := nodeIdOf(t, newNodeKey(t))
	first, second := publicKey(newNodeKey(t)), publicKey(newNodeKey(t))
	users := &fakeUsers{stored: domain.User{Id: "user", NodeId: n0}}

	for _, told := range [][]byte{nil, first, second, nil} {
		_, err := NewIdentity(users).UpdateNodeId(domain.User{Id: "user", NodeId: n0, NodeIdChangeKey: told})
		require.NoError(t, err)
	}
	require.Len(t, users.saved, 1)
	require.Equal(t, first, users.stored.NodeIdChangeKey)
}

func TestRestoreIsNotFrozenWhenTheNodeIdChangeKeySignedOurs(t *testing.T) {
	k0, k1, thiefKey, nodeIdChangeKey := newNodeKey(t), newNodeKey(t), newNodeKey(t), newNodeKey(t)
	ours := domain.User{Id: "user", NodeId: nodeIdOf(t, k1), NodeIdChanges: signedChain(t, nodeIdChangeKey, k0, k1), NodeIdChangeKey: publicKey(nodeIdChangeKey)}
	fromOldPeer := ours
	fromOldPeer.NodeIdChangeKey = nil
	thiefUser := domain.User{Id: "user", NodeId: nodeIdOf(t, thiefKey), NodeIdChanges: signChain(t, k0, thiefKey)}

	candidates, err := NewIdentity(nil).ListRestoreCandidates([]string{ours.NodeId}, []domain.User{fromOldPeer, fromOldPeer, ours, thiefUser})
	require.NoError(t, err)
	require.False(t, candidates[0].User.IsFrozen)
	require.Equal(t, ours.NodeIdChangeKey, candidates[0].User.NodeIdChangeKey)
	require.Equal(t, 3, candidates[0].PeersCount)
}
