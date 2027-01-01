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

	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/hashicorp/golang-lru/v2/expirable"
	log "github.com/sirupsen/logrus"
)

const (
	searchTime       = 2 * time.Minute
	searchRoundDelay = 5 * time.Second
	searchPageLimit  = uint64(100)
	searchPagesLimit = 3
	maxRetryDelay    = 5 * time.Minute

	copiesTTL  = 30 * time.Minute
	copiesSize = 4096
)

// accountSearch asks peers for the users on nodeIds and keeps what each answered.
type accountSearch struct {
	requester     *memberRequester
	nodeIds       []string
	copiesByPeer  *expirable.LRU[string, []domain.User]
	retriesByPeer map[string]peerRetry
}

type peerRetry struct {
	delay       time.Duration
	nextAttempt time.Time
}

func newAccountSearch(requester *memberRequester) *accountSearch {
	return &accountSearch{
		requester:     requester,
		copiesByPeer:  expirable.NewLRU[string, []domain.User](copiesSize, nil, copiesTTL),
		retriesByPeer: map[string]peerRetry{},
	}
}

// run asks every member online. It takes the whole search time, because the first to
// answer may all belong to one stranger.
func (s *accountSearch) run(nodeIds []string) error {
	s.setNodeIds(nodeIds)
	deadline := time.Now().Add(searchTime)
	for time.Now().Before(deadline) {
		members, err := s.requester.listMembers(nodeIds)
		if err != nil {
			return err
		}
		// in a random order: a peer picks its NodeId, so it must not pick its place
		rand.Shuffle(len(members), func(i, j int) { members[i], members[j] = members[j], members[i] }) //nolint:gosec
		for _, member := range members {
			if time.Now().Before(deadline) {
				s.askPeer(member.NodeId)
			}
		}
		// give discovery time to find more peers
		time.Sleep(searchRoundDelay)
	}
	return nil
}

// runUnlessKnown skips the search when a peer has already named the user.
func (s *accountSearch) runUnlessKnown(userId string, nodeIds []string) error {
	s.setNodeIds(nodeIds)
	isKnown := slices.ContainsFunc(s.listCopies(), func(u domain.User) bool { return u.Id == userId })
	if isKnown {
		return nil
	}
	return s.run(nodeIds)
}

func (s *accountSearch) listCopies() []domain.User {
	return slices.Concat(s.copiesByPeer.Values()...)
}

func (s *accountSearch) listPeerNodeIds(userId string) []string {
	return slices.DeleteFunc(s.copiesByPeer.Keys(), func(peerNodeId string) bool {
		copies, _ := s.copiesByPeer.Peek(peerNodeId)
		return !slices.ContainsFunc(copies, func(u domain.User) bool {
			return u.Id == userId && slices.Contains(s.nodeIds, u.NodeId)
		})
	})
}

func (s *accountSearch) setNodeIds(nodeIds []string) {
	if slices.Equal(nodeIds, s.nodeIds) {
		return
	}
	// answers about other NodeIds are of no use
	s.copiesByPeer.Purge()
	clear(s.retriesByPeer)
	s.nodeIds = nodeIds
}

func (s *accountSearch) askPeer(peerNodeId string) {
	retry := s.retriesByPeer[peerNodeId]
	if s.copiesByPeer.Contains(peerNodeId) || time.Now().Before(retry.nextAttempt) {
		return
	}
	copies, err := s.requestCopies(peerNodeId)
	if err != nil {
		log.Debugf("restore: ask %s: %v", peerNodeId, err)
		delay := min(max(retry.delay, searchRoundDelay)*2, maxRetryDelay)
		s.retriesByPeer[peerNodeId] = peerRetry{delay: delay, nextAttempt: time.Now().Add(delay)}
		return
	}
	delete(s.retriesByPeer, peerNodeId)
	s.copiesByPeer.Add(peerNodeId, copies)
}

func (s *accountSearch) requestCopies(peerNodeId string) ([]domain.User, error) {
	var copies []domain.User
	for _, nodeId := range slices.Compact(slices.Sorted(slices.Values(s.nodeIds))) {
		users, err := s.requestUsers(peerNodeId, nodeId)
		if err != nil {
			return nil, err
		}
		copies = append(copies, users...)
	}
	listedIds := map[string]bool{}
	return slices.DeleteFunc(copies, func(u domain.User) bool {
		isListed := listedIds[u.Id]
		listedIds[u.Id] = true
		return isListed
	}), nil
}

func (s *accountSearch) requestUsers(peerNodeId, nodeId string) ([]domain.User, error) {
	var (
		cursor string
		limit  = searchPageLimit
	)
	for range searchPagesLimit {
		var page event.SearchUsersResponse
		request := event.SearchUsersEvent{Query: nodeId, Limit: &limit, Cursor: &cursor}
		if err := s.requester.request(peerNodeId, event.PUBLIC_GET_USERS_SEARCH, request, &page); err != nil {
			return nil, err
		}
		// a name or a bio with the NodeId in it matches the search too
		users := slices.DeleteFunc(page.Users, func(u domain.User) bool {
			return u.Id == "" || !slices.Contains(u.ListNodeIds(), nodeId)
		})
		isLast := page.Cursor == "" || page.Cursor == event.EndCursor || page.Cursor == cursor
		if len(users) > 0 || isLast {
			return users, nil
		}
		cursor = page.Cursor
	}
	return nil, nil
}
