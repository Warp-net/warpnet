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
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/oklog/ulid/v2"
	log "github.com/sirupsen/logrus"
)

const (
	maxDuration    = 24 * time.Hour
	audioKeyLen    = 64
	maxTweetVoices = 10

	ErrVoiceNotFound   warpnet.WarpError = "voice not found"
	ErrMalformedVoice  warpnet.WarpError = "voices: malformed voice"
	ErrTooManyVoices   warpnet.WarpError = "voices: too many attached: 10 is the maximum"
	ErrSponsoredVoices warpnet.WarpError = "voices: not allowed in a sponsored tweet"
	ErrQuoteVoices     warpnet.WarpError = "voices: not allowed in a quote"
	ErrOthersVoice     warpnet.WarpError = "voices: attached voice belongs to another user"
	ErrUnfinishedVoice warpnet.WarpError = "voices: attached voice is still being copied"
	ErrOwnerOffline    warpnet.WarpError = "voices: owner is offline"
	ErrNodeBusy        warpnet.WarpError = "voices: node is busy"
)

// readResponse unpacks the response of another node, unless it is an error.
func readResponse(resp []byte, target any) error {
	var possibleError event.ResponseError
	_ = json.Unmarshal(resp, &possibleError)
	if possibleError.Code == event.RateLimitErrorCode {
		return ErrNodeBusy
	}
	if possibleError.Message != "" {
		return possibleError
	}
	return json.Unmarshal(resp, target)
}

// ValidateAttached tells whether the tweet may carry its voices.
func (*Voices) ValidateAttached(tweet domain.Tweet) error {
	if len(tweet.Voices) == 0 {
		return nil
	}
	if tweet.IsSponsored() {
		return ErrSponsoredVoices
	}
	if tweet.QuotedTweetId != nil && *tweet.QuotedTweetId != "" {
		return ErrQuoteVoices
	}
	if len(tweet.Voices) > maxTweetVoices {
		return ErrTooManyVoices
	}
	for _, attached := range tweet.Voices {
		if attached.UserId != tweet.UserId {
			return ErrOthersVoice
		}
		if attached.IsCopying {
			return ErrUnfinishedVoice
		}
		if err := validateVoice(attached); err != nil {
			return err
		}
	}
	return nil
}

// validateVoice tells whether a voice has all that is needed to show and to play it.
func validateVoice(voice domain.Voice) error {
	if _, err := ulid.ParseStrict(voice.Id); err != nil {
		return fmt.Errorf("%w: id: %w", ErrMalformedVoice, err)
	}
	isHash := len(voice.AudioKey) == audioKeyLen && strings.Trim(voice.AudioKey, "0123456789abcdef") == ""
	if voice.Title == "" || voice.UserId == "" || !isHash {
		return fmt.Errorf("%w: no title, owner or audio", ErrMalformedVoice)
	}
	for _, name := range []string{voice.Title, voice.Speaker, voice.Album} {
		if name != audio.CleanName(name) {
			return fmt.Errorf("%w: name", ErrMalformedVoice)
		}
	}
	if voice.Size <= 0 || voice.Size > audio.MaxSize {
		return fmt.Errorf("%w: size", ErrMalformedVoice)
	}
	if voice.DurationMs <= 0 || voice.DurationMs > maxDuration.Milliseconds() {
		return fmt.Errorf("%w: duration", ErrMalformedVoice)
	}
	return nil
}

// cleanVoice checks a voice another node described and keeps only what its owner may tell.
func cleanVoice(ownerId string, voice domain.Voice) (domain.Voice, error) {
	if _, err := ulid.ParseStrict(voice.SourceUserId); err != nil {
		voice.SourceUserId = ""
	}
	clean := domain.Voice{
		Id:           voice.Id,
		UserId:       ownerId,
		AudioKey:     voice.AudioKey,
		Speaker:      audio.CleanName(voice.Speaker),
		Title:        audio.CleanName(voice.Title),
		Album:        audio.CleanName(voice.Album),
		DurationMs:   voice.DurationMs,
		Size:         voice.Size,
		SourceUserId: voice.SourceUserId,
		CreatedAt:    voice.CreatedAt,
	}
	if err := validateVoice(clean); err != nil {
		return domain.Voice{}, err
	}
	return clean, nil
}

// cleanVoices skips malformed voices and keeps at most limit of the others.
func cleanVoices(ownerId string, voices []domain.Voice, limit int) []domain.Voice {
	clean := make([]domain.Voice, 0, min(len(voices), limit))
	for _, described := range voices {
		if len(clean) == limit {
			break
		}
		voice, err := cleanVoice(ownerId, described)
		if err != nil {
			log.Warnf("voices: a voice of %s is skipped: %v", ownerId, err)
			continue
		}
		clean = append(clean, voice)
	}
	return clean
}
