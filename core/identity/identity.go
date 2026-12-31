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
	nodeIdChangeContext    = "warpnet/node-id-change/v1"
	nodeIdChangeKeyContext = "warpnet/node-id-change-key/v1"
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
	unsigned := slices.Clone(c[:i+1])
	unsigned[i].NodeIdChangeKeySig = nil
	return slices.Concat([]byte(nodeIdChangeKeyContext+"\x00"), unsigned.buildPayload(i))
}

// isSignedByNodeIdChangeKey reports whether the device that made change i had the
// NodeId change key known before it.
func (c Chain) isSignedByNodeIdChangeKey(i int, firstKey []byte) bool {
	key := firstKey
	if i > 0 {
		key = c[i-1].NodeIdChangeKey
	}
	return len(key) == ed25519.PublicKeySize && ed25519.Verify(key, c.buildNodeIdChangeKeyPayload(i), c[i].NodeIdChangeKeySig)
}

func (c Chain) hash(i int) []byte {
	sum := sha256.Sum256(slices.Concat(c.buildPayload(i), c[i].FromSig, c[i].ToSig))
	return sum[:]
}

// findFirstDifference returns the index of the first change the chains don't share.
func (c Chain) findFirstDifference(other Chain) (index int, isFound bool) {
	for n := range min(len(c), len(other)) {
		if !bytes.Equal(c.hash(n), other.hash(n)) {
			return n, true
		}
	}
	return 0, false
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
// passes through the NodeId the store knows. Of two different changes of one NodeId, the one
// signed by the NodeId change key wins; with none, the user is frozen. It returns the
// user as stored; an error means user is not the stored one's record.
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
func (i *Identity) ListRestoreCandidates(ownNodeIds []string, peersCopies []domain.User) ([]domain.RestoreCandidate, error) {
	// drop the copies with a broken chain
	copies := slices.DeleteFunc(slices.Clone(peersCopies), func(u domain.User) bool {
		chain := Chain(u.NodeIdChanges)
		return len(chain) > 0 && (chain[len(chain)-1].To != u.NodeId || chain.Verify(u.Id) != nil)
	})

	// take the copies on our NodeIds, newest first
	ownCopies := slices.DeleteFunc(slices.Clone(copies), func(u domain.User) bool {
		return !slices.Contains(ownNodeIds, u.NodeId)
	})
	slices.SortStableFunc(ownCopies, func(a, b domain.User) int {
		return getUpdatedAt(b).Compare(getUpdatedAt(a))
	})

	// stop when a chain goes from our NodeIds to another one and no chain of ours differs from it
	for _, u := range copies {
		hasNewerNodeId := !slices.Contains(ownNodeIds, u.NodeId) &&
			slices.ContainsFunc(u.ListNodeIds(), func(id string) bool { return slices.Contains(ownNodeIds, id) })
		hasOwnChain := slices.ContainsFunc(ownCopies, func(ours domain.User) bool {
			_, isDifferent := Chain(u.NodeIdChanges).findFirstDifference(ours.NodeIdChanges)
			isLonger := len(ours.NodeIdChanges) > len(u.NodeIdChanges)
			return ours.Id == u.Id && (isDifferent || isLonger)
		})
		if hasNewerNodeId && !hasOwnChain {
			return nil, ErrOldNodeId
		}
	}

	// group the copies by user, and mark the users a chain or a profile signed by our key names
	copiesByUser := map[string][]domain.User{}
	signedUserIds := map[string]bool{}
	for _, u := range ownCopies {
		copiesByUser[u.Id] = append(copiesByUser[u.Id], u)
		record := (*Record)(u.SignedRecord)
		profile, err := record.VerifyProfile(ownNodeIds)
		if len(u.NodeIdChanges) > 0 || (err == nil && profile.Id == u.Id) {
			signedUserIds[u.Id] = true
		}
	}
	if len(copiesByUser) == 0 {
		return nil, ErrUnknownNodeId
	}

	// merge the copies of each user; next to a signed user the others are only claims
	var candidates []domain.RestoreCandidate
	for userId, userCopies := range copiesByUser {
		if len(signedUserIds) > 0 && !signedUserIds[userId] {
			continue
		}
		candidate := i.mergeUserCopies(ownNodeIds, userCopies)

		// another change of the same NodeId freezes the user, unless the NodeId change key signed ours
		chain := Chain(candidate.User.NodeIdChanges)
		for _, u := range copies {
			index, isFound := chain.findFirstDifference(u.NodeIdChanges)
			if u.Id == userId && isFound && chain[index].From == u.NodeIdChanges[index].From &&
				!chain.isSignedByNodeIdChangeKey(index, candidate.User.NodeIdChangeKey) {
				candidate.User.IsFrozen = true
			}
		}
		candidates = append(candidates, candidate)
	}

	// the most kept first
	slices.SortFunc(candidates, func(a, b domain.RestoreCandidate) int {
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
	if index, isFound := known.findFirstDifference(chain); isFound {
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

// mergeUserCopies merges one user's copies, sorted from the newest. A signature
// decides; without one, the value most peers keep does.
func (i *Identity) mergeUserCopies(ownNodeIds []string, copies []domain.User) domain.RestoreCandidate {
	// the longest chain
	longest := slices.MaxFunc(copies, func(a, b domain.User) int {
		return cmp.Compare(len(a.NodeIdChanges), len(b.NodeIdChanges))
	})
	hasChain := len(longest.NodeIdChanges) > 0
	signerNodeIds := ownNodeIds
	if hasChain {
		signerNodeIds = longest.ListNodeIds()
	}

	// the newest profile signed by the latest NodeId that signed any
	var user domain.User
	for _, nodeId := range slices.Backward(signerNodeIds) {
		for _, u := range copies {
			record := (*Record)(u.SignedRecord)
			profile, err := record.VerifyProfile([]string{nodeId})
			isNewer := user.Id == "" || getUpdatedAt(profile).After(getUpdatedAt(user))
			if err == nil && profile.Id == u.Id && isNewer {
				user = profile
			}
		}
		if user.Id != "" {
			break
		}
	}
	isProfileSigned := user.Id != ""

	// with no signed one, the profile and the NodeId most peers keep
	if !isProfileSigned {
		profiles, nodeIds := make([]string, 0, len(copies)), make([]string, 0, len(copies))
		for _, u := range copies {
			profile := u.Profile()
			profile.UpdatedAt = nil // peers set it themselves
			content, _ := json.Marshal(profile)
			profiles = append(profiles, string(content))
			nodeIds = append(nodeIds, u.NodeId)
		}
		user = copies[findMostCommonIndex(profiles)].Profile()
		user.NodeId = nodeIds[findMostCommonIndex(nodeIds)]
	}

	// the chain, its NodeId and the first NodeId change key most peers keep
	if hasChain {
		user.NodeId = longest.NodeId
		user.NodeIdChanges = longest.NodeIdChanges
		var nodeIdChangeKeys []string
		for _, u := range copies {
			if len(u.NodeIdChangeKey) > 0 {
				nodeIdChangeKeys = append(nodeIdChangeKeys, string(u.NodeIdChangeKey))
			}
		}
		if len(nodeIdChangeKeys) > 0 {
			user.NodeIdChangeKey = []byte(nodeIdChangeKeys[findMostCommonIndex(nodeIdChangeKeys)])
		}
	}
	return domain.RestoreCandidate{
		User:            user,
		PeersCount:      len(copies),
		IsSigned:        hasChain || isProfileSigned,
		IsProfileSigned: isProfileSigned,
	}
}

// findMostCommonIndex returns the first index of the value met most often.
func findMostCommonIndex(values []string) int {
	counts := map[string]int{}
	for _, value := range values {
		counts[value]++
	}
	mostCommon := 0
	for index, value := range values {
		if counts[value] > counts[values[mostCommon]] {
			mostCommon = index
		}
	}
	return mostCommon
}

func getUpdatedAt(u domain.User) time.Time {
	if u.UpdatedAt == nil {
		return time.Time{}
	}
	return *u.UpdatedAt
}
