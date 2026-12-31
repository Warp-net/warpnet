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

package identity

import (
	"bytes"
	"cmp"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/json"
)

const (
	nodeIdChangeContext = "warpnet/node-id-change/v1"
	cancelContext       = "warpnet/node-id-cancel/v1"
)

const (
	ErrBadNodeIdChange      = warpnet.WarpError("the NodeId changes do not verify")
	ErrNodeIdChangeConflict = warpnet.WarpError("two NodeId changes left one NodeId: the user is frozen")
	ErrUserOfAnotherNode    = warpnet.WarpError("user is bound to another node")
	ErrUnknownNodeId        = warpnet.WarpError("no peer knows a user on this NodeId")
	ErrOldNodeId            = warpnet.WarpError("the login and password or the phrase are old ones: the user has moved to another NodeId")
)

// Chain is a user's history of NodeIds, one change signed by both NodeIds per step.
type Chain []domain.NodeIdChange

// Verify checks that the chain changes the NodeId of userId one step at a time
// and that both NodeIds of every change signed it.
func (c Chain) Verify(userId string) error {
	for i, change := range c {
		if change.UserId != userId || change.Seq != uint64(i)+1 || change.From == change.To {
			return ErrBadNodeIdChange
		}
		if i == 0 && len(change.Prev) != 0 {
			return ErrBadNodeIdChange
		}
		if i > 0 && (change.From != c[i-1].To || !bytes.Equal(change.Prev, c.hash(i-1))) {
			return ErrBadNodeIdChange
		}
		payload := c.buildPayload(i)
		signed := [2]struct {
			nodeId string
			sig    []byte
		}{{change.From, change.FromSig}, {change.To, change.ToSig}}
		for _, s := range signed {
			id := warpnet.FromStringToPeerID(s.nodeId)
			if id == "" || id.String() != s.nodeId {
				return ErrBadNodeIdChange
			}
			pub := warpnet.FromIDToPubKey(id)
			if len(pub) != ed25519.PublicKeySize || !ed25519.Verify(pub, payload, s.sig) {
				return ErrBadNodeIdChange
			}
		}
	}
	return nil
}

// Extend returns the chain with a change of userId's NodeId for every key after
// the one the chain ends on, each signed by the key before and the key after.
// keys go from the oldest to the newest; an empty chain starts at the oldest.
// cancelKey, when given, signs each change too and stays the cancel key after it.
func (c Chain) Extend(userId string, cancelKey ed25519.PrivateKey, keys ...ed25519.PrivateKey) (Chain, error) {
	if len(keys) < 2 {
		return c, nil
	}
	nodeIds, err := ListNodeIds(keys...)
	if err != nil {
		return c, err
	}
	start := 0
	if len(c) > 0 {
		// the last one: going back to an old login and password repeats its NodeId
		start = findLast(nodeIds, c[len(c)-1].To)
	}
	if start < 0 {
		return c, ErrBadNodeIdChange
	}
	extended := slices.Clip(c)
	for k := start; k < len(keys)-1; k++ {
		change := domain.NodeIdChange{
			UserId:   userId,
			From:     nodeIds[k],
			To:       nodeIds[k+1],
			Seq:      uint64(len(extended)) + 1,
			IssuedAt: time.Now().UTC(),
		}
		if len(extended) > 0 {
			change.Prev = extended.hash(len(extended) - 1)
		}
		extended = append(extended, change)
		last := len(extended) - 1
		if cancelKey != nil {
			extended[last].CancelKey = cancelKey.Public().(ed25519.PublicKey)
			extended[last].CancelSig = ed25519.Sign(cancelKey, extended.buildCancelPayload(last))
		}
		payload := extended.buildPayload(last)
		extended[last].FromSig = ed25519.Sign(keys[k], payload)
		extended[last].ToSig = ed25519.Sign(keys[k+1], payload)
	}
	return extended, nil
}

// ListNodeIds returns the NodeId of each node private key, in the same order.
func ListNodeIds(keys ...ed25519.PrivateKey) ([]string, error) {
	nodeIds := make([]string, 0, len(keys))
	for _, key := range keys {
		id, err := warpnet.IDFromPublicKey(key.Public().(ed25519.PublicKey))
		if err != nil {
			return nil, err
		}
		nodeIds = append(nodeIds, id.String())
	}
	return nodeIds, nil
}

// buildPayload returns what both NodeIds sign. The cancel signature is in it,
// so nobody can take it off a change.
func (c Chain) buildPayload(i int) []byte {
	fields := []string{
		nodeIdChangeContext,
		c[i].UserId,
		c[i].From,
		c[i].To,
		strconv.FormatUint(c[i].Seq, 10),
		hex.EncodeToString(c[i].Prev),
		strconv.FormatInt(c[i].IssuedAt.UnixNano(), 10),
	}
	if len(c[i].CancelKey) > 0 || len(c[i].CancelSig) > 0 {
		fields = append(fields, hex.EncodeToString(c[i].CancelKey), hex.EncodeToString(c[i].CancelSig))
	}
	return []byte(strings.Join(fields, "\x00"))
}

// buildCancelPayload returns what the cancel key signs.
func (c Chain) buildCancelPayload(i int) []byte {
	unsigned := slices.Clone(c[:i+1])
	unsigned[i].CancelSig = nil
	return slices.Concat([]byte(cancelContext+"\x00"), unsigned.buildPayload(i))
}

// isSignedByCancelKey reports whether the cancel key known before change i
// signed it. firstCancelKey is the one of the first NodeId.
func (c Chain) isSignedByCancelKey(i int, firstCancelKey []byte) bool {
	cancelKey := firstCancelKey
	if i > 0 {
		cancelKey = c[i-1].CancelKey
	}
	return len(cancelKey) == ed25519.PublicKeySize && ed25519.Verify(cancelKey, c.buildCancelPayload(i), c[i].CancelSig)
}

func (c Chain) hash(i int) []byte {
	sum := sha256.Sum256(slices.Concat(c.buildPayload(i), c[i].FromSig, c[i].ToSig))
	return sum[:]
}

// isContinuing reports whether the chain is start or goes on from its end:
// every change carries the hash of the one before, so the last one is enough.
func (c Chain) isContinuing(start Chain) bool {
	last := len(start) - 1
	return last < 0 || last < len(c) && bytes.Equal(c.hash(last), start.hash(last))
}

// findFork returns the first change the chains do not share, or -1 when one
// chain goes on from the other.
func (c Chain) findFork(other Chain) int {
	for n := range min(len(c), len(other)) {
		if !bytes.Equal(c.hash(n), other.hash(n)) {
			return n
		}
	}
	return -1
}

type UserStorer interface {
	Get(userId string) (domain.User, error)
	UpdateNodeId(userId, oldNodeId string, user domain.User) (domain.User, error)
}

type Identity struct {
	users UserStorer
}

func NewIdentity(users UserStorer) *Identity {
	return &Identity{users: users}
}

// UpdateNodeId moves the stored user to the NodeId of user when its chain
// passes through the NodeId the store knows. When two chains fork, the one the
// cancel key signed wins; with no such one the user is frozen. user must come from
// its own node to carry a CancelKey. It returns the user as stored; an error means user is not the stored
// one's record.
func (i *Identity) UpdateNodeId(user domain.User) (domain.User, error) {
	stored, err := i.users.Get(user.Id)
	if err != nil {
		return stored, err
	}
	updated, err := i.applyNodeIdChanges(stored, user)
	isChanged := updated.NodeId != stored.NodeId || updated.IsFrozen != stored.IsFrozen ||
		len(updated.NodeIdChanges) != len(stored.NodeIdChanges) || !bytes.Equal(updated.CancelKey, stored.CancelKey)
	if !isChanged {
		return stored, err
	}
	saved, saveErr := i.users.UpdateNodeId(user.Id, stored.NodeId, updated)
	if saveErr != nil {
		return stored, saveErr
	}
	return saved, err
}

// IsMovedAway reports whether claimed, another node's record of own, proves with
// a chain that own's NodeId was left for another one, unknown to own.
func (i *Identity) IsMovedAway(own, claimed domain.User) bool {
	if Chain(claimed.NodeIdChanges).Verify(own.Id) != nil {
		return false
	}
	return slices.ContainsFunc(claimed.NodeIdChanges, func(change domain.NodeIdChange) bool {
		isKnown := slices.ContainsFunc(own.NodeIdChanges, func(known domain.NodeIdChange) bool {
			return bytes.Equal(known.ToSig, change.ToSig)
		})
		return change.From == own.NodeId && !isKnown
	})
}

// ListRestoreCandidates merges the copies peers keep of the users on
// ownNodeIds, the NodeIds whose keys this node holds, into one candidate per
// user, the one most peers keep first. peersCopies holds one copy of a user per
// peer. A copy whose NodeId change chain ends on ownNodeIds carries our key's
// signature, and so does a signed profile: with either only their users are
// candidates. A signed profile is the newest one, whoever keeps it; with none, the
// profile is the peers' word, the one most of them keep the same.
func (i *Identity) ListRestoreCandidates(ownNodeIds []string, peersCopies []domain.User) ([]domain.RestoreCandidate, error) {
	// drop the copies whose chain is broken: it must verify and end on the copy's NodeId
	var intactCopies []domain.User
	for _, u := range peersCopies {
		chain := Chain(u.NodeIdChanges)
		isBroken := len(chain) > 0 && (chain[len(chain)-1].To != u.NodeId || chain.Verify(u.Id) != nil)
		if !isBroken {
			intactCopies = append(intactCopies, u)
		}
	}

	// sort the copies on our NodeIds: the last change of a chain that ends there
	// was signed by our key, and a copy with no chain is only the peer's word
	var signedByOurKey, withoutChain []domain.User
	for _, u := range intactCopies {
		switch {
		case !slices.Contains(ownNodeIds, u.NodeId):
		case len(u.NodeIdChanges) > 0:
			signedByOurKey = append(signedByOurKey, u)
		default:
			withoutChain = append(withoutChain, u)
		}
	}

	// a chain that leads away from one of our NodeIds means the login and password or
	// the phrase are old, unless a chain signed by our key goes on from it or forks with it
	for _, u := range intactCopies {
		isLeavingOurs := len(u.NodeIdChanges) > 0 && !slices.Contains(ownNodeIds, u.NodeId) &&
			slices.ContainsFunc(u.ListNodeIds(), func(id string) bool { return slices.Contains(ownNodeIds, id) })
		isAnswered := slices.ContainsFunc(signedByOurKey, func(ours domain.User) bool {
			return ours.Id == u.Id && !Chain(u.NodeIdChanges).isContinuing(ours.NodeIdChanges)
		})
		if isLeavingOurs && !isAnswered {
			return nil, ErrOldNodeId
		}
	}

	// the users signed by our key are the candidates; with none, the users with no chain are
	deciding := slices.Clone(signedByOurKey)
	for _, u := range withoutChain {
		if signed, err := VerifyProfile(u.Signed, ownNodeIds); err == nil && signed.Id == u.Id {
			deciding = append(deciding, u)
		}
	}
	if len(deciding) == 0 {
		deciding = withoutChain
	}
	if len(deciding) == 0 {
		return nil, ErrUnknownNodeId
	}

	var candidates []domain.RestoreCandidate
	for _, named := range deciding {
		if slices.ContainsFunc(candidates, func(c domain.RestoreCandidate) bool { return c.User.Id == named.Id }) {
			continue
		}

		// that user's copies on our NodeIds, signed or not
		userCopies := slices.DeleteFunc(slices.Concat(signedByOurKey, withoutChain), func(u domain.User) bool {
			return u.Id != named.Id
		})

		peersCount := len(userCopies)

		// the NodeId and the chain come from the longest chain; with none, most peers name the NodeId
		longest := slices.MaxFunc(userCopies, func(a, b domain.User) int {
			return cmp.Compare(len(a.NodeIdChanges), len(b.NodeIdChanges))
		})
		if len(longest.NodeIdChanges) == 0 {
			longest = findMostKept(userCopies, func(u domain.User) string { return u.NodeId })
		}

		// the newest signed profile; one the current NodeId signed beats an older
		// NodeId's: that key may be stolen
		signerNodeIds := ownNodeIds
		if len(longest.NodeIdChanges) > 0 {
			signerNodeIds = longest.ListNodeIds()
		}
		signed, isProfileSigned := findSignedProfile(userCopies, signerNodeIds, len(longest.NodeIdChanges) > 0)
		if isProfileSigned && len(longest.NodeIdChanges) == 0 {
			longest.NodeId = signed.NodeId
		}

		user := profile(signed)
		if !isProfileSigned {
			user = profile(findMostKept(userCopies, func(u domain.User) string {
				kept := profile(u)
				kept.UpdatedAt = nil // peers stamp it themselves
				data, _ := json.Marshal(kept)
				return string(data)
			}))
		}
		user.NodeId = longest.NodeId
		user.NodeIdChanges = longest.NodeIdChanges

		// a peer's word freezes nobody: two chains that part prove it, unless
		// the cancel key signed ours
		chain := Chain(longest.NodeIdChanges)
		withCancelKey := slices.DeleteFunc(userCopies, func(u domain.User) bool { return len(u.CancelKey) == 0 })
		if len(chain) > 0 && len(withCancelKey) > 0 {
			user.CancelKey = findMostKept(withCancelKey, func(u domain.User) string { return hex.EncodeToString(u.CancelKey) }).CancelKey
		}
		user.IsFrozen = slices.ContainsFunc(intactCopies, func(u domain.User) bool {
			fork := chain.findFork(u.NodeIdChanges)
			return u.Id == user.Id && fork >= 0 && chain[fork].From == u.NodeIdChanges[fork].From &&
				!chain.isSignedByCancelKey(fork, user.CancelKey)
		})
		candidates = append(candidates, domain.RestoreCandidate{
			User:       user,
			PeersCount: peersCount,

			IsSigned:        len(longest.NodeIdChanges) > 0 || isProfileSigned,
			IsProfileSigned: isProfileSigned,
		})
	}
	slices.SortStableFunc(candidates, func(a, b domain.RestoreCandidate) int {
		return cmp.Compare(b.PeersCount, a.PeersCount)
	})
	return candidates, nil
}

// profile returns only what the user wrote about itself: the network, the
// moderation, the freeze and the counters are the keeping peer's own view.
func profile(u domain.User) domain.User {
	return domain.User{
		Id:                 u.Id,
		Username:           u.Username,
		Bio:                u.Bio,
		Birthdate:          u.Birthdate,
		AvatarKey:          u.AvatarKey,
		BackgroundImageKey: u.BackgroundImageKey,
		Website:            u.Website,
		Metadata:           u.Metadata,
		LinkedAccounts:     u.LinkedAccounts,
		Locked:             u.Locked,
		CreatedAt:          u.CreatedAt.UTC(),
		UpdatedAt:          u.UpdatedAt,
	}
}

// findSignedProfile returns the newest profile of the copies one of nodeIds
// signed. With isOrdered nodeIds go from the oldest to the newest, and a later
// NodeId's signature counts more.
func findSignedProfile(copies []domain.User, nodeIds []string, isOrdered bool) (newest domain.User, isFound bool) {
	for _, u := range copies {
		signed, err := VerifyProfile(u.Signed, nodeIds)
		if err != nil || signed.Id != u.Id {
			continue
		}
		order := 0
		if isOrdered {
			order = cmp.Compare(findLast(nodeIds, signed.NodeId), findLast(nodeIds, newest.NodeId))
		}
		if order == 0 {
			order = compareTimes(signed.UpdatedAt, newest.UpdatedAt)
		}
		if !isFound || order > 0 {
			newest, isFound = signed, true
		}
	}
	return newest, isFound
}

// findLast returns the last place of nodeId in nodeIds, or -1.
func findLast(nodeIds []string, nodeId string) int {
	for i, id := range slices.Backward(nodeIds) {
		if id == nodeId {
			return i
		}
	}
	return -1
}

// compareTimes orders no time before any time.
func compareTimes(a, b *time.Time) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return -1
	case b == nil:
		return 1
	}
	return a.Compare(*b)
}

// findMostKept returns a copy from the largest group with one key, the group
// and the copy updated last when groups are equal.
func findMostKept(copies []domain.User, key func(u domain.User) string) domain.User {
	counts := map[string]int{}
	for _, u := range copies {
		counts[key(u)]++
	}
	return slices.MaxFunc(copies, func(a, b domain.User) int {
		return cmp.Or(cmp.Compare(counts[key(a)], counts[key(b)]), compareTimes(a.UpdatedAt, b.UpdatedAt))
	})
}

func (i *Identity) applyNodeIdChanges(stored, incoming domain.User) (domain.User, error) {
	isNodeIdChanged := incoming.NodeId != "" && stored.NodeId != "" && incoming.NodeId != stored.NodeId
	// the first cancel key a node hears of stays, and it comes before any change
	// of the NodeId: a later one may be a thief's
	if len(stored.CancelKey) == 0 && len(stored.NodeIdChanges) == 0 && !isNodeIdChanged {
		stored.CancelKey = incoming.CancelKey
	}
	if len(incoming.NodeIdChanges) == 0 {
		switch {
		case stored.IsFrozen && isNodeIdChanged:
			return stored, ErrNodeIdChangeConflict
		case isNodeIdChanged:
			return stored, ErrUserOfAnotherNode
		case stored.NodeId == "":
			stored.NodeId = incoming.NodeId
		}
		return stored, nil
	}
	chain, known := Chain(incoming.NodeIdChanges), Chain(stored.NodeIdChanges)
	if chain[len(chain)-1].To != incoming.NodeId {
		return stored, ErrBadNodeIdChange
	}
	if err := chain.Verify(stored.Id); err != nil {
		return stored, err
	}
	if fork := known.findFork(chain); fork >= 0 {
		if known[fork].From != chain[fork].From {
			return stored, ErrBadNodeIdChange
		}
		isKnownSigned := known.isSignedByCancelKey(fork, stored.CancelKey)
		isIncomingSigned := chain.isSignedByCancelKey(fork, stored.CancelKey)
		switch {
		case isKnownSigned && !isIncomingSigned:
			return stored, ErrUserOfAnotherNode
		case isIncomingSigned && !isKnownSigned:
			stored.NodeId, stored.NodeIdChanges, stored.IsFrozen = incoming.NodeId, chain, false
			return stored, nil
		}
		stored.IsFrozen = true
		return stored, ErrNodeIdChangeConflict
	}
	if stored.IsFrozen && isNodeIdChanged {
		return stored, ErrNodeIdChangeConflict
	}
	if len(chain) <= len(known) {
		if isNodeIdChanged {
			return stored, ErrUserOfAnotherNode
		}
		return stored, nil
	}
	if stored.NodeId != "" && !slices.Contains(incoming.ListNodeIds(), stored.NodeId) {
		return stored, ErrBadNodeIdChange
	}
	stored.NodeId = incoming.NodeId
	stored.NodeIdChanges = chain
	return stored, nil
}
