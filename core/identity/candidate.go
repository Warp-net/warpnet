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
		profile, err := VerifyProfile(u.SignedRecord, ownNodeIds)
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
			profile, err := VerifyProfile(u.SignedRecord, []string{nodeId})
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
			profile := copyProfile(u)
			profile.UpdatedAt = nil // peers set it themselves
			content, _ := json.Marshal(profile)
			profiles = append(profiles, string(content))
			nodeIds = append(nodeIds, u.NodeId)
		}
		user = copyProfile(copies[findMostCommonIndex(profiles)])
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

// copyProfile keeps only what the user wrote about itself.
func copyProfile(u domain.User) domain.User {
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
