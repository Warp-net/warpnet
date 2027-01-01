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
	"sync"
	"time"

	"github.com/Warp-net/warpnet/core/audio"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/hashicorp/golang-lru/v2/expirable"
	log "github.com/sirupsen/logrus"
)

const (
	maxDownloads  = 8
	downloadTTL   = 10 * time.Minute
	maxDistrusted = 1024
	distrustTTL   = 24 * time.Hour

	ErrReplaced      warpnet.WarpError = "voices: the audio was replaced, start over"
	ErrNoHolders     warpnet.WarpError = "voices: nobody has this audio"
	errBadAudioChunk warpnet.WarpError = "voices: malformed chunk of an audio"
)

type HoldersReader interface {
	ListVoiceOwners(audioKey string) (userIds []string, err error)
}

type UsersReader interface {
	Get(userId string) (domain.User, error)
}

type download struct {
	data          []byte
	size          int64
	lastSource    string
	sources       []string
	failed        []string
	banned        []string
	lastErr       error
	isFromOneNode bool
}

func (d *download) reset() {
	d.data, d.size, d.lastSource, d.sources = nil, 0, "", nil
}

func (d *download) isFitting(chunk event.VoiceAudioResponse) bool {
	downloaded := int64(len(d.data))
	if len(chunk.Data) == 0 || len(chunk.Data) > nextChunkSize {
		return false
	}
	if chunk.Size > audio.MaxSize || downloaded+int64(len(chunk.Data)) > chunk.Size {
		return false
	}
	return d.size == 0 || d.size == chunk.Size
}

// Downloads puts together the audio that comes in chunks, maybe from several nodes, and
// checks that nobody has replaced it.
type Downloads struct {
	ownerId string
	holders HoldersReader
	users   UsersReader

	mx         sync.Mutex
	active     *expirable.LRU[string, *download]
	distrusted *expirable.LRU[string, struct{}]
}

func NewDownloads(ownerId string, holders HoldersReader, users UsersReader) *Downloads {
	return &Downloads{
		ownerId:    ownerId,
		holders:    holders,
		users:      users,
		active:     expirable.NewLRU[string, *download](maxDownloads, nil, downloadTTL),
		distrusted: expirable.NewLRU[string, struct{}](maxDistrusted, nil, distrustTTL),
	}
}

// Read gives the chunk at the offset. It is not ready while more has to be downloaded.
func (ds *Downloads) Read(audioKey string, offset int64) (chunk event.VoiceAudioResponse, isReady bool, err error) {
	ds.mx.Lock()
	defer ds.mx.Unlock()

	d := ds.get(audioKey)
	if offset < 0 || (d.size > 0 && offset >= d.size) {
		return chunk, false, ErrBadOffset
	}
	if int64(len(d.data)) <= offset {
		return chunk, false, nil
	}
	chunk, err = readAudioChunk(d.data, offset)
	if err != nil {
		return chunk, false, err
	}
	chunk.Size = d.size
	isLast := offset+int64(len(chunk.Data)) == d.size
	if isLast {
		ds.active.Remove(audioKey) // the clients keep what they have played
	}
	return chunk, true, nil
}

// ChooseSource tells which node to ask for the next chunk. Once every node that has the audio has failed
// it returns the error of the last one, and the next call starts over.
func (ds *Downloads) ChooseSource(userId, audioKey string) (nodeId string, request event.GetVoiceAudioEvent, err error) {
	nodeIds, err := ds.listHolders(userId, audioKey)

	ds.mx.Lock()
	defer ds.mx.Unlock()

	d := ds.get(audioKey)
	for _, id := range append([]string{d.lastSource}, nodeIds...) {
		if id == "" || slices.Contains(d.failed, id) || slices.Contains(d.banned, id) {
			continue
		}
		if !ds.distrusted.Contains(id) {
			nodeId = id
			break
		}
		if nodeId == "" {
			nodeId = id // it has replaced another audio, so the others go first
		}
	}
	if nodeId == "" {
		if len(d.failed) > 0 {
			err = d.lastErr
		}
		if err == nil {
			err = ErrNoHolders
		}
		d.failed, d.lastErr = nil, err
		return "", request, err
	}
	if d.isFromOneNode && d.lastSource != "" && d.lastSource != nodeId {
		d.reset() // one of the nodes lies, and a mix of their chunks would not tell which one
	}
	return nodeId, event.GetVoiceAudioEvent{UserId: userId, AudioKey: audioKey, Offset: int64(len(d.data))}, nil
}

// SkipSource leaves the node out until the others have been asked.
func (ds *Downloads) SkipSource(nodeId, audioKey string, reason error) {
	ds.mx.Lock()
	defer ds.mx.Unlock()
	ds.skip(nodeId, audioKey, reason)
}

// AddAnswer takes the chunk the node has answered the request with. Only a replaced audio is an error:
// a node with a wrong answer is skipped.
func (ds *Downloads) AddAnswer(nodeId string, request event.GetVoiceAudioEvent, answer []byte) error {
	var chunk event.VoiceAudioResponse
	err := readAnswer(answer, &chunk)

	ds.mx.Lock()
	defer ds.mx.Unlock()

	d := ds.get(request.AudioKey)
	if err == nil && request.Offset != int64(len(d.data)) {
		return nil // another request has changed the download meanwhile
	}
	if err == nil && (chunk.Offset != request.Offset || !d.isFitting(chunk)) {
		err = errBadAudioChunk
	}
	if err != nil {
		ds.skip(nodeId, request.AudioKey, err)
		return nil
	}
	d.data, d.size, d.lastSource, d.lastErr = append(d.data, chunk.Data...), chunk.Size, nodeId, nil
	if !d.isFromOneNode {
		d.failed = nil
	}
	if !slices.Contains(d.sources, nodeId) {
		d.sources = append(d.sources, nodeId)
	}
	if int64(len(d.data)) < d.size || audio.HashData(d.data) == request.AudioKey {
		return nil
	}
	log.Warnf("voices: a replaced audio from %v is dropped", d.sources)
	if len(d.sources) == 1 {
		d.banned = append(d.banned, nodeId)
		ds.distrusted.Add(nodeId, struct{}{})
	}
	d.isFromOneNode = true
	d.reset()
	return ErrReplaced
}

// getWhole gives the audio once all of it is here. It is going on while the nodes answer.
func (ds *Downloads) getWhole(audioKey string) (data []byte, isWhole, isGoingOn bool) {
	ds.mx.Lock()
	defer ds.mx.Unlock()

	d := ds.get(audioKey)
	isGoingOn = len(d.data) > 0 && d.lastErr == nil
	isWhole = d.size > 0 && int64(len(d.data)) == d.size
	if !isWhole {
		return nil, false, isGoingOn
	}
	return d.data, true, isGoingOn
}

func (ds *Downloads) remove(audioKey string) {
	ds.mx.Lock()
	defer ds.mx.Unlock()
	ds.active.Remove(audioKey)
}

func (ds *Downloads) listHolders(userId, audioKey string) (nodeIds []string, err error) {
	userIds, err := ds.holders.ListVoiceOwners(audioKey)
	if err != nil {
		return nil, err
	}
	for _, id := range append([]string{userId}, userIds...) {
		if id == ds.ownerId {
			continue
		}
		user, userErr := ds.users.Get(id)
		if userErr != nil {
			err = userErr
			continue
		}
		nodeIds = append(nodeIds, user.NodeId)
	}
	return nodeIds, err
}

func (ds *Downloads) skip(nodeId, audioKey string, reason error) {
	log.Debugf("voices: a chunk of an audio from %s: %v", nodeId, reason)
	if errors.Is(reason, warpnet.ErrNodeIsOffline) {
		reason = ErrOwnerOffline
	}
	d := ds.get(audioKey)
	if len(d.failed) == 0 || !errors.Is(d.lastErr, ErrNodeBusy) {
		d.lastErr = reason // that a node is busy tells more than that another one is away
	}
	d.failed = append(d.failed, nodeId)
}

func (ds *Downloads) get(audioKey string) *download {
	if d, ok := ds.active.Get(audioKey); ok {
		return d
	}
	d := &download{}
	ds.active.Add(audioKey, d)
	return d
}
