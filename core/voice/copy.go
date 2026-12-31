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
	"time"

	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/domain"
	"github.com/oklog/ulid/v2"
	log "github.com/sirupsen/logrus"
)

const (
	copyRetry        = 30 * time.Second
	copyPause        = 100 * time.Millisecond
	copyLimitedPause = 10 * time.Second

	errStopped warpnet.WarpError = "voices: library is stopped"
)

func (l *Library) Copy(card domain.Voice) (_ domain.Voice, isDuplicate bool, err error) {
	if card.UserId == l.ownerId {
		return domain.Voice{}, false, ErrAlreadyOwn
	}
	card, err = Card(card).Clean(card.UserId)
	if err != nil {
		return domain.Voice{}, false, err
	}

	l.addMx.Lock()
	defer l.addMx.Unlock()

	existing, err := l.repo.FindVoiceByAudio(l.ownerId, card.AudioKey)
	if err == nil {
		return existing, true, nil
	}
	if !errors.Is(err, database.ErrVoiceNotFound) {
		return domain.Voice{}, false, err
	}
	if err := l.checkFreeSpace(); err != nil {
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
	l.startCopying()
	return voice, false, nil
}

func (l *Library) Close() {
	if l == nil {
		return
	}
	l.closeOnce.Do(func() { close(l.stop) })
}

// startCopying copies the queued voices in the background until none is left.
func (l *Library) startCopying() {
	l.mx.Lock()
	defer l.mx.Unlock()
	if !l.isCopyingRunning {
		l.isCopyingRunning = true
		go l.runCopying()
		return
	}
	select {
	case l.copyRequested <- struct{}{}:
	default:
	}
}

func (l *Library) runCopying() {
	retry := time.NewTicker(copyRetry)
	defer retry.Stop()
	for {
		leftCount, err := l.copyQueued()
		if errors.Is(err, errStopped) {
			return
		}
		if err != nil {
			log.Errorf("voices: copying voices: %v", err)
		}
		if err == nil && leftCount == 0 && l.isCopyingOver() {
			return
		}
		select {
		case <-l.stop:
			return
		case <-l.copyRequested:
		case <-retry.C:
		}
	}
}

func (l *Library) isCopyingOver() bool {
	l.mx.Lock()
	defer l.mx.Unlock()
	l.isCopyingRunning = len(l.copyRequested) > 0
	return !l.isCopyingRunning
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

func (l *Library) copyQueued() (leftCount int, err error) {
	voices, err := l.repo.ListCopying(l.ownerId)
	if err != nil {
		return 0, err
	}
	for _, voice := range voices {
		err := l.copyAudio(voice)
		if err == nil || errors.Is(err, database.ErrVoiceNotFound) {
			continue
		}
		if errors.Is(err, errStopped) {
			return leftCount, err
		}
		leftCount++
		log.Warnf("voices: copying %s from %s: %v", voice.Id, voice.SourceUserId, err)
		if err := l.setWaiting(voice, true); err != nil && !errors.Is(err, database.ErrVoiceNotFound) {
			return leftCount, err
		}
	}
	return leftCount, nil
}

func (l *Library) setWaiting(voice domain.Voice, isWaiting bool) error {
	if voice.IsWaiting == isWaiting {
		return nil
	}
	_, err := l.repo.UpdateVoice(l.ownerId, voice.Id, func(voice *domain.Voice) { voice.IsWaiting = isWaiting })
	return err
}

func (l *Library) copyAudio(voice domain.Voice) error {
	restarts := 0
	for offset := int64(0); ; {
		if _, err := l.repo.GetVoice(l.ownerId, voice.Id); err != nil {
			return err
		}
		part, err := l.Audio(voice.SourceUserId, voice.AudioKey, offset)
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
		if err := l.sleep(l.partPause); err != nil {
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
