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
	"time"

	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
)

const maxUpdateVoices = 20

type UpdatesStorer interface {
	AddVoiceUpdates(authorId string, voices []domain.Voice) error
	ListVoiceUpdates(isFollowed func(authorId string) bool, limit *uint64, cursor *string) (domain.VoicesPage, error)
}

// updates are the new voices of the followed users.
type updates struct {
	ownerId string
	repo    UpdatesStorer
	circle  *circle
	marks   *ownMarks
}

func newUpdates(ownerId string, repo UpdatesStorer, circle *circle, marks *ownMarks) *updates {
	return &updates{ownerId: ownerId, repo: repo, circle: circle, marks: marks}
}

func (u *updates) AddVoiceUpdates(authorId string, voices []domain.Voice) error {
	if !u.circle.isFollowed(authorId) {
		return nil
	}
	voices = cleanVoices(authorId, voices, maxUpdateVoices)
	if len(voices) == 0 {
		return nil
	}
	now := time.Now()
	for i := range voices {
		voices[i].CreatedAt = now
	}
	return u.repo.AddVoiceUpdates(authorId, voices)
}

func (u *updates) ListVoiceUpdates(limit *uint64, cursor *string) (event.VoicesResponse, error) {
	page, err := u.repo.ListVoiceUpdates(u.circle.isFollowed, limit, cursor)
	if err != nil {
		return event.VoicesResponse{}, err
	}
	voices := u.marks.markAll(page.Voices)
	return event.VoicesResponse{UserId: u.ownerId, Voices: voices, Total: page.Total, Cursor: page.Cursor}, nil
}
