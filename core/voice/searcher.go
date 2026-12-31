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
	"strings"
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
	maxAnswerVoices = 50
	maxFoundVoices  = 200
	maxAskedNodes   = 50
	askTimeout      = 4 * time.Second
	maxKeptAnswers  = 128
	keptAnswersTTL  = 10 * time.Minute
	indexTTL        = 15 * time.Second
	ownSearchesKey  = "search"
)

var ownSearches = ratelimit.PerMinute(10, 10)

type SearchStorer interface {
	ListKnownVoices() ([]domain.Voice, error)
	FindVoiceByAudio(userId, audioKey string) (domain.Voice, error)
}

type NodeUsersReader interface {
	GetByNodeID(nodeId string) (domain.User, error)
}

type BlocksReader interface {
	IsBlocked(blockerId, blockeeId string) (bool, error)
}

type PeersLister interface {
	Peers() []warpnet.WarpPeerID
}

type indexedVoice struct {
	voice     domain.Voice
	titleTags []audioTag
	nameTags  []audioTag
}

// Searcher looks for voices among the known ones and asks the connected nodes for theirs.
type Searcher struct {
	ownerId    string
	repo       SearchStorer
	users      NodeUsersReader
	follows    FollowsReader
	blocks     BlocksReader
	nodes      *requester
	peers      PeersLister
	askTimeout time.Duration

	mx        sync.Mutex
	indexed   []indexedVoice
	indexedAt time.Time

	answers         *expirable.LRU[string, []domain.Voice]
	ownSearchLimits *ratelimit.Buckets
}

func NewSearcher(
	ownerId string,
	repo SearchStorer,
	users NodeUsersReader,
	follows FollowsReader,
	blocks BlocksReader,
	streamer NodeStreamer,
	peers PeersLister,
) *Searcher {
	return &Searcher{
		ownerId:         ownerId,
		repo:            repo,
		users:           users,
		follows:         follows,
		blocks:          blocks,
		nodes:           newRequester(streamer),
		peers:           peers,
		askTimeout:      askTimeout,
		answers:         expirable.NewLRU[string, []domain.Voice](maxKeptAnswers, nil, keptAnswersTTL),
		ownSearchLimits: ratelimit.NewBuckets(1, time.Hour),
	}
}

func (s *Searcher) Close() {
	if s == nil {
		return
	}
	s.ownSearchLimits.Close()
}

// SearchLocal looks among the voices this node has already seen, so it answers at once.
func (s *Searcher) SearchLocal(query string) (event.FoundVoicesResponse, error) {
	tags := newQueryTags(query)
	var matching []domain.Voice
	for _, answer := range s.answers.Values() {
		for _, voice := range answer {
			nameTags := newAudioTags(voice.Speaker, voice.Title)
			if isMatching(tags, nameTags) {
				matching = append(matching, voice)
			}
		}
	}
	return s.mergeWithIndexed(tags, matching)
}

// SearchNetwork asks the connected nodes too.
func (s *Searcher) SearchNetwork(query string) (event.FoundVoicesResponse, error) {
	tags := newQueryTags(query)
	if !isLongEnough(query) || len(tags) == 0 {
		return s.mergeWithIndexed(tags, nil)
	}
	answerKey := strings.ToLower(strings.TrimSpace(query))
	answer, ok := s.answers.Get(answerKey)
	if !ok {
		if !s.ownSearchLimits.Allow(ownSearchesKey, ownSearches) {
			resp, err := s.SearchLocal(query)
			resp.IsLimited = true
			return resp, err
		}
		answer = s.askNodes(query, tags)
		if len(answer) > 0 {
			s.answers.Add(answerKey, answer)
		}
	}
	return s.mergeWithIndexed(tags, answer)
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

// mergeWithIndexed adds the voices from the network to the known ones, and tells the voices
// of the owner and the friends from those of strangers.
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

// askNodes asks all the chosen nodes at once and takes what comes in time.
func (s *Searcher) askNodes(query string, tags []audioTag) (found []domain.Voice) {
	users := s.chooseUsers()
	answers := make(chan []domain.Voice, len(users))
	for _, user := range users {
		go s.askNode(user, query, tags, answers)
	}
	timeout := time.After(s.askTimeout)
	for range users {
		select {
		case voices := <-answers:
			found = append(found, voices...)
		case <-timeout:
			return found
		}
	}
	return found
}

// chooseUsers returns the users whose nodes are connected now, the friends first.
func (s *Searcher) chooseUsers() (users []domain.User) {
	for _, peerId := range s.peers.Peers() {
		user, err := s.users.GetByNodeID(peerId.String())
		if err != nil || user.Id == s.ownerId || s.isBlocked(user.Id) {
			continue // a relay or a moderator has no user
		}
		users = append(users, user)
	}
	rand.Shuffle(len(users), func(i, j int) { users[i], users[j] = users[j], users[i] }) //nolint:gosec
	slices.SortStableFunc(users, func(a, b domain.User) int {
		return compareTrueFirst(s.isFriend(a.Id), s.isFriend(b.Id))
	})
	return users[:min(len(users), maxAskedNodes)]
}

func (s *Searcher) askNode(user domain.User, query string, tags []audioTag, answers chan<- []domain.Voice) {
	var resp event.SearchVoicesResponse
	err := s.nodes.request(user.NodeId, event.PUBLIC_GET_VOICE_SEARCH, event.SearchVoicesEvent{Query: query}, &resp)
	if err != nil {
		log.Debugf("voices: searching at %s: %v", user.NodeId, err)
		answers <- nil
		return
	}
	voices := cleanVoices(user.Id, resp.Voices, maxAnswerVoices)
	answers <- slices.DeleteFunc(voices, func(voice domain.Voice) bool {
		nameTags := newAudioTags(voice.Speaker, voice.Title)
		return !isMatching(tags, nameTags)
	})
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
