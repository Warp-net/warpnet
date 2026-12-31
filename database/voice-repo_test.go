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
package database

import (
	"fmt"
	"testing"
	"time"

	"github.com/Warp-net/warpnet/database/local-store"
	"github.com/Warp-net/warpnet/domain"
	"github.com/stretchr/testify/require"
)

const voiceOwner = "owner"

func newVoiceRepo(t *testing.T) *VoiceRepo {
	t.Helper()
	db, err := local_store.New(t.TempDir(), local_store.DefaultOptions())
	require.NoError(t, err)
	t.Cleanup(db.Close)
	require.NoError(t, NewAuthRepo(db, "test").Authenticate("test", "test"))
	return NewVoiceRepo(db)
}

func addVoice(t *testing.T, repo *VoiceRepo, voice domain.Voice) {
	t.Helper()
	voice.UserId = voiceOwner
	if voice.AudioKey == "" {
		voice.AudioKey = "audio-" + voice.Id
	}
	require.NoError(t, repo.AddAudio(voice.AudioKey, []byte("sound")))
	_, err := repo.AddVoice(voice)
	require.NoError(t, err)
}

func voiceIds(t *testing.T, repo *VoiceRepo) (ids []string) {
	t.Helper()
	voices, _, _, err := repo.ListVoices(voiceOwner, nil, nil)
	require.NoError(t, err)
	for _, v := range voices {
		ids = append(ids, v.Id)
	}
	return ids
}

func TestVoiceRepo_GroupsBySpeakerThenAlbumThenManualOrder(t *testing.T) {
	repo := newVoiceRepo(t)
	for _, v := range []domain.Voice{
		{Id: "nobody"},
		{Id: "boris-tale", Speaker: "Борис", Album: "Сказки"},
		{Id: "anna-loose", Speaker: "анна"},
		{Id: "anna-tale-1", Speaker: "Анна", Album: "Сказки"},
		{Id: "anna-letter", Speaker: "Анна", Album: "Письма"},
		{Id: "anna-tale-2", Speaker: "АННА", Album: "сказки"},
		{Id: "zhanna", Speaker: "Жанна"},
		{Id: "elena", Speaker: "Ёлена"},
	} {
		addVoice(t, repo, v)
	}
	require.Equal(t, []string{
		"anna-letter", "anna-tale-1", "anna-tale-2", "anna-loose", "boris-tale", "elena", "zhanna", "nobody",
	}, voiceIds(t, repo))

	require.NoError(t, repo.MoveVoice(voiceOwner, "anna-tale-2", "anna-tale-1"))
	require.Equal(t, []string{"anna-letter", "anna-tale-2", "anna-tale-1"}, voiceIds(t, repo)[:3])
	require.NoError(t, repo.MoveVoice(voiceOwner, "anna-tale-2", ""))
	require.Equal(t, []string{"anna-letter", "anna-tale-1", "anna-tale-2"}, voiceIds(t, repo)[:3])

	require.ErrorIs(t, repo.MoveVoice(voiceOwner, "x", "nobody"), ErrVoiceNotFound)
	require.ErrorIs(t, repo.MoveVoice(voiceOwner, "nobody", "x"), ErrVoiceNotFound)
}

func TestVoiceRepo_Pages(t *testing.T) {
	repo := newVoiceRepo(t)
	for i := range 7 {
		addVoice(t, repo, domain.Voice{Id: fmt.Sprintf("v%d", i), AudioKey: "same"})
	}
	limit, cursor := uint64(3), ""
	var got []string
	for range 5 {
		voices, total, next, err := repo.ListVoices(voiceOwner, &limit, &cursor)
		require.NoError(t, err)
		require.Equal(t, 7, total)
		for _, v := range voices {
			got = append(got, v.Id)
		}
		if cursor = next; next == local_store.EndCursor {
			break
		}
	}
	require.Equal(t, []string{"v0", "v1", "v2", "v3", "v4", "v5", "v6"}, got)

	cursor = "-5"
	_, _, _, err := repo.ListVoices(voiceOwner, &limit, &cursor)
	require.Error(t, err)
	voices, total, next, err := repo.ListVoices("nobody", nil, nil)
	require.NoError(t, err)
	require.Empty(t, voices)
	require.Zero(t, total)
	require.Equal(t, local_store.EndCursor, next)
}

func TestVoiceRepo_SoundLivesWhileAVoiceUsesIt(t *testing.T) {
	repo := newVoiceRepo(t)
	addVoice(t, repo, domain.Voice{Id: "a", AudioKey: "shared"})
	addVoice(t, repo, domain.Voice{Id: "b", AudioKey: "shared"})

	require.NoError(t, repo.DeleteVoice(voiceOwner, "a"))
	sound, err := repo.GetAudio("shared")
	require.NoError(t, err)
	require.Equal(t, "sound", string(sound))
	found, err := repo.FindVoiceByAudio(voiceOwner, "shared")
	require.NoError(t, err)
	require.Equal(t, "b", found.Id)

	require.NoError(t, repo.DeleteVoice(voiceOwner, "b"))
	_, err = repo.GetAudio("shared")
	require.ErrorIs(t, err, ErrAudioNotFound)
	_, err = repo.FindVoiceByAudio(voiceOwner, "shared")
	require.ErrorIs(t, err, ErrVoiceNotFound)
	require.Empty(t, voiceIds(t, repo))
	require.ErrorIs(t, repo.DeleteVoice(voiceOwner, "b"), ErrVoiceNotFound)
}

func TestVoiceRepo_Update(t *testing.T) {
	repo := newVoiceRepo(t)
	addVoice(t, repo, domain.Voice{Id: "a", Title: "old"})
	_, err := repo.UpdateVoice(voiceOwner, "a", func(v *domain.Voice) { v.Title = "new" })
	require.NoError(t, err)
	voice, err := repo.GetVoice(voiceOwner, "a")
	require.NoError(t, err)
	require.Equal(t, "new", voice.Title)
	_, err = repo.UpdateVoice(voiceOwner, "x", func(v *domain.Voice) {})
	require.ErrorIs(t, err, ErrVoiceNotFound)
	_, err = repo.AddVoice(domain.Voice{Id: "x"})
	require.Error(t, err)
	require.Error(t, repo.AddAudio("", nil))
}

func TestVoiceRepo_Copying(t *testing.T) {
	repo := newVoiceRepo(t)
	addVoice(t, repo, domain.Voice{Id: "own"})
	voice, err := repo.AddVoice(domain.Voice{Id: "copy", UserId: voiceOwner, AudioKey: "foreign"})
	require.NoError(t, err)
	require.True(t, voice.IsCopying)
	queue, err := repo.ListCopying(voiceOwner)
	require.NoError(t, err)
	require.Len(t, queue, 1)
	_, total, _, err := repo.ListReadyVoices(voiceOwner, nil, nil)
	require.NoError(t, err)
	require.Equal(t, 1, total)

	require.ErrorIs(t, repo.FinishCopying(voiceOwner, "copy"), ErrAudioNotFound)
	require.NoError(t, repo.AddAudio("foreign", []byte("one")))
	require.NoError(t, repo.FinishCopying(voiceOwner, "copy"))
	queue, err = repo.ListCopying(voiceOwner)
	require.NoError(t, err)
	require.Empty(t, queue)
	require.ErrorIs(t, repo.FinishCopying(voiceOwner, "x"), ErrVoiceNotFound)

	_, err = repo.AddVoice(domain.Voice{Id: "half", UserId: voiceOwner, AudioKey: "nothing"})
	require.NoError(t, err)
	require.NoError(t, repo.DeleteVoice(voiceOwner, "half"))
	queue, err = repo.ListCopying(voiceOwner)
	require.NoError(t, err)
	require.Empty(t, queue)
}

func TestVoiceRepo_CleanCachedSounds(t *testing.T) {
	repo := newVoiceRepo(t)
	addVoice(t, repo, domain.Voice{Id: "own"})
	for _, key := range []string{"old", "middle", "new"} {
		require.NoError(t, repo.AddAudio(key, []byte("12345")))
	}
	require.NoError(t, repo.MarkPlayed("old"))
	require.NoError(t, repo.CleanCachedAudio(10, time.Hour))
	_, err := repo.GetAudio("middle")
	require.ErrorIs(t, err, ErrAudioNotFound)
	for _, key := range []string{"old", "new", "audio-own"} {
		_, err := repo.GetAudio(key)
		require.NoError(t, err)
	}
	require.NoError(t, repo.CleanCachedAudio(100, 0))
	_, err = repo.GetAudio("old")
	require.ErrorIs(t, err, ErrAudioNotFound)
	_, err = repo.GetAudio("audio-own")
	require.NoError(t, err)
	require.ErrorIs(t, repo.MarkPlayed("old"), ErrAudioNotFound)
}

func TestVoiceRepo_ForeignVoicesAndOwners(t *testing.T) {
	repo := newVoiceRepo(t)
	page := func(ids ...string) (voices []domain.Voice) {
		for _, id := range ids {
			voices = append(voices, domain.Voice{Id: id, UserId: "friend", AudioKey: id, SourceUserId: "source"})
		}
		return voices
	}
	stored := func() (ids []string) {
		voices, _, _, err := repo.ListVoices("friend", nil, nil)
		require.NoError(t, err)
		for _, v := range voices {
			ids = append(ids, v.Id)
		}
		return ids
	}
	require.NoError(t, repo.SetForeignVoices("friend", 0, page("a", "b")))
	require.NoError(t, repo.SetForeignVoices("friend", 2, page("c")))
	require.Equal(t, []string{"a", "b", "c"}, stored())
	require.NoError(t, repo.SetForeignVoices("friend", 0, page("d", "a")))
	require.Equal(t, []string{"d", "a"}, stored())
	require.Empty(t, voiceIds(t, repo))
	owners, err := repo.ListVoiceOwners("a")
	require.NoError(t, err)
	require.Equal(t, []string{"friend", "source"}, owners)
	_, err = repo.FindVoiceByAudio(voiceOwner, "a")
	require.ErrorIs(t, err, ErrVoiceNotFound)
}

func TestVoiceRepo_Digests(t *testing.T) {
	repo := newVoiceRepo(t)
	require.Error(t, repo.SetAudioTags("", []byte("x"), time.Hour))
	for _, nodeId := range []string{"c", "a", "b"} {
		require.NoError(t, repo.SetAudioTags(nodeId, []byte(nodeId+"-digest"), time.Hour))
	}

	first, next, err := repo.ListAudioTags("", 10)
	require.NoError(t, err)
	require.Equal(t, [][]byte{[]byte("a-digest"), []byte("b-digest")}, first)
	require.Equal(t, "b", next)
	rest, next, err := repo.ListAudioTags(next, 10)
	require.NoError(t, err)
	require.Equal(t, [][]byte{[]byte("c-digest")}, rest)
	require.Equal(t, local_store.EndCursor, next)

	wanted, _, err := repo.ListAudioTagsByNodes([]string{"b", "gone"}, "", 100)
	require.NoError(t, err)
	require.Equal(t, [][]byte{[]byte("b-digest")}, wanted)

	require.NoError(t, repo.DeleteAudioTags("b"))
	left, _, err := repo.ListAudioTags("", 100)
	require.NoError(t, err)
	require.Len(t, left, 2)
}

func TestVoiceRepo_KnownVoices(t *testing.T) {
	repo := newVoiceRepo(t)
	_, err := repo.AddVoice(domain.Voice{Id: "m1", UserId: "me", Title: "Mine", AudioKey: "1"})
	require.NoError(t, err)
	require.NoError(t, repo.SetForeignVoices("friend", 0, []domain.Voice{{Id: "f1", UserId: "friend", Title: "Hers", AudioKey: "2"}}))

	voices, err := repo.ListKnownVoices()
	require.NoError(t, err)
	titles := map[string]string{}
	for _, voice := range voices {
		titles[voice.Title] = voice.UserId
	}
	require.Equal(t, map[string]string{"Mine": "me", "Hers": "friend"}, titles)
}
