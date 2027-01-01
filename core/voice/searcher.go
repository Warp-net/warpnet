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
	"slices"
	"time"

	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/hashicorp/golang-lru/v2/expirable"
	log "github.com/sirupsen/logrus"
)

const (
	maxResponseVoices = 50
	maxFoundVoices    = 200
	maxKeptVoices     = 2000
	keptVoicesTTL     = 10 * time.Minute
)

// Searcher looks for voices among those of the owner and those seen or found on other nodes.
type Searcher struct {
	ownerId string
	index   *searchIndex
	circle  *circle
	marks   *ownMarks
	found   *expirable.LRU[string, domain.Voice]
}

func newSearcher(ownerId string, repo SearchStorer, circle *circle, marks *ownMarks) *Searcher {
	return &Searcher{
		ownerId: ownerId,
		index:   newSearchIndex(repo),
		circle:  circle,
		marks:   marks,
		found:   expirable.NewLRU[string, domain.Voice](maxKeptVoices, nil, keptVoicesTTL),
	}
}

// SearchKnown looks among the voices this node has seen or found, and tells those of the owner and the
// followed users from those of strangers.
func (s *Searcher) SearchKnown(query string) (event.FoundVoicesResponse, error) {
	known, err := s.index.list()
	if err != nil {
		return event.FoundVoicesResponse{}, err
	}
	found := indexVoices(s.found.Values())
	tags := newQueryTags(query)
	matching := findMatching(tags, slices.Concat(known, found))

	var near, strange []indexedVoice
	isNearAudio, isBlocked := map[string]bool{}, map[string]bool{}
	for _, candidate := range matching {
		userId := candidate.voice.UserId
		if _, ok := isBlocked[userId]; !ok {
			isBlocked[userId] = s.circle.isBlocked(userId)
		}
		if isBlocked[userId] {
			continue
		}
		if s.circle.isNear(userId) {
			near = append(near, candidate)
			isNearAudio[candidate.voice.AudioKey] = true
			continue
		}
		strange = append(strange, candidate)
	}
	strange = slices.DeleteFunc(strange, func(candidate indexedVoice) bool { return isNearAudio[candidate.voice.AudioKey] })
	return event.FoundVoicesResponse{Near: s.rank(tags, near), Network: s.rank(tags, strange)}, nil
}

// SearchOwn responds to another node: only the voices of the owner are searched.
func (s *Searcher) SearchOwn(query string) (event.SearchVoicesResponse, error) {
	known, err := s.index.list()
	if err != nil {
		return event.SearchVoicesResponse{}, err
	}
	tags := newQueryTags(query)
	matching := findMatching(tags, known)
	matching = slices.DeleteFunc(matching, func(candidate indexedVoice) bool {
		return candidate.voice.UserId != s.ownerId || candidate.voice.IsCopying
	})
	ranked := mergeAndRank(tags, matching, s.circle.isNear)
	return event.SearchVoicesResponse{Voices: cleanVoices(s.ownerId, ranked, maxResponseVoices)}, nil
}

// AddFound remembers the voices from the response of the user's node, for this search and those that follow.
func (s *Searcher) AddFound(userId string, resp []byte) {
	var found event.SearchVoicesResponse
	if err := readResponse(resp, &found); err != nil {
		log.Debugf("voices: searching at the node of %s: %v", userId, err)
		return
	}
	for _, voice := range cleanVoices(userId, found.Voices, maxResponseVoices) {
		s.found.Add(voice.UserId+voice.Id, voice)
	}
}

func (s *Searcher) rank(tags []audioTag, voices []indexedVoice) []domain.Voice {
	ranked := mergeAndRank(tags, voices, s.circle.isNear)
	return s.marks.markAll(ranked)
}
