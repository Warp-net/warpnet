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
	"sync"
	"time"

	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/docker/go-units"
	"github.com/hashicorp/golang-lru/v2/expirable"
)

const (
	firstChunkSize = 256 * units.KiB
	nextChunkSize  = 2 * units.MiB
	maxOpenAudio   = 4
	openAudioTTL   = 10 * time.Minute

	ErrBadOffset warpnet.WarpError = "voices: no audio at this offset"
)

type AudioStorer interface {
	FindVoiceByAudio(userId, audioKey string) (domain.Voice, error)
	GetAudio(audioKey string) ([]byte, error)
}

// audioReader gives audio in chunks.
type audioReader struct {
	ownerId   string
	repo      AudioStorer
	downloads *downloads

	mx   sync.Mutex
	open *expirable.LRU[string, []byte]
}

func newAudioReader(ownerId string, repo AudioStorer, downloads *downloads) *audioReader {
	return &audioReader{
		ownerId:   ownerId,
		repo:      repo,
		downloads: downloads,
		open:      expirable.NewLRU[string, []byte](maxOpenAudio, nil, openAudioTTL),
	}
}

// ReadOwnAudio gives a chunk of an own voice.
func (r *audioReader) ReadOwnAudio(audioKey string, offset int64) (event.VoiceAudioResponse, error) {
	own, err := r.repo.FindVoiceByAudio(r.ownerId, audioKey)
	if err != nil {
		return event.VoiceAudioResponse{}, err
	}
	if own.IsCopying {
		return event.VoiceAudioResponse{}, database.ErrVoiceNotFound
	}
	data, err := r.load(audioKey)
	if err != nil {
		return event.VoiceAudioResponse{}, err
	}
	return readAudioChunk(data, offset)
}

// ReadAudio gives a chunk of an own voice or of a downloaded one. It fails with ErrNotDownloaded while more has to
// be downloaded.
func (r *audioReader) ReadAudio(audioKey string, offset int64) (event.VoiceAudioResponse, error) {
	chunk, err := r.ReadOwnAudio(audioKey, offset)
	if errors.Is(err, database.ErrVoiceNotFound) {
		return r.downloads.read(audioKey, offset)
	}
	return chunk, err
}

func (r *audioReader) load(audioKey string) ([]byte, error) {
	r.mx.Lock()
	defer r.mx.Unlock()
	if data, ok := r.open.Get(audioKey); ok {
		return data, nil
	}
	data, err := r.repo.GetAudio(audioKey)
	if err != nil {
		return nil, err
	}
	r.open.Add(audioKey, data)
	return data, nil
}

// readAudioChunk takes the piece of an audio that starts at the offset. The first one is small, to start playing at once.
func readAudioChunk(data []byte, offset int64) (event.VoiceAudioResponse, error) {
	size := int64(len(data))
	if offset < 0 || offset >= size {
		return event.VoiceAudioResponse{}, ErrBadOffset
	}
	chunkSize := int64(nextChunkSize)
	if offset == 0 {
		chunkSize = firstChunkSize
	}
	end := min(offset+chunkSize, size)
	return event.VoiceAudioResponse{Offset: offset, Size: size, Data: data[offset:end]}, nil
}
