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

	ErrTooManyAttached   warpnet.WarpError = "No more than 10 voice messages can be attached"
	ErrAttachedSponsored warpnet.WarpError = "sponsored tweet: voices are not allowed"
	ErrAttachedQuote     warpnet.WarpError = "quote: voices are not allowed"
)

// Attachments are the voices attached to a tweet.
type Attachments struct {
	tweet *domain.Tweet
}

func NewAttachments(tweet *domain.Tweet) *Attachments {
	return &Attachments{tweet: tweet}
}

// Attach checks the voices of a new tweet. A tweet with no text of its own gets their names as the text.
func (a *Attachments) Attach() error {
	if len(a.tweet.Voices) == 0 {
		return nil
	}
	if a.tweet.IsSponsored() {
		return ErrAttachedSponsored
	}
	if a.tweet.QuotedTweetId != nil && *a.tweet.QuotedTweetId != "" {
		return ErrAttachedQuote
	}
	if len(a.tweet.Voices) > maxAttachments {
		return ErrTooManyAttached
	}
	a.Clean()
	if strings.TrimSpace(a.tweet.Text) == "" {
		a.tweet.Text = a.joinNames()
	}
	return nil
}

// Clean leaves only the voices that can be played, as the author's.
func (a *Attachments) Clean() {
	if len(a.tweet.Voices) == 0 {
		a.tweet.Voices = nil
		return
	}
	voices := slices.Clone(a.tweet.Voices)
	ready := slices.DeleteFunc(voices, func(voice domain.Voice) bool { return voice.IsCopying })
	a.tweet.Voices = cleanVoices(a.tweet.UserId, ready, maxAttachments)
}

func (a *Attachments) joinNames() string {
	names := ""
	for _, voice := range a.tweet.Voices {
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
