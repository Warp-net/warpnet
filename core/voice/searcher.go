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
	"sync"
	"time"

	"github.com/Warp-net/warpnet/core/ratelimit"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/hashicorp/golang-lru/v2/expirable"
	log "github.com/sirupsen/logrus"
)

const (
	maxAskedUsers   = 50
	maxAnswerVoices = 50
	maxFoundVoices  = 200
	maxKeptVoices   = 2000
	keptVoicesTTL   = 10 * time.Minute
	indexTTL        = 15 * time.Second
	ownSearchesKey  = "search"
)

var ownSearches = ratelimit.PerMinute(10, 10)

type SearchStorer interface {
	ListKnownVoices() ([]domain.Voice, error)
	FindVoiceByAudio(userId, audioKey string) (domain.Voice, error)
}

type BlocksReader interface {
	IsBlocked(blockerId, blockeeId string) (bool, error)
}

type NodeUsersReader interface {
	GetByNodeID(nodeId string) (domain.User, error)
}

type PeersLister interface {
	Peers() []warpnet.WarpPeerID
}

type indexedVoice struct {
	voice     domain.Voice
	titleTags []audioTag
	nameTags  []audioTag
}

// Searcher looks for voices among those of the owner and those seen or found on other nodes.
type Searcher struct {
	ownerId string
	repo    SearchStorer
	follows FollowsReader
	blocks  BlocksReader
	users   NodeUsersReader
	peers   PeersLister

	mx        sync.Mutex
	indexed   []indexedVoice
	indexedAt time.Time

	found           *expirable.LRU[string, domain.Voice]
	ownSearchLimits *ratelimit.Buckets
}

func NewSearcher(
	ownerId string,
	repo SearchStorer,
	follows FollowsReader,
	blocks BlocksReader,
	users NodeUsersReader,
	peers PeersLister,
) *Searcher {
	return &Searcher{
		ownerId:         ownerId,
		repo:            repo,
		follows:         follows,
		blocks:          blocks,
		users:           users,
		peers:           peers,
		found:           expirable.NewLRU[string, domain.Voice](maxKeptVoices, nil, keptVoicesTTL),
		ownSearchLimits: ratelimit.NewBuckets(1, time.Hour),
	}
}

func (s *Searcher) Close() {
	if s == nil {
		return
	}
	s.ownSearchLimits.Close()
}

// SearchLocal looks among the voices this node has seen or found.
func (s *Searcher) SearchLocal(query string) (event.FoundVoicesResponse, error) {
	tags := newQueryTags(query)
	return s.mergeWithIndexed(tags, s.found.Values())
}

// ChooseUsers tells whose connected nodes to ask, the followed users first. It is limited after too many
// searches in a row: the other nodes would refuse them anyway.
func (s *Searcher) ChooseUsers(query string) (users []domain.User, isLimited bool) {
	if !isLongEnough(query) || len(newQueryTags(query)) == 0 {
		return nil, false
	}
	if !s.ownSearchLimits.Allow(ownSearchesKey, ownSearches) {
		return nil, true
	}
	var followed, others []domain.User
	for _, peerId := range s.peers.Peers() {
		user, err := s.users.GetByNodeID(peerId.String())
		if err != nil || user.Id == s.ownerId || s.isBlocked(user.Id) {
			continue // a relay or a moderator has no user
		}
		if s.isFriend(user.Id) {
			followed = append(followed, user)
			continue
		}
		others = append(others, user)
	}
	rand.Shuffle(len(followed), func(i, j int) { followed[i], followed[j] = followed[j], followed[i] }) //nolint:gosec
	rand.Shuffle(len(others), func(i, j int) { others[i], others[j] = others[j], others[i] })           //nolint:gosec
	users = slices.Concat(followed, others)
	return users[:min(len(users), maxAskedUsers)], false
}

// AddAnswer remembers what the user's node has answered with, for this search and those that follow.
func (s *Searcher) AddAnswer(userId string, answer []byte) {
	var found event.SearchVoicesResponse
	if err := readAnswer(answer, &found); err != nil {
		log.Debugf("voices: searching at the node of %s: %v", userId, err)
		return
	}
	for _, voice := range cleanVoices(userId, found.Voices, maxAnswerVoices) {
		s.found.Add(voice.UserId+voice.Id, voice)
	}
}

// SearchOwn answers another node: only the voices of the owner are searched.
func (s *Searcher) SearchOwn(query string) (event.SearchVoicesResponse, error) {
	indexed, err := s.loadIndex()
	if err != nil {
		return event.SearchVoicesResponse{}, err
	}
	tags := newQueryTags(query)
	var matching []indexedVoice
	for _, candidate := range indexed {
		isReady := candidate.voice.UserId == s.ownerId && !candidate.voice.IsCopying
		if isReady && isMatching(tags, candidate.nameTags) {
			matching = append(matching, candidate)
		}
	}
	ranked := mergeAndRank(tags, matching, s.isFriend)
	voices := cleanVoices(s.ownerId, ranked, maxAnswerVoices)
	return event.SearchVoicesResponse{Voices: voices}, nil
}

func (s *Searcher) loadIndex() ([]indexedVoice, error) {
	s.mx.Lock()
	defer s.mx.Unlock()
	if time.Since(s.indexedAt) < indexTTL {
		return s.indexed, nil
	}
	voices, err := s.repo.ListKnownVoices()
	if err != nil {
		return nil, err
	}
	s.indexed, s.indexedAt = indexVoices(voices), time.Now()
	return s.indexed, nil
}

// mergeWithIndexed adds the found voices to the known ones, and tells the voices of the owner
// and the friends from those of strangers.
func (s *Searcher) mergeWithIndexed(query []audioTag, fromNetwork []domain.Voice) (event.FoundVoicesResponse, error) {
	indexed, err := s.loadIndex()
	if err != nil {
		return event.FoundVoicesResponse{}, err
	}
	var fromFriends, fromStrangers []indexedVoice
	isFriendAudio := map[string]bool{}
	isBlocked := map[string]bool{}
	for _, candidate := range slices.Concat(indexed, indexVoices(fromNetwork)) {
		if !isMatching(query, candidate.nameTags) {
			continue
		}
		userId := candidate.voice.UserId
		if _, ok := isBlocked[userId]; !ok {
			isBlocked[userId] = s.isBlocked(userId)
		}
		if isBlocked[userId] {
			continue
		}
		if s.isFriend(userId) {
			fromFriends = append(fromFriends, candidate)
			isFriendAudio[candidate.voice.AudioKey] = true
			continue
		}
		fromStrangers = append(fromStrangers, candidate)
	}
	fromStrangers = slices.DeleteFunc(fromStrangers, func(found indexedVoice) bool {
		return isFriendAudio[found.voice.AudioKey]
	})

	near := mergeAndRank(query, fromFriends, s.isFriend)
	near = s.markAdded(near)
	network := mergeAndRank(query, fromStrangers, s.isFriend)
	network = s.markAdded(network)
	return event.FoundVoicesResponse{Near: near, Network: network}, nil
}

func (s *Searcher) isFriend(userId string) bool {
	return userId == s.ownerId || s.follows.IsFollowing(s.ownerId, userId)
}

func (s *Searcher) isBlocked(userId string) bool {
	if userId == s.ownerId {
		return false
	}
	isBlocked, err := s.blocks.IsBlocked(s.ownerId, userId)
	if err != nil {
		log.Warnf("voices: is %s blocked: %v", userId, err)
	}
	return isBlocked
}

func (s *Searcher) markAdded(voices []domain.Voice) []domain.Voice {
	for i := range voices {
		if voices[i].UserId == s.ownerId {
			continue
		}
		own, err := s.repo.FindVoiceByAudio(s.ownerId, voices[i].AudioKey)
		voices[i].IsAdded = err == nil && !own.IsCopying
		voices[i].IsCopying, voices[i].IsWaiting = own.IsCopying, own.IsWaiting
	}
	return voices
}

func indexVoices(voices []domain.Voice) []indexedVoice {
	indexed := make([]indexedVoice, 0, len(voices))
	for _, voice := range voices {
		indexed = append(indexed, indexedVoice{
			voice: voice, titleTags: newAudioTags(voice.Title), nameTags: newAudioTags(voice.Speaker, voice.Title),
		})
	}
	return indexed
}
