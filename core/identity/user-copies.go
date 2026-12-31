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

// userCopies are the records of users as peers keep them, the newest first.
type userCopies []domain.User

// merge makes one user of its copies. A signature decides; without one, what most
// peers keep does.
func (c userCopies) merge(ownNodeIds []string) domain.RestoreCandidate {
	longest := slices.MaxFunc(c, func(a, b domain.User) int {
		return cmp.Compare(len(a.NodeIdChanges), len(b.NodeIdChanges))
	})
	hasChain := len(longest.NodeIdChanges) > 0
	signerNodeIds := ownNodeIds
	if hasChain {
		signerNodeIds = longest.ListNodeIds()
	}

	user, isProfileSigned := c.findSignedProfile(signerNodeIds)
	if !isProfileSigned {
		user = c.findCommonProfile()
	}
	if hasChain {
		user.NodeId = longest.NodeId
		user.NodeIdChanges = longest.NodeIdChanges
		user.NodeIdChangeKey = c.findCommonNodeIdChangeKey()
	}
	return domain.RestoreCandidate{
		User:            user,
		PeersCount:      len(c),
		IsSigned:        hasChain || isProfileSigned,
		IsProfileSigned: isProfileSigned,
	}
}

// findSignedProfile returns the newest profile signed by the last of nodeIds that
// signed any.
func (c userCopies) findSignedProfile(nodeIds []string) (domain.User, bool) {
	for _, nodeId := range slices.Backward(nodeIds) {
		var newest domain.User
		for _, u := range c {
			record := (*Record)(u.SignedRecord)
			profile, err := record.VerifyProfile([]string{nodeId})
			if err != nil || profile.Id != u.Id {
				continue
			}
			if newest.Id == "" || getUpdatedAt(profile).After(getUpdatedAt(newest)) {
				newest = profile
			}
		}
		if newest.Id != "" {
			return newest, true
		}
	}
	return domain.User{}, false
}

func (c userCopies) findCommonProfile() domain.User {
	profiles := make([]string, 0, len(c))
	nodeIds := make([]string, 0, len(c))
	for _, u := range c {
		profile := u.Profile()
		profile.UpdatedAt = nil // peers set it themselves
		content, _ := json.Marshal(profile)
		profiles = append(profiles, string(content))
		nodeIds = append(nodeIds, u.NodeId)
	}
	user := c[findMostCommonIndex(profiles)].Profile()
	user.NodeId = nodeIds[findMostCommonIndex(nodeIds)]
	return user
}

func (c userCopies) findCommonNodeIdChangeKey() []byte {
	var keys []string
	for _, u := range c {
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
	return slices.ContainsFunc(c, func(u domain.User) bool {
		isOwn := func(nodeId string) bool { return slices.Contains(ownNodeIds, nodeId) }
		if isOwn(u.NodeId) || !slices.ContainsFunc(u.ListNodeIds(), isOwn) {
			return false
		}
		return !slices.ContainsFunc(ownCopies, func(own domain.User) bool {
			_, isDifferent := Chain(u.NodeIdChanges).findFirstDifference(own.NodeIdChanges)
			return own.Id == u.Id && (isDifferent || len(own.NodeIdChanges) > len(u.NodeIdChanges))
		})
	})
}

// hasConflict reports whether a copy has another change of a NodeId of the user and
// the NodeId change key did not sign the user's one.
func (c userCopies) hasConflict(user domain.User) bool {
	chain := Chain(user.NodeIdChanges)
	return slices.ContainsFunc(c, func(u domain.User) bool {
		index, isFound := chain.findFirstDifference(u.NodeIdChanges)
		return u.Id == user.Id && isFound && chain[index].From == u.NodeIdChanges[index].From &&
			!chain.isSignedByNodeIdChangeKey(index, user.NodeIdChangeKey)
	})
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
