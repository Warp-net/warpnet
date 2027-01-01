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
	voices.library.space.minFree = 0
	return voices, repo
}

func respondWith(t *testing.T, request AudioRequest, data []byte) []byte {
	t.Helper()
	chunk, err := readAudioChunk(data, request.Event.Offset)
	require.NoError(t, err)
	return marshal(t, chunk)
}

func TestOthersVoices_AreCheckedAndRemembered(t *testing.T) {
	voices, _ := newTestVoices(t)
	good := newTestVoice(newTestAudio(10))
	good.IsCopying, good.UserId = true, "liar"
	resp := marshal(t, event.VoicesResponse{Voices: []domain.Voice{good, {Id: "../x"}}, Total: 5, Cursor: "2"})
	page, err := voices.ReadVoicesPage(friend, nil, resp)
	require.NoError(t, err)
	require.Len(t, page.Voices, 1)
	require.Equal(t, friend, page.Voices[0].UserId)
	require.False(t, page.Voices[0].IsCopying || page.Voices[0].IsAdded)
	require.Equal(t, "2", page.Cursor)
	require.Equal(t, 5, page.Total)

	stored, err := voices.ListOthersVoices(friend, nil, nil)
	require.NoError(t, err)
	require.Len(t, stored.Voices, 1)

	last, broken := "2", "x"
	page, err = voices.ReadVoicesPage(friend, &last, marshal(t, event.VoicesResponse{Total: 2, Cursor: event.EndCursor}))
	require.NoError(t, err)
	require.Equal(t, event.EndCursor, page.Cursor)
	_, err = voices.ReadVoicesPage(friend, &broken, resp)
	require.Error(t, err)
}

func TestCopies_AudioComesInChunks(t *testing.T) {
	voices, _ := newTestVoices(t)
	data := newTestAudio(units.MiB)
	source := newTestVoice(data)
	copied, err := voices.Copy(source)
	require.NoError(t, err)
	require.False(t, copied.IsDuplicate)
	require.True(t, copied.Voice.IsCopying)
	require.Equal(t, []domain.Voice{copied.Voice}, voices.ListUnfinished([]domain.Voice{source, copied.Voice}))
	require.Equal(t, me, copied.Voice.UserId)
	require.Equal(t, friend, copied.Voice.SourceUserId)
	require.NotEqual(t, source.Id, copied.Voice.Id)
	seen, err := voices.ReadVoice(friend, source.Id, marshal(t, source))
	require.NoError(t, err)
	require.True(t, seen.IsCopying)
	_, err = voices.GetReadyVoice(copied.Voice.Id)
	require.ErrorIs(t, err, database.ErrVoiceNotFound)
	_, err = voices.ReadOwnAudio(source.AudioKey, 0)
	require.ErrorIs(t, err, database.ErrVoiceNotFound)
	_, err = voices.ReadAudio(source.AudioKey, 0)
	require.ErrorIs(t, err, ErrNotDownloaded)

	request, err := voices.NextCopyRequest(copied.Voice.Id)
	require.NoError(t, err)
	require.Equal(t, friend, request.NodeId)
	_, err = voices.NextCopyRequest(copied.Voice.Id)
	require.ErrorIs(t, err, ErrCopyBusy)
	voices.FailRequest(request, warpnet.ErrNodeIsOffline)
	_, err = voices.NextCopyRequest(copied.Voice.Id)
	require.ErrorIs(t, err, ErrOwnerOffline)
	waiting, err := voices.GetOwnVoice(copied.Voice.Id)
	require.NoError(t, err)
	require.True(t, waiting.IsWaiting)

	request, err = voices.NextCopyRequest(copied.Voice.Id)
	require.NoError(t, err)
	busy := event.ResponseError{Code: event.RateLimitErrorCode, Message: "slow down"}
	_, err = voices.AddResponse(request, marshal(t, busy))
	require.NoError(t, err)
	waiting, err = voices.GetOwnVoice(copied.Voice.Id)
	require.NoError(t, err)
	require.True(t, waiting.IsWaiting)
	_, err = voices.NextCopyRequest(copied.Voice.Id)
	require.ErrorIs(t, err, ErrNodeBusy)

	for isWhole := false; !isWhole; {
		request, err = voices.NextCopyRequest(copied.Voice.Id)
		require.NoError(t, err)
		isWhole, err = voices.AddResponse(request, respondWith(t, request, data))
		require.NoError(t, err)
		current, err := voices.GetOwnVoice(copied.Voice.Id)
		require.NoError(t, err)
		require.False(t, current.IsWaiting)
	}
	require.Zero(t, voices.active.Len())
	_, err = voices.NextCopyRequest(copied.Voice.Id)
	require.ErrorIs(t, err, ErrCopyReady)
	again, err := voices.Copy(source)
	require.NoError(t, err)
	require.True(t, again.IsDuplicate)
	require.Equal(t, copied.Voice.Id, again.Voice.Id)
	require.False(t, again.Voice.IsCopying)
	seen, err = voices.ReadVoice(friend, source.Id, marshal(t, source))
	require.NoError(t, err)
	require.True(t, seen.IsAdded)

	first, err := voices.ReadAudio(source.AudioKey, 0)
	require.NoError(t, err)
	rest, err := voices.ReadOwnAudio(source.AudioKey, int64(len(first.Data)))
	require.NoError(t, err)
	require.Equal(t, data, append(bytes.Clone(first.Data), rest.Data...))
	_, err = voices.ReadAudio(source.AudioKey, units.MiB)
	require.ErrorIs(t, err, ErrBadOffset)
}

func TestCopies_StopWhenTheVoiceIsDeletedOrTheDiskIsFull(t *testing.T) {
	voices, repo := newTestVoices(t)
	data := newTestAudio(10)
	copied, err := voices.Copy(newTestVoice(data))
	require.NoError(t, err)
	request, err := voices.NextCopyRequest(copied.Voice.Id)
	require.NoError(t, err)
	require.NoError(t, repo.DeleteVoice(me, copied.Voice.Id))
	_, err = voices.AddResponse(request, respondWith(t, request, data))
	require.NoError(t, err)
	_, err = repo.GetAudio(copied.Voice.AudioKey)
	require.ErrorIs(t, err, database.ErrAudioNotFound)
	_, err = voices.NextCopyRequest(copied.Voice.Id)
	require.ErrorIs(t, err, database.ErrVoiceNotFound)

	copied, err = voices.Copy(newTestVoice(newTestAudio(20)))
	require.NoError(t, err)
	voices.library.space.minFree = math.MaxUint64
	_, err = voices.NextCopyRequest(copied.Voice.Id)
	require.ErrorIs(t, err, ErrLowDiskSpace)
	_, err = voices.Copy(newTestVoice(newTestAudio(30)))
	require.ErrorIs(t, err, ErrLowDiskSpace)
}

func TestLibrary_CopyRefuses(t *testing.T) {
	voices, _ := newTestVoices(t)
	own := newTestVoice(newTestAudio(10))
	own.UserId = me
	_, err := voices.Copy(own)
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
		_, err := voices.Copy(voice)
		require.ErrorIs(t, err, domain.ErrMalformedVoice, name)
	}
}

func TestUpdates_ComeOnlyFromFollowed(t *testing.T) {
	voices, _ := newTestVoices(t)
	voice := newTestVoice(newTestAudio(10))
	voice.CreatedAt = time.Now().Add(1000 * time.Hour)
	require.NoError(t, voices.AddVoiceUpdates("stranger", []domain.Voice{voice}))
	require.NoError(t, voices.AddVoiceUpdates(friend, []domain.Voice{voice, {Id: "../x"}}))

	updates, err := voices.ListVoiceUpdates(nil, nil)
	require.NoError(t, err)
	require.Len(t, updates.Voices, 1)
	require.Equal(t, friend, updates.Voices[0].UserId)
	require.WithinDuration(t, time.Now(), updates.Voices[0].CreatedAt, time.Minute)
	require.False(t, updates.Voices[0].IsAdded)
}

func TestStatus(t *testing.T) {
	own := &status{}
	voice := newTestVoice(newTestAudio(10))
	require.Error(t, own.SetStatus(&domain.Voice{Id: "x"}))
	require.Nil(t, own.GetStatus())

	require.NoError(t, own.SetStatus(&voice))
	require.Equal(t, voice.Id, own.GetStatus().Id)
	own.until = time.Now().Add(-time.Second)
	require.Nil(t, own.GetStatus())
	require.NoError(t, own.SetStatus(&voice))
	require.NoError(t, own.SetStatus(nil))
	require.Nil(t, own.GetStatus())
}

func TestOthersVoices_ResponsesAreChecked(t *testing.T) {
	voices, _ := newTestVoices(t)
	theirs := newTestVoice(newTestAudio(10))
	_, err := voices.ReadVoice(friend, "other", marshal(t, theirs))
	require.ErrorIs(t, err, ErrWrongVoice)
	_, err = voices.ReadVoice(friend, theirs.Id, marshal(t, event.ResponseError{Code: event.RateLimitErrorCode, Message: "x"}))
	require.ErrorIs(t, err, ErrNodeBusy)
	status, err := voices.ReadStatus(friend, marshal(t, event.VoiceStatusResponse{Voice: &theirs}))
	require.NoError(t, err)
	require.Equal(t, theirs.Id, status.Voice.Id)
	status, err = voices.ReadStatus(friend, marshal(t, event.VoiceStatusResponse{}))
	require.NoError(t, err)
	require.Equal(t, event.VoiceStatusResponse{UserId: friend}, status)
	_, err = voices.ReadStatus(friend, marshal(t, event.VoiceStatusResponse{Voice: &domain.Voice{Id: "x"}}))
	require.ErrorIs(t, err, domain.ErrMalformedVoice)
}
