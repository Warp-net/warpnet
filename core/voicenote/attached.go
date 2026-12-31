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
	"slices"
	"strings"

	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/domain"
)

const (
	maxAttachedVoices = 10
	maxNamesLength    = 2048

	ErrTooManyAttached   warpnet.WarpError = "No more than 10 voice messages can be attached"
	ErrAttachedSponsored warpnet.WarpError = "sponsored tweet: voices are not allowed"
	ErrAttachedQuote     warpnet.WarpError = "quote: voices are not allowed"
)

func CleanAttached(authorId string, voices []domain.Voice) []domain.Voice {
	if len(voices) == 0 {
		return nil
	}
	ready := slices.DeleteFunc(slices.Clone(voices), func(voice domain.Voice) bool { return voice.IsCopying })
	return cleanCards(authorId, ready, maxAttachedVoices)
}

func Attach(tweet *domain.Tweet) error {
	if len(tweet.Voices) == 0 {
		return nil
	}
	if tweet.IsSponsored() {
		return ErrAttachedSponsored
	}
	if tweet.QuotedTweetId != nil && *tweet.QuotedTweetId != "" {
		return ErrAttachedQuote
	}
	if len(tweet.Voices) > maxAttachedVoices {
		return ErrTooManyAttached
	}
	tweet.Voices = CleanAttached(tweet.UserId, tweet.Voices)
	tweet.Text = TextOrNames(tweet.Text, tweet.Voices)
	return nil
}

func TextOrNames(text string, voices []domain.Voice) string {
	if strings.TrimSpace(text) != "" {
		return text
	}
	names := ""
	for _, voice := range voices {
		longer := strings.TrimPrefix(names+"\n"+fullName(voice), "\n")
		if len(longer) > maxNamesLength {
			break
		}
		names = longer
	}
	return names
}

func fullName(voice domain.Voice) string {
	if voice.Speaker == "" {
		return voice.Title
	}
	return voice.Speaker + " — " + voice.Title
}
