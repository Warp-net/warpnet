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
	"fmt"
	"strings"
	"time"

	"github.com/Warp-net/warpnet/core/audio"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/domain"
	"github.com/oklog/ulid/v2"
	log "github.com/sirupsen/logrus"
)

const (
	maxDuration = 24 * time.Hour
	audioKeyLen = 64

	ErrMalformedVoice warpnet.WarpError = "voices: malformed voice"
)

// Card is a voice as another node describes it.
type Card domain.Voice

// Clean checks the card and keeps only what its owner may tell, with userId as the owner.
func (c Card) Clean(userId string) (domain.Voice, error) {
	if _, err := ulid.ParseStrict(c.Id); err != nil {
		return domain.Voice{}, fmt.Errorf("%w: id: %w", ErrMalformedVoice, err)
	}
	title := audio.Name(c.Title).Clean()
	if title == "" || userId == "" || !c.hasAudioKey() {
		return domain.Voice{}, fmt.Errorf("%w: no title, owner or audio", ErrMalformedVoice)
	}
	if c.Size <= 0 || c.Size > audio.MaxSize {
		return domain.Voice{}, fmt.Errorf("%w: size", ErrMalformedVoice)
	}
	if c.DurationMs <= 0 || c.DurationMs > maxDuration.Milliseconds() {
		return domain.Voice{}, fmt.Errorf("%w: duration", ErrMalformedVoice)
	}
	if _, err := ulid.ParseStrict(c.SourceUserId); err != nil {
		c.SourceUserId = ""
	}
	return domain.Voice{
		Id:           c.Id,
		UserId:       userId,
		AudioKey:     c.AudioKey,
		Speaker:      audio.Name(c.Speaker).Clean(),
		Title:        title,
		Album:        audio.Name(c.Album).Clean(),
		DurationMs:   c.DurationMs,
		Size:         c.Size,
		SourceUserId: c.SourceUserId,
		CreatedAt:    c.CreatedAt,
	}, nil
}

func (c Card) hasAudioKey() bool {
	return len(c.AudioKey) == audioKeyLen && strings.Trim(c.AudioKey, "0123456789abcdef") == ""
}

type Cards []domain.Voice

// Clean skips malformed cards and keeps at most limit of the others.
func (c Cards) Clean(ownerId string, limit int) []domain.Voice {
	clean := make([]domain.Voice, 0, min(len(c), limit))
	for _, card := range c {
		if len(clean) == limit {
			break
		}
		voice, err := Card(card).Clean(ownerId)
		if err != nil {
			log.Warnf("voices: a voice of %s is skipped: %v", ownerId, err)
			continue
		}
		clean = append(clean, voice)
	}
	return clean
}
