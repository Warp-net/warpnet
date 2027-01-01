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

//nolint:all
package domain

import (
	"strings"
	"testing"

	"github.com/oklog/ulid/v2"
	"github.com/stretchr/testify/assert"
)

func newTestVoice() Voice {
	return Voice{Id: ulid.Make().String(), UserId: "u", AudioKey: strings.Repeat("a", 64), Title: "x", DurationMs: 1, Size: 1}
}

func TestTweet_ValidateVoices(t *testing.T) {
	quoted, many := "q", make([]Voice, maxTweetVoices+1)
	for i := range many {
		many[i] = newTestVoice()
	}
	broken, copied := newTestVoice(), newTestVoice()
	broken.AudioKey, copied.IsCopying = "x", true
	for _, valid := range []Tweet{{UserId: "u", QuotedTweetId: &quoted}, {UserId: "u", Voices: many[1:]}} {
		assert.NoError(t, valid.ValidateVoices())
	}
	for want, tweet := range map[error]Tweet{
		ErrTooManyVoices:   {UserId: "u", Voices: many},
		ErrQuoteVoices:     {UserId: "u", Voices: many[:1], QuotedTweetId: &quoted},
		ErrSponsoredVoices: {UserId: "u", Voices: many[:1], Price: &Price{}},
		ErrOthersVoice:     {UserId: "liar", Voices: many[:1]},
		ErrUnfinishedVoice: {UserId: "u", Voices: []Voice{many[0], copied}},
		ErrMalformedVoice:  {UserId: "u", Voices: []Voice{many[0], broken}},
	} {
		assert.ErrorIs(t, tweet.ValidateVoices(), want)
	}
}

func TestVoice_Validate(t *testing.T) {
	for name, change := range map[string]func(v *Voice){
		"id":       func(v *Voice) { v.Id = "../" },
		"title":    func(v *Voice) { v.Title = "" },
		"control":  func(v *Voice) { v.Speaker = "a\x00" },
		"long":     func(v *Voice) { v.Album = strings.Repeat("я", maxVoiceNameLength+1) },
		"owner":    func(v *Voice) { v.UserId = "" },
		"audio":    func(v *Voice) { v.AudioKey = strings.Repeat("Z", 64) },
		"size":     func(v *Voice) { v.Size = maxVoiceSize + 1 },
		"duration": func(v *Voice) { v.DurationMs = 0 },
	} {
		voice := newTestVoice()
		assert.NoError(t, voice.Validate())
		change(&voice)
		assert.ErrorIs(t, voice.Validate(), ErrMalformedVoice, name)
	}
}
