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
	"slices"
	"strings"

	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/domain"
)

const (
	maxAttachments = 10
	maxNamesLength = 2048

	ErrTooManyAttached   warpnet.WarpError = "voices: too many attached: 10 is the maximum"
	ErrAttachedSponsored warpnet.WarpError = "voices: not allowed in a sponsored tweet"
	ErrAttachedQuote     warpnet.WarpError = "voices: not allowed in a quote"
)

// CheckAttached tells whether the tweet may carry its voices.
func CheckAttached(tweet domain.Tweet) error {
	if len(tweet.Voices) > maxAttachments {
		return ErrTooManyAttached
	}
	isQuote := tweet.QuotedTweetId != nil && *tweet.QuotedTweetId != ""
	if isQuote && len(tweet.Voices) > 0 {
		return ErrAttachedQuote
	}
	return nil
}

// CleanAttached leaves only the voices that can be played, as the author's.
func CleanAttached(authorId string, voices []domain.Voice) []domain.Voice {
	if len(voices) == 0 {
		return nil
	}
	ready := slices.Clone(voices)
	ready = slices.DeleteFunc(ready, func(voice domain.Voice) bool { return voice.IsCopying })
	return cleanVoices(authorId, ready, maxAttachments)
}

// JoinNames gives a text to a tweet that has nothing but voices.
func JoinNames(voices []domain.Voice) string {
	names := ""
	for _, voice := range voices {
		name := voice.Title
		if voice.Speaker != "" {
			name = voice.Speaker + " — " + voice.Title
		}
		longer := strings.TrimPrefix(names+"\n"+name, "\n")
		if len(longer) > maxNamesLength {
			break
		}
		names = longer
	}
	return names
}
