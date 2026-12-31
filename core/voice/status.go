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
	"time"

	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
)

const statusTTL = 150 * time.Second

func (l *Library) SetStatus(voice *domain.Voice) error {
	if voice == nil {
		l.setStatus(nil)
		return nil
	}
	card, err := cleanStatus(*voice)
	if err != nil {
		return err
	}
	l.setStatus(&card)
	return nil
}

func (l *Library) setStatus(voice *domain.Voice) {
	l.mx.Lock()
	defer l.mx.Unlock()
	l.ownStatus, l.ownStatusUntil = voice, time.Now().Add(statusTTL)
}

func cleanStatus(voice domain.Voice) (domain.Voice, error) {
	if voice.UserId == "" {
		return voice, fmt.Errorf("%w: no owner", ErrMalformedVoice)
	}
	return Card(voice).Clean(voice.UserId)
}

func (l *Library) OwnStatus() *domain.Voice {
	l.mx.Lock()
	defer l.mx.Unlock()
	if l.ownStatus == nil || time.Now().After(l.ownStatusUntil) {
		return nil
	}
	voice := *l.ownStatus
	return &voice
}

func (l *Library) Status(userId string) (*domain.Voice, error) {
	if userId == l.ownerId {
		return l.OwnStatus(), nil
	}
	var resp event.VoiceStatusResponse
	err := l.request(userId, event.PUBLIC_GET_VOICE_STATUS, event.GetVoiceStatusEvent{UserId: userId}, &resp)
	if errors.Is(err, ErrOldVersion) || errors.Is(err, ErrOwnerOffline) {
		return nil, nil
	}
	if err != nil || resp.Voice == nil {
		return nil, err
	}
	card, err := cleanStatus(*resp.Voice)
	if err != nil {
		return nil, err
	}
	return &l.markAdded([]domain.Voice{card})[0], nil
}
