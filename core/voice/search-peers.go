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

package voice

import (
	"math/rand/v2"
	"slices"
	"time"

	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/domain"
	"golang.org/x/time/rate"
)

const (
	maxAskedUsers    = 50
	ownSearchesBurst = 10
	ownSearchPause   = 6 * time.Second

	ErrShortQuery      warpnet.WarpError = "voices: search query is too short"
	ErrTooManySearches warpnet.WarpError = "voices: too many searches in a row"
)

type NodeUserFetcher interface {
	GetByNodeID(nodeId string) (domain.User, error)
}

type PeersLister interface {
	Peers() []warpnet.WarpPeerID
}

// searchPeers chooses whom to ask when the owner searches.
type searchPeers struct {
	peers   PeersLister
	users   NodeUserFetcher
	circle  *circle
	limiter *rate.Limiter
}

func newSearchPeers(peers PeersLister, users NodeUserFetcher, circle *circle) *searchPeers {
	return &searchPeers{
		peers:   peers,
		users:   users,
		circle:  circle,
		limiter: rate.NewLimiter(rate.Every(ownSearchPause), ownSearchesBurst),
	}
}

// ChooseSearchPeers returns the users with connected nodes, the followed ones first. It fails after too many searches in
// a row: the other nodes would refuse them anyway.
func (p *searchPeers) ChooseSearchPeers(query string) ([]domain.User, error) {
	if !isLongEnough(query) || len(newQueryTags(query)) == 0 {
		return nil, ErrShortQuery
	}
	if !p.limiter.Allow() {
		return nil, ErrTooManySearches
	}
	var followed, others []domain.User
	for _, peerId := range p.peers.Peers() {
		user, err := p.users.GetByNodeID(peerId.String())
		if err != nil || p.circle.isOwner(user.Id) || p.circle.isBlocked(user.Id) {
			continue // a relay or a moderator has no user
		}
		if p.circle.isFollowed(user.Id) {
			followed = append(followed, user)
			continue
		}
		others = append(others, user)
	}
	rand.Shuffle(len(followed), func(i, j int) { followed[i], followed[j] = followed[j], followed[i] }) //nolint:gosec
	rand.Shuffle(len(others), func(i, j int) { others[i], others[j] = others[j], others[i] })           //nolint:gosec
	users := slices.Concat(followed, others)
	return users[:min(len(users), maxAskedUsers)], nil
}
