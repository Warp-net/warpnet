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
package database

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database/local-store"
	"github.com/Warp-net/warpnet/domain"
)

const nodeIdChangeContext = "warpnet/node-id-change/v1"

var (
	ErrBadNodeIdChange      = local_store.DBError("the NodeId changes do not verify")
	ErrNodeIdChangeConflict = local_store.DBError("two NodeId changes left one NodeId: the user is frozen")
)

// newNodeIdChange signs the change of a user's NodeId from oldKey's to newKey's,
// as the next link of chain.
func newNodeIdChange(userId string, chain []domain.NodeIdChange, oldKey, newKey ed25519.PrivateKey) (domain.NodeIdChange, error) {
	from, err := warpnet.IDFromPublicKey(oldKey.Public().(ed25519.PublicKey))
	if err != nil {
		return domain.NodeIdChange{}, err
	}
	to, err := warpnet.IDFromPublicKey(newKey.Public().(ed25519.PublicKey))
	if err != nil {
		return domain.NodeIdChange{}, err
	}
	h := domain.NodeIdChange{
		UserId:   userId,
		From:     from.String(),
		To:       to.String(),
		Seq:      uint64(len(chain)) + 1,
		IssuedAt: time.Now().UTC(),
	}
	if len(chain) > 0 {
		h.Prev = hashNodeIdChange(chain[len(chain)-1])
	}
	payload := buildNodeIdChangePayload(h)
	h.FromSig = ed25519.Sign(oldKey, payload)
	h.ToSig = ed25519.Sign(newKey, payload)
	return h, nil
}

func buildNodeIdChangePayload(h domain.NodeIdChange) []byte {
	return []byte(strings.Join([]string{
		nodeIdChangeContext,
		h.UserId,
		h.From,
		h.To,
		strconv.FormatUint(h.Seq, 10),
		hex.EncodeToString(h.Prev),
		strconv.FormatInt(h.IssuedAt.UnixNano(), 10),
	}, "\x00"))
}

func hashNodeIdChange(h domain.NodeIdChange) []byte {
	sum := sha256.Sum256(slices.Concat(buildNodeIdChangePayload(h), h.FromSig, h.ToSig))
	return sum[:]
}

// verifyNodeIdChanges checks that chain changes the NodeId of userId one at a
// time, from the first on, each link signed by both of its NodeIds.
func verifyNodeIdChanges(userId string, chain []domain.NodeIdChange) error {
	for i, h := range chain {
		if h.UserId != userId || h.Seq != uint64(i)+1 || h.From == h.To {
			return ErrBadNodeIdChange
		}
		if i == 0 && len(h.Prev) != 0 {
			return ErrBadNodeIdChange
		}
		if i > 0 && (h.From != chain[i-1].To || !bytes.Equal(h.Prev, hashNodeIdChange(chain[i-1]))) {
			return ErrBadNodeIdChange
		}
		payload := buildNodeIdChangePayload(h)
		if !verifyNodeSignature(h.From, payload, h.FromSig) || !verifyNodeSignature(h.To, payload, h.ToSig) {
			return ErrBadNodeIdChange
		}
	}
	return nil
}

// verifyNodeSignature checks sig against the ed25519 key inside the NodeId. The
// NodeId must be in its canonical form, or one node could pass for two.
func verifyNodeSignature(nodeId string, payload, sig []byte) bool {
	id := warpnet.FromStringToPeerID(nodeId)
	if id == "" || id.String() != nodeId {
		return false
	}
	pub := warpnet.FromIDToPubKey(id)
	return len(pub) == ed25519.PublicKeySize && ed25519.Verify(pub, payload, sig)
}

// acceptNodeIdChanges decides whether incoming may replace the stored NodeId and
// returns the chain to keep. A chain must pass through the stored NodeId:
// that is what stops anyone from claiming a user with a chain of their own.
func acceptNodeIdChanges(stored, incoming domain.User) ([]domain.NodeIdChange, error) {
	isNodeIdChanged := incoming.NodeId != "" && stored.NodeId != "" && incoming.NodeId != stored.NodeId
	if stored.IsFrozen && isNodeIdChanged {
		return nil, ErrNodeIdChangeConflict
	}
	if len(incoming.NodeIdChanges) == 0 {
		if isNodeIdChanged {
			return nil, ErrUserOfAnotherNode
		}
		return stored.NodeIdChanges, nil
	}
	chain := incoming.NodeIdChanges
	if chain[len(chain)-1].To != incoming.NodeId {
		return nil, ErrBadNodeIdChange
	}
	if err := verifyNodeIdChanges(stored.Id, chain); err != nil {
		return nil, err
	}
	for i := range min(len(stored.NodeIdChanges), len(chain)) {
		if !bytes.Equal(hashNodeIdChange(stored.NodeIdChanges[i]), hashNodeIdChange(chain[i])) {
			return nil, ErrNodeIdChangeConflict
		}
	}
	if len(chain) <= len(stored.NodeIdChanges) {
		if isNodeIdChanged {
			return nil, ErrUserOfAnotherNode // an older copy
		}
		return stored.NodeIdChanges, nil
	}
	if stored.NodeId != "" && !slices.Contains(incoming.ListNodeIds(), stored.NodeId) {
		return nil, ErrBadNodeIdChange
	}
	return chain, nil
}

// applyNodeIdChanges settles whether incoming may change the stored user's
// NodeId: it keeps the accepted chain on stored and returns the update to
// apply. When two NodeId changes raced, stored is frozen and the update shrinks to nothing.
func applyNodeIdChanges(stored *domain.User, incoming domain.User) (domain.User, bool, error) {
	chain, err := acceptNodeIdChanges(*stored, incoming)
	if errors.Is(err, ErrNodeIdChangeConflict) {
		stored.IsFrozen = true
		return domain.User{RoundTripTime: stored.RoundTripTime, IsOffline: stored.IsOffline}, true, nil
	}
	if err != nil {
		return incoming, false, err
	}
	stored.NodeIdChanges = chain
	return incoming, false, nil
}
