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

func marshal(t *testing.T, answer any) []byte {
	t.Helper()
	bt, err := json.Marshal(answer)
	require.NoError(t, err)
	return bt
}

// downloadWith takes what is left of the audio from the node of the friend.
func downloadWith(t *testing.T, l *Library, audioKey string, data []byte) (isCopied bool) {
	t.Helper()
	for offset := int64(0); offset < int64(len(data)); {
		nodeId, request, err := l.ChooseSource(friend, audioKey)
		require.NoError(t, err)
		chunk, err := readAudioChunk(data, request.Offset)
		require.NoError(t, err)
		isCopied, err = l.AddChunk(nodeId, request, marshal(t, chunk))
		require.NoError(t, err)
		offset = request.Offset + int64(len(chunk.Data))
	}
	return isCopied
}

// failToGive makes the only node go away, so the copy has to wait.
func failToGive(t *testing.T, l *Library, repo *database.VoiceRepo, copied domain.Voice, nodeId string) {
	t.Helper()
	l.SkipSource(nodeId, copied.AudioKey, warpnet.ErrNodeIsOffline)
	_, _, isNeeded := l.ChooseCopySource(copied.Id)
	require.False(t, isNeeded)
	waiting, err := repo.GetVoice(me, copied.Id)
	require.NoError(t, err)
	require.True(t, waiting.IsWaiting)
}

func newLibrary(t *testing.T) (*Library, *database.VoiceRepo) {
	t.Helper()
	db, err := local_store.New(t.TempDir(), local_store.DefaultOptions())
	require.NoError(t, err)
	t.Cleanup(db.Close)
	require.NoError(t, database.NewAuthRepo(db, "test").Authenticate("test", "test"))
	repo := database.NewVoiceRepo(db)
	l := NewLibrary(me, repo, holders{}, onlyFriend{}, nil, nil, db.Path())
	l.minFree = 0
	return l, repo
}

func TestLibrary_ForeignVoicesAreCheckedAndRemembered(t *testing.T) {
	l, _ := newLibrary(t)
	good := newTestVoice(newTestAudio(10))
	good.IsCopying, good.UserId = true, "liar"
	answer := marshal(t, event.VoicesResponse{Voices: []domain.Voice{good, {Id: "../x"}}, Total: 5, Cursor: "2"})
	page, err := l.KeepForeignVoices(friend, nil, answer)
	require.NoError(t, err)
	require.Len(t, page.Voices, 1)
	require.Equal(t, friend, page.Voices[0].UserId)
	require.False(t, page.Voices[0].IsCopying || page.Voices[0].IsAdded)
	require.Equal(t, "2", page.Cursor)
	require.Equal(t, 5, page.Total)

	stored, err := l.ListVoices(friend, nil, nil)
	require.NoError(t, err)
	require.Len(t, stored.Voices, 1)

	last, broken := "2", "x"
	page, err = l.KeepForeignVoices(friend, &last, marshal(t, event.VoicesResponse{Total: 2, Cursor: event.EndCursor}))
	require.NoError(t, err)
	require.Equal(t, event.EndCursor, page.Cursor)
	_, err = l.KeepForeignVoices(friend, &broken, answer)
	require.Error(t, err)
}

func TestLibrary_Copy(t *testing.T) {
	l, repo := newLibrary(t)
	data := newTestAudio(units.MiB)
	source := newTestVoice(data)
	copied, isDuplicate, err := l.Copy(source)
	require.NoError(t, err)
	require.False(t, isDuplicate)
	require.True(t, copied.IsCopying)
	require.Equal(t, me, copied.UserId)
	require.Equal(t, friend, copied.SourceUserId)
	require.NotEqual(t, source.Id, copied.Id)
	checked, err := l.ReadForeignVoice(friend, source.Id, marshal(t, source))
	require.NoError(t, err)
	require.True(t, checked.IsCopying)

	_, err = l.GetReadyVoice(copied.Id)
	require.ErrorIs(t, err, database.ErrVoiceNotFound)
	_, err = l.GetStoredAudio(copied.AudioKey, 0)
	require.ErrorIs(t, err, database.ErrVoiceNotFound)
	_, isReady, err := l.ReadAudio(copied.AudioKey, 0)
	require.NoError(t, err)
	require.False(t, isReady)

	nodeId, _, isNeeded := l.ChooseCopySource(copied.Id)
	require.True(t, isNeeded)
	require.Equal(t, friend, nodeId)
	_, _, isNeeded = l.ChooseCopySource(copied.Id)
	require.False(t, isNeeded) // it is on its way already
	failToGive(t, l, repo, copied, nodeId)
	l.minFree = math.MaxUint64
	_, _, isNeeded = l.ChooseCopySource(copied.Id)
	require.False(t, isNeeded)
	_, _, err = l.Copy(newTestVoice(newTestAudio(20)))
	require.ErrorIs(t, err, ErrLowDiskSpace)

	require.True(t, downloadWith(t, l, source.AudioKey, data))
	require.Zero(t, l.active.Len())
	_, _, isNeeded = l.ChooseCopySource(copied.Id)
	require.False(t, isNeeded)
	ready, err := l.GetReadyVoice(copied.Id)
	require.NoError(t, err)
	require.Equal(t, copied.Id, ready.Id)
	again, isDuplicate, err := l.Copy(source)
	require.NoError(t, err)
	require.True(t, isDuplicate)
	require.Equal(t, copied.Id, again.Id)
	require.False(t, again.IsCopying)
	checked, err = l.ReadForeignVoice(friend, source.Id, marshal(t, source))
	require.NoError(t, err)
	require.True(t, checked.IsAdded)

	first, err := l.GetStoredAudio(copied.AudioKey, 0)
	require.NoError(t, err)
	rest, err := l.GetStoredAudio(copied.AudioKey, int64(len(first.Data)))
	require.NoError(t, err)
	require.Equal(t, data, append(bytes.Clone(first.Data), rest.Data...))
	_, err = l.GetStoredAudio(copied.AudioKey, units.MiB)
	require.ErrorIs(t, err, ErrBadOffset)
}

func TestLibrary_CopyRefuses(t *testing.T) {
	l, _ := newLibrary(t)
	own := newTestVoice(newTestAudio(10))
	own.UserId = me
	_, _, err := l.Copy(own)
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
		_, _, err := l.Copy(voice)
		require.ErrorIs(t, err, ErrMalformedVoice, name)
	}
}

func TestLibrary_UpdatesComeOnlyFromFollowed(t *testing.T) {
	l, _ := newLibrary(t)
	voice := newTestVoice(newTestAudio(10))
	voice.CreatedAt = time.Now().Add(1000 * time.Hour)
	require.NoError(t, l.AddUpdate("stranger", []domain.Voice{voice}))
	require.NoError(t, l.AddUpdate(friend, []domain.Voice{voice, {Id: "../x"}}))

	updates, err := l.ListUpdates(nil, nil)
	require.NoError(t, err)
	require.Len(t, updates.Voices, 1)
	require.Equal(t, friend, updates.Voices[0].UserId)
	require.WithinDuration(t, time.Now(), updates.Voices[0].CreatedAt, time.Minute)
	require.False(t, updates.Voices[0].IsAdded)
}

func TestLibrary_Status(t *testing.T) {
	l, _ := newLibrary(t)
	voice := newTestVoice(newTestAudio(10))
	require.Error(t, l.SetStatus(&domain.Voice{Id: "x"}))
	require.Nil(t, l.GetOwnStatus())

	require.NoError(t, l.SetStatus(&voice))
	require.Equal(t, voice.Id, l.GetOwnStatus().Id)
	l.ownStatusUntil = time.Now().Add(-time.Second)
	require.Nil(t, l.GetOwnStatus())
	require.NoError(t, l.SetStatus(&voice))
	require.NoError(t, l.SetStatus(nil))
	require.Nil(t, l.GetOwnStatus())
}

func TestLibrary_CopyIsNotWaitingWhileTheNodesAnswer(t *testing.T) {
	l, repo := newLibrary(t)
	data := newTestAudio(units.MiB)
	copied, _, err := l.Copy(newTestVoice(data))
	require.NoError(t, err)
	failToGive(t, l, repo, copied, friend)
	first, err := readAudioChunk(data, 0)
	require.NoError(t, err)
	request := event.GetVoiceAudioEvent{AudioKey: copied.AudioKey}
	busy := event.ResponseError{Code: event.RateLimitErrorCode, Message: "slow down"}
	_, err = l.AddChunk(friend, request, marshal(t, busy))
	require.NoError(t, err)
	waiting, err := repo.GetVoice(me, copied.Id)
	require.NoError(t, err)
	require.True(t, waiting.IsWaiting)
	isCopied, err := l.AddChunk(friend, request, marshal(t, first))
	require.NoError(t, err)
	require.False(t, isCopied)
	current, err := repo.GetVoice(me, copied.Id)
	require.NoError(t, err)
	require.False(t, current.IsWaiting)

	require.NoError(t, repo.DeleteVoice(me, copied.Id))
	require.False(t, downloadWith(t, l, copied.AudioKey, data))
	_, _, isNeeded := l.ChooseCopySource(copied.Id)
	require.False(t, isNeeded)
	_, err = repo.GetAudio(copied.AudioKey)
	require.ErrorIs(t, err, database.ErrAudioNotFound)
}

func TestLibrary_ForeignAnswersAreChecked(t *testing.T) {
	l, _ := newLibrary(t)
	theirs := newTestVoice(newTestAudio(10))
	_, err := l.ReadForeignVoice(friend, "other", marshal(t, theirs))
	require.ErrorIs(t, err, ErrWrongVoice)
	_, err = l.ReadForeignVoice(friend, theirs.Id, marshal(t, event.ResponseError{Code: event.RateLimitErrorCode, Message: "x"}))
	require.ErrorIs(t, err, ErrNodeBusy)
	status, err := l.ReadForeignStatus(friend, marshal(t, event.VoiceStatusResponse{Voice: &theirs}))
	require.NoError(t, err)
	require.Equal(t, theirs.Id, status.Voice.Id)
	status, err = l.ReadForeignStatus(friend, marshal(t, event.VoiceStatusResponse{}))
	require.NoError(t, err)
	require.Equal(t, event.VoiceStatusResponse{UserId: friend}, status)
	_, err = l.ReadForeignStatus(friend, marshal(t, event.VoiceStatusResponse{Voice: &domain.Voice{Id: "x"}}))
	require.ErrorIs(t, err, ErrMalformedVoice)
}
