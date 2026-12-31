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

package voicesearch

import (
	"cmp"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Warp-net/warpnet/core/ratelimit"
	"github.com/Warp-net/warpnet/core/voice"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/hashicorp/golang-lru/v2/expirable"
	"github.com/libp2p/go-libp2p/core/network"
	log "github.com/sirupsen/logrus"
)

const (
	maxAnswerVoices  = 50
	maxFoundVoices   = 200
	maxAskedNodes    = 20
	maxAskAttempts   = 60
	askedAtOnce      = 5
	askTimeout       = 4 * time.Second
	firstSyncWait    = 10 * time.Second
	maxPeerSearches  = 4
	maxHolders       = 5
	missesPerPenalty = 3
	answersCacheSize = 128
	answersCacheTTL  = 10 * time.Minute
	indexTTL         = 15 * time.Second
	ownSearchesKey   = "search"

	ErrBusyNode   warpnet.WarpError = "voices: the node is busy with other searches"
	ErrOtherOwner warpnet.WarpError = "voices: the user lives on another node"
)

var ownSearches = ratelimit.PerMinute(10, 10)

type SearchStorer interface {
	ListKnownVoices() ([]domain.Voice, error)
	FindVoiceByAudio(userId, audioKey string) (domain.Voice, error)
	SetAudioTags(nodeId string, nodeAudioTags []byte, ttl time.Duration) error
	DeleteAudioTags(nodeId string) error
	ListAudioTags(after string, maxSize int) (signed [][]byte, next string, err error)
	ListAudioTagsByNodes(nodeIds []string, after string, maxSize int) (signed [][]byte, next string, err error)
	ListVoices(userId string, limit *uint64, cursor *string) (voices []domain.Voice, total int, next string, err error)
}

type SearchUsersStorer interface {
	Get(userId string) (domain.User, error)
	Create(user domain.User) (domain.User, error)
}

type FollowsReader interface {
	IsFollowing(ownerId, otherUserId string) bool
}

type TrustReader interface {
	Trust(userId string) domain.Trust
}

type BlocksReader interface {
	IsBlocked(blockerId, blockeeId string) (bool, error)
}

type PeersNetwork interface {
	Peers() []warpnet.WarpPeerID
	Connectedness(id warpnet.WarpPeerID) network.Connectedness
}

type AudioTagsGossip interface {
	Sign(msg event.Message) ([]byte, error)
	PublishRaw(topicName string, data []byte) error
	Subscribers(topicName string) []warpnet.WarpAddrInfo
	SetValidator(topicName string, isAcceptable func(author warpnet.WarpPeerID, data []byte) bool) error
	SubscribeRaw(topicName string, handler func(data []byte) error) error
}

type indexedVoice struct {
	voice     domain.Voice
	titleTags []audioTag
	nameTags  []audioTag
}

func indexVoices(voices ...domain.Voice) []indexedVoice {
	indexed := make([]indexedVoice, 0, len(voices))
	for _, voice := range voices {
		indexed = append(indexed, indexedVoice{
			voice: voice, titleTags: newAudioTags(voice.Title), nameTags: newAudioTags(voice.Speaker, voice.Title),
		})
	}
	return indexed
}

type Searcher struct {
	ownerId    string
	nodeId     string
	repo       SearchStorer
	users      SearchUsersStorer
	follows    FollowsReader
	trust      TrustReader
	blocks     BlocksReader
	nodes      *voice.Requester
	peers      PeersNetwork
	gossip     AudioTagsGossip
	askTimeout time.Duration
	pagePause  time.Duration

	mx              sync.RWMutex
	audioTagsByNode map[string]nodeAudioTags
	audioTagsBytes  int
	missesByNode    map[string]int // searches in a row that found nothing there

	indexMx   sync.Mutex
	indexed   []indexedVoice
	indexedAt time.Time

	networkAnswers  *expirable.LRU[string, []domain.Voice]
	ownSearchLimits *ratelimit.Buckets
	peerSearches    chan struct{} // a slot for each search of another node running here

	loadOnce      sync.Once
	listenOnce    sync.Once
	publishOnce   sync.Once
	closeOnce     sync.Once
	firstSyncDone chan struct{}
	stop          chan struct{}
}

func NewSearcher(
	ownerId, nodeId string,
	repo SearchStorer,
	users SearchUsersStorer,
	follows FollowsReader,
	trust TrustReader,
	blocks BlocksReader,
	streamer voice.NodeStreamer,
	peers PeersNetwork,
	gossip AudioTagsGossip,
) *Searcher {
	return &Searcher{
		ownerId:         ownerId,
		nodeId:          nodeId,
		repo:            repo,
		users:           users,
		follows:         follows,
		trust:           trust,
		blocks:          blocks,
		nodes:           voice.NewRequester(streamer),
		peers:           peers,
		gossip:          gossip,
		askTimeout:      askTimeout,
		pagePause:       pagesPause,
		audioTagsByNode: map[string]nodeAudioTags{},
		missesByNode:    map[string]int{},
		networkAnswers:  expirable.NewLRU[string, []domain.Voice](answersCacheSize, nil, answersCacheTTL),
		ownSearchLimits: ratelimit.NewBuckets(1, time.Hour),
		peerSearches:    make(chan struct{}, maxPeerSearches),
		firstSyncDone:   make(chan struct{}),
		stop:            make(chan struct{}),
	}
}

func (s *Searcher) Close() {
	if s == nil {
		return
	}
	s.closeOnce.Do(func() {
		close(s.stop)
		s.ownSearchLimits.Close()
	})
}

func (s *Searcher) isStopped() bool {
	select {
	case <-s.stop:
		return true
	default:
		return false
	}
}

func (s *Searcher) isOwnReady(voice domain.Voice) bool {
	return voice.UserId == s.ownerId && !voice.IsCopying
}

func (s *Searcher) indexedVoices() ([]indexedVoice, error) {
	s.indexMx.Lock()
	defer s.indexMx.Unlock()
	if time.Since(s.indexedAt) < indexTTL {
		return s.indexed, nil
	}
	voices, err := s.repo.ListKnownVoices()
	if err != nil {
		return nil, err
	}
	s.indexed, s.indexedAt = indexVoices(voices...), time.Now()
	return s.indexed, nil
}

func (s *Searcher) findIndexed(query []audioTag) (fromCircle, fromStrangers []indexedVoice, err error) {
	indexed, err := s.indexedVoices()
	if err != nil {
		return nil, nil, err
	}
	groups := map[string]ownerGroup{}
	for _, candidate := range indexed {
		if !isMatching(query, candidate.nameTags, true) {
			continue
		}
		userId := candidate.voice.UserId
		if _, ok := groups[userId]; !ok {
			groups[userId] = s.ownerGroup(userId)
		}
		switch groups[userId] {
		case groupCircle:
			fromCircle = append(fromCircle, candidate)
		case groupStrangers:
			fromStrangers = append(fromStrangers, candidate)
		}
	}
	return fromCircle, fromStrangers, nil
}

type ownerGroup int

const (
	groupBlocked ownerGroup = iota
	groupCircle
	groupStrangers
)

func (s *Searcher) ownerGroup(userId string) ownerGroup {
	switch {
	case userId == s.ownerId:
		return groupCircle
	case s.isBlocked(userId):
		return groupBlocked
	case s.isFriend(userId):
		return groupCircle
	}
	return groupStrangers
}

func (s *Searcher) isFriend(userId string) bool {
	return userId == s.ownerId || s.follows.IsFollowing(s.ownerId, userId)
}

func (s *Searcher) isBlocked(userId string) bool {
	isBlocked, err := s.blocks.IsBlocked(s.ownerId, userId)
	if err != nil {
		log.Warnf("voices: is %s blocked: %v", userId, err)
	}
	return isBlocked
}

func (s *Searcher) SearchLocal(query string) (event.FoundVoicesResponse, error) {
	s.startListening()
	tags := newQueryTags(query)
	var matching []domain.Voice
	for _, answer := range s.networkAnswers.Values() {
		for _, voice := range answer {
			if isMatching(tags, newAudioTags(voice.Speaker, voice.Title), true) {
				matching = append(matching, voice)
			}
		}
	}
	return s.mergeWithIndexed(tags, matching)
}

func (s *Searcher) mergeWithIndexed(query []audioTag, fromNetwork []domain.Voice) (event.FoundVoicesResponse, error) {
	fromCircle, fromStrangers, err := s.findIndexed(query)
	if err != nil {
		return event.FoundVoicesResponse{}, err
	}
	for _, found := range indexVoices(fromNetwork...) {
		if s.isFriend(found.voice.UserId) {
			fromCircle = append(fromCircle, found)
		} else {
			fromStrangers = append(fromStrangers, found)
		}
	}
	circleAudioKeys := map[string]bool{}
	for _, found := range fromCircle {
		circleAudioKeys[found.voice.AudioKey] = true
	}
	fromStrangers = slices.DeleteFunc(fromStrangers, func(found indexedVoice) bool {
		return circleAudioKeys[found.voice.AudioKey]
	})
	return event.FoundVoicesResponse{
		Near:    s.markAdded(mergeAndRank(query, fromCircle, s.countHolders, s.isFriend)),
		Network: s.markAdded(mergeAndRank(query, fromStrangers, s.countHolders, s.isFriend)),
	}, nil
}

func (s *Searcher) markAdded(voices []domain.Voice) []domain.Voice {
	voices = voices[:min(len(voices), maxFoundVoices)]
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

func (s *Searcher) SearchNetwork(query string) (event.FoundVoicesResponse, error) {
	s.startListening()
	tags := newQueryTags(query)
	if !isLongEnough(query) || len(tags) == 0 {
		return s.mergeWithIndexed(tags, nil)
	}
	cacheKey := strings.Join(listForms(tags), " ")
	answer, ok := s.networkAnswers.Get(cacheKey)
	if !ok {
		if !s.ownSearchLimits.Allow(ownSearchesKey, ownSearches) {
			resp, err := s.SearchLocal(query)
			resp.IsLimited = true
			return resp, err
		}
		isFirstSyncDone := s.waitForFirstSync()
		answer = s.askNetwork(query, tags)
		if isFirstSyncDone {
			s.networkAnswers.Add(cacheKey, answer)
		}
	}
	return s.mergeWithIndexed(tags, slices.Clone(answer))
}

func (s *Searcher) askNetwork(query string, tags []audioTag) []domain.Voice {
	candidates := s.candidates(hashAudioTags(tags), maxAskAttempts)
	isLastUnfinished := len(candidates) == 0 && len(tags) > 1
	if isLastUnfinished {
		candidates = s.candidates(hashAudioTags(tags[:len(tags)-1]), maxAskAttempts)
	}
	return s.ask(candidates, event.SearchVoicesEvent{Query: query, IsLastPartial: isLastUnfinished}, tags)
}

func (s *Searcher) SearchOwn(query string, isLastUnfinished bool) (event.SearchVoicesResponse, error) {
	select {
	case s.peerSearches <- struct{}{}:
		defer func() { <-s.peerSearches }()
	default:
		return event.SearchVoicesResponse{Voices: []domain.Voice{}, IsBusy: true}, nil
	}
	indexed, err := s.indexedVoices()
	if err != nil {
		return event.SearchVoicesResponse{}, err
	}
	tags := newQueryTags(query)
	var matching []indexedVoice
	for _, candidate := range indexed {
		if s.isOwnReady(candidate.voice) && isMatching(tags, candidate.nameTags, isLastUnfinished) {
			matching = append(matching, candidate)
		}
	}
	ranked := mergeAndRank(tags, matching, oneHolder, s.isFriend)
	return event.SearchVoicesResponse{Voices: voice.Cards(ranked).Clean(s.ownerId, maxAnswerVoices)}, nil
}

// oneHolder is for the voices of one user: how many others have them does not matter.
func oneHolder(string) int { return 1 }

func (s *Searcher) countHolders(audioKey string) (count int) {
	hash := hashKey(audioKey)
	s.mx.RLock()
	defer s.mx.RUnlock()
	for _, d := range s.audioTagsByNode {
		if d.keySet.has(hash) {
			count++
		}
	}
	return count
}

func (s *Searcher) Holders(audioKey string) (nodeIds []string) {
	s.loadOnFirstUse()
	for _, d := range s.candidates(askedHashes{{hashKey(audioKey)}}, maxHolders) {
		nodeIds = append(nodeIds, d.nodeId)
	}
	return nodeIds
}

type candidate struct {
	nodeAudioTags

	penalty        int
	isDisconnected bool
	closeness      int
}

const (
	closenessFriend = iota
	closenessTrusted
	closenessStranger
)

func (s *Searcher) ownerCloseness(userId string) int {
	switch {
	case s.follows.IsFollowing(s.ownerId, userId):
		return closenessFriend
	case s.trust.Trust(userId).IsTrusted:
		return closenessTrusted
	}
	return closenessStranger
}

func (s *Searcher) candidates(asked askedHashes, limit int) []nodeAudioTags {
	var suitable []candidate
	s.mx.RLock()
	for nodeId, d := range s.audioTagsByNode {
		if nodeId != s.nodeId && d.tagsVersion == tagsVersion && d.keySet.hasAll(asked) {
			suitable = append(suitable, candidate{nodeAudioTags: d, penalty: s.missesByNode[nodeId] / missesPerPenalty})
		}
	}
	s.mx.RUnlock()

	for i := range suitable {
		connectedness := s.peers.Connectedness(warpnet.FromStringToPeerID(suitable[i].nodeId))
		suitable[i].isDisconnected = connectedness != warpnet.Connected && connectedness != warpnet.Limited
		suitable[i].closeness = s.ownerCloseness(suitable[i].userId)
	}
	rand.Shuffle(len(suitable), func(i, j int) { suitable[i], suitable[j] = suitable[j], suitable[i] }) //nolint:gosec
	slices.SortStableFunc(suitable, func(a, b candidate) int {
		if a.isDisconnected != b.isDisconnected {
			if b.isDisconnected {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(a.penalty, b.penalty), cmp.Compare(a.closeness, b.closeness))
	})

	var chosen []nodeAudioTags
	for _, c := range suitable {
		if len(chosen) == limit {
			break
		}
		if !s.isBlocked(c.userId) {
			chosen = append(chosen, c.nodeAudioTags)
		}
	}
	return chosen
}

type nodeAnswer struct {
	nodeId string
	voices []domain.Voice
	err    error
}

func (s *Searcher) ask(candidates []nodeAudioTags, ev event.SearchVoicesEvent, query []audioTag) (found []domain.Voice) {
	answers := make(chan nodeAnswer, len(candidates))
	pendingNodes := map[string]bool{}
	answeredCount := 0
	timeout := time.After(s.askTimeout)
	for {
		for len(candidates) > 0 && len(pendingNodes) < askedAtOnce && answeredCount+len(pendingNodes) < maxAskedNodes {
			pendingNodes[candidates[0].nodeId] = true
			go s.askInBackground(candidates[0], ev, query, answers)
			candidates = candidates[1:]
		}
		if len(pendingNodes) == 0 {
			return found
		}
		select {
		case answer := <-answers:
			delete(pendingNodes, answer.nodeId)
			if answer.isRefused() {
				continue
			}
			s.countMiss(answer.nodeId, answer.err != nil || len(answer.voices) == 0)
			if answer.err != nil {
				log.Debugf("voices: searching at %s: %v", answer.nodeId, answer.err)
				continue
			}
			answeredCount++
			found = append(found, answer.voices...)
		case <-timeout:
			for nodeId := range pendingNodes {
				s.countMiss(nodeId, true)
			}
			return found
		case <-s.stop:
			return found
		}
	}
}

// isRefused tells that the node could not search now, which says nothing about its voices.
func (a nodeAnswer) isRefused() bool {
	return errors.Is(a.err, ErrBusyNode) || errors.Is(a.err, voice.ErrRateLimited) || errors.Is(a.err, voice.ErrOwnerOffline)
}

func (s *Searcher) askInBackground(d nodeAudioTags, ev event.SearchVoicesEvent, query []audioTag, answers chan<- nodeAnswer) {
	voices, err := s.askNode(d, ev, query)
	answers <- nodeAnswer{nodeId: d.nodeId, voices: voices, err: err}
}

func (s *Searcher) countMiss(nodeId string, isMissed bool) {
	s.mx.Lock()
	defer s.mx.Unlock()
	if isMissed {
		s.missesByNode[nodeId]++
		return
	}
	delete(s.missesByNode, nodeId)
}

func (s *Searcher) askNode(d nodeAudioTags, ev event.SearchVoicesEvent, query []audioTag) ([]domain.Voice, error) {
	var resp event.SearchVoicesResponse
	err := s.nodes.Request(d.nodeId, event.PUBLIC_GET_VOICE_SEARCH, ev, &resp)
	if err != nil {
		return nil, err
	}
	if resp.IsBusy {
		return nil, ErrBusyNode
	}
	voices := slices.DeleteFunc(voice.Cards(resp.Voices).Clean(d.userId, maxAnswerVoices), func(voice domain.Voice) bool {
		return !isMatching(query, newAudioTags(voice.Speaker, voice.Title), ev.IsLastPartial)
	})
	if len(voices) == 0 {
		return nil, nil
	}
	return voices, s.rememberUser(d)
}

func (s *Searcher) rememberUser(d nodeAudioTags) error {
	user, err := s.users.Get(d.userId)
	if err == nil {
		if user.NodeId != d.nodeId {
			return ErrOtherOwner
		}
		return nil
	}
	if !errors.Is(err, database.ErrUserNotFound) {
		return err
	}
	if err := s.nodes.Request(d.nodeId, event.PUBLIC_GET_USER, event.GetUserEvent{UserId: d.userId}, &user); err != nil {
		return fmt.Errorf("voices: the owner of found voices: %w", err)
	}
	if user.Id != d.userId || user.Username == "" {
		return ErrOtherOwner
	}
	user.NodeId = d.nodeId
	if _, err := s.users.Create(user); err != nil && !errors.Is(err, database.ErrUserAlreadyExists) {
		return err
	}
	return nil
}
