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
	"time"

	"github.com/Warp-net/warpnet/event"
	log "github.com/sirupsen/logrus"
)

// Start makes the node tell the network about the voices of its owner, if there are any.
// The rest waits for the first search.
func (s *Searcher) Start() {
	go s.findOwnVoices()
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

func (s *Searcher) StartPublishing() {
	s.publishOnce.Do(func() { go s.runPublishing() })
}

func (s *Searcher) runPublishing() {
	s.loadOnFirstUse()
	for s.sleep(s.checkInterval()) {
		if err := s.publishAudioTags(time.Now()); err != nil {
			log.Warnf("voices: sending the audio tags: %v", err)
		}
	}
}

func (s *Searcher) startListening() {
	s.listenOnce.Do(func() { go s.runListening() })
}

func (s *Searcher) runListening() {
	s.loadOnFirstUse()
	if err := s.subscribe(); err != nil {
		log.Errorf("voices: listening to audio tags: %v", err)
	}
	isAnswered := s.syncAudioTags()
	close(s.firstSyncDone)
	lastSyncAt := time.Now()
	for s.sleep(s.checkInterval()) {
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

// waitForFirstSync gives the first search time to learn who has which voices.
func (s *Searcher) waitForFirstSync() (isDone bool) {
	select {
	case <-s.firstSyncDone:
		return true
	case <-time.After(firstSyncWait):
	case <-s.stop:
	}
	return false
}

func (s *Searcher) loadOnFirstUse() {
	s.loadOnce.Do(func() {
		if err := s.loadAudioTags(); err != nil {
			log.Errorf("voices: loading audio tags: %v", err)
		}
	})
}

func (s *Searcher) checkInterval() time.Duration {
	if len(s.peers.Peers()) == 0 {
		return noPeersCheckPeriod
	}
	return checkPeriod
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
