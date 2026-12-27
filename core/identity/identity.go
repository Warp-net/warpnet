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

// Extend returns the chain with the change of userId's NodeId from oldKey's to
// newKey's, signed by both keys.
func (c Chain) Extend(userId string, oldKey, newKey ed25519.PrivateKey) (Chain, error) {
	from, err := warpnet.IDFromPublicKey(oldKey.Public().(ed25519.PublicKey))
	if err != nil {
		return c, err
	}
	to, err := warpnet.IDFromPublicKey(newKey.Public().(ed25519.PublicKey))
	if err != nil {
		return c, err
	}
	change := domain.NodeIdChange{
		UserId:   userId,
		From:     from.String(),
		To:       to.String(),
		Seq:      uint64(len(c)) + 1,
		IssuedAt: time.Now().UTC(),
	}
	if len(c) > 0 {
		change.Prev = c.hash(len(c) - 1)
	}
	extended := append(slices.Clip(c), change)
	payload := extended.buildPayload(len(c))
	extended[len(c)].FromSig = ed25519.Sign(oldKey, payload)
	extended[len(c)].ToSig = ed25519.Sign(newKey, payload)
	return extended, nil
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
