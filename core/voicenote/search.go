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

package voicenote

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Warp-net/warpnet/core/ratelimit"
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
	foreignSearches  = 4
	maxHolders       = 5
	missesPerPenalty = 3
	answersCacheSize = 128
	answersCacheTTL  = 10 * time.Minute
	knownVoicesTTL   = 15 * time.Second
	ownSearchesKey   = "search"

	ErrBusyNode   warpnet.WarpError = "voices: the node is busy with other searches"
	ErrOtherOwner warpnet.WarpError = "voices: the user lives on another node"
)

var ownSearches = ratelimit.PerMinute(10, 10)

type SearchStorer interface {
	ListKnownVoices() ([]domain.Voice, error)
	FindVoiceByAudio(userId, audioKey string) (domain.Voice, error)
	SetDigest(nodeId string, digest []byte, ttl time.Duration) error
	DeleteDigest(nodeId string) error
	ListDigests(after string, isWanted func(nodeId string) bool, maxSize int) (digests [][]byte, next string, err error)
}

type SearchUsersStorer interface {
	Get(userId string) (domain.User, error)
	Create(user domain.User) (domain.User, error)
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

type DigestsPublisher interface {
	Publish(msg event.Message, topics ...string) error
	Subscribers(topicName string) []warpnet.WarpAddrInfo
}

type knownVoice struct {
	voice domain.Voice
	title []word
	words []word
}

func toKnown(voices ...domain.Voice) []knownVoice {
	known := make([]knownVoice, 0, len(voices))
	for _, voice := range voices {
		known = append(known, knownVoice{voice: voice, title: wordsOf(voice.Title), words: wordsOfVoice(voice)})
	}
	return known
}

type Searcher struct {
	ownerId   string
	nodeId    string
	repo      SearchStorer
	users     SearchUsersStorer
	follows   FollowsReader
	trust     TrustReader
	blocks    BlocksReader
	streamer  NodeStreamer
	peers     PeersNetwork
	publisher DigestsPublisher
	timeout   time.Duration
	pagePause time.Duration

	mx          sync.RWMutex
	digests     map[string]digest
	digestsSize int
	misses      map[string]int

	knownMx sync.Mutex
	known   []knownVoice
	knownAt time.Time

	answers   *expirable.LRU[string, []domain.Voice]
	limits    *ratelimit.Buckets
	foreign   chan struct{}
	stop      chan struct{}
	closeOnce sync.Once
}

func NewSearcher(
	ownerId, nodeId string,
	repo SearchStorer,
	users SearchUsersStorer,
	follows FollowsReader,
	trust TrustReader,
	blocks BlocksReader,
	streamer NodeStreamer,
	peers PeersNetwork,
	publisher DigestsPublisher,
) *Searcher {
	return &Searcher{
		ownerId:   ownerId,
		nodeId:    nodeId,
		repo:      repo,
		users:     users,
		follows:   follows,
		trust:     trust,
		blocks:    blocks,
		streamer:  streamer,
		peers:     peers,
		publisher: publisher,
		timeout:   askTimeout,
		pagePause: digestsPagePause,
		digests:   map[string]digest{},
		misses:    map[string]int{},
		answers:   expirable.NewLRU[string, []domain.Voice](answersCacheSize, nil, answersCacheTTL),
		limits:    ratelimit.NewBuckets(1, time.Hour),
		foreign:   make(chan struct{}, foreignSearches),
		stop:      make(chan struct{}),
	}
}

func (s *Searcher) Start() {
	if err := s.loadDigests(); err != nil {
		log.Errorf("voices: loading digests: %v", err)
	}
	go s.run()
}

func (s *Searcher) Close() {
	if s == nil {
		return
	}
	s.closeOnce.Do(func() {
		close(s.stop)
		s.limits.Close()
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

func (s *Searcher) run() {
	timer := time.NewTimer(firstDigestCheck)
	defer timer.Stop()
	var syncedAt time.Time
	for {
		select {
		case <-s.stop:
			return
		case <-timer.C:
		}
		now := time.Now()
		s.dropOldDigests(now)
		if now.Sub(syncedAt) >= digestSync && s.syncDigests() {
			syncedAt = now
		}
		if err := s.publishDigest(now); err != nil {
			log.Warnf("voices: sending the digest: %v", err)
		}
		if len(s.peers.Peers()) == 0 {
			timer.Reset(firstDigestCheck)
			continue
		}
		timer.Reset(digestCheck)
	}
}

func (s *Searcher) isOwnReady(voice domain.Voice) bool {
	return voice.UserId == s.ownerId && !voice.IsCopying
}

func (s *Searcher) knownVoices() ([]knownVoice, error) {
	s.knownMx.Lock()
	defer s.knownMx.Unlock()
	if time.Since(s.knownAt) < knownVoicesTTL {
		return s.known, nil
	}
	voices, err := s.repo.ListKnownVoices()
	if err != nil {
		return nil, err
	}
	s.known, s.knownAt = toKnown(voices...), time.Now()
	return s.known, nil
}

func (s *Searcher) findKnown(query []word) (near, foreign []knownVoice, err error) {
	known, err := s.knownVoices()
	if err != nil {
		return nil, nil, err
	}
	circles := map[string]int{}
	for _, k := range known {
		if !isMatching(query, k.words, true) {
			continue
		}
		userId := k.voice.UserId
		if _, ok := circles[userId]; !ok {
			circles[userId] = s.nearnessOf(userId)
		}
		switch circles[userId] {
		case nearVoices:
			near = append(near, k)
		case foreignVoices:
			foreign = append(foreign, k)
		}
	}
	return near, foreign, nil
}

const (
	hiddenVoices = iota
	nearVoices
	foreignVoices
)

func (s *Searcher) nearnessOf(userId string) int {
	switch {
	case userId == s.ownerId:
		return nearVoices
	case s.isBlocked(userId):
		return hiddenVoices
	case s.isFriend(userId):
		return nearVoices
	}
	return foreignVoices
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
	words := queryWords(query)
	var remembered []domain.Voice
	for _, voices := range s.answers.Values() {
		for _, voice := range voices {
			if isMatching(words, wordsOfVoice(voice), true) {
				remembered = append(remembered, voice)
			}
		}
	}
	return s.found(words, remembered)
}

func (s *Searcher) found(words []word, answered []domain.Voice) (event.FoundVoicesResponse, error) {
	near, foreign, err := s.findKnown(words)
	if err != nil {
		return event.FoundVoicesResponse{}, err
	}
	for _, k := range toKnown(answered...) {
		if s.isFriend(k.voice.UserId) {
			near = append(near, k)
		} else {
			foreign = append(foreign, k)
		}
	}
	shown := map[string]bool{}
	for _, k := range near {
		shown[k.voice.AudioKey] = true
	}
	foreign = slices.DeleteFunc(foreign, func(k knownVoice) bool { return shown[k.voice.AudioKey] })
	return event.FoundVoicesResponse{
		Near:    s.markAdded(mergeAndRank(words, near, s.countHolders, s.isFriend)),
		Network: s.markAdded(mergeAndRank(words, foreign, s.countHolders, s.isFriend)),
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
	words := queryWords(query)
	if !isLongEnough(query) || len(words) == 0 {
		return s.found(words, nil)
	}
	key := strings.Join(allKeys(words), " ")
	answered, ok := s.answers.Get(key)
	if !ok {
		if !s.limits.Allow(ownSearchesKey, ownSearches) {
			resp, err := s.SearchLocal(query)
			resp.IsLimited = true
			return resp, err
		}
		answered = s.askNetwork(query, words)
		s.answers.Add(key, answered)
	}
	return s.found(words, slices.Clone(answered))
}

func allKeys(words []word) (keys []string) {
	for _, w := range words {
		keys = append(keys, w.keys()...)
	}
	return keys
}

func (s *Searcher) askNetwork(query string, words []word) []domain.Voice {
	nodes := s.candidates(hashAsked(words), maxAskAttempts)
	isLastPartial := len(nodes) == 0 && len(words) > 1
	if isLastPartial {
		nodes = s.candidates(hashAsked(words[:len(words)-1]), maxAskAttempts)
	}
	return s.ask(nodes, event.SearchVoicesEvent{Query: query, IsLastPartial: isLastPartial}, words)
}

func (s *Searcher) SearchOwn(query string, isLastPartial bool) (event.SearchVoicesResponse, error) {
	select {
	case s.foreign <- struct{}{}:
		defer func() { <-s.foreign }()
	default:
		return event.SearchVoicesResponse{Voices: []domain.Voice{}, IsBusy: true}, nil
	}
	known, err := s.knownVoices()
	if err != nil {
		return event.SearchVoicesResponse{}, err
	}
	words := queryWords(query)
	var own []knownVoice
	for _, k := range known {
		if s.isOwnReady(k.voice) && isMatching(words, k.words, isLastPartial) {
			own = append(own, k)
		}
	}
	ranked := mergeAndRank(words, own, func(string) int { return 1 }, s.isFriend)
	return event.SearchVoicesResponse{Voices: cleanCards(s.ownerId, ranked, maxAnswerVoices)}, nil
}

func (s *Searcher) countHolders(audioKey string) (count int) {
	hash := hashWord(audioKey)
	s.mx.RLock()
	defer s.mx.RUnlock()
	for _, d := range s.digests {
		if d.words.has(hash) {
			count++
		}
	}
	return count
}

func (s *Searcher) Holders(audioKey string) (nodeIds []string) {
	for _, d := range s.candidates(askedHashes{{hashWord(audioKey)}}, maxHolders) {
		nodeIds = append(nodeIds, d.nodeId)
	}
	return nodeIds
}

type candidate struct {
	digest

	penalty int
	isAway  bool
	circle  int
}

const (
	circleFriend = iota
	circleTrusted
	circleStranger
)

func (s *Searcher) circleOf(userId string) int {
	switch {
	case s.follows.IsFollowing(s.ownerId, userId):
		return circleFriend
	case s.trust.Trust(userId).IsTrusted:
		return circleTrusted
	}
	return circleStranger
}

func (s *Searcher) candidates(asked askedHashes, limit int) []digest {
	var suitable []candidate
	s.mx.RLock()
	for nodeId, d := range s.digests {
		if nodeId != s.nodeId && d.version == wordsVersion && d.words.hasAll(asked) {
			suitable = append(suitable, candidate{digest: d, penalty: s.misses[nodeId] / missesPerPenalty})
		}
	}
	s.mx.RUnlock()

	for i := range suitable {
		connectedness := s.peers.Connectedness(warpnet.FromStringToPeerID(suitable[i].nodeId))
		suitable[i].isAway = connectedness != warpnet.Connected && connectedness != warpnet.Limited
		suitable[i].circle = s.circleOf(suitable[i].userId)
	}
	rand.Shuffle(len(suitable), func(i, j int) { suitable[i], suitable[j] = suitable[j], suitable[i] }) //nolint:gosec
	slices.SortStableFunc(suitable, func(a, b candidate) int {
		if a.isAway != b.isAway {
			if b.isAway {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(a.penalty, b.penalty), cmp.Compare(a.circle, b.circle))
	})

	var chosen []digest
	for _, c := range suitable {
		if len(chosen) == limit {
			break
		}
		if !s.isBlocked(c.userId) {
			chosen = append(chosen, c.digest)
		}
	}
	return chosen
}

type nodeAnswer struct {
	nodeId string
	voices []domain.Voice
	err    error
}

func (s *Searcher) ask(nodes []digest, ev event.SearchVoicesEvent, words []word) (voices []domain.Voice) {
	answers := make(chan nodeAnswer, len(nodes))
	waiting := map[string]bool{}
	answered := 0
	timeout := time.After(s.timeout)
	for {
		for len(nodes) > 0 && len(waiting) < askedAtOnce && answered+len(waiting) < maxAskedNodes {
			d := nodes[0]
			nodes = nodes[1:]
			waiting[d.nodeId] = true
			go func() {
				found, err := s.askNode(d, ev, words)
				answers <- nodeAnswer{nodeId: d.nodeId, voices: found, err: err}
			}()
		}
		if len(waiting) == 0 {
			return voices
		}
		select {
		case answer := <-answers:
			delete(waiting, answer.nodeId)
			if errors.Is(answer.err, ErrBusyNode) || errors.Is(answer.err, ErrRateLimited) || errors.Is(answer.err, ErrOwnerOffline) {
				continue
			}
			s.countMiss(answer.nodeId, answer.err != nil || len(answer.voices) == 0)
			if answer.err != nil {
				log.Debugf("voices: searching at %s: %v", answer.nodeId, answer.err)
				continue
			}
			answered++
			voices = append(voices, answer.voices...)
		case <-timeout:
			for nodeId := range maps.Keys(waiting) {
				s.countMiss(nodeId, true)
			}
			return voices
		case <-s.stop:
			return voices
		}
	}
}

func (s *Searcher) countMiss(nodeId string, isMissed bool) {
	s.mx.Lock()
	defer s.mx.Unlock()
	if isMissed {
		s.misses[nodeId]++
		return
	}
	delete(s.misses, nodeId)
}

func (s *Searcher) askNode(d digest, ev event.SearchVoicesEvent, words []word) ([]domain.Voice, error) {
	var resp event.SearchVoicesResponse
	err := requestNode(s.streamer, d.nodeId, event.PUBLIC_GET_VOICE_SEARCH, ev, &resp)
	if err != nil {
		return nil, err
	}
	if resp.IsBusy {
		return nil, ErrBusyNode
	}
	voices := slices.DeleteFunc(cleanCards(d.userId, resp.Voices, maxAnswerVoices), func(voice domain.Voice) bool {
		return !isMatching(words, wordsOfVoice(voice), ev.IsLastPartial)
	})
	if len(voices) == 0 {
		return nil, nil
	}
	return voices, s.rememberUser(d)
}

func (s *Searcher) rememberUser(d digest) error {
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
	if err := requestNode(s.streamer, d.nodeId, event.PUBLIC_GET_USER, event.GetUserEvent{UserId: d.userId}, &user); err != nil {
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
