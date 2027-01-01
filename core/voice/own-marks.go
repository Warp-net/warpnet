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
	"github.com/Warp-net/warpnet/domain"
)

type OwnVoiceFinder interface {
	FindVoiceByAudio(userId, audioKey string) (domain.Voice, error)
}

// ownMarks tells which voices the owner has, and how far the copying of the others is.
type ownMarks struct {
	ownerId string
	repo    OwnVoiceFinder
	copied  *copiedVoices
}

func newOwnMarks(ownerId string, repo OwnVoiceFinder, copied *copiedVoices) *ownMarks {
	return &ownMarks{ownerId: ownerId, repo: repo, copied: copied}
}

func (m *ownMarks) mark(voice domain.Voice) domain.Voice {
	if voice.UserId != m.ownerId {
		own, err := m.repo.FindVoiceByAudio(m.ownerId, voice.AudioKey)
		voice.IsCopying = own.IsCopying
		voice.IsAdded = err == nil && own.Id != "" && !own.IsCopying
	}
	voice.IsWaiting = voice.IsCopying && m.copied.isWaiting(voice.AudioKey)
	return voice
}

func (m *ownMarks) markAll(voices []domain.Voice) []domain.Voice {
	for i := range voices {
		voices[i] = m.mark(voices[i])
	}
	return voices
}
