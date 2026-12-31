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
	"strings"
	"testing"

	"github.com/Warp-net/warpnet/domain"
	"github.com/stretchr/testify/require"
)

func TestAttach(t *testing.T) {
	good := newTestVoice(newTestAudio(10))
	broken, copied, nameless := good, good, good
	broken.AudioKey, copied.IsCopying, nameless.Speaker = "x", true, ""

	tweet := domain.Tweet{UserId: "author", Voices: []domain.Voice{broken, copied, good, nameless}}
	require.NoError(t, NewAttachments(&tweet).Attach())
	require.Len(t, tweet.Voices, 2)
	require.Equal(t, "author", tweet.Voices[0].UserId)
	require.Equal(t, "Артист — Запись\nЗапись", tweet.Text)

	tweet.Text = "С днём рождения!"
	require.NoError(t, NewAttachments(&tweet).Attach())
	require.Equal(t, "С днём рождения!", tweet.Text)

	many := make([]domain.Voice, maxAttachments)
	for i := range many {
		many[i] = good
		many[i].Speaker = strings.Repeat("я", 200)
	}
	full := domain.Tweet{UserId: "author", Voices: many}
	require.NoError(t, NewAttachments(&full).Attach())
	require.Len(t, full.Voices, maxAttachments)
	require.LessOrEqual(t, len(full.Text), maxNamesLength)
	require.ErrorIs(t, NewAttachments(&domain.Tweet{UserId: "author", Voices: append(many, good)}).Attach(), ErrTooManyAttached)

	quoted := "q"
	require.ErrorIs(t, NewAttachments(&domain.Tweet{Voices: many, QuotedTweetId: &quoted}).Attach(), ErrAttachedQuote)
	require.ErrorIs(t, NewAttachments(&domain.Tweet{Voices: many, Price: &domain.Price{}}).Attach(), ErrAttachedSponsored)
	silent := domain.Tweet{}
	require.NoError(t, NewAttachments(&silent).Attach())
	require.Empty(t, silent.Text)
}
