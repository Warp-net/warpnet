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
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/Warp-net/warpnet/core/audio"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/event"
	"github.com/hashicorp/golang-lru/v2/expirable"
	log "github.com/sirupsen/logrus"
)

const (
	maxDownloads  = 8
	downloadTTL   = 24 * time.Hour
	maxDistrusted = 1024
	distrustTTL   = 24 * time.Hour

	ErrReplaced     warpnet.WarpError = "voices: the sound was replaced, start over"
	ErrNoHolders    warpnet.WarpError = "voices: nobody has this sound"
	errBadSoundPart warpnet.WarpError = "voices: malformed part of a sound"
)

type download struct {
	mx       sync.Mutex
	data     []byte
	size     int64
	source   string
	sources  []string
	banned   []string
	isSingle bool
	isWhole  bool
}

func (d *download) reset() {
	d.data, d.size, d.source, d.sources = nil, 0, "", nil
}

func (d *download) add(nodeId string, part event.VoiceSoundResponse) error {
	size := int64(len(d.data) + len(part.Data))
	isFitting := part.Size > 0 && part.Size <= audio.MaxSize && size <= part.Size && (d.size == 0 || d.size == part.Size)
	if !isFitting || part.Offset != int64(len(d.data)) || len(part.Data) == 0 || len(part.Data) > nextPart {
		return errBadSoundPart
	}
	d.data, d.size, d.source = append(d.data, part.Data...), part.Size, nodeId
	if !slices.Contains(d.sources, nodeId) {
		d.sources = append(d.sources, nodeId)
	}
	return nil
}

type downloads struct {
	mx         sync.Mutex
	active     *expirable.LRU[string, *download]
	distrusted *expirable.LRU[string, struct{}]
}

func newDownloads() *downloads {
	return &downloads{
		active:     expirable.NewLRU[string, *download](maxDownloads, nil, downloadTTL),
		distrusted: expirable.NewLRU[string, struct{}](maxDistrusted, nil, distrustTTL),
	}
}

func (ds *downloads) get(audioKey string) *download {
	ds.mx.Lock()
	defer ds.mx.Unlock()
	if d, ok := ds.active.Get(audioKey); ok {
		return d
	}
	d := &download{}
	ds.active.Add(audioKey, d)
	return d
}

func (l *Library) downloadPart(userId, audioKey string, offset int64) (event.VoiceSoundResponse, error) {
	d := l.downloads.get(audioKey)
	d.mx.Lock()
	defer d.mx.Unlock()
	if offset < 0 || (d.size > 0 && offset >= d.size) {
		return event.VoiceSoundResponse{}, ErrBadOffset
	}
	for !d.isWhole && int64(len(d.data)) <= offset {
		if err := l.downloadNext(d, userId, audioKey); err != nil {
			return event.VoiceSoundResponse{}, err
		}
	}
	if d.isWhole && offset == 0 {
		l.keepSound(audioKey, d.data)
	}
	part, err := partOf(d.data, offset)
	part.Size = d.size
	return part, err
}

func (l *Library) downloadNext(d *download, userId, audioKey string) error {
	nodeIds, err := l.holdersOf(d, userId, audioKey)
	for _, nodeId := range nodeIds {
		if d.isSingle && d.source != "" && d.source != nodeId {
			d.reset()
		}
		var part event.VoiceSoundResponse
		partErr := requestNode(l.streamer, nodeId, event.PUBLIC_GET_VOICE_SOUND, event.GetVoiceSoundEvent{
			UserId: userId, AudioKey: audioKey, Offset: int64(len(d.data)),
		}, &part)
		if partErr == nil {
			partErr = d.add(nodeId, part)
		}
		if partErr == nil {
			return l.checkWhole(d, audioKey)
		}
		log.Debugf("voices: a part of a sound from %s: %v", nodeId, partErr)
		if !errors.Is(err, ErrRateLimited) {
			err = partErr
		}
	}
	if err == nil {
		return ErrNoHolders
	}
	return err
}

func (l *Library) checkWhole(d *download, audioKey string) error {
	if int64(len(d.data)) < d.size {
		return nil
	}
	if audio.Key(d.data) == audioKey {
		d.isWhole = true
		l.keepSound(audioKey, d.data)
		return nil
	}
	log.Warnf("voices: a replaced sound from %v is dropped", d.sources)
	if len(d.sources) == 1 {
		d.banned = append(d.banned, d.sources[0])
		l.downloads.distrusted.Add(d.sources[0], struct{}{})
	}
	d.isSingle = true
	d.reset()
	return ErrReplaced
}

func (l *Library) keepSound(audioKey string, sound []byte) {
	err := l.freeSpace.Check()
	if err == nil {
		err = l.repo.AddSound(audioKey, sound)
	}
	if err != nil {
		log.Warnf("voices: a sound is played but not stored: %v", err)
		return
	}
	l.downloads.active.Remove(audioKey)
	if err := l.repo.CleanCachedSounds(maxCacheSize, cacheAge); err != nil {
		log.Errorf("voices: cleaning listened voices: %v", err)
	}
}

func (l *Library) holdersOf(d *download, userId, audioKey string) (nodeIds []string, err error) {
	add := func(nodeId string) {
		if nodeId != "" && nodeId != l.nodeId && !slices.Contains(nodeIds, nodeId) && !slices.Contains(d.banned, nodeId) {
			nodeIds = append(nodeIds, nodeId)
		}
	}
	add(d.source)
	userIds, err := l.repo.ListVoiceOwners(audioKey)
	if err != nil {
		return nil, fmt.Errorf("voices: owners of a sound: %w", err)
	}
	var userErr error
	for _, id := range append([]string{userId}, userIds...) {
		if id == l.ownerId {
			continue
		}
		user, err := l.users.Get(id)
		if err != nil {
			userErr = err
			continue
		}
		add(user.NodeId)
	}
	for _, nodeId := range l.holders.Holders(audioKey) {
		add(nodeId)
	}
	slices.SortStableFunc(nodeIds, func(a, b string) int {
		isDistrusted := func(nodeId string) int {
			if l.downloads.distrusted.Contains(nodeId) {
				return 1
			}
			return 0
		}
		return isDistrusted(a) - isDistrusted(b)
	})
	return nodeIds, userErr
}
