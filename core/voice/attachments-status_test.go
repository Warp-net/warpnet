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
	"time"

	"github.com/Warp-net/warpnet/core/audio"
	"github.com/Warp-net/warpnet/domain"
	"github.com/stretchr/testify/require"
)

func TestAttach(t *testing.T) {
	good := newTestCard(newTestAudio(10))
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

func TestLibrary_NewVoicesAreAnnouncedOnceAndLater(t *testing.T) {
	sound := newTestAudio(10)
	network := newNetwork(sound)
	l, repo := newLibrary(t, network)
	sent := l.publisher.(*followers)
	_, err := listen(l, friend, audio.Data(sound).Key())
	require.NoError(t, err)
	voice, _, err := l.Copy(network.voices[0])
	require.NoError(t, err)
	l.announce("deleted meanwhile")
	_, err = repo.UpdateVoice(me, voice.Id, func(voice *domain.Voice) { voice.Title = "Исправлено" })
	require.NoError(t, err)

	require.NoError(t, l.announceAddedBefore(time.Now().Add(-announceDelay)))
	require.Empty(t, sent.updates)
	require.NoError(t, l.announceAddedBefore(time.Now()))
	require.NoError(t, l.announceAddedBefore(time.Now()))
	require.Len(t, sent.updates, 1)
	require.Equal(t, me, sent.updates[0].UserId)
	require.Equal(t, "Исправлено", sent.updates[0].Voices[0].Title)

	for range maxUpdateVoices + 5 {
		l.announce(voice.Id)
	}
	require.NoError(t, l.announceAddedBefore(time.Now()))
	require.Len(t, sent.updates[1].Voices, maxUpdateVoices)
	require.NoError(t, l.announceAddedBefore(time.Now()))
	require.Len(t, sent.updates[2].Voices, 5)
}

func TestLibrary_UpdatesComeOnlyFromFollowed(t *testing.T) {
	l, _ := newLibrary(t, newNetwork(newTestAudio(10)))
	voice := newTestCard(newTestAudio(10))
	voice.CreatedAt = time.Now().Add(1000 * time.Hour)
	require.NoError(t, l.AddUpdate("stranger", []domain.Voice{voice}))
	require.NoError(t, l.AddUpdate(friend, []domain.Voice{voice, {Id: "../x"}}))

	updates, err := l.Updates(nil, nil)
	require.NoError(t, err)
	require.Len(t, updates.Voices, 1)
	require.Equal(t, friend, updates.Voices[0].UserId)
	require.WithinDuration(t, time.Now(), updates.Voices[0].CreatedAt, time.Minute)
	require.False(t, updates.Voices[0].IsAdded)
}

func TestLibrary_Status(t *testing.T) {
	network := newNetwork(newTestAudio(10))
	l, _ := newLibrary(t, network)
	voice := newTestCard(newTestAudio(10))
	require.Error(t, l.SetStatus(&domain.Voice{Id: "x"}))
	require.Nil(t, l.OwnStatus())

	require.NoError(t, l.SetStatus(&voice))
	own, err := l.Status(me)
	require.NoError(t, err)
	require.Equal(t, voice.Id, own.Id)
	l.ownStatusUntil = time.Now()
	require.Nil(t, l.OwnStatus())
	require.NoError(t, l.SetStatus(&voice))
	require.NoError(t, l.SetStatus(nil))
	require.Nil(t, l.OwnStatus())

	theirs, err := l.Status(friend)
	require.NoError(t, err)
	require.Nil(t, theirs)
	network.status = &domain.Voice{Id: "../x", UserId: second}
	_, err = l.Status(friend)
	require.Error(t, err)
	voice.UserId = second
	network.status = &voice
	theirs, err = l.Status(friend)
	require.NoError(t, err)
	require.Equal(t, second, theirs.UserId)
	theirs, err = l.Status(second)
	require.NoError(t, err)
	require.Nil(t, theirs)
}
