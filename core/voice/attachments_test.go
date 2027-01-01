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

func TestCleanAttached(t *testing.T) {
	good := newTestVoice(newTestAudio(10))
	broken, copied, nameless := good, good, good
	broken.AudioKey, copied.IsCopying, nameless.Speaker = "x", true, ""
	attached := []domain.Voice{broken, copied, good, nameless}

	clean := CleanAttached("author", attached)
	require.Len(t, clean, 2)
	require.Equal(t, "author", clean[0].UserId)
	require.Equal(t, "Артист — Запись\nЗапись", JoinNames(clean))
	require.True(t, attached[1].IsCopying)
	require.Nil(t, CleanAttached("author", nil))
}

func TestJoinNames_FitsATweet(t *testing.T) {
	voices := make([]domain.Voice, maxAttachments)
	for i := range voices {
		voices[i].Speaker = strings.Repeat("я", 200)
	}
	names := JoinNames(voices)
	require.NotEmpty(t, names)
	require.LessOrEqual(t, len(names), maxNamesLength)
	require.Empty(t, JoinNames(nil))
}

func TestCheckAttached(t *testing.T) {
	quoted, voices := "q", make([]domain.Voice, maxAttachments+1)
	require.NoError(t, CheckAttached(domain.Tweet{Voices: voices[:maxAttachments]}))
	require.NoError(t, CheckAttached(domain.Tweet{QuotedTweetId: &quoted}))
	require.ErrorIs(t, CheckAttached(domain.Tweet{Voices: voices}), ErrTooManyAttached)
	require.ErrorIs(t, CheckAttached(domain.Tweet{Voices: voices[:1], QuotedTweetId: &quoted}), ErrAttachedQuote)
}
