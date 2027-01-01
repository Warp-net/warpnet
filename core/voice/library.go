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
	"sync"
	"time"

	"github.com/Warp-net/warpnet/core/audio"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
)

const (
	ErrAlreadyOwn       warpnet.WarpError = "voices: already added"
	ErrUnsupportedVoice warpnet.WarpError = "voices: not an mp3 file"
	ErrTooLargeVoice    warpnet.WarpError = "voices: audio is too large: 36 MB is the maximum"
)

type LibraryStorer interface {
	AddVoice(voice domain.Voice, audio []byte) (domain.Voice, error)
	GetVoice(userId, voiceId string) (domain.Voice, error)
	FindVoiceByAudio(userId, audioKey string) (domain.Voice, error)
	SetAudio(userId, voiceId string, audio []byte) (domain.Voice, error)
	ListVoices(userId string, limit *uint64, cursor *string) (domain.VoicesPage, error)
	ListReadyVoices(userId string, limit *uint64, cursor *string) (domain.VoicesPage, error)
}

// library is the voices of the owner.
type library struct {
	ownerId string
	repo    LibraryStorer
	space   *diskSpace
	marks   *ownMarks
	mx      sync.Mutex
}

func newLibrary(ownerId string, repo LibraryStorer, space *diskSpace, marks *ownMarks) *library {
	return &library{ownerId: ownerId, repo: repo, space: space, marks: marks}
}

func (l *library) Upload(fileName string, data []byte) (event.UploadVoiceResponse, error) {
	if len(data) > audio.MaxSize {
		return event.UploadVoiceResponse{}, ErrTooLargeVoice
	}
	track, err := audio.NewTrack(fileName, data)
	if errors.Is(err, audio.ErrNotMP3) {
		return event.UploadVoiceResponse{}, ErrUnsupportedVoice
	}
	if err != nil {
		return event.UploadVoiceResponse{}, err
	}

	l.mx.Lock()
	defer l.mx.Unlock()

	existing, err := l.repo.FindVoiceByAudio(l.ownerId, track.Key())
	if errors.Is(err, database.ErrVoiceNotFound) {
		voice := newVoice(l.ownerId, track)
		voice, err = l.add(voice, track.Data())
		return event.UploadVoiceResponse{Voice: voice}, err
	}
	if err != nil {
		return event.UploadVoiceResponse{}, err
	}
	if !existing.IsCopying {
		return event.UploadVoiceResponse{Voice: existing, IsDuplicate: true}, nil
	}
	if err := l.space.check(); err != nil {
		return event.UploadVoiceResponse{}, err
	}
	finished, err := l.repo.SetAudio(l.ownerId, existing.Id, track.Data())
	return event.UploadVoiceResponse{Voice: finished, IsDuplicate: true}, err
}

// Copy adds a voice of another user to the own ones. Its audio is still to be downloaded.
func (l *library) Copy(source domain.Voice) (event.CopyVoiceResponse, error) {
	if source.UserId == l.ownerId {
		return event.CopyVoiceResponse{}, ErrAlreadyOwn
	}
	voice, err := cleanVoice(source.UserId, source)
	if err != nil {
		return event.CopyVoiceResponse{}, err
	}

	l.mx.Lock()
	defer l.mx.Unlock()

	existing, err := l.repo.FindVoiceByAudio(l.ownerId, voice.AudioKey)
	if err == nil {
		return event.CopyVoiceResponse{Voice: l.marks.mark(existing), IsDuplicate: true}, nil
	}
	if !errors.Is(err, database.ErrVoiceNotFound) {
		return event.CopyVoiceResponse{}, err
	}
	voice.Id = "" // the copy gets an id of its own
	voice.SourceUserId = voice.UserId
	voice.UserId = l.ownerId
	voice.CreatedAt = time.Now()
	voice, err = l.add(voice, nil)
	return event.CopyVoiceResponse{Voice: voice}, err
}

func (l *library) ListOwnVoices(limit *uint64, cursor *string) (event.VoicesResponse, error) {
	page, err := l.repo.ListVoices(l.ownerId, limit, cursor)
	if err != nil {
		return event.VoicesResponse{}, err
	}
	voices := l.marks.markAll(page.Voices)
	return event.VoicesResponse{UserId: l.ownerId, Voices: voices, Total: page.Total, Cursor: page.Cursor}, nil
}

// ListReadyVoices gives the voices others may see: those with the audio in place.
func (l *library) ListReadyVoices(limit *uint64, cursor *string) (event.VoicesResponse, error) {
	page, err := l.repo.ListReadyVoices(l.ownerId, limit, cursor)
	if err != nil {
		return event.VoicesResponse{}, err
	}
	return event.VoicesResponse{UserId: l.ownerId, Voices: page.Voices, Total: page.Total, Cursor: page.Cursor}, nil
}

func (l *library) GetOwnVoice(voiceId string) (domain.Voice, error) {
	own, err := l.repo.GetVoice(l.ownerId, voiceId)
	if err != nil {
		return domain.Voice{}, err
	}
	return l.marks.mark(own), nil
}

// GetReadyVoice gives an own voice others may see: one with the audio in place.
func (l *library) GetReadyVoice(voiceId string) (domain.Voice, error) {
	own, err := l.repo.GetVoice(l.ownerId, voiceId)
	if err == nil && own.IsCopying {
		return domain.Voice{}, database.ErrVoiceNotFound
	}
	return own, err
}

func (l *library) add(voice domain.Voice, data []byte) (domain.Voice, error) {
	if err := l.space.check(); err != nil {
		return domain.Voice{}, err
	}
	voice, err := l.repo.AddVoice(voice, data)
	if err != nil {
		return domain.Voice{}, fmt.Errorf("voices: adding a voice: %w", err)
	}
	return voice, nil
}

func newVoice(ownerId string, track *audio.Track) domain.Voice {
	return domain.Voice{
		UserId:     ownerId,
		AudioKey:   track.Key(),
		Speaker:    track.Speaker(),
		Title:      track.Title(),
		DurationMs: track.Duration().Milliseconds(),
		Size:       track.Size(),
		CreatedAt:  time.Now(),
	}
}
