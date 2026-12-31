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
package handler

import (
	"bytes"
	"testing"

	"github.com/Warp-net/warpnet/core/audio"
	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/voicenote"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/database/local-store"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/docker/go-units"
	"github.com/stretchr/testify/require"
	"golang.org/x/text/encoding/charmap"
)

type voiceOwner string

func (o voiceOwner) GetOwner() domain.Owner { return domain.Owner{UserId: string(o)} }

func plentyOfSpace() (uint64, error) { return 100 * units.GiB, nil }

type voiceNode struct{ mediaStreamerDouble }

func (voiceNode) NodeInfo() warpnet.NodeInfo {
	return warpnet.NodeInfo{ID: warpnet.FromStringToPeerID(selfNodeID), OwnerId: "me"}
}

type voiceStreamer struct{ mediaStreamerDouble }

func (*voiceStreamer) IsRouteUnknown(string, stream.WarpRoute) bool { return false }

type noFollows struct{}

func (noFollows) IsFollowing(_, _ string) bool { return false }

func (noFollows) PublishUpdateToFollowers(_, _ string, _ []byte) error { return nil }

type noHolders struct{}

func (noHolders) Holders(string) []string { return nil }

type noUsers struct{}

func (noUsers) Get(string) (domain.User, error) { return domain.User{}, database.ErrUserNotFound }

func ownStream() warpnet.WarpStream { return streamFrom(warpnet.FromStringToPeerID(selfNodeID)) }

func strangerStream() warpnet.WarpStream { return streamFrom(warpnet.FromStringToPeerID(remoteNodeID)) }

func newVoiceLibrary(repo *database.VoiceRepo, space voicenote.FreeSpaceFunc) *voicenote.Library {
	return voicenote.NewLibrary("me", selfNodeID, repo, noUsers{}, noFollows{}, &voiceStreamer{}, noFollows{}, space, noHolders{})
}

func newVoiceTestRepo(t *testing.T) *database.VoiceRepo {
	t.Helper()
	db, err := local_store.New(t.TempDir(), local_store.DefaultOptions())
	require.NoError(t, err)
	t.Cleanup(db.Close)
	require.NoError(t, database.NewAuthRepo(db, "test").Authenticate("test", "test"))
	return database.NewVoiceRepo(db)
}

func testMP3(frames int, fill byte) []byte {
	frame := bytes.Repeat([]byte{fill}, 417)
	copy(frame, []byte{0xFF, 0xFB, 0x90, 0x00})
	return bytes.Repeat(frame, frames)
}

func withTags(t *testing.T, data []byte, title, artist string) []byte {
	t.Helper()
	tag := make([]byte, 128)
	copy(tag, "TAG")
	for from, value := range map[int]string{3: title, 33: artist} {
		encoded, err := charmap.Windows1251.NewEncoder().String(value)
		require.NoError(t, err)
		copy(tag[from:from+30], encoded)
	}
	return append(bytes.Clone(data), tag...)
}

func uploadTestVoice(t *testing.T, library VoiceLibrary, name string, data []byte) event.UploadVoiceResponse {
	t.Helper()
	resp, err := StreamUploadVoiceHandler(library)(marshal(t, event.UploadVoiceEvent{FileName: name, Data: data}), nil)
	require.NoError(t, err)
	return resp.(event.UploadVoiceResponse)
}

func TestVoice_UploadListPlayEditDelete(t *testing.T) {
	repo, owner := newVoiceTestRepo(t), voiceOwner("me")
	library := newVoiceLibrary(repo, plentyOfSpace)
	sound := testMP3(7000, 7)

	added := uploadTestVoice(t, library, "Северный ветер - Маяк.mp3", withTags(t, sound, "Другое", "Другой"))
	require.False(t, added.IsDuplicate)
	require.Equal(t, "Северный ветер", added.Voice.Speaker)
	require.Equal(t, "Маяк", added.Voice.Title)
	require.Equal(t, audio.Key(sound), added.Voice.AudioKey)

	again := uploadTestVoice(t, library, "other.mp3", sound)
	require.True(t, again.IsDuplicate)
	require.Equal(t, added.Voice.Id, again.Voice.Id)

	getVoices := StreamGetVoicesHandler(voiceNode{}, repo, library)
	list, err := getVoices(marshal(t, event.GetVoicesEvent{UserId: "me"}), ownStream())
	require.NoError(t, err)
	require.Equal(t, 1, list.(event.VoicesResponse).Total)
	list, err = getVoices(marshal(t, event.GetVoicesEvent{UserId: "stranger"}), strangerStream())
	require.NoError(t, err)
	require.Empty(t, list.(event.VoicesResponse).Voices)

	getSound := StreamGetVoiceSoundHandler(voiceNode{}, repo, library)
	var (
		played []byte
		parts  []int
	)
	for len(played) < len(sound) {
		out, err := getSound(marshal(t, event.GetVoiceSoundEvent{
			UserId: "me", AudioKey: added.Voice.AudioKey, Offset: int64(len(played)),
		}), strangerStream())
		require.NoError(t, err)
		part := out.(event.VoiceSoundResponse)
		require.EqualValues(t, len(sound), part.Size)
		played = append(played, part.Data...)
		parts = append(parts, len(part.Data))
	}
	require.True(t, bytes.Equal(sound, played))
	require.Equal(t, []int{256 << 10, 2 << 20, len(sound) - 256<<10 - 2<<20}, parts)
	for _, offset := range []int64{-1, int64(len(sound))} {
		_, err = getSound(marshal(t, event.GetVoiceSoundEvent{AudioKey: added.Voice.AudioKey, Offset: offset}), strangerStream())
		require.ErrorIs(t, err, voicenote.ErrBadOffset)
	}

	edit := StreamEditVoiceHandler(owner, repo)
	_, err = edit(marshal(t, event.EditVoiceEvent{VoiceId: added.Voice.Id, Title: "  "}), nil)
	require.ErrorIs(t, err, ErrEmptyVoiceTitle)
	edited, err := edit(marshal(t, event.EditVoiceEvent{VoiceId: added.Voice.Id, Speaker: " A ", Title: "B"}), nil)
	require.NoError(t, err)
	require.Equal(t, "A", edited.(domain.Voice).Speaker)
	require.Equal(t, "B", edited.(domain.Voice).Title)

	_, err = StreamDeleteVoiceHandler(owner, repo)(marshal(t, event.DeleteVoiceEvent{VoiceId: added.Voice.Id}), nil)
	require.NoError(t, err)
	_, err = getSound(marshal(t, event.GetVoiceSoundEvent{AudioKey: added.Voice.AudioKey}), strangerStream())
	require.ErrorIs(t, err, database.ErrVoiceNotFound)
}

func TestVoice_NameComesFromTheFileAndGapsFromTags(t *testing.T) {
	library := newVoiceLibrary(newVoiceTestRepo(t), plentyOfSpace)
	for i, tc := range []struct{ file, tagTitle, tagArtist, speaker, title string }{
		{"Анна - Как доехать.mp3", "Tag", "Tag", "Анна", "Как доехать"},
		{"поздравление с новым годом.mp3", "Tag", "Борис", "Борис", "поздравление с новым годом"},
		{"поздравление с новым годом.mp3", "", "", "", "поздравление с новым годом"},
		{".mp3", "Письмо", "Борис", "Борис", "Письмо"},
	} {
		sound := testMP3(100, byte(i+1))
		if tc.tagTitle+tc.tagArtist != "" {
			sound = withTags(t, sound, tc.tagTitle, tc.tagArtist)
		}
		voice := uploadTestVoice(t, library, tc.file, sound).Voice
		require.Equal(t, tc.speaker, voice.Speaker)
		require.Equal(t, tc.title, voice.Title)
	}
}

func TestVoice_UploadRefuses(t *testing.T) {
	repo := newVoiceTestRepo(t)
	upload := func(space voicenote.FreeSpaceFunc, data []byte) error {
		h := StreamUploadVoiceHandler(newVoiceLibrary(repo, space))
		_, err := h(marshal(t, event.UploadVoiceEvent{FileName: "a.mp3", Data: data}), nil)
		return err
	}
	full := func() (uint64, error) { return units.MiB, nil }
	require.ErrorIs(t, upload(plentyOfSpace, bytes.Repeat([]byte("hello "), 1000)), voicenote.ErrUnsupportedVoice)
	require.ErrorIs(t, upload(plentyOfSpace, nil), voicenote.ErrUnsupportedVoice)
	require.ErrorIs(t, upload(plentyOfSpace, make([]byte, audio.MaxSize+1)), voicenote.ErrTooLargeVoice)
	require.ErrorIs(t, upload(full, testMP3(100, 1)), voicenote.ErrLowDiskSpace)
	require.NoError(t, upload(plentyOfSpace, testMP3(audio.MaxSize/417, 1)))
}

func TestVoice_EmptyIdsAreRefused(t *testing.T) {
	repo, owner := newVoiceTestRepo(t), voiceOwner("me")
	library := newVoiceLibrary(repo, plentyOfSpace)
	for want, h := range map[error][]warpnet.WarpHandlerFunc{
		ErrEmptyVoiceId: {
			StreamEditVoiceHandler(owner, repo), StreamMoveVoiceHandler(owner, repo), StreamDeleteVoiceHandler(owner, repo),
		},
		ErrEmptyVoiceOwner: {StreamGetVoicesHandler(voiceNode{}, repo, library)},
		ErrEmptyVoiceAudio: {StreamGetVoiceSoundHandler(voiceNode{}, repo, library)},
	} {
		for _, handle := range h {
			_, err := handle([]byte(`{}`), nil)
			require.ErrorIs(t, err, want)
			_, err = handle([]byte(`[`), nil)
			require.Error(t, err)
		}
	}
}

func TestVoice_StrangersSeeOnlyReadyOwnVoices(t *testing.T) {
	repo := newVoiceTestRepo(t)
	library := newVoiceLibrary(repo, plentyOfSpace)
	uploadTestVoice(t, library, "mine.mp3", testMP3(100, 1))
	copying, err := repo.AddVoice(domain.Voice{Id: "copying", UserId: "me", AudioKey: "half", Title: "copying", SourceUserId: "friend"})
	require.NoError(t, err)
	require.True(t, copying.IsCopying)
	require.NoError(t, repo.AddSound("listened", []byte("one")))
	require.NoError(t, repo.SetForeignVoices("friend", 0, []domain.Voice{{Id: "f", UserId: "friend", AudioKey: "listened", Title: "secret"}}))

	list := func(userId string, s warpnet.WarpStream) []domain.Voice {
		out, err := StreamGetVoicesHandler(voiceNode{}, repo, library)(marshal(t, event.GetVoicesEvent{UserId: userId}), s)
		require.NoError(t, err)
		return out.(event.VoicesResponse).Voices
	}
	require.Len(t, list("me", ownStream()), 2)
	require.Len(t, list("me", strangerStream()), 1)
	require.Equal(t, "mine", list("me", strangerStream())[0].Title)
	require.Empty(t, list("friend", strangerStream()))

	getVoice := StreamGetVoiceHandler(voiceNode{}, repo, library)
	mine, err := getVoice(marshal(t, event.GetVoiceEvent{UserId: "me", VoiceId: list("me", ownStream())[0].Id}), ownStream())
	require.NoError(t, err)
	require.Equal(t, "me", mine.(domain.Voice).UserId)
	for _, ev := range []event.GetVoiceEvent{{UserId: "me", VoiceId: "copying"}, {UserId: "friend", VoiceId: "f"}} {
		_, err := getVoice(marshal(t, ev), strangerStream())
		require.ErrorIs(t, err, database.ErrVoiceNotFound)
	}
	getSound := StreamGetVoiceSoundHandler(voiceNode{}, repo, library)
	for _, key := range []string{"half", "listened"} {
		_, err := getSound(marshal(t, event.GetVoiceSoundEvent{UserId: "me", AudioKey: key}), strangerStream())
		require.ErrorIs(t, err, database.ErrVoiceNotFound)
	}
	_, err = getSound(marshal(t, event.GetVoiceSoundEvent{UserId: "friend", AudioKey: "listened"}), ownStream())
	require.NoError(t, err)
	_, err = StreamCopyVoiceHandler(library)(marshal(t, event.CopyVoiceEvent{Voice: domain.Voice{UserId: "me"}}), nil)
	require.ErrorIs(t, err, voicenote.ErrAlreadyOwn)
}
