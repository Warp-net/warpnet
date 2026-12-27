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

func SignNodeIdChange(userId string, chain []domain.NodeIdChange, oldKey, newKey ed25519.PrivateKey) (domain.NodeIdChange, error) {
	from, err := warpnet.IDFromPublicKey(oldKey.Public().(ed25519.PublicKey))
	if err != nil {
		return domain.NodeIdChange{}, err
	}
	to, err := warpnet.IDFromPublicKey(newKey.Public().(ed25519.PublicKey))
	if err != nil {
		return domain.NodeIdChange{}, err
	}
	change := domain.NodeIdChange{
		UserId:   userId,
		From:     from.String(),
		To:       to.String(),
		Seq:      uint64(len(chain)) + 1,
		IssuedAt: time.Now().UTC(),
	}
	if len(chain) > 0 {
		change.Prev = hashNodeIdChange(chain[len(chain)-1])
	}
	payload := buildPayload(change)
	change.FromSig = ed25519.Sign(oldKey, payload)
	change.ToSig = ed25519.Sign(newKey, payload)
	return change, nil
}

func VerifyNodeIdChanges(userId string, chain []domain.NodeIdChange) error {
	for i, change := range chain {
		if change.UserId != userId || change.Seq != uint64(i)+1 || change.From == change.To {
			return ErrBadNodeIdChange
		}
		if i == 0 && len(change.Prev) != 0 {
			return ErrBadNodeIdChange
		}
		if i > 0 && (change.From != chain[i-1].To || !bytes.Equal(change.Prev, hashNodeIdChange(chain[i-1]))) {
			return ErrBadNodeIdChange
		}
		payload := buildPayload(change)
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

func FollowNodeIdChanges(stored, incoming domain.User) (domain.User, error) {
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
	chain := incoming.NodeIdChanges
	if chain[len(chain)-1].To != incoming.NodeId {
		return stored, ErrBadNodeIdChange
	}
	if err := VerifyNodeIdChanges(stored.Id, chain); err != nil {
		return stored, err
	}
	for i := range min(len(stored.NodeIdChanges), len(chain)) {
		if !bytes.Equal(hashNodeIdChange(stored.NodeIdChanges[i]), hashNodeIdChange(chain[i])) {
			stored.IsFrozen = true
			return stored, ErrNodeIdChangeConflict
		}
	}
	if len(chain) <= len(stored.NodeIdChanges) {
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

func buildPayload(change domain.NodeIdChange) []byte {
	return []byte(strings.Join([]string{
		nodeIdChangeContext,
		change.UserId,
		change.From,
		change.To,
		strconv.FormatUint(change.Seq, 10),
		hex.EncodeToString(change.Prev),
		strconv.FormatInt(change.IssuedAt.UnixNano(), 10),
	}, "\x00"))
}

func hashNodeIdChange(change domain.NodeIdChange) []byte {
	sum := sha256.Sum256(slices.Concat(buildPayload(change), change.FromSig, change.ToSig))
	return sum[:]
}
