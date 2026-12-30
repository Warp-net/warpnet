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

const nodeIdChangeContext = "warpnet/node-id-change/v1"

const (
	ErrBadNodeIdChange      = warpnet.WarpError("the NodeId changes do not verify")
	ErrNodeIdChangeConflict = warpnet.WarpError("two NodeId changes left one NodeId: the user is frozen")
	ErrUserOfAnotherNode    = warpnet.WarpError("user is bound to another node")
	ErrUnknownNodeId        = warpnet.WarpError("no peer knows a user on this NodeId")
	ErrUserConflict         = warpnet.WarpError("peers name different users on this NodeId")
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
func (c Chain) Extend(userId string, keys ...ed25519.PrivateKey) (Chain, error) {
	if len(keys) < 2 {
		return c, nil
	}
	nodeIds, err := ListNodeIds(keys...)
	if err != nil {
		return c, err
	}
	start := 0
	if len(c) > 0 {
		start = slices.Index(nodeIds, c[len(c)-1].To)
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

func (c Chain) buildPayload(i int) []byte {
	return []byte(strings.Join([]string{
		nodeIdChangeContext,
		c[i].UserId,
		c[i].From,
		c[i].To,
		strconv.FormatUint(c[i].Seq, 10),
		hex.EncodeToString(c[i].Prev),
		strconv.FormatInt(c[i].IssuedAt.UnixNano(), 10),
	}, "\x00"))
}

func (c Chain) hash(i int) []byte {
	sum := sha256.Sum256(slices.Concat(c.buildPayload(i), c[i].FromSig, c[i].ToSig))
	return sum[:]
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
// passes through the NodeId the store knows, and freezes it when two chains
// fork. It returns the user as stored; an error means user is not the stored
// one's record.
func (i *Identity) UpdateNodeId(user domain.User) (domain.User, error) {
	stored, err := i.users.Get(user.Id)
	if err != nil {
		return stored, err
	}
	updated, err := i.applyNodeIdChanges(stored, user)
	isChanged := updated.NodeId != stored.NodeId || updated.IsFrozen != stored.IsFrozen ||
		len(updated.NodeIdChanges) != len(stored.NodeIdChanges)
	if !isChanged {
		return stored, err
	}
	saved, saveErr := i.users.UpdateNodeId(user.Id, stored.NodeId, updated)
	if saveErr != nil {
		return stored, saveErr
	}
	return saved, err
}

// MergeAgreedCopies merges the copies peers keep of the user on one of
// ownNodeIds, the NodeIds whose keys this node holds, into one user. A copy
// whose NodeId change chain ends on ownNodeIds carries our key's signature, so
// such copies decide; with none, the copies with no chain must all name the
// same user. The profile comes from the copy updated last, the NodeId and the
// chain from the longest chain.
func (i *Identity) MergeAgreedCopies(ownNodeIds []string, peersCopies []domain.User) (domain.User, error) {
	// drop the copies whose chain is broken: it must verify and end on the copy's NodeId
	var intactCopies []domain.User
	for _, u := range peersCopies {
		chain := Chain(u.NodeIdChanges)
		isBroken := len(chain) > 0 && (chain[len(chain)-1].To != u.NodeId || chain.Verify(u.Id) != nil)
		if !isBroken {
			intactCopies = append(intactCopies, u)
		}
	}

	// a chain that leads away from one of our NodeIds means the login and password or the phrase are old
	for _, u := range intactCopies {
		isLeavingOurs := len(u.NodeIdChanges) > 0 && !slices.Contains(ownNodeIds, u.NodeId) &&
			slices.ContainsFunc(u.ListNodeIds(), func(id string) bool { return slices.Contains(ownNodeIds, id) })
		if isLeavingOurs {
			return domain.User{}, ErrOldNodeId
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

	// the copies signed by our key decide; with none, the copies with no chain do
	deciding := signedByOurKey
	if len(deciding) == 0 {
		deciding = withoutChain
	}
	if len(deciding) == 0 {
		return domain.User{}, ErrUnknownNodeId
	}

	// the deciding copies must all name one user
	userId := deciding[0].Id
	if slices.ContainsFunc(deciding, func(u domain.User) bool { return u.Id != userId }) {
		return domain.User{}, ErrUserConflict
	}

	// that user's copies on our NodeIds, signed or not
	userCopies := slices.DeleteFunc(slices.Concat(signedByOurKey, withoutChain), func(u domain.User) bool {
		return u.Id != userId
	})

	// the profile comes from the copy updated last
	merged := userCopies[0]
	for _, u := range userCopies[1:] {
		if u.UpdatedAt != nil && (merged.UpdatedAt == nil || u.UpdatedAt.After(*merged.UpdatedAt)) {
			merged = u
		}
	}

	// the NodeId and the chain come from the longest chain
	longest := slices.MaxFunc(userCopies, func(a, b domain.User) int {
		return cmp.Compare(len(a.NodeIdChanges), len(b.NodeIdChanges))
	})
	merged.NodeId = longest.NodeId
	merged.NodeIdChanges = longest.NodeIdChanges

	// one frozen copy freezes the user
	merged.IsFrozen = slices.ContainsFunc(userCopies, func(u domain.User) bool { return u.IsFrozen })
	return merged, nil
}

func (i *Identity) applyNodeIdChanges(stored, incoming domain.User) (domain.User, error) {
	isNodeIdChanged := incoming.NodeId != "" && stored.NodeId != "" && incoming.NodeId != stored.NodeId
	if stored.IsFrozen && isNodeIdChanged {
		return stored, ErrNodeIdChangeConflict
	}
	if len(incoming.NodeIdChanges) == 0 {
		if isNodeIdChanged {
			return stored, ErrUserOfAnotherNode
		}
		if stored.NodeId == "" {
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
	for n := range min(len(known), len(chain)) {
		if bytes.Equal(known.hash(n), chain.hash(n)) {
			continue
		}
		if known[n].From != chain[n].From {
			return stored, ErrBadNodeIdChange
		}
		stored.IsFrozen = true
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
