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

func (d *download) add(nodeId string, chunk event.VoiceAudioResponse) error {
	size := int64(len(d.data) + len(chunk.Data))
	isFitting := chunk.Size > 0 && chunk.Size <= audio.MaxSize && size <= chunk.Size && (d.size == 0 || d.size == chunk.Size)
	if !isFitting || chunk.Offset != int64(len(d.data)) || len(chunk.Data) == 0 || len(chunk.Data) > nextChunkSize {
		return errBadAudioChunk
	}
	d.data, d.size, d.lastSource = append(d.data, chunk.Data...), chunk.Size, nodeId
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
