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

	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/domain"
	"github.com/hashicorp/golang-lru/v2/expirable"
	log "github.com/sirupsen/logrus"
)

const (
	ErrCopyReady warpnet.WarpError = "voices: the copy is ready"
	ErrCopyBusy  warpnet.WarpError = "voices: the copy is being downloaded already"
)

type CopyStorer interface {
	GetVoice(userId, voiceId string) (domain.Voice, error)
	FindVoiceByAudio(userId, audioKey string) (domain.Voice, error)
	SetWaitingForSource(userId, voiceId string, isWaiting bool) error
	SetAudio(userId, voiceId string, audio []byte) (domain.Voice, error)
}

// Copies downloads the audio of the voices the owner has copied, each of them once at a time.
type Copies struct {
	ownerId   string
	repo      CopyStorer
	space     *diskSpace
	downloads *Downloads

	mx        sync.Mutex
	requested *expirable.LRU[string, struct{}]
}

func newCopies(ownerId string, repo CopyStorer, space *diskSpace, downloads *Downloads) *Copies {
	return &Copies{
		ownerId:   ownerId,
		repo:      repo,
		space:     space,
		downloads: downloads,
		requested: expirable.NewLRU[string, struct{}](0, nil, downloadTTL),
	}
}

// NextRequest tells what to ask for next. It fails if there is nothing to ask for now. When nobody can give
// the audio, the copy waits.
func (c *Copies) NextRequest(voiceId string) (AudioRequest, error) {
	copied, err := c.repo.GetVoice(c.ownerId, voiceId)
	if err != nil {
		return AudioRequest{}, err
	}
	if !copied.IsCopying {
		return AudioRequest{}, ErrCopyReady
	}
	if err := c.space.check(); err != nil {
		return AudioRequest{}, err
	}

	c.mx.Lock()
	defer c.mx.Unlock()
	if c.requested.Contains(copied.AudioKey) {
		return AudioRequest{}, ErrCopyBusy
	}
	request, err := c.downloads.NextRequest(copied.SourceUserId, copied.AudioKey)
	if err == nil {
		c.requested.Add(copied.AudioKey, struct{}{})
		return request, nil
	}
	log.Warnf("voices: copying %s from %s: %v", voiceId, copied.SourceUserId, err)
	if err := c.repo.SetWaitingForSource(c.ownerId, voiceId, true); err != nil {
		log.Errorf("voices: marking %s as waiting: %v", voiceId, err)
	}
	return AudioRequest{}, err
}

func (c *Copies) AddResponse(request AudioRequest, resp []byte) (isWhole bool, err error) {
	defer c.requested.Remove(request.Event.AudioKey)
	return c.downloads.AddResponse(request, resp)
}

func (c *Copies) Fail(request AudioRequest, reason error) {
	defer c.requested.Remove(request.Event.AudioKey)
	c.downloads.Fail(request, reason)
}

// copiedVoices changes the stored state of a copy as its audio comes.
type copiedVoices struct {
	ownerId string
	repo    CopyStorer
}

func newCopiedVoices(ownerId string, repo CopyStorer) *copiedVoices {
	return &copiedVoices{ownerId: ownerId, repo: repo}
}

// resume marks that the audio has begun to come, if the owner copies it.
func (c *copiedVoices) resume(audioKey string) error {
	own, err := c.repo.FindVoiceByAudio(c.ownerId, audioKey)
	if errors.Is(err, database.ErrVoiceNotFound) {
		return nil
	}
	if err != nil || !own.IsWaiting {
		return err
	}
	return c.repo.SetWaitingForSource(c.ownerId, own.Id, false)
}

// finish stores the audio, if the owner copies it.
func (c *copiedVoices) finish(audioKey string, audio []byte) (isStored bool, err error) {
	own, err := c.repo.FindVoiceByAudio(c.ownerId, audioKey)
	if errors.Is(err, database.ErrVoiceNotFound) {
		return false, nil
	}
	if err != nil || !own.IsCopying {
		return false, err
	}
	_, err = c.repo.SetAudio(c.ownerId, own.Id, audio)
	return err == nil, err
}
