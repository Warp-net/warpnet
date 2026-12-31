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
)

const (
	nodeIdChangeContext    = "warpnet/node-id-change"
	nodeIdChangeKeyContext = "warpnet/node-id-change-key"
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
// nodeIdChangeKey, when given, signs each change too.
func (c Chain) Extend(userId string, nodeIdChangeKey ed25519.PrivateKey, keys ...ed25519.PrivateKey) (Chain, error) {
	if len(keys) < 2 {
		return c, nil
	}
	nodeIds, err := ListNodeIds(keys...)
	if err != nil {
		return c, err
	}
	start := 0
	if len(c) > 0 {
		start = -1
		for n, nodeId := range nodeIds {
			if nodeId == c[len(c)-1].To {
				start = n
			}
		}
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
		if nodeIdChangeKey != nil {
			extended[last].NodeIdChangeKey = nodeIdChangeKey.Public().(ed25519.PublicKey)
			extended[last].NodeIdChangeKeySig = ed25519.Sign(nodeIdChangeKey, extended.buildNodeIdChangeKeyPayload(last))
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

// buildPayload returns what both NodeIds sign, the key signature included.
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
	if len(c[i].NodeIdChangeKey) > 0 || len(c[i].NodeIdChangeKeySig) > 0 {
		fields = append(fields, hex.EncodeToString(c[i].NodeIdChangeKey), hex.EncodeToString(c[i].NodeIdChangeKeySig))
	}
	return []byte(strings.Join(fields, "\x00"))
}

// buildNodeIdChangeKeyPayload returns what the NodeId change key signs.
func (c Chain) buildNodeIdChangeKeyPayload(i int) []byte {
	chainWithoutKeySig := slices.Clone(c[:i+1])
	chainWithoutKeySig[i].NodeIdChangeKeySig = nil
	return slices.Concat([]byte(nodeIdChangeKeyContext+"\x00"), chainWithoutKeySig.buildPayload(i))
}

// isSignedByNodeIdChangeKey reports whether the device that made change i had the
// NodeId change key known before it.
func (c Chain) isSignedByNodeIdChangeKey(i int, firstKey []byte) bool {
	knownKey := firstKey
	if i > 0 {
		knownKey = c[i-1].NodeIdChangeKey
	}
	return len(knownKey) == ed25519.PublicKeySize && ed25519.Verify(knownKey, c.buildNodeIdChangeKeyPayload(i), c[i].NodeIdChangeKeySig)
}

func (c Chain) hash(i int) []byte {
	sum := sha256.Sum256(slices.Concat(c.buildPayload(i), c[i].FromSig, c[i].ToSig))
	return sum[:]
}

// findFirstDifference returns the index of the first change the chains don't share.
func (c Chain) findFirstDifference(other Chain) (index int, isDifferent bool) {
	for n := range min(len(c), len(other)) {
		if !bytes.Equal(c.hash(n), other.hash(n)) {
			return n, true
		}
	}
	return 0, false
}

// Candidate is a user who may be the account on the NodeIds of this device's keys.
type Candidate struct {
	User            domain.User
	PeersCount      int
	IsSigned        bool // the account's own key names the user
	IsProfileSigned bool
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
// passes through the NodeId the store knows. Of two different changes of one
// NodeId, the one signed by the NodeId change key wins; with none, the user is
// frozen. It returns the user as stored; an error means user is not the stored
// one's record.
func (i *Identity) UpdateNodeId(user domain.User) (domain.User, error) {
	stored, err := i.users.Get(user.Id)
	if err != nil {
		return stored, err
	}
	updated, err := i.applyNodeIdChanges(stored, user)
	isChanged := updated.NodeId != stored.NodeId || updated.IsFrozen != stored.IsFrozen ||
		len(updated.NodeIdChanges) != len(stored.NodeIdChanges) || !bytes.Equal(updated.NodeIdChangeKey, stored.NodeIdChangeKey)
	if !isChanged {
		return stored, err
	}
	saved, saveErr := i.users.UpdateNodeId(user.Id, stored.NodeId, updated)
	if saveErr != nil {
		return stored, saveErr
	}
	return saved, err
}

// IsNodeIdChangedElsewhere reports whether another node's record of own has a
// change of its NodeId that own's node did not make.
func (i *Identity) IsNodeIdChangedElsewhere(own, claimed domain.User) bool {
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

// ListRestoreCandidates returns the users who may be the account on ownNodeIds,
// the one most peers keep first. peersCopies has one copy of a user per peer.
func (i *Identity) ListRestoreCandidates(ownNodeIds []string, peersCopies []domain.User) ([]Candidate, error) {
	users := slices.DeleteFunc(slices.Clone(peersCopies), func(u domain.User) bool {
		chain := Chain(u.NodeIdChanges)
		return len(chain) > 0 && (chain[len(chain)-1].To != u.NodeId || chain.Verify(u.Id) != nil)
	})
	slices.SortStableFunc(users, func(a, b domain.User) int {
		return getUpdatedAt(b).Compare(getUpdatedAt(a))
	})
	usersOnOwnNodeIds := slices.DeleteFunc(slices.Clone(users), func(u domain.User) bool {
		return !slices.Contains(ownNodeIds, u.NodeId)
	})
	copies := userCopies{users: users}
	ownCopies := userCopies{users: usersOnOwnNodeIds}
	if copies.hasNewerNodeId(ownNodeIds, ownCopies) {
		return nil, ErrOldNodeId
	}
	if len(usersOnOwnNodeIds) == 0 {
		return nil, ErrUnknownNodeId
	}

	usersById := map[string][]domain.User{}
	for _, u := range usersOnOwnNodeIds {
		usersById[u.Id] = append(usersById[u.Id], u)
	}
	var signedCandidates, unsignedCandidates []Candidate
	for _, sameUser := range usersById {
		sameUserCopies := userCopies{users: sameUser}
		candidate := sameUserCopies.merge(ownNodeIds)
		candidate.User.IsFrozen = copies.hasConflict(candidate.User)
		if candidate.IsSigned {
			signedCandidates = append(signedCandidates, candidate)
		} else {
			unsignedCandidates = append(unsignedCandidates, candidate)
		}
	}

	// next to a signed user the others are only claims
	candidates := signedCandidates
	if len(candidates) == 0 {
		candidates = unsignedCandidates
	}
	slices.SortFunc(candidates, func(a, b Candidate) int {
		return cmp.Or(cmp.Compare(b.PeersCount, a.PeersCount), cmp.Compare(a.User.Id, b.User.Id))
	})
	return candidates, nil
}

func (i *Identity) applyNodeIdChanges(stored, incoming domain.User) (domain.User, error) {
	isNodeIdChanged := incoming.NodeId != "" && stored.NodeId != "" && incoming.NodeId != stored.NodeId

	// only the first NodeId change key counts, and only before any change
	isKeyUnknown := len(stored.NodeIdChangeKey) == 0 && len(stored.NodeIdChanges) == 0
	if isKeyUnknown && !isNodeIdChanged {
		stored.NodeIdChangeKey = incoming.NodeIdChangeKey
	}

	// a record with no chain never changes the NodeId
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

	// the chain must verify and end on the claimed NodeId
	chain, known := Chain(incoming.NodeIdChanges), Chain(stored.NodeIdChanges)
	if chain[len(chain)-1].To != incoming.NodeId {
		return stored, ErrBadNodeIdChange
	}
	if err := chain.Verify(stored.Id); err != nil {
		return stored, err
	}

	// of two different changes of one NodeId, the one signed by the NodeId change key wins
	if index, isDifferent := known.findFirstDifference(chain); isDifferent {
		isKnownSigned := known.isSignedByNodeIdChangeKey(index, stored.NodeIdChangeKey)
		isIncomingSigned := chain.isSignedByNodeIdChangeKey(index, stored.NodeIdChangeKey)
		switch {
		case known[index].From != chain[index].From:
			return stored, ErrBadNodeIdChange
		case isKnownSigned && !isIncomingSigned:
			return stored, ErrUserOfAnotherNode
		case isKnownSigned == isIncomingSigned:
			stored.IsFrozen = true
			return stored, ErrNodeIdChangeConflict
		}
		stored.NodeId = incoming.NodeId
		stored.NodeIdChanges = chain
		stored.IsFrozen = false
		return stored, nil
	}
	if stored.IsFrozen && isNodeIdChanged {
		return stored, ErrNodeIdChangeConflict
	}

	// the stored chain is at least as long: the record is an old one
	if len(chain) <= len(known) {
		if isNodeIdChanged {
			return stored, ErrUserOfAnotherNode
		}
		return stored, nil
	}

	// the longer chain must pass through the stored NodeId
	if stored.NodeId != "" && !slices.Contains(incoming.ListNodeIds(), stored.NodeId) {
		return stored, ErrBadNodeIdChange
	}
	stored.NodeId = incoming.NodeId
	stored.NodeIdChanges = chain
	return stored, nil
}
