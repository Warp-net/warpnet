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
	_, err := repo.AddVoice(voice, []byte("sound"))
	require.NoError(t, err)
}

func listVoiceIds(t *testing.T, repo *VoiceRepo) (ids []string) {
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
	}, listVoiceIds(t, repo))

	require.NoError(t, repo.MoveVoice(voiceOwner, "anna-tale-2", "anna-tale-1"))
	require.Equal(t, []string{"anna-letter", "anna-tale-2", "anna-tale-1"}, listVoiceIds(t, repo)[:3])
	require.NoError(t, repo.MoveVoice(voiceOwner, "anna-tale-2", ""))
	require.Equal(t, []string{"anna-letter", "anna-tale-1", "anna-tale-2"}, listVoiceIds(t, repo)[:3])

	require.ErrorIs(t, repo.MoveVoice(voiceOwner, "x", "nobody"), ErrVoiceNotFound)
	require.ErrorIs(t, repo.MoveVoice(voiceOwner, "nobody", "x"), ErrVoiceNotFound)
}

func TestVoiceRepo_Pages(t *testing.T) {
	repo := newVoiceRepo(t)
	for i := range 7 {
		addVoice(t, repo, domain.Voice{Id: fmt.Sprintf("v%d", i), AudioKey: fmt.Sprintf("audio-%d", i)})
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

func TestVoiceRepo_AudioIsDeletedWithItsVoice(t *testing.T) {
	repo := newVoiceRepo(t)
	addVoice(t, repo, domain.Voice{Id: "a", AudioKey: "one"})
	addVoice(t, repo, domain.Voice{Id: "b", AudioKey: "two"})

	require.NoError(t, repo.DeleteVoice(voiceOwner, "a"))
	_, err := repo.GetAudio("one")
	require.ErrorIs(t, err, ErrAudioNotFound)
	_, err = repo.FindVoiceByAudio(voiceOwner, "one")
	require.ErrorIs(t, err, ErrVoiceNotFound)

	audio, err := repo.GetAudio("two")
	require.NoError(t, err)
	require.Equal(t, "sound", string(audio))
	found, err := repo.FindVoiceByAudio(voiceOwner, "two")
	require.NoError(t, err)
	require.Equal(t, "b", found.Id)
	require.Equal(t, []string{"b"}, listVoiceIds(t, repo))
	require.ErrorIs(t, repo.DeleteVoice(voiceOwner, "a"), ErrVoiceNotFound)
}

func TestVoiceRepo_Edit(t *testing.T) {
	repo := newVoiceRepo(t)
	addVoice(t, repo, domain.Voice{Id: "a", Title: "old"})
	edited, err := repo.EditVoice(domain.Voice{Id: "a", UserId: voiceOwner, Title: "new", AudioKey: "ignored"})
	require.NoError(t, err)
	require.Equal(t, "audio-a", edited.AudioKey)
	voice, err := repo.GetVoice(voiceOwner, "a")
	require.NoError(t, err)
	require.Equal(t, "new", voice.Title)
	_, err = repo.EditVoice(domain.Voice{Id: "x", UserId: voiceOwner})
	require.ErrorIs(t, err, ErrVoiceNotFound)
	_, err = repo.AddVoice(domain.Voice{Id: "x"}, nil)
	require.Error(t, err)
	voice, err = repo.AddVoice(domain.Voice{UserId: voiceOwner, AudioKey: "k"}, []byte("x"))
	require.NoError(t, err)
	require.NotEmpty(t, voice.Id)
}

func TestVoiceRepo_Copying(t *testing.T) {
	repo := newVoiceRepo(t)
	addVoice(t, repo, domain.Voice{Id: "own"})
	voice, err := repo.AddVoice(domain.Voice{Id: "copy", UserId: voiceOwner, AudioKey: "foreign"}, nil)
	require.NoError(t, err)
	require.True(t, voice.IsCopying)
	require.NoError(t, repo.SetWaiting(voiceOwner, "copy", true))
	queue, err := repo.ListCopying(voiceOwner)
	require.NoError(t, err)
	require.Len(t, queue, 1)
	require.True(t, queue[0].IsWaiting)
	_, total, _, err := repo.ListReadyVoices(voiceOwner, nil, nil)
	require.NoError(t, err)
	require.Equal(t, 1, total)

	_, err = repo.FinishCopying(voiceOwner, "copy", nil)
	require.ErrorIs(t, err, ErrAudioNotFound)
	voice, err = repo.FinishCopying(voiceOwner, "copy", []byte("one"))
	require.NoError(t, err)
	require.False(t, voice.IsCopying || voice.IsWaiting)
	queue, err = repo.ListCopying(voiceOwner)
	require.NoError(t, err)
	require.Empty(t, queue)
	_, err = repo.FinishCopying(voiceOwner, "x", []byte("one"))
	require.ErrorIs(t, err, ErrVoiceNotFound)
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
	require.Empty(t, listVoiceIds(t, repo))
	owners, err := repo.ListVoiceOwners("a")
	require.NoError(t, err)
	require.Equal(t, []string{"friend", "source"}, owners)
	_, err = repo.FindVoiceByAudio(voiceOwner, "a")
	require.ErrorIs(t, err, ErrVoiceNotFound)
}

func TestVoiceRepo_NodeAudioTags(t *testing.T) {
	repo := newVoiceRepo(t)
	require.Error(t, repo.SetNodeAudioTags("", []byte("x"), time.Hour))
	for _, nodeId := range []string{"c", "a", "b"} {
		require.NoError(t, repo.SetNodeAudioTags(nodeId, []byte("tags of "+nodeId), time.Hour))
	}
	limit, cursor := uint64(2), ""
	first, next, err := repo.ListNodeAudioTags(&limit, &cursor)
	require.NoError(t, err)
	require.Equal(t, [][]byte{[]byte("tags of a"), []byte("tags of b")}, first)
	rest, next, err := repo.ListNodeAudioTags(&limit, &next)
	require.NoError(t, err)
	require.Equal(t, [][]byte{[]byte("tags of c")}, rest)
	require.Equal(t, local_store.EndCursor, next)

	require.NoError(t, repo.DeleteNodeAudioTags("b"))
	_, err = repo.GetNodeAudioTags("b")
	require.True(t, local_store.IsNotFoundError(err))
	signed, err := repo.GetNodeAudioTags("c")
	require.NoError(t, err)
	require.Equal(t, "tags of c", string(signed))
}

func TestVoiceRepo_Updates(t *testing.T) {
	repo := newVoiceRepo(t)
	now := time.Now()
	require.Error(t, repo.AddUpdates("", nil))
	require.NoError(t, repo.AddUpdates("anna", []domain.Voice{{Id: "a1", UserId: "anna", Title: "old", CreatedAt: now}}))
	require.NoError(t, repo.AddUpdates("anna", []domain.Voice{{Id: "a1", UserId: "anna", Title: "new", CreatedAt: now.Add(time.Minute)}}))
	require.NoError(t, repo.AddUpdates("boris", []domain.Voice{{Id: "b1", UserId: "boris", CreatedAt: now.Add(time.Hour)}}))

	voices, total, _, err := repo.ListUpdates(func(string) bool { return true }, nil, nil)
	require.NoError(t, err)
	require.Equal(t, 2, total)
	require.Equal(t, "b1", voices[0].Id)
	require.Equal(t, "new", voices[1].Title)
	voices, _, _, err = repo.ListUpdates(func(authorId string) bool { return authorId == "anna" }, nil, nil)
	require.NoError(t, err)
	require.Len(t, voices, 1)
}

func TestVoiceRepo_KnownVoices(t *testing.T) {
	repo := newVoiceRepo(t)
	_, err := repo.AddVoice(domain.Voice{Id: "m1", UserId: "me", Title: "Mine", AudioKey: "1"}, []byte("x"))
	require.NoError(t, err)
	require.NoError(t, repo.SetForeignVoices("friend", 0, []domain.Voice{{Id: "f1", UserId: "friend", Title: "Hers", AudioKey: "2"}}))
	require.NoError(t, repo.AddUpdates("friend", []domain.Voice{{Id: "f1", UserId: "friend", Title: "Hers", AudioKey: "2"}}))

	voices, err := repo.ListKnownVoices()
	require.NoError(t, err)
	require.Len(t, voices, 2)
	titles := map[string]string{}
	for _, voice := range voices {
		titles[voice.Title] = voice.UserId
	}
	require.Equal(t, map[string]string{"Mine": "me", "Hers": "friend"}, titles)
}
