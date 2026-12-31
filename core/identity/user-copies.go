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
	"cmp"
	"slices"
	"time"

	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/json"
)

// userCopies holds the records of users as peers keep them, the newest first.
type userCopies struct {
	users []domain.User
}

// merge makes one user of its copies. A signature decides; without one, what most
// peers keep does.
func (c userCopies) merge(ownNodeIds []string) domain.RestoreCandidate {
	longestChainCopy := slices.MaxFunc(c.users, func(a, b domain.User) int {
		return cmp.Compare(len(a.NodeIdChanges), len(b.NodeIdChanges))
	})
	hasChain := len(longestChainCopy.NodeIdChanges) > 0
	allowedSignerNodeIds := ownNodeIds
	if hasChain {
		allowedSignerNodeIds = longestChainCopy.ListNodeIds()
	}

	user, isProfileSigned := c.findSignedProfile(allowedSignerNodeIds)
	if !isProfileSigned {
		user = c.findMostCommonProfile()
	}
	if hasChain {
		user.NodeId = longestChainCopy.NodeId
		user.NodeIdChanges = longestChainCopy.NodeIdChanges
		user.NodeIdChangeKey = c.findMostCommonNodeIdChangeKey()
	}
	return domain.RestoreCandidate{
		User:            user,
		PeersCount:      len(c.users),
		IsSigned:        hasChain || isProfileSigned,
		IsProfileSigned: isProfileSigned,
	}
}

// findSignedProfile returns the newest profile signed by the last of nodeIds that
// signed any.
func (c userCopies) findSignedProfile(nodeIds []string) (domain.User, bool) {
	for _, nodeId := range slices.Backward(nodeIds) {
		verifier := NewVerifier(nodeId)
		var newestProfile domain.User
		for _, u := range c.users {
			profile, err := verifier.VerifyProfile(u.SignedRecord)
			if err != nil || profile.Id != u.Id {
				continue
			}
			if newestProfile.Id == "" || getUpdatedAt(profile).After(getUpdatedAt(newestProfile)) {
				newestProfile = profile
			}
		}
		if newestProfile.Id != "" {
			return newestProfile, true
		}
	}
	return domain.User{}, false
}

func (c userCopies) findMostCommonProfile() domain.User {
	profileContents := make([]string, 0, len(c.users))
	nodeIds := make([]string, 0, len(c.users))
	for _, u := range c.users {
		profile := u.Profile()
		profile.UpdatedAt = nil // peers set it themselves
		content, _ := json.Marshal(profile)
		profileContents = append(profileContents, string(content))
		nodeIds = append(nodeIds, u.NodeId)
	}
	user := c.users[findMostCommonIndex(profileContents)].Profile()
	user.NodeId = nodeIds[findMostCommonIndex(nodeIds)]
	return user
}

func (c userCopies) findMostCommonNodeIdChangeKey() []byte {
	var keys []string
	for _, u := range c.users {
		if len(u.NodeIdChangeKey) > 0 {
			keys = append(keys, string(u.NodeIdChangeKey))
		}
	}
	if len(keys) == 0 {
		return nil
	}
	return []byte(keys[findMostCommonIndex(keys)])
}

// hasNewerNodeId reports whether a chain goes from ownNodeIds to another NodeId and
// no chain that ends on ours differs from it.
func (c userCopies) hasNewerNodeId(ownNodeIds []string, ownCopies userCopies) bool {
	return slices.ContainsFunc(c.users, func(u domain.User) bool {
		isOwn := func(nodeId string) bool { return slices.Contains(ownNodeIds, nodeId) }
		if isOwn(u.NodeId) || !slices.ContainsFunc(u.ListNodeIds(), isOwn) {
			return false
		}
		return !slices.ContainsFunc(ownCopies.users, func(own domain.User) bool {
			_, isDifferent := Chain(u.NodeIdChanges).findFirstDifference(own.NodeIdChanges)
			return own.Id == u.Id && (isDifferent || len(own.NodeIdChanges) > len(u.NodeIdChanges))
		})
	})
}

// hasConflict reports whether a copy has another change of a NodeId of the user and
// the NodeId change key did not sign the user's one.
func (c userCopies) hasConflict(user domain.User) bool {
	chain := Chain(user.NodeIdChanges)
	return slices.ContainsFunc(c.users, func(u domain.User) bool {
		index, isDifferent := chain.findFirstDifference(u.NodeIdChanges)
		return u.Id == user.Id && isDifferent && chain[index].From == u.NodeIdChanges[index].From &&
			!chain.isSignedByNodeIdChangeKey(index, user.NodeIdChangeKey)
	})
}

// findMostCommonIndex returns the first index of the value met most often.
func findMostCommonIndex(values []string) int {
	counts := map[string]int{}
	for _, value := range values {
		counts[value]++
	}
	mostCommonIndex := 0
	for index, value := range values {
		if counts[value] > counts[values[mostCommonIndex]] {
			mostCommonIndex = index
		}
	}
	return mostCommonIndex
}

func getUpdatedAt(u domain.User) time.Time {
	if u.UpdatedAt == nil {
		return time.Time{}
	}
	return *u.UpdatedAt
}
