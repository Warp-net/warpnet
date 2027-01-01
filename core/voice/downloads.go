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
	downloadTTL   = 10 * time.Minute
	maxDistrusted = 1024
	distrustTTL   = 24 * time.Hour

	ErrReplaced      warpnet.WarpError = "voices: audio was replaced, start over"
	ErrNotDownloaded warpnet.WarpError = "voices: audio is not downloaded yet"
	errBadAudioChunk warpnet.WarpError = "voices: malformed audio chunk"
)

// AudioRequest is what to ask a node for.
type AudioRequest struct {
	NodeId string
	Event  event.GetVoiceAudioEvent
}

// download is an audio that comes in chunks.
type download struct {
	data    []byte
	size    int64
	sources sources
}

func (d *download) restart() {
	d.data, d.size = nil, 0
	d.sources.restart()
}

func (d *download) add(chunk event.VoiceAudioResponse) error {
	downloaded := int64(len(d.data))
	isFitting := chunk.Offset == downloaded && len(chunk.Data) > 0 && len(chunk.Data) <= nextChunkSize &&
		chunk.Size <= audio.MaxSize && downloaded+int64(len(chunk.Data)) <= chunk.Size &&
		(d.size == 0 || d.size == chunk.Size)
	if !isFitting {
		return errBadAudioChunk
	}
	d.data, d.size = append(d.data, chunk.Data...), chunk.Size
	return nil
}

func (d *download) isWhole() bool {
	return d.size > 0 && int64(len(d.data)) == d.size
}

// downloads puts together the audio that comes in chunks, maybe from several nodes, and
// checks that nobody has replaced it.
type downloads struct {
	holders *holders
	copied  *copiedVoices

	mx         sync.Mutex
	active     *expirable.LRU[string, *download]
	distrusted *expirable.LRU[string, struct{}]
}

func newDownloads(holders *holders, copied *copiedVoices) *downloads {
	return &downloads{
		holders:    holders,
		copied:     copied,
		active:     expirable.NewLRU[string, *download](maxDownloads, nil, downloadTTL),
		distrusted: expirable.NewLRU[string, struct{}](maxDistrusted, nil, distrustTTL),
	}
}

// NextRequest tells which node to ask for the next chunk. Once every node that has the audio has failed
// it returns the reason, and the next call starts over.
func (ds *downloads) NextRequest(userId, audioKey string) (AudioRequest, error) {
	nodeIds, err := ds.holders.listNodes(userId, audioKey)
	if err != nil {
		return AudioRequest{}, err
	}

	ds.mx.Lock()
	defer ds.mx.Unlock()

	d := ds.get(audioKey)
	nodeId := d.sources.choose(nodeIds, ds.distrusted.Contains)
	if nodeId == "" {
		return AudioRequest{}, d.sources.giveUp()
	}
	if d.sources.isMixedWith(nodeId) {
		d.restart()
	}
	return AudioRequest{
		NodeId: nodeId,
		Event:  event.GetVoiceAudioEvent{UserId: userId, AudioKey: audioKey, Offset: int64(len(d.data))},
	}, nil
}

// AddResponse takes the chunk from the response of the node. Only a replaced audio is an error:
// a node with a wrong response is skipped.
func (ds *downloads) AddResponse(request AudioRequest, resp []byte) (isWhole bool, err error) {
	defer ds.copied.endRequest(request.Event.AudioKey)
	var chunk event.VoiceAudioResponse
	if err := readResponse(resp, &chunk); err != nil {
		ds.FailRequest(request, err)
		return false, nil
	}

	ds.mx.Lock()
	defer ds.mx.Unlock()

	audioKey := request.Event.AudioKey
	d := ds.get(audioKey)
	if request.Event.Offset != int64(len(d.data)) {
		return false, nil // another request has changed the download meanwhile
	}
	if err := d.add(chunk); err != nil {
		d.sources.fail(request.NodeId, err)
		return false, nil
	}
	d.sources.use(request.NodeId)
	if !d.isWhole() {
		ds.copied.resume(audioKey)
		return false, nil
	}
	if audio.HashData(d.data) != audioKey {
		ds.drop(d)
		return false, ErrReplaced
	}
	isStored, err := ds.copied.finish(audioKey, d.data)
	if isStored || err != nil {
		ds.active.Remove(audioKey)
	}
	return true, err
}

// FailRequest leaves the node out until the others have been asked.
func (ds *downloads) FailRequest(request AudioRequest, reason error) {
	defer ds.copied.endRequest(request.Event.AudioKey)
	log.Debugf("voices: a chunk of an audio from %s: %v", request.NodeId, reason)
	ds.mx.Lock()
	defer ds.mx.Unlock()
	ds.get(request.Event.AudioKey).sources.fail(request.NodeId, reason)
}

// read fails with ErrNotDownloaded while more has to be downloaded.
func (ds *downloads) read(audioKey string, offset int64) (event.VoiceAudioResponse, error) {
	ds.mx.Lock()
	defer ds.mx.Unlock()

	d := ds.get(audioKey)
	if offset < 0 || (d.size > 0 && offset >= d.size) {
		return event.VoiceAudioResponse{}, ErrBadOffset
	}
	if int64(len(d.data)) <= offset {
		return event.VoiceAudioResponse{}, ErrNotDownloaded
	}
	chunk, err := readAudioChunk(d.data, offset)
	if err != nil {
		return event.VoiceAudioResponse{}, err
	}
	chunk.Size = d.size
	isLast := offset+int64(len(chunk.Data)) == d.size
	if isLast {
		ds.active.Remove(audioKey) // the clients keep what they have played
	}
	return chunk, nil
}

func (ds *downloads) drop(d *download) {
	log.Warnf("voices: a replaced audio from %v is dropped", d.sources.used)
	if liar := d.sources.banLiar(); liar != "" {
		ds.distrusted.Add(liar, struct{}{})
	}
	d.restart()
}

func (ds *downloads) get(audioKey string) *download {
	if d, ok := ds.active.Get(audioKey); ok {
		return d
	}
	d := &download{}
	ds.active.Add(audioKey, d)
	return d
}
