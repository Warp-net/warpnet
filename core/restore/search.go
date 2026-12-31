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

package restore

import (
	"math/rand/v2"
	"slices"
	"time"

	"github.com/Warp-net/warpnet/core/bridge"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	log "github.com/sirupsen/logrus"
)

const (
	searchTime       = 2 * time.Minute
	searchRoundDelay = 5 * time.Second
	searchPageLimit  = uint64(100)
	searchPagesLimit = 3
	maxRetryDelay    = 5 * time.Minute
)

// peerRetry is when to ask again a peer that failed to answer.
type peerRetry struct {
	delay       time.Duration
	nextAttempt time.Time
}

// requestUsers asks the online members for the users on nodeIds and keeps the
// answers in peersCopies. It takes the whole search time, because the first
// to answer may all belong to one stranger; with userId already found it is over
// at once.
func (r *Restorer) requestUsers(nodeIds []string, userId string) error {
	// answers about other NodeIds are of no use
	if !slices.Equal(nodeIds, r.searchedNodeIds) {
		r.peersCopies.Purge()
		clear(r.peersRetries)
		r.searchedNodeIds = nodeIds
	}
	copies := slices.Concat(r.peersCopies.Values()...)
	isFound := slices.ContainsFunc(copies, func(u domain.User) bool {
		return u.Id == userId
	})
	if isFound {
		return nil
	}

	deadline := time.Now().Add(searchTime)
	for time.Now().Before(deadline) {
		// in a random order: a peer picks its NodeId, so it must not pick its place
		members, err := r.listOnlineMembers(nodeIds)
		if err != nil {
			return err
		}
		rand.Shuffle(len(members), func(i, j int) { members[i], members[j] = members[j], members[i] }) //nolint:gosec

		for _, member := range members {
			peer := member.NodeId
			isAsked := r.peersCopies.Contains(peer) || time.Now().Before(r.peersRetries[peer].nextAttempt)
			if isAsked || time.Now().After(deadline) {
				continue
			}
			copies, err := r.requestPeerUsers(peer, nodeIds)
			if err != nil {
				// ask again later, each time after a longer pause
				delay := min(max(r.peersRetries[peer].delay, searchRoundDelay)*2, maxRetryDelay)
				r.peersRetries[peer] = peerRetry{delay: delay, nextAttempt: time.Now().Add(delay)}
				log.Debugf("restore: ask %s: %v", peer, err)
				continue
			}
			delete(r.peersRetries, peer)
			r.peersCopies.Add(peer, copies)
		}
		// give discovery time to find more peers
		time.Sleep(searchRoundDelay)
	}
	return nil
}

// requestPeerUsers returns the peer's copies of the users on nodeIds, one per user.
func (r *Restorer) requestPeerUsers(peer string, nodeIds []string) ([]domain.User, error) {
	var copies []domain.User
	for _, nodeId := range slices.Compact(slices.Sorted(slices.Values(nodeIds))) {
		limit, cursor := searchPageLimit, ""
		for range searchPagesLimit {
			var page event.SearchUsersResponse
			request := event.SearchUsersEvent{Query: nodeId, Limit: &limit, Cursor: &cursor}
			if err := r.requestPeer(peer, event.PUBLIC_GET_USERS_SEARCH, request, &page); err != nil {
				return nil, err
			}

			// a name or a bio with the NodeId in it matches the search too
			isFound := false
			for _, u := range page.Users {
				if u.Id == "" || !slices.Contains(u.ListNodeIds(), nodeId) {
					continue
				}
				isFound = true
				if !slices.ContainsFunc(copies, func(known domain.User) bool { return known.Id == u.Id }) {
					copies = append(copies, u)
				}
			}
			if isFound || page.Cursor == "" || page.Cursor == event.EndCursor || page.Cursor == cursor {
				break
			}
			cursor = page.Cursor
		}
	}
	return copies, nil
}

// listOnlineMembers returns the online members this node knows, one per NodeId, without
// our own NodeIds, bridged users and the gateway.
func (r *Restorer) listOnlineMembers(ownNodeIds []string) ([]domain.User, error) {
	var members []domain.User
	listedNodeIds := map[string]bool{}
	limit, cursor := searchPageLimit, ""
	for {
		users, next, err := r.userRepo.List(&limit, &cursor)
		if err != nil {
			return nil, err
		}
		for _, u := range users {
			isOwn := slices.Contains(ownNodeIds, u.NodeId)
			isGateway := u.NodeId == bridge.GatewayNodeID()
			if u.NodeId == "" || u.IsOffline || isOwn || isGateway || bridge.IsBridged(u.Network) || listedNodeIds[u.NodeId] {
				continue
			}
			listedNodeIds[u.NodeId] = true
			members = append(members, u)
		}
		if len(users) == 0 || next == "" || next == event.EndCursor {
			return members, nil
		}
		cursor = next
	}
}
