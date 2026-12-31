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

	ErrReplaced     warpnet.WarpError = "voices: the audio was replaced, start over"
	ErrNoHolders    warpnet.WarpError = "voices: nobody has this audio"
	errBadAudioPart warpnet.WarpError = "voices: malformed part of an audio"
)

type download struct {
	mx            sync.Mutex
	data          []byte
	size          int64
	lastSource    string
	sources       []string
	banned        []string
	isFromOneNode bool
	isComplete    bool
}

func (d *download) reset() {
	d.data, d.size, d.lastSource, d.sources = nil, 0, "", nil
}

func (d *download) add(nodeId string, part event.VoiceAudioResponse) error {
	size := int64(len(d.data) + len(part.Data))
	isFitting := part.Size > 0 && part.Size <= audio.MaxSize && size <= part.Size && (d.size == 0 || d.size == part.Size)
	if !isFitting || part.Offset != int64(len(d.data)) || len(part.Data) == 0 || len(part.Data) > nextPart {
		return errBadAudioPart
	}
	d.data, d.size, d.lastSource = append(d.data, part.Data...), part.Size, nodeId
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

func (l *Library) downloadPart(userId, audioKey string, offset int64) (event.VoiceAudioResponse, error) {
	d := l.downloads.get(audioKey)
	d.mx.Lock()
	defer d.mx.Unlock()
	if offset < 0 || (d.size > 0 && offset >= d.size) {
		return event.VoiceAudioResponse{}, ErrBadOffset
	}
	for !d.isComplete && int64(len(d.data)) <= offset {
		if err := l.downloadNext(d, userId, audioKey); err != nil {
			return event.VoiceAudioResponse{}, err
		}
	}
	if d.isComplete && offset == 0 {
		l.keepAudio(audioKey, d.data)
	}
	part, err := cutPart(d.data, offset)
	part.Size = d.size
	return part, err
}

func (l *Library) downloadNext(d *download, userId, audioKey string) error {
	nodeIds, err := l.findHolders(d, userId, audioKey)
	for _, nodeId := range nodeIds {
		if d.isFromOneNode && d.lastSource != "" && d.lastSource != nodeId {
			d.reset()
		}
		var part event.VoiceAudioResponse
		partErr := l.nodes.Request(nodeId, event.PUBLIC_GET_VOICE_AUDIO, event.GetVoiceAudioEvent{
			UserId: userId, AudioKey: audioKey, Offset: int64(len(d.data)),
		}, &part)
		if partErr == nil {
			partErr = d.add(nodeId, part)
		}
		if partErr == nil {
			return l.finishIfComplete(d, audioKey)
		}
		log.Debugf("voices: a part of an audio from %s: %v", nodeId, partErr)
		if !errors.Is(err, ErrRateLimited) {
			err = partErr
		}
	}
	if err == nil {
		return ErrNoHolders
	}
	return err
}

func (l *Library) finishIfComplete(d *download, audioKey string) error {
	if int64(len(d.data)) < d.size {
		return nil
	}
	if audio.Data(d.data).Key() == audioKey {
		d.isComplete = true
		l.keepAudio(audioKey, d.data)
		return nil
	}
	log.Warnf("voices: a replaced audio from %v is dropped", d.sources)
	if len(d.sources) == 1 {
		d.banned = append(d.banned, d.sources[0])
		l.downloads.distrusted.Add(d.sources[0], struct{}{})
	}
	d.isFromOneNode = true
	d.reset()
	return ErrReplaced
}

func (l *Library) keepAudio(audioKey string, data []byte) {
	err := l.checkFreeSpace()
	if err == nil {
		err = l.repo.AddAudio(audioKey, data)
	}
	if err != nil {
		log.Warnf("voices: an audio is played but not stored: %v", err)
		return
	}
	l.downloads.active.Remove(audioKey)
	if err := l.repo.CleanCachedAudio(maxCacheSize, cacheAge); err != nil {
		log.Errorf("voices: cleaning listened voices: %v", err)
	}
}

func (l *Library) findHolders(d *download, userId, audioKey string) (nodeIds []string, err error) {
	userIds, err := l.repo.ListVoiceOwners(audioKey)
	if err != nil {
		return nil, fmt.Errorf("voices: owners of an audio: %w", err)
	}
	found := []string{d.lastSource}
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
		found = append(found, user.NodeId)
	}
	found = append(found, l.searcher.Holders(audioKey)...)

	var distrusted []string
	for _, nodeId := range found {
		isKnown := slices.Contains(nodeIds, nodeId) || slices.Contains(distrusted, nodeId)
		if nodeId == "" || nodeId == l.nodeId || isKnown || slices.Contains(d.banned, nodeId) {
			continue
		}
		if l.downloads.distrusted.Contains(nodeId) {
			distrusted = append(distrusted, nodeId)
			continue
		}
		nodeIds = append(nodeIds, nodeId)
	}
	return append(nodeIds, distrusted...), userErr
}
