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
	digestTTL        = 14 * 24 * time.Hour
	digestInterval   = 24 * time.Hour
	digestRepeat     = 7 * 24 * time.Hour
	digestMinGap     = 20 * time.Hour
	digestClockDrift = 10 * time.Minute
	digestCheck      = 10 * time.Minute
	firstDigestCheck = time.Minute
	digestSync       = 24 * time.Hour
	maxDigestsPage   = 3 * units.MiB
	maxDigestPages   = 100
	digestsPagePause = 4 * time.Second
	maxDigestsSize   = 64 * units.MiB
	syncedNeighbours = 3
	maxSyncAttempts  = 30

	ErrMalformedDigest warpnet.WarpError = "voices: malformed digest"
)

type digest struct {
	userId  string
	nodeId  string
	version int
	words   wordSet
	sentAt  time.Time
}

func readDigest(data []byte, now time.Time) (digest, error) {
	var msg event.Message
	if err := json.Unmarshal(data, &msg); err != nil {
		return digest{}, fmt.Errorf("%w: %w", ErrMalformedDigest, err)
	}
	if msg.Destination != event.VoiceDigestsTopic {
		return digest{}, fmt.Errorf("%w: destination", ErrMalformedDigest)
	}
	if msg.Timestamp.After(now.Add(digestClockDrift)) || msg.Timestamp.Before(now.Add(-digestTTL)) {
		return digest{}, fmt.Errorf("%w: time", ErrMalformedDigest)
	}
	pubKey := warpnet.FromIDToPubKey(warpnet.FromStringToPeerID(msg.NodeId))
	if len(pubKey) != ed25519.PublicKeySize {
		return digest{}, fmt.Errorf("%w: node id", ErrMalformedDigest)
	}
	if err := security.VerifySignature(pubKey, msg.SigningBytes(), msg.Signature); err != nil {
		return digest{}, fmt.Errorf("%w: %w", ErrMalformedDigest, err)
	}
	var body event.VoiceDigest
	if err := json.Unmarshal(msg.Body, &body); err != nil {
		return digest{}, fmt.Errorf("%w: %w", ErrMalformedDigest, err)
	}
	if body.UserId == "" || !wordSet(body.Words).isValid() {
		return digest{}, fmt.Errorf("%w: words", ErrMalformedDigest)
	}
	return digest{
		userId: body.UserId, nodeId: msg.NodeId, version: body.WordsVersion, words: body.Words, sentAt: msg.Timestamp,
	}, nil
}

func digestWords(voices []domain.Voice) []string {
	var (
		words []string
		known = map[string]bool{}
	)
	for _, voice := range voices {
		keys := []string{voice.AudioKey}
		for _, w := range wordsOfVoice(voice) {
			keys = append(keys, w.keys()...)
		}
		for _, key := range keys {
			if !known[key] {
				known[key] = true
				words = append(words, key)
			}
		}
	}
	return words
}

func (s *Searcher) IsDigestWanted(author warpnet.WarpPeerID, data []byte) bool {
	d, err := readDigest(data, time.Now())
	if err != nil || d.nodeId != author.String() {
		return false
	}
	s.mx.RLock()
	defer s.mx.RUnlock()
	known, ok := s.digests[d.nodeId]
	return !ok || d.sentAt.Sub(known.sentAt) >= digestMinGap
}

func (s *Searcher) AddDigest(data []byte) error {
	d, err := readDigest(data, time.Now())
	if err != nil {
		return err
	}
	s.mx.Lock()
	defer s.mx.Unlock()
	if known, ok := s.digests[d.nodeId]; ok && !d.sentAt.After(known.sentAt) {
		return nil
	}
	if err := s.repo.SetDigest(d.nodeId, data, time.Until(d.sentAt.Add(digestTTL))); err != nil {
		return err
	}
	s.keepDigest(d)
	return s.dropExtraDigests()
}

func (s *Searcher) keepDigest(d digest) {
	s.digestsSize += len(d.words) - len(s.digests[d.nodeId].words)
	s.digests[d.nodeId] = d
}

func (s *Searcher) forgetDigest(nodeId string) {
	s.digestsSize -= len(s.digests[nodeId].words)
	delete(s.digests, nodeId)
}

func (s *Searcher) dropExtraDigests() error {
	for s.digestsSize > maxDigestsSize {
		extra := ""
		for nodeId, d := range s.digests {
			if nodeId == s.nodeId || s.follows.IsFollowing(s.ownerId, d.userId) {
				continue
			}
			if extra == "" || len(d.words) > len(s.digests[extra].words) {
				extra = nodeId
			}
		}
		if extra == "" {
			return nil
		}
		s.forgetDigest(extra)
		if err := s.repo.DeleteDigest(extra); err != nil {
			return err
		}
	}
	return nil
}

func (s *Searcher) dropOldDigests(now time.Time) {
	s.mx.Lock()
	defer s.mx.Unlock()
	for nodeId, d := range s.digests {
		if d.sentAt.Before(now.Add(-digestTTL)) {
			s.forgetDigest(nodeId)
		}
	}
}

func (s *Searcher) loadDigests() error {
	after := ""
	for {
		stored, next, err := s.repo.ListDigests(after, nil, maxDigestsPage)
		if err != nil {
			return err
		}
		s.mx.Lock()
		for _, data := range stored {
			if d, err := readDigest(data, time.Now()); err == nil {
				s.keepDigest(d)
			}
		}
		s.mx.Unlock()
		if next == event.EndCursor {
			return nil
		}
		after = next
	}
}

func (s *Searcher) Digests(since time.Time, cursor string) (event.VoiceDigestsResponse, error) {
	resp := event.VoiceDigestsResponse{Digests: []event.Message{}, Cursor: event.EndCursor}
	if cursor == event.EndCursor {
		return resp, nil
	}
	isFresh := func(nodeId string) bool {
		s.mx.RLock()
		defer s.mx.RUnlock()
		d, ok := s.digests[nodeId]
		return ok && d.sentAt.After(since)
	}
	stored, next, err := s.repo.ListDigests(cursor, isFresh, maxDigestsPage)
	if err != nil {
		return resp, err
	}
	for _, data := range stored {
		var msg event.Message
		if err := json.Unmarshal(data, &msg); err != nil {
			return resp, err
		}
		resp.Digests = append(resp.Digests, msg)
	}
	resp.Cursor = next
	return resp, nil
}

func (s *Searcher) syncDigests() (isSynced bool) {
	since := s.latestDigest().Add(-digestInterval)
	peers := s.peers.Peers()
	rand.Shuffle(len(peers), func(i, j int) { peers[i], peers[j] = peers[j], peers[i] }) //nolint:gosec
	synced := 0
	for _, peerId := range peers[:min(len(peers), maxSyncAttempts)] {
		if synced == syncedNeighbours || s.isStopped() {
			break
		}
		if err := s.fetchDigests(peerId.String(), since); err != nil {
			log.Debugf("voices: digests of %s: %v", peerId, err)
			continue
		}
		synced++
	}
	return synced > 0
}

func (s *Searcher) latestDigest() (latest time.Time) {
	s.mx.RLock()
	defer s.mx.RUnlock()
	for nodeId, d := range s.digests {
		if nodeId != s.nodeId && d.sentAt.After(latest) {
			latest = d.sentAt
		}
	}
	return latest
}

func (s *Searcher) fetchDigests(nodeId string, since time.Time) error {
	cursor := ""
	for range maxDigestPages {
		var page event.VoiceDigestsResponse
		ev := event.GetVoiceDigestsEvent{Since: since, Cursor: cursor}
		if err := requestNode(s.streamer, nodeId, event.PUBLIC_GET_VOICE_DIGESTS, ev, &page); err != nil {
			return err
		}
		for _, msg := range page.Digests {
			data, err := json.Marshal(msg)
			if err != nil {
				return err
			}
			if err := s.AddDigest(data); err != nil && !errors.Is(err, ErrMalformedDigest) {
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

func (s *Searcher) isDigestDue(voicesCount int, words wordSet, now time.Time) bool {
	s.mx.RLock()
	defer s.mx.RUnlock()
	sent, ok := s.digests[s.nodeId]
	if !ok {
		return voicesCount > 0
	}
	age := now.Sub(sent.sentAt)
	return age >= digestRepeat || (age >= digestInterval && !bytes.Equal(sent.words, words))
}

func (s *Searcher) publishDigest(now time.Time) error {
	known, err := s.knownVoices()
	if err != nil {
		return err
	}
	var voices []domain.Voice
	for _, k := range known {
		if s.isOwnReady(k.voice) {
			voices = append(voices, k.voice)
		}
	}
	words := newWordSet(digestWords(voices))
	if !s.isDigestDue(len(voices), words, now) || len(s.publisher.Subscribers(event.VoiceDigestsTopic)) == 0 {
		return nil
	}
	body, err := json.Marshal(event.VoiceDigest{UserId: s.ownerId, WordsVersion: wordsVersion, Words: words})
	if err != nil {
		return err
	}
	return s.publisher.Publish(event.Message{Body: body, Destination: event.VoiceDigestsTopic}, event.VoiceDigestsTopic)
}
