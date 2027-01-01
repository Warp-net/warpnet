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
package voice

import (
	"testing"

	"github.com/Warp-net/warpnet/domain"
	"github.com/stretchr/testify/require"
)

func TestValidateAttached(t *testing.T) {
	good, quoted := newTestVoice(newTestAudio(10)), "q"
	broken, copied := good, good
	broken.AudioKey, copied.IsCopying = "x", true
	many := make([]domain.Voice, maxTweetVoices+1)
	for i := range many {
		many[i] = newTestVoice(newTestAudio(10))
	}
	require.NoError(t, (&Voices{}).ValidateAttached(domain.Tweet{UserId: friend, QuotedTweetId: &quoted}))
	require.NoError(t, (&Voices{}).ValidateAttached(domain.Tweet{UserId: friend, Voices: many[1:]}))
	for want, tweet := range map[error]domain.Tweet{
		ErrTooManyVoices:   {UserId: friend, Voices: many},
		ErrQuoteVoices:     {UserId: friend, Voices: many[:1], QuotedTweetId: &quoted},
		ErrSponsoredVoices: {UserId: friend, Voices: many[:1], Price: &domain.Price{}},
		ErrOthersVoice:     {UserId: "liar", Voices: many[:1]},
		ErrUnfinishedVoice: {UserId: friend, Voices: []domain.Voice{good, copied}},
		ErrMalformedVoice:  {UserId: friend, Voices: []domain.Voice{good, broken}},
	} {
		require.ErrorIs(t, (&Voices{}).ValidateAttached(tweet), want)
	}
}
