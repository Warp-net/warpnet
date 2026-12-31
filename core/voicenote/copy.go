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
	"time"

	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/domain"
	"github.com/oklog/ulid/v2"
	log "github.com/sirupsen/logrus"
)

const (
	cleanInterval    = time.Hour
	copyRetry        = 30 * time.Second
	copyPause        = 100 * time.Millisecond
	copyLimitedPause = 10 * time.Second

	errStopped warpnet.WarpError = "voices: library is stopped"
)

func (l *Library) Copy(card domain.Voice) (_ domain.Voice, isDuplicate bool, err error) {
	if card.UserId == l.ownerId {
		return domain.Voice{}, false, ErrAlreadyOwn
	}
	card, err = cleanVoice(card.UserId, card)
	if err != nil {
		return domain.Voice{}, false, err
	}

	l.adding.Lock()
	defer l.adding.Unlock()

	existing, err := l.repo.FindVoiceByAudio(l.ownerId, card.AudioKey)
	if err == nil {
		return existing, true, nil
	}
	if !errors.Is(err, database.ErrVoiceNotFound) {
		return domain.Voice{}, false, err
	}
	if err := l.freeSpace.Check(); err != nil {
		return domain.Voice{}, false, err
	}
	card.Id = ulid.Make().String()
	card.SourceUserId = card.UserId
	card.UserId = l.ownerId
	card.CreatedAt = time.Now()
	voice, err := l.repo.AddVoice(card)
	if err != nil {
		return domain.Voice{}, false, err
	}
	if !voice.IsCopying {
		l.announce(voice.Id)
		return voice, false, nil
	}
	select {
	case l.wake <- struct{}{}:
	default:
	}
	return voice, false, nil
}

func (l *Library) Start() {
	go l.run()
	go l.runAnnouncing()
}

func (l *Library) Close() {
	if l == nil {
		return
	}
	l.closeOnce.Do(func() { close(l.stop) })
}

func (l *Library) run() {
	retry := time.NewTicker(copyRetry)
	defer retry.Stop()
	clean := time.NewTicker(cleanInterval)
	defer clean.Stop()
	for {
		if err := l.copyQueued(); err != nil && !errors.Is(err, errStopped) {
			log.Errorf("voices: copying voices: %v", err)
		}
		select {
		case <-l.stop:
			return
		case <-clean.C:
			if err := l.repo.CleanCachedSounds(maxCacheSize, cacheAge); err != nil {
				log.Errorf("voices: cleaning listened voices: %v", err)
			}
		case <-l.wake:
		case <-retry.C:
		}
	}
}

func (l *Library) sleep(d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-l.stop:
		return errStopped
	case <-timer.C:
		return nil
	}
}

func (l *Library) copyQueued() error {
	voices, err := l.repo.ListCopying(l.ownerId)
	if err != nil {
		return err
	}
	for _, voice := range voices {
		err := l.copySound(voice)
		if err == nil || errors.Is(err, database.ErrVoiceNotFound) {
			continue
		}
		if errors.Is(err, errStopped) {
			return err
		}
		log.Warnf("voices: copying %s from %s: %v", voice.Id, voice.SourceUserId, err)
		if err := l.setWaiting(voice, true); err != nil && !errors.Is(err, database.ErrVoiceNotFound) {
			return err
		}
	}
	return nil
}

func (l *Library) setWaiting(voice domain.Voice, isWaiting bool) error {
	if voice.IsWaiting == isWaiting {
		return nil
	}
	_, err := l.repo.UpdateVoice(l.ownerId, voice.Id, func(voice *domain.Voice) { voice.IsWaiting = isWaiting })
	return err
}

func (l *Library) copySound(voice domain.Voice) error {
	restarts := 0
	for offset := int64(0); ; {
		if _, err := l.repo.GetVoice(l.ownerId, voice.Id); err != nil {
			return err
		}
		part, err := l.Sound(voice.SourceUserId, voice.AudioKey, offset)
		if errors.Is(err, ErrRateLimited) {
			if err := l.sleep(copyLimitedPause); err != nil {
				return err
			}
			continue
		}
		if errors.Is(err, ErrReplaced) && restarts < maxDownloads {
			restarts++
			offset = 0
			continue
		}
		if err != nil {
			return err
		}
		if err := l.setWaiting(voice, false); err != nil {
			return err
		}
		voice.IsWaiting = false
		if offset += int64(len(part.Data)); offset >= part.Size {
			break
		}
		if err := l.sleep(l.pause); err != nil {
			return err
		}
	}
	err := l.repo.FinishCopying(l.ownerId, voice.Id)
	if errors.Is(err, database.ErrAudioNotFound) {
		return ErrLowDiskSpace
	}
	if err == nil {
		l.announce(voice.Id)
	}
	return err
}
