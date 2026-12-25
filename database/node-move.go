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

const moveContext = "warpnet/node-move/v1"

var (
	ErrBadMove      = local_store.DBError("the node move chain does not verify")
	ErrMoveConflict = local_store.DBError("two moves left one node: the user is frozen")
)

// newMove signs the move of a user from the node of oldKey to the node of
// newKey, as the next link of chain.
func newMove(userId string, chain []domain.NodeMove, oldKey, newKey ed25519.PrivateKey) (domain.NodeMove, error) {
	from, err := warpnet.IDFromPublicKey(oldKey.Public().(ed25519.PublicKey))
	if err != nil {
		return domain.NodeMove{}, err
	}
	to, err := warpnet.IDFromPublicKey(newKey.Public().(ed25519.PublicKey))
	if err != nil {
		return domain.NodeMove{}, err
	}
	h := domain.NodeMove{
		UserId:   userId,
		From:     from.String(),
		To:       to.String(),
		Seq:      uint64(len(chain)) + 1,
		IssuedAt: time.Now().UTC(),
	}
	if len(chain) > 0 {
		h.Prev = hashMove(chain[len(chain)-1])
	}
	payload := buildMovePayload(h)
	h.FromSig = ed25519.Sign(oldKey, payload)
	h.ToSig = ed25519.Sign(newKey, payload)
	return h, nil
}

func buildMovePayload(h domain.NodeMove) []byte {
	return []byte(strings.Join([]string{
		moveContext,
		h.UserId,
		h.From,
		h.To,
		strconv.FormatUint(h.Seq, 10),
		hex.EncodeToString(h.Prev),
		strconv.FormatInt(h.IssuedAt.UnixNano(), 10),
	}, "\x00"))
}

func hashMove(h domain.NodeMove) []byte {
	sum := sha256.Sum256(slices.Concat(buildMovePayload(h), h.FromSig, h.ToSig))
	return sum[:]
}

// verifyMoves checks that chain moves userId one node at a time, from the
// first node on, each link signed by both of its nodes.
func verifyMoves(userId string, chain []domain.NodeMove) error {
	for i, h := range chain {
		if h.UserId != userId || h.Seq != uint64(i)+1 || h.From == h.To {
			return ErrBadMove
		}
		if i == 0 && len(h.Prev) != 0 {
			return ErrBadMove
		}
		if i > 0 && (h.From != chain[i-1].To || !bytes.Equal(h.Prev, hashMove(chain[i-1]))) {
			return ErrBadMove
		}
		payload := buildMovePayload(h)
		if !verifyNodeSignature(h.From, payload, h.FromSig) || !verifyNodeSignature(h.To, payload, h.ToSig) {
			return ErrBadMove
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

// acceptMoves decides whether incoming may replace the stored node binding
// and returns the chain to keep. A chain must pass through the stored node:
// that is what stops anyone from claiming a user with a chain of their own.
func acceptMoves(stored, incoming domain.User) ([]domain.NodeMove, error) {
	isMove := incoming.NodeId != "" && stored.NodeId != "" && incoming.NodeId != stored.NodeId
	if stored.IsFrozen && isMove {
		return nil, ErrMoveConflict
	}
	if len(incoming.Moves) == 0 {
		if isMove {
			return nil, ErrUserOfAnotherNode
		}
		return stored.Moves, nil
	}
	chain := incoming.Moves
	if chain[len(chain)-1].To != incoming.NodeId {
		return nil, ErrBadMove
	}
	if err := verifyMoves(stored.Id, chain); err != nil {
		return nil, err
	}
	for i := range min(len(stored.Moves), len(chain)) {
		if !bytes.Equal(hashMove(stored.Moves[i]), hashMove(chain[i])) {
			return nil, ErrMoveConflict
		}
	}
	if len(chain) <= len(stored.Moves) {
		if isMove {
			return nil, ErrUserOfAnotherNode // an older copy
		}
		return stored.Moves, nil
	}
	if stored.NodeId != "" && !slices.Contains(incoming.ListNodeIds(), stored.NodeId) {
		return nil, ErrBadMove
	}
	return chain, nil
}

// applyMoves settles how incoming may move the stored user: it keeps the
// accepted chain on stored and returns the update to apply. When two moves
// raced, stored is frozen and the update shrinks to nothing.
func applyMoves(stored *domain.User, incoming domain.User) (domain.User, bool, error) {
	chain, err := acceptMoves(*stored, incoming)
	if errors.Is(err, ErrMoveConflict) {
		stored.IsFrozen = true
		return domain.User{RoundTripTime: stored.RoundTripTime, IsOffline: stored.IsOffline}, true, nil
	}
	if err != nil {
		return incoming, false, err
	}
	stored.Moves = chain
	return incoming, false, nil
}
