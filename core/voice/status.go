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

	"github.com/Warp-net/warpnet/domain"
)

const statusTTL = 150 * time.Second

// status is the voice the owner listens to now and lets others see.
type status struct {
	mx    sync.Mutex
	voice *domain.Voice
	until time.Time
}

func (s *status) SetStatus(voice *domain.Voice) error {
	s.mx.Lock()
	defer s.mx.Unlock()
	if voice == nil {
		s.voice = nil
		return nil
	}
	shown, err := cleanVoice(voice.UserId, *voice)
	if err != nil {
		return err
	}
	s.voice, s.until = &shown, time.Now().Add(statusTTL)
	return nil
}

func (s *status) GetStatus() *domain.Voice {
	s.mx.Lock()
	defer s.mx.Unlock()
	if s.voice == nil || time.Now().After(s.until) {
		return nil
	}
	voice := *s.voice
	return &voice
}
