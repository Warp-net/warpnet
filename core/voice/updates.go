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
	"errors"
	"slices"
	"time"

	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	log "github.com/sirupsen/logrus"
)

const (
	maxUpdateVoices = 20
	announceDelay   = time.Minute
	announcePause   = 20 * time.Second
)

type unannouncedVoice struct {
	id      string
	addedAt time.Time
}

// announce tells the followers about an own voice a while later: it may still be renamed or deleted.
func (l *Library) announce(voiceId string) {
	l.searcher.StartPublishing()

	l.mx.Lock()
	defer l.mx.Unlock()
	l.unannounced = append(l.unannounced, unannouncedVoice{id: voiceId, addedAt: time.Now()})
	if !l.isAnnounceScheduled {
		l.isAnnounceScheduled = true
		time.AfterFunc(announceDelay, l.announceNext)
	}
}

func (l *Library) announceNext() {
	select {
	case <-l.stop:
		return
	default:
	}
	if err := l.announceAddedBefore(time.Now().Add(-announceDelay)); err != nil {
		log.Errorf("voices: telling followers about new voices: %v", err)
	}

	l.mx.Lock()
	defer l.mx.Unlock()
	l.isAnnounceScheduled = len(l.unannounced) > 0
	if l.isAnnounceScheduled {
		time.AfterFunc(announcePause, l.announceNext)
	}
}

func (l *Library) takeUnannounced(addedBefore time.Time) (voiceIds []string) {
	l.mx.Lock()
	defer l.mx.Unlock()
	for len(l.unannounced) > 0 && len(voiceIds) < maxUpdateVoices && !l.unannounced[0].addedAt.After(addedBefore) {
		voiceIds = append(voiceIds, l.unannounced[0].id)
		l.unannounced = l.unannounced[1:]
	}
	return voiceIds
}

func (l *Library) announceAddedBefore(addedBefore time.Time) error {
	var voices []domain.Voice
	for _, voiceId := range l.takeUnannounced(addedBefore) {
		voice, err := l.repo.GetVoice(l.ownerId, voiceId)
		if errors.Is(err, database.ErrVoiceNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		voices = append(voices, voice)
	}
	voices = Cards(voices).Clean(l.ownerId, maxUpdateVoices)
	if len(voices) == 0 {
		return nil
	}
	slices.Reverse(voices)
	bt, err := json.Marshal(event.VoiceUpdateEvent{UserId: l.ownerId, Voices: voices})
	if err != nil {
		return err
	}
	return l.publisher.PublishUpdateToFollowers(l.ownerId, event.PUBLIC_POST_VOICE_UPDATE, bt)
}

func (l *Library) AddUpdate(authorId string, voices []domain.Voice) error {
	if authorId == l.ownerId || !l.isFollowed(authorId) {
		return nil
	}
	voices = Cards(voices).Clean(authorId, maxUpdateVoices)
	if len(voices) == 0 {
		return nil
	}
	now := time.Now()
	for i := range voices {
		voices[i].CreatedAt = now
	}
	return l.repo.AddUpdates(authorId, voices)
}

func (l *Library) isFollowed(authorId string) bool {
	return l.follows.IsFollowing(l.ownerId, authorId)
}

func (l *Library) Updates(limit *uint64, cursor *string) (event.VoicesResponse, error) {
	voices, total, next, err := l.repo.ListUpdates(l.isFollowed, limit, cursor)
	if err != nil {
		return event.VoicesResponse{}, err
	}
	return event.VoicesResponse{UserId: l.ownerId, Voices: l.markAdded(voices), Total: total, Cursor: next}, nil
}
