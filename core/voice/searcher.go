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
	"bytes"
	"cmp"
	"errors"
	"fmt"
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
	"github.com/Warp-net/warpnet/json"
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
	SetNodeAudioTags(nodeId string, nodeAudioTags []byte, ttl time.Duration) error
	DeleteNodeAudioTags(nodeId string) error
	GetNodeAudioTags(nodeId string) ([]byte, error)
	ListNodeAudioTags(limit *uint64, cursor *string) (signed [][]byte, next string, err error)
	ListVoices(userId string, limit *uint64, cursor *string) (voices []domain.Voice, total int, next string, err error)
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

type Searcher struct {
	ownerId    string
	nodeId     string
	repo       SearchStorer
	users      SearchUsersStorer
	follows    FollowsReader
	trust      TrustReader
	blocks     BlocksReader
	nodes      *requester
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
	firstWaitOver chan struct{}
	stop          chan struct{}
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
		nodes:           newRequester(streamer),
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
		firstWaitOver:   make(chan struct{}),
		stop:            make(chan struct{}),
	}
}

type ownerGroup int

const (
	groupBlocked ownerGroup = iota
	groupCircle
	groupStrangers
)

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

type nodeAnswer struct {
	nodeId string
	voices []domain.Voice
	err    error
}

// isRefused tells that the node could not search now, which says nothing about its voices.
func (a nodeAnswer) isRefused() bool {
	return errors.Is(a.err, ErrBusyNode) || errors.Is(a.err, ErrRateLimited) || errors.Is(a.err, ErrOwnerOffline)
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

func (s *Searcher) SearchLocal(query string) (event.FoundVoicesResponse, error) {
	s.startListening()
	tags := newQueryTags(query)
	var matching []domain.Voice
	for _, answer := range s.networkAnswers.Values() {
		for _, voice := range answer {
			nameTags := newAudioTags(voice.Speaker, voice.Title)
			if isMatching(tags, nameTags, true) {
				matching = append(matching, voice)
			}
		}
	}
	return s.mergeWithIndexed(tags, matching)
}

func (s *Searcher) SearchNetwork(query string) (event.FoundVoicesResponse, error) {
	s.startListening()
	tags := newQueryTags(query)
	if !isLongEnough(query) || len(tags) == 0 {
		return s.mergeWithIndexed(tags, nil)
	}
	forms := listAllForms(tags)
	cacheKey := strings.Join(forms, " ")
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
	fromNetwork := slices.Clone(answer)
	return s.mergeWithIndexed(tags, fromNetwork)
}

func (s *Searcher) SearchOwn(query string, isLastUnfinished bool) (event.SearchVoicesResponse, error) {
	select {
	case s.peerSearches <- struct{}{}:
		defer func() { <-s.peerSearches }()
	default:
		return event.SearchVoicesResponse{Voices: []domain.Voice{}, IsBusy: true}, nil
	}
	indexed, err := s.loadIndex()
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
	ranked := mergeAndRank(tags, matching, countOneHolder, s.isFriend)
	voices := cleanVoices(s.ownerId, ranked, maxAnswerVoices)
	return event.SearchVoicesResponse{Voices: voices}, nil
}

func (s *Searcher) FindHolders(audioKey string) (nodeIds []string) {
	s.loadOnFirstUse()
	asked := askedHashes{{hashKey(audioKey)}}
	for _, d := range s.findCandidates(asked, maxHolders) {
		nodeIds = append(nodeIds, d.nodeId)
	}
	return nodeIds
}

// IsAcceptable checks that the author signed the audio tags and does not send them too often.
func (s *Searcher) IsAcceptable(author warpnet.WarpPeerID, data []byte) bool {
	d, err := readNodeAudioTags(data, time.Now())
	if err != nil || d.nodeId != author.String() {
		return false
	}
	s.mx.RLock()
	defer s.mx.RUnlock()
	previous, ok := s.audioTagsByNode[d.nodeId]
	return !ok || d.sentAt.Sub(previous.sentAt) >= minPublishGap
}

func (s *Searcher) AddNodeAudioTags(data []byte) error {
	d, err := readNodeAudioTags(data, time.Now())
	if err != nil {
		return err
	}
	s.mx.Lock()
	defer s.mx.Unlock()
	if stored, ok := s.audioTagsByNode[d.nodeId]; ok && !d.sentAt.After(stored.sentAt) {
		return nil
	}
	expiresAt := d.sentAt.Add(audioTagsTTL)
	if err := s.repo.SetNodeAudioTags(d.nodeId, data, time.Until(expiresAt)); err != nil {
		return err
	}
	s.setAudioTags(d)
	return s.dropLargestAudioTags()
}

// ListNodeAudioTags pages by size and not by count: one node may send 128 KB and another a hundred bytes.
func (s *Searcher) ListNodeAudioTags(since time.Time, cursor string) (event.NodeAudioTagsResponse, error) {
	resp := event.NodeAudioTagsResponse{Nodes: []event.Message{}, Cursor: event.EndCursor}
	if cursor == event.EndCursor {
		return resp, nil
	}
	s.loadOnFirstUse()
	nodeIds := s.listNodesSentAfter(since)
	slices.Sort(nodeIds)
	pageBytes := 0
	for _, nodeId := range nodeIds {
		if nodeId <= cursor {
			continue
		}
		if pageBytes >= maxPageBytes {
			resp.Cursor = cursor
			return resp, nil
		}
		signed, err := s.repo.GetNodeAudioTags(nodeId)
		if err != nil {
			log.Debugf("voices: reading audio tags of %s: %v", nodeId, err)
			continue
		}
		var msg event.Message
		if err := json.Unmarshal(signed, &msg); err != nil {
			return resp, err
		}
		resp.Nodes = append(resp.Nodes, msg)
		pageBytes += len(signed)
		cursor = nodeId
	}
	return resp, nil
}

// Start makes the node tell the network about the voices of its owner, if there are any.
// The rest waits for the first search.
func (s *Searcher) Start() {
	go s.findOwnVoices()
}

func (s *Searcher) StartPublishing() {
	s.publishOnce.Do(func() { go s.runPublishing() })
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

func (s *Searcher) loadIndex() ([]indexedVoice, error) {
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
	indexed, err := s.loadIndex()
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
			groups[userId] = s.chooseGroup(userId)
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

func (s *Searcher) chooseGroup(userId string) ownerGroup {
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
	near := mergeAndRank(query, fromCircle, s.countHolders, s.isFriend)
	near = s.markAdded(near)
	network := mergeAndRank(query, fromStrangers, s.countHolders, s.isFriend)
	network = s.markAdded(network)
	return event.FoundVoicesResponse{Near: near, Network: network}, nil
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

func (s *Searcher) askNetwork(query string, tags []audioTag) []domain.Voice {
	asked := hashAudioTags(tags)
	candidates := s.findCandidates(asked, maxAskAttempts)
	isLastUnfinished := len(candidates) == 0 && len(tags) > 1
	if isLastUnfinished {
		withoutLast := asked[:len(asked)-1]
		candidates = s.findCandidates(withoutLast, maxAskAttempts)
	}
	return s.ask(candidates, event.SearchVoicesEvent{Query: query, IsLastPartial: isLastUnfinished}, tags)
}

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

func (s *Searcher) rateCloseness(userId string) int {
	switch {
	case s.follows.IsFollowing(s.ownerId, userId):
		return closenessFriend
	case s.trust.Trust(userId).IsTrusted:
		return closenessTrusted
	}
	return closenessStranger
}

func (s *Searcher) findCandidates(asked askedHashes, limit int) []nodeAudioTags {
	var suitable []candidate
	s.mx.RLock()
	for nodeId, d := range s.audioTagsByNode {
		if nodeId != s.nodeId && d.tagsVersion == tagsVersion && d.keySet.hasAll(asked) {
			suitable = append(suitable, candidate{nodeAudioTags: d, penalty: s.missesByNode[nodeId] / missesPerPenalty})
		}
	}
	s.mx.RUnlock()

	for i := range suitable {
		peerId := warpnet.FromStringToPeerID(suitable[i].nodeId)
		connectedness := s.peers.Connectedness(peerId)
		suitable[i].isDisconnected = connectedness != warpnet.Connected && connectedness != warpnet.Limited
		suitable[i].closeness = s.rateCloseness(suitable[i].userId)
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
	err := s.nodes.request(d.nodeId, event.PUBLIC_GET_VOICE_SEARCH, ev, &resp)
	if err != nil {
		return nil, err
	}
	if resp.IsBusy {
		return nil, ErrBusyNode
	}
	voices := cleanVoices(d.userId, resp.Voices, maxAnswerVoices)
	voices = slices.DeleteFunc(voices, func(voice domain.Voice) bool {
		nameTags := newAudioTags(voice.Speaker, voice.Title)
		return !isMatching(query, nameTags, ev.IsLastPartial)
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
	if err := s.nodes.request(d.nodeId, event.PUBLIC_GET_USER, event.GetUserEvent{UserId: d.userId}, &user); err != nil {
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

func (s *Searcher) setAudioTags(d nodeAudioTags) {
	s.audioTagsBytes += len(d.keySet) - len(s.audioTagsByNode[d.nodeId].keySet)
	s.audioTagsByNode[d.nodeId] = d
}

func (s *Searcher) removeAudioTags(nodeId string) {
	s.audioTagsBytes -= len(s.audioTagsByNode[nodeId].keySet)
	delete(s.audioTagsByNode, nodeId)
}

func (s *Searcher) dropLargestAudioTags() error {
	for s.audioTagsBytes > maxAudioTagsBytes {
		largestNodeId := ""
		for nodeId, d := range s.audioTagsByNode {
			if nodeId == s.nodeId || s.follows.IsFollowing(s.ownerId, d.userId) {
				continue
			}
			if largestNodeId == "" || len(d.keySet) > len(s.audioTagsByNode[largestNodeId].keySet) {
				largestNodeId = nodeId
			}
		}
		if largestNodeId == "" {
			return nil
		}
		s.removeAudioTags(largestNodeId)
		if err := s.repo.DeleteNodeAudioTags(largestNodeId); err != nil {
			return err
		}
	}
	return nil
}

func (s *Searcher) dropOldAudioTags(now time.Time) {
	s.mx.Lock()
	defer s.mx.Unlock()
	for nodeId, d := range s.audioTagsByNode {
		if d.sentAt.Before(now.Add(-audioTagsTTL)) {
			s.removeAudioTags(nodeId)
		}
	}
}

func (s *Searcher) loadAudioTags() error {
	limit, cursor := uint64(loadedAtOnce), ""
	for cursor != event.EndCursor {
		signedAudioTags, next, err := s.repo.ListNodeAudioTags(&limit, &cursor)
		if err != nil {
			return err
		}
		s.mx.Lock()
		for _, data := range signedAudioTags {
			d, err := readNodeAudioTags(data, time.Now())
			if err == nil && d.sentAt.After(s.audioTagsByNode[d.nodeId].sentAt) {
				s.setAudioTags(d)
			}
		}
		s.mx.Unlock()
		cursor = next
	}
	return nil
}

func (s *Searcher) listNodesSentAfter(since time.Time) (nodeIds []string) {
	s.mx.RLock()
	defer s.mx.RUnlock()
	for nodeId, d := range s.audioTagsByNode {
		if d.sentAt.After(since) {
			nodeIds = append(nodeIds, nodeId)
		}
	}
	return nodeIds
}

func (s *Searcher) syncAudioTags() (isAnswered bool) {
	since := s.findLatestSentAt().Add(-publishInterval)
	peers := s.peers.Peers()
	rand.Shuffle(len(peers), func(i, j int) { peers[i], peers[j] = peers[j], peers[i] }) //nolint:gosec
	answeredCount := 0
	for _, peerId := range peers[:min(len(peers), maxSyncAttempts)] {
		if answeredCount == syncedNeighbours || s.isStopped() {
			break
		}
		if err := s.fetchAudioTags(peerId.String(), since); err != nil {
			log.Debugf("voices: audio tags of %s: %v", peerId, err)
			continue
		}
		answeredCount++
	}
	return answeredCount > 0
}

func (s *Searcher) findLatestSentAt() (sentAt time.Time) {
	s.mx.RLock()
	defer s.mx.RUnlock()
	for nodeId, d := range s.audioTagsByNode {
		if nodeId != s.nodeId && d.sentAt.After(sentAt) {
			sentAt = d.sentAt
		}
	}
	return sentAt
}

func (s *Searcher) fetchAudioTags(nodeId string, since time.Time) error {
	cursor := ""
	for range maxPages {
		var page event.NodeAudioTagsResponse
		ev := event.GetNodeAudioTagsEvent{Since: since, Cursor: cursor}
		if err := s.nodes.request(nodeId, event.PUBLIC_GET_VOICE_AUDIO_TAGS, ev, &page); err != nil {
			return err
		}
		for _, msg := range page.Nodes {
			data, err := json.Marshal(msg)
			if err != nil {
				return err
			}
			if err := s.AddNodeAudioTags(data); err != nil && !errors.Is(err, ErrMalformedAudioTags) {
				return err
			}
		}
		if page.Cursor == event.EndCursor || page.Cursor <= cursor {
			return nil
		}
		cursor = page.Cursor
		select {
		case <-s.stop:
			return nil
		case <-time.After(s.pagePause):
		}
	}
	return nil
}

func (s *Searcher) isPublishingDue(voicesCount int, current keySet, now time.Time) bool {
	s.mx.RLock()
	defer s.mx.RUnlock()
	sent, ok := s.audioTagsByNode[s.nodeId]
	if !ok {
		return voicesCount > 0
	}
	age := now.Sub(sent.sentAt)
	return age >= republishInterval || (age >= publishInterval && !bytes.Equal(sent.keySet, current))
}

func (s *Searcher) isRecentlyPublished(now time.Time) bool {
	s.mx.RLock()
	defer s.mx.RUnlock()
	sent, ok := s.audioTagsByNode[s.nodeId]
	return ok && now.Sub(sent.sentAt) < publishInterval
}

func (s *Searcher) publishAudioTags(now time.Time) error {
	if s.isRecentlyPublished(now) || len(s.gossip.Subscribers(event.NodeAudioTagsTopic)) == 0 {
		return nil
	}
	indexed, err := s.loadIndex()
	if err != nil {
		return err
	}
	var ownVoices []domain.Voice
	for _, candidate := range indexed {
		if s.isOwnReady(candidate.voice) {
			ownVoices = append(ownVoices, candidate.voice)
		}
	}
	ownKeys := listAudioKeys(ownVoices)
	current := newKeySet(ownKeys)
	if !s.isPublishingDue(len(ownVoices), current, now) {
		return nil
	}
	body, err := json.Marshal(event.NodeAudioTags{UserId: s.ownerId, TagsVersion: tagsVersion, Keys: current})
	if err != nil {
		return err
	}
	data, err := s.gossip.Sign(event.Message{Body: body, Destination: event.NodeAudioTagsTopic})
	if err != nil {
		return err
	}
	if err := s.gossip.PublishRaw(event.NodeAudioTagsTopic, data); err != nil {
		return err
	}
	return s.AddNodeAudioTags(data)
}

func (s *Searcher) findOwnVoices() {
	limit := uint64(1)
	voices, _, _, err := s.repo.ListVoices(s.ownerId, &limit, nil)
	if err != nil {
		log.Errorf("voices: looking for own voices: %v", err)
		return
	}
	if len(voices) > 0 {
		s.StartPublishing()
	}
}

func (s *Searcher) runPublishing() {
	s.loadOnFirstUse()
	for s.sleepUntilNextCheck() {
		if err := s.publishAudioTags(time.Now()); err != nil {
			log.Warnf("voices: sending the audio tags: %v", err)
		}
	}
}

func (s *Searcher) startListening() {
	s.listenOnce.Do(func() {
		time.AfterFunc(firstSyncWait, func() { close(s.firstWaitOver) })
		go s.runListening()
	})
}

func (s *Searcher) runListening() {
	s.loadOnFirstUse()
	if err := s.subscribe(); err != nil {
		log.Errorf("voices: listening to audio tags: %v", err)
	}
	isAnswered := s.syncAudioTags()
	close(s.firstSyncDone)
	lastSyncAt := time.Now()
	for s.sleepUntilNextCheck() {
		now := time.Now()
		s.dropOldAudioTags(now)
		if isAnswered && now.Sub(lastSyncAt) < syncInterval {
			continue
		}
		isAnswered, lastSyncAt = s.syncAudioTags(), now
	}
}

func (s *Searcher) subscribe() error {
	if err := s.gossip.SetValidator(event.NodeAudioTagsTopic, s.IsAcceptable); err != nil {
		return err
	}
	return s.gossip.SubscribeRaw(event.NodeAudioTagsTopic, s.AddNodeAudioTags)
}

// waitForFirstSync gives the first searches time to learn who has which voices, once for all of them.
func (s *Searcher) waitForFirstSync() (isDone bool) {
	select {
	case <-s.firstSyncDone:
	case <-s.firstWaitOver:
	case <-s.stop:
	}
	select {
	case <-s.firstSyncDone:
		return true
	default:
		return false
	}
}

func (s *Searcher) loadOnFirstUse() {
	s.loadOnce.Do(func() {
		if err := s.loadAudioTags(); err != nil {
			log.Errorf("voices: loading audio tags: %v", err)
		}
	})
}

func (s *Searcher) sleepUntilNextCheck() (isRunning bool) {
	if len(s.peers.Peers()) == 0 {
		return s.sleep(noPeersCheckPeriod)
	}
	return s.sleep(checkPeriod)
}

func (s *Searcher) sleep(d time.Duration) (isRunning bool) {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-s.stop:
		return false
	case <-timer.C:
		return true
	}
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

// countOneHolder ranks the voices of one user: how many others have them does not matter.
func countOneHolder(string) int { return 1 }
