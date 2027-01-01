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
	"bytes"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/Warp-net/warpnet/core/audio"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/database/local-store"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/docker/go-units"
	"github.com/oklog/ulid/v2"
	"github.com/stretchr/testify/require"
)

const (
	me     = "01ARZ3NDEKTSV4RRFFQ69G5FAV"
	friend = "01ARZ3NDEKTSV4RRFFQ69G5FAW"
)

type onlyFriend struct{}

func (onlyFriend) IsFollowing(ownerId, otherUserId string) bool {
	return ownerId == me && otherUserId == friend
}

func newTestAudio(size int) []byte { return bytes.Repeat([]byte("sound"), size/5+1)[:size] }

func newTestVoice(data []byte) domain.Voice {
	return domain.Voice{
		Id: ulid.Make().String(), UserId: friend, AudioKey: audio.HashData(data), Speaker: "Артист", Title: "Запись",
		DurationMs: 1000, Size: int64(len(data)), CreatedAt: time.Now(),
	}
}

func marshal(t *testing.T, resp any) []byte {
	t.Helper()
	bt, err := json.Marshal(resp)
	require.NoError(t, err)
	return bt
}

func newTestVoices(t *testing.T) (*Voices, *database.VoiceRepo) {
	t.Helper()
	db, err := local_store.New(t.TempDir(), local_store.DefaultOptions())
	require.NoError(t, err)
	t.Cleanup(db.Close)
	require.NoError(t, database.NewAuthRepo(db, "test").Authenticate("test", "test"))
	repo := database.NewVoiceRepo(db)
	voices := NewVoices(me, repo, haveAudio{}, onlyFriend{}, nil, nil, db.Path())
	voices.Library.space.minFree = 0
	return voices, repo
}

func respondWith(t *testing.T, request AudioRequest, data []byte) []byte {
	t.Helper()
	chunk, err := readAudioChunk(data, request.Event.Offset)
	require.NoError(t, err)
	return marshal(t, chunk)
}

func TestForeignVoices_AreCheckedAndRemembered(t *testing.T) {
	voices, _ := newTestVoices(t)
	good := newTestVoice(newTestAudio(10))
	good.IsCopying, good.UserId = true, "liar"
	resp := marshal(t, event.VoicesResponse{Voices: []domain.Voice{good, {Id: "../x"}}, Total: 5, Cursor: "2"})
	page, err := voices.Foreign.ReadPage(friend, nil, resp)
	require.NoError(t, err)
	require.Len(t, page.Voices, 1)
	require.Equal(t, friend, page.Voices[0].UserId)
	require.False(t, page.Voices[0].IsCopying || page.Voices[0].IsAdded)
	require.Equal(t, "2", page.Cursor)
	require.Equal(t, 5, page.Total)

	stored, err := voices.Foreign.List(friend, nil, nil)
	require.NoError(t, err)
	require.Len(t, stored.Voices, 1)

	last, broken := "2", "x"
	page, err = voices.Foreign.ReadPage(friend, &last, marshal(t, event.VoicesResponse{Total: 2, Cursor: event.EndCursor}))
	require.NoError(t, err)
	require.Equal(t, event.EndCursor, page.Cursor)
	_, err = voices.Foreign.ReadPage(friend, &broken, resp)
	require.Error(t, err)
}

func TestCopies_AudioComesInChunks(t *testing.T) {
	voices, _ := newTestVoices(t)
	data := newTestAudio(units.MiB)
	source := newTestVoice(data)
	copied, err := voices.Library.Copy(source)
	require.NoError(t, err)
	require.False(t, copied.IsDuplicate)
	require.True(t, copied.Voice.IsCopying)
	require.Equal(t, []domain.Voice{copied.Voice}, voices.Copies.ListUnfinished([]domain.Voice{source, copied.Voice}))
	require.Equal(t, me, copied.Voice.UserId)
	require.Equal(t, friend, copied.Voice.SourceUserId)
	require.NotEqual(t, source.Id, copied.Voice.Id)
	seen, err := voices.Foreign.ReadVoice(friend, source.Id, marshal(t, source))
	require.NoError(t, err)
	require.True(t, seen.IsCopying)
	_, err = voices.Library.GetReadyVoice(copied.Voice.Id)
	require.ErrorIs(t, err, database.ErrVoiceNotFound)
	_, err = voices.Audio.ReadOwn(source.AudioKey, 0)
	require.ErrorIs(t, err, database.ErrVoiceNotFound)
	_, err = voices.Audio.Read(source.AudioKey, 0)
	require.ErrorIs(t, err, ErrNotDownloaded)

	request, err := voices.Copies.NextRequest(copied.Voice.Id)
	require.NoError(t, err)
	require.Equal(t, friend, request.NodeId)
	_, err = voices.Copies.NextRequest(copied.Voice.Id)
	require.ErrorIs(t, err, ErrCopyBusy)
	voices.Copies.Fail(request, warpnet.ErrNodeIsOffline)
	_, err = voices.Copies.NextRequest(copied.Voice.Id)
	require.ErrorIs(t, err, ErrOwnerOffline)
	waiting, err := voices.Library.GetVoice(copied.Voice.Id)
	require.NoError(t, err)
	require.True(t, waiting.IsWaiting)

	request, err = voices.Copies.NextRequest(copied.Voice.Id)
	require.NoError(t, err)
	busy := event.ResponseError{Code: event.RateLimitErrorCode, Message: "slow down"}
	_, err = voices.Copies.AddResponse(request, marshal(t, busy))
	require.NoError(t, err)
	waiting, err = voices.Library.GetVoice(copied.Voice.Id)
	require.NoError(t, err)
	require.True(t, waiting.IsWaiting)
	_, err = voices.Copies.NextRequest(copied.Voice.Id)
	require.ErrorIs(t, err, ErrNodeBusy)

	for isWhole := false; !isWhole; {
		request, err = voices.Copies.NextRequest(copied.Voice.Id)
		require.NoError(t, err)
		isWhole, err = voices.Copies.AddResponse(request, respondWith(t, request, data))
		require.NoError(t, err)
		current, err := voices.Library.GetVoice(copied.Voice.Id)
		require.NoError(t, err)
		require.False(t, current.IsWaiting)
	}
	require.Zero(t, voices.Downloads.active.Len())
	_, err = voices.Copies.NextRequest(copied.Voice.Id)
	require.ErrorIs(t, err, ErrCopyReady)
	again, err := voices.Library.Copy(source)
	require.NoError(t, err)
	require.True(t, again.IsDuplicate)
	require.Equal(t, copied.Voice.Id, again.Voice.Id)
	require.False(t, again.Voice.IsCopying)
	seen, err = voices.Foreign.ReadVoice(friend, source.Id, marshal(t, source))
	require.NoError(t, err)
	require.True(t, seen.IsAdded)

	first, err := voices.Audio.Read(source.AudioKey, 0)
	require.NoError(t, err)
	rest, err := voices.Audio.ReadOwn(source.AudioKey, int64(len(first.Data)))
	require.NoError(t, err)
	require.Equal(t, data, append(bytes.Clone(first.Data), rest.Data...))
	_, err = voices.Audio.Read(source.AudioKey, units.MiB)
	require.ErrorIs(t, err, ErrBadOffset)
}

func TestCopies_StopWhenTheVoiceIsDeletedOrTheDiskIsFull(t *testing.T) {
	voices, repo := newTestVoices(t)
	data := newTestAudio(10)
	copied, err := voices.Library.Copy(newTestVoice(data))
	require.NoError(t, err)
	request, err := voices.Copies.NextRequest(copied.Voice.Id)
	require.NoError(t, err)
	require.NoError(t, repo.DeleteVoice(me, copied.Voice.Id))
	_, err = voices.Copies.AddResponse(request, respondWith(t, request, data))
	require.NoError(t, err)
	_, err = repo.GetAudio(copied.Voice.AudioKey)
	require.ErrorIs(t, err, database.ErrAudioNotFound)
	_, err = voices.Copies.NextRequest(copied.Voice.Id)
	require.ErrorIs(t, err, database.ErrVoiceNotFound)

	copied, err = voices.Library.Copy(newTestVoice(newTestAudio(20)))
	require.NoError(t, err)
	voices.Library.space.minFree = math.MaxUint64
	_, err = voices.Copies.NextRequest(copied.Voice.Id)
	require.ErrorIs(t, err, ErrLowDiskSpace)
	_, err = voices.Library.Copy(newTestVoice(newTestAudio(30)))
	require.ErrorIs(t, err, ErrLowDiskSpace)
}

func TestLibrary_CopyRefuses(t *testing.T) {
	voices, _ := newTestVoices(t)
	own := newTestVoice(newTestAudio(10))
	own.UserId = me
	_, err := voices.Library.Copy(own)
	require.ErrorIs(t, err, ErrAlreadyOwn)
	for name, change := range map[string]func(v *domain.Voice){
		"id":       func(v *domain.Voice) { v.Id = "../" },
		"title":    func(v *domain.Voice) { v.Title = "\x00" },
		"owner":    func(v *domain.Voice) { v.UserId = "" },
		"audio":    func(v *domain.Voice) { v.AudioKey = strings.Repeat("Z", 64) },
		"size":     func(v *domain.Voice) { v.Size = audio.MaxSize + 1 },
		"duration": func(v *domain.Voice) { v.DurationMs = 0 },
	} {
		voice := newTestVoice(newTestAudio(10))
		change(&voice)
		_, err := voices.Library.Copy(voice)
		require.ErrorIs(t, err, ErrMalformedVoice, name)
	}
}

func TestUpdates_ComeOnlyFromFollowed(t *testing.T) {
	voices, _ := newTestVoices(t)
	voice := newTestVoice(newTestAudio(10))
	voice.CreatedAt = time.Now().Add(1000 * time.Hour)
	require.NoError(t, voices.Updates.Add("stranger", []domain.Voice{voice}))
	require.NoError(t, voices.Updates.Add(friend, []domain.Voice{voice, {Id: "../x"}}))

	updates, err := voices.Updates.List(nil, nil)
	require.NoError(t, err)
	require.Len(t, updates.Voices, 1)
	require.Equal(t, friend, updates.Voices[0].UserId)
	require.WithinDuration(t, time.Now(), updates.Voices[0].CreatedAt, time.Minute)
	require.False(t, updates.Voices[0].IsAdded)
}

func TestStatus(t *testing.T) {
	status := &Status{}
	voice := newTestVoice(newTestAudio(10))
	require.Error(t, status.Set(&domain.Voice{Id: "x"}))
	require.Nil(t, status.Get())

	require.NoError(t, status.Set(&voice))
	require.Equal(t, voice.Id, status.Get().Id)
	status.until = time.Now().Add(-time.Second)
	require.Nil(t, status.Get())
	require.NoError(t, status.Set(&voice))
	require.NoError(t, status.Set(nil))
	require.Nil(t, status.Get())
}

func TestForeignVoices_ResponsesAreChecked(t *testing.T) {
	voices, _ := newTestVoices(t)
	theirs := newTestVoice(newTestAudio(10))
	_, err := voices.Foreign.ReadVoice(friend, "other", marshal(t, theirs))
	require.ErrorIs(t, err, ErrWrongVoice)
	_, err = voices.Foreign.ReadVoice(friend, theirs.Id, marshal(t, event.ResponseError{Code: event.RateLimitErrorCode, Message: "x"}))
	require.ErrorIs(t, err, ErrNodeBusy)
	status, err := voices.Foreign.ReadStatus(friend, marshal(t, event.VoiceStatusResponse{Voice: &theirs}))
	require.NoError(t, err)
	require.Equal(t, theirs.Id, status.Voice.Id)
	status, err = voices.Foreign.ReadStatus(friend, marshal(t, event.VoiceStatusResponse{}))
	require.NoError(t, err)
	require.Equal(t, event.VoiceStatusResponse{UserId: friend}, status)
	_, err = voices.Foreign.ReadStatus(friend, marshal(t, event.VoiceStatusResponse{Voice: &domain.Voice{Id: "x"}}))
	require.ErrorIs(t, err, ErrMalformedVoice)
}
