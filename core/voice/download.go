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
	downloadTTL   = 10 * time.Minute
	maxDistrusted = 1024
	distrustTTL   = 24 * time.Hour

	ErrReplaced      warpnet.WarpError = "voices: the audio was replaced, start over"
	errBadAudioChunk warpnet.WarpError = "voices: malformed chunk of an audio"
)

type download struct {
	data          []byte
	size          int64
	lastSource    string
	sources       []string
	banned        []string
	isFromOneNode bool
}

func (d *download) reset() {
	d.data, d.size, d.lastSource, d.sources = nil, 0, "", nil
}

func (d *download) isFitting(chunk event.VoiceAudioResponse) bool {
	downloaded := int64(len(d.data))
	if len(chunk.Data) == 0 || len(chunk.Data) > nextChunkSize || chunk.Offset != downloaded {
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
	mx         sync.Mutex
	active     *expirable.LRU[string, *download]
	distrusted *expirable.LRU[string, struct{}]
}

func NewDownloads() *Downloads {
	return &Downloads{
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

// OrderSources leaves out the nodes that replaced this audio, and puts those that replaced another one last.
func (ds *Downloads) OrderSources(audioKey string, nodeIds []string) (ordered []string) {
	ds.mx.Lock()
	defer ds.mx.Unlock()

	d := ds.get(audioKey)
	var distrusted []string
	for _, nodeId := range append([]string{d.lastSource}, nodeIds...) {
		isListed := slices.Contains(ordered, nodeId) || slices.Contains(distrusted, nodeId)
		if nodeId == "" || isListed || slices.Contains(d.banned, nodeId) {
			continue
		}
		if ds.distrusted.Contains(nodeId) {
			distrusted = append(distrusted, nodeId)
			continue
		}
		ordered = append(ordered, nodeId)
	}
	return append(ordered, distrusted...)
}

// GetNextOffset tells what to ask the node for. After a replaced audio everything is taken from one node, to find the liar.
func (ds *Downloads) GetNextOffset(audioKey, nodeId string) int64 {
	ds.mx.Lock()
	defer ds.mx.Unlock()

	d := ds.get(audioKey)
	if d.isFromOneNode && d.lastSource != "" && d.lastSource != nodeId {
		d.reset()
	}
	return int64(len(d.data))
}

func (ds *Downloads) Add(audioKey, nodeId string, chunk event.VoiceAudioResponse) error {
	ds.mx.Lock()
	defer ds.mx.Unlock()

	d := ds.get(audioKey)
	if chunk.Offset < int64(len(d.data)) {
		return nil // another request has brought it already
	}
	if !d.isFitting(chunk) {
		return errBadAudioChunk
	}
	d.data, d.size, d.lastSource = append(d.data, chunk.Data...), chunk.Size, nodeId
	if !slices.Contains(d.sources, nodeId) {
		d.sources = append(d.sources, nodeId)
	}
	if int64(len(d.data)) < d.size || audio.HashData(d.data) == audioKey {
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

func (ds *Downloads) get(audioKey string) *download {
	if d, ok := ds.active.Get(audioKey); ok {
		return d
	}
	d := &download{}
	ds.active.Add(audioKey, d)
	return d
}
