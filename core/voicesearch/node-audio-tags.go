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
	"bytes"
	"crypto/ed25519"
	"errors"
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/Warp-net/warpnet/security"
	"github.com/docker/go-units"
	log "github.com/sirupsen/logrus"
)

const (
	audioTagsTTL       = 14 * 24 * time.Hour
	publishInterval    = 24 * time.Hour
	republishInterval  = 7 * 24 * time.Hour
	minPublishGap      = 20 * time.Hour
	maxClockDrift      = 10 * time.Minute
	checkPeriod        = 10 * time.Minute
	noPeersCheckPeriod = time.Minute
	syncInterval       = 24 * time.Hour
	maxPageBytes       = 3 * units.MiB
	maxPages           = 100
	pagesPause         = 4 * time.Second
	maxAudioTagsBytes  = 64 * units.MiB
	syncedNeighbours   = 3
	maxSyncAttempts    = 30

	ErrMalformedAudioTags warpnet.WarpError = "voices: malformed nodeAudioTags"
)

type nodeAudioTags struct {
	userId      string
	nodeId      string
	tagsVersion int
	keySet      keySet
	sentAt      time.Time
}

func readNodeAudioTags(data []byte, now time.Time) (nodeAudioTags, error) {
	var msg event.Message
	if err := json.Unmarshal(data, &msg); err != nil {
		return nodeAudioTags{}, fmt.Errorf("%w: %w", ErrMalformedAudioTags, err)
	}
	if msg.Destination != event.NodeAudioTagsTopic {
		return nodeAudioTags{}, fmt.Errorf("%w: destination", ErrMalformedAudioTags)
	}
	if msg.Timestamp.After(now.Add(maxClockDrift)) || msg.Timestamp.Before(now.Add(-audioTagsTTL)) {
		return nodeAudioTags{}, fmt.Errorf("%w: time", ErrMalformedAudioTags)
	}
	pubKey := warpnet.FromIDToPubKey(warpnet.FromStringToPeerID(msg.NodeId))
	if len(pubKey) != ed25519.PublicKeySize {
		return nodeAudioTags{}, fmt.Errorf("%w: node id", ErrMalformedAudioTags)
	}
	if err := security.VerifySignature(pubKey, msg.SigningBytes(), msg.Signature); err != nil {
		return nodeAudioTags{}, fmt.Errorf("%w: %w", ErrMalformedAudioTags, err)
	}
	var body event.NodeAudioTags
	if err := json.Unmarshal(msg.Body, &body); err != nil {
		return nodeAudioTags{}, fmt.Errorf("%w: %w", ErrMalformedAudioTags, err)
	}
	if body.UserId == "" || !keySet(body.Keys).isValid() {
		return nodeAudioTags{}, fmt.Errorf("%w: keys", ErrMalformedAudioTags)
	}
	return nodeAudioTags{
		userId: body.UserId, nodeId: msg.NodeId, tagsVersion: body.TagsVersion, keySet: body.Keys, sentAt: msg.Timestamp,
	}, nil
}

// listAudioKeys are what others can look for: the audio tags of the voices and the audio itself.
func listAudioKeys(voices []domain.Voice) (keys []string) {
	isListed := map[string]bool{}
	for _, voice := range voices {
		for _, key := range append(listForms(newAudioTags(voice.Speaker, voice.Title)), voice.AudioKey) {
			if !isListed[key] {
				isListed[key] = true
				keys = append(keys, key)
			}
		}
	}
	return keys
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
	if err := s.repo.SetAudioTags(d.nodeId, data, time.Until(d.sentAt.Add(audioTagsTTL))); err != nil {
		return err
	}
	s.setAudioTags(d)
	return s.dropLargestAudioTags()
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
		if err := s.repo.DeleteAudioTags(largestNodeId); err != nil {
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
	lastNodeId := ""
	for {
		signedAudioTags, nextNodeId, err := s.repo.ListAudioTags(lastNodeId, maxPageBytes)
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
		if nextNodeId == event.EndCursor {
			return nil
		}
		lastNodeId = nextNodeId
	}
}

func (s *Searcher) NodeAudioTags(since time.Time, cursor string) (event.NodeAudioTagsResponse, error) {
	resp := event.NodeAudioTagsResponse{Nodes: []event.Message{}, Cursor: event.EndCursor}
	if cursor == event.EndCursor {
		return resp, nil
	}
	s.loadOnFirstUse()
	signedAudioTags, next, err := s.repo.ListAudioTagsByNodes(s.nodesSentAfter(since), cursor, maxPageBytes)
	if err != nil {
		return resp, err
	}
	for _, data := range signedAudioTags {
		var msg event.Message
		if err := json.Unmarshal(data, &msg); err != nil {
			return resp, err
		}
		resp.Nodes = append(resp.Nodes, msg)
	}
	resp.Cursor = next
	return resp, nil
}

func (s *Searcher) nodesSentAfter(since time.Time) (nodeIds []string) {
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
	since := s.latestSentAt().Add(-publishInterval)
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

func (s *Searcher) latestSentAt() (sentAt time.Time) {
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
		if err := s.nodes.Request(nodeId, event.PUBLIC_GET_VOICE_AUDIO_TAGS, ev, &page); err != nil {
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
	indexed, err := s.indexedVoices()
	if err != nil {
		return err
	}
	var ownVoices []domain.Voice
	for _, candidate := range indexed {
		if s.isOwnReady(candidate.voice) {
			ownVoices = append(ownVoices, candidate.voice)
		}
	}
	current := newKeySet(listAudioKeys(ownVoices))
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
