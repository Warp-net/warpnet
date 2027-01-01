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
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Warp-net/warpnet/core/audio"
	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/voice"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/database/local-store"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/oklog/ulid/v2"
	"github.com/stretchr/testify/require"
	"golang.org/x/text/encoding/charmap"
)

type voiceOwner string

func (o voiceOwner) GetOwner() domain.Owner { return domain.Owner{UserId: string(o)} }

// voiceNetwork is the node of "me" with the nodes of the others around it.
type voiceNetwork struct {
	mx        sync.Mutex
	nodes     map[string]warpnet.WarpHandlerFunc // by user
	asked     []string
	published []event.VoiceUpdateEvent
}

func newVoiceNetwork() *voiceNetwork {
	return &voiceNetwork{nodes: map[string]warpnet.WarpHandlerFunc{}}
}

func (n *voiceNetwork) NodeInfo() warpnet.NodeInfo {
	return warpnet.NodeInfo{ID: warpnet.FromStringToPeerID(selfNodeID), OwnerId: "me"}
}

func (n *voiceNetwork) Get(userId string) (domain.User, error) {
	return domain.User{Id: userId, NodeId: warpnet.WarpPeerID(userId).String()}, nil
}

func (n *voiceNetwork) connect(userId string, resp warpnet.WarpHandlerFunc) {
	n.mx.Lock()
	defer n.mx.Unlock()
	n.nodes[userId] = resp
}

func (n *voiceNetwork) GetByNodeID(nodeId string) (domain.User, error) {
	n.mx.Lock()
	defer n.mx.Unlock()
	for userId := range n.nodes {
		if user, _ := n.Get(userId); user.NodeId == nodeId && userId != "relay" {
			return user, nil
		}
	}
	return domain.User{}, database.ErrUserNotFound
}

func (n *voiceNetwork) PublishUpdateToFollowers(_, _ string, bt []byte) error {
	var update event.VoiceUpdateEvent
	if err := json.Unmarshal(bt, &update); err != nil {
		return err
	}
	n.published = append(n.published, update)
	return nil
}

func (n *voiceNetwork) GenericStream(nodeId string, _ stream.WarpRoute, data any) ([]byte, error) {
	user, err := n.GetByNodeID(nodeId)
	if err != nil {
		return nil, warpnet.ErrNodeIsOffline
	}
	n.mx.Lock()
	n.asked = append(n.asked, user.Id)
	handle := n.nodes[user.Id]
	n.mx.Unlock()
	bt, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	resp, err := handle(bt, nil)
	if err != nil {
		return nil, err
	}
	return json.Marshal(resp)
}

type noFollows struct{}

func (noFollows) IsFollowing(_, _ string) bool { return false }

func newOwnStream() warpnet.WarpStream { return streamFrom(warpnet.FromStringToPeerID(selfNodeID)) }

func newStrangerStream() warpnet.WarpStream {
	return streamFrom(warpnet.FromStringToPeerID(remoteNodeID))
}

func newTestVoices(repo *database.VoiceRepo, network *voiceNetwork) *voice.Voices {
	return voice.NewVoices("me", repo, network, noFollows{}, nil, nil, ".")
}

func newVoiceTestRepo(t *testing.T) *database.VoiceRepo {
	t.Helper()
	db, err := local_store.New(t.TempDir(), local_store.DefaultOptions())
	require.NoError(t, err)
	t.Cleanup(db.Close)
	require.NoError(t, database.NewAuthRepo(db, "test").Authenticate("test", "test"))
	return database.NewVoiceRepo(db)
}

func buildMP3(frames int, fill byte) []byte {
	frame := bytes.Repeat([]byte{fill}, 417)
	copy(frame, []byte{0xFF, 0xFB, 0x90, 0x00})
	return bytes.Repeat(frame, frames)
}

func addTags(t *testing.T, data []byte, title, artist string) []byte {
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

func uploadTestVoice(t *testing.T, voices *voice.Voices, name string, data []byte) event.UploadVoiceResponse {
	t.Helper()
	uploaded, err := voices.Library.Upload(name, data)
	require.NoError(t, err)
	return uploaded
}

func TestVoice_UploadListPlayEditDelete(t *testing.T) {
	network := newVoiceNetwork()
	repo, owner := newVoiceTestRepo(t), voiceOwner("me")
	voices := newTestVoices(repo, network)
	sound := buildMP3(7000, 7)

	added := uploadTestVoice(t, voices, "Северный ветер - Маяк.mp3", addTags(t, sound, "Другое", "Другой"))
	require.False(t, added.IsDuplicate)
	require.Equal(t, "Северный ветер", added.Voice.Speaker)
	require.Equal(t, "Маяк", added.Voice.Title)
	require.Equal(t, audio.HashData(sound), added.Voice.AudioKey)

	again := uploadTestVoice(t, voices, "other.mp3", sound)
	require.True(t, again.IsDuplicate)
	require.Equal(t, added.Voice.Id, again.Voice.Id)

	getVoices := StreamGetVoicesHandler(voices.Library, voices.Copies, voices.Foreign, repo, network, network, network)
	list, err := getVoices(marshal(t, event.GetVoicesEvent{UserId: "me"}), newOwnStream())
	require.NoError(t, err)
	require.Equal(t, 1, list.(event.VoicesResponse).Total)
	list, err = getVoices(marshal(t, event.GetVoicesEvent{UserId: "stranger"}), newStrangerStream())
	require.NoError(t, err)
	require.Empty(t, list.(event.VoicesResponse).Voices)

	getSound := StreamGetVoiceAudioHandler(voices.Audio, voices.Downloads, network)
	var (
		played []byte
		parts  []int
	)
	for len(played) < len(sound) {
		out, err := getSound(marshal(t, event.GetVoiceAudioEvent{
			UserId: "me", AudioKey: added.Voice.AudioKey, Offset: int64(len(played)),
		}), newStrangerStream())
		require.NoError(t, err)
		part := out.(event.VoiceAudioResponse)
		require.EqualValues(t, len(sound), part.Size)
		played = append(played, part.Data...)
		parts = append(parts, len(part.Data))
	}
	require.True(t, bytes.Equal(sound, played))
	require.Equal(t, []int{256 << 10, 2 << 20, len(sound) - 256<<10 - 2<<20}, parts)
	for _, offset := range []int64{-1, int64(len(sound))} {
		_, err = getSound(marshal(t, event.GetVoiceAudioEvent{AudioKey: added.Voice.AudioKey, Offset: offset}), newStrangerStream())
		require.ErrorIs(t, err, voice.ErrBadOffset)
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
	_, err = getSound(marshal(t, event.GetVoiceAudioEvent{AudioKey: added.Voice.AudioKey}), newStrangerStream())
	require.ErrorIs(t, err, database.ErrVoiceNotFound)
}

func TestVoice_NameComesFromTheFileAndGapsFromTags(t *testing.T) {
	voices := newTestVoices(newVoiceTestRepo(t), newVoiceNetwork())
	for i, tc := range []struct{ file, tagTitle, tagArtist, speaker, title string }{
		{"Анна - Как доехать.mp3", "Tag", "Tag", "Анна", "Как доехать"},
		{"поздравление с новым годом.mp3", "Tag", "Борис", "Борис", "поздравление с новым годом"},
		{"поздравление с новым годом.mp3", "", "", "", "поздравление с новым годом"},
		{".mp3", "Письмо", "Борис", "Борис", "Письмо"},
	} {
		sound := buildMP3(100, byte(i+1))
		if tc.tagTitle+tc.tagArtist != "" {
			sound = addTags(t, sound, tc.tagTitle, tc.tagArtist)
		}
		voice := uploadTestVoice(t, voices, tc.file, sound).Voice
		require.Equal(t, tc.speaker, voice.Speaker)
		require.Equal(t, tc.title, voice.Title)
	}
}

func TestVoice_UploadRefuses(t *testing.T) {
	repo := newVoiceTestRepo(t)
	voices := newTestVoices(repo, newVoiceNetwork())
	upload := func(data []byte) error {
		_, err := StreamUploadVoiceHandler(voices.Library, repo, newVoiceNetwork())(marshal(t, event.UploadVoiceEvent{FileName: "a.mp3", Data: data}), nil)
		return err
	}
	require.ErrorIs(t, upload(bytes.Repeat([]byte("hello "), 1000)), voice.ErrUnsupportedVoice)
	require.ErrorIs(t, upload(nil), voice.ErrUnsupportedVoice)
	require.ErrorIs(t, upload(make([]byte, audio.MaxSize+1)), voice.ErrTooLargeVoice)
	require.NoError(t, upload(buildMP3(audio.MaxSize/417, 1)))
}

func TestVoice_EmptyIdsAreRefused(t *testing.T) {
	network := newVoiceNetwork()
	repo, owner := newVoiceTestRepo(t), voiceOwner("me")
	voices := newTestVoices(repo, network)
	for want, h := range map[error][]warpnet.WarpHandlerFunc{
		ErrEmptyVoiceId: {
			StreamEditVoiceHandler(owner, repo), StreamMoveVoiceHandler(owner, repo), StreamDeleteVoiceHandler(owner, repo),
		},
		ErrEmptyVoiceOwner: {StreamGetVoicesHandler(voices.Library, voices.Copies, voices.Foreign, repo, network, network, network)},
		ErrEmptyVoiceAudio: {StreamGetVoiceAudioHandler(voices.Audio, voices.Downloads, network)},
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
	network := newVoiceNetwork()
	repo := newVoiceTestRepo(t)
	voices := newTestVoices(repo, network)
	uploadTestVoice(t, voices, "mine.mp3", buildMP3(100, 1))
	copying, err := repo.AddVoice(domain.Voice{Id: "copying", UserId: "me", AudioKey: "half", Title: "copying", SourceUserId: "friend"}, nil)
	require.NoError(t, err)
	require.True(t, copying.IsCopying)
	require.NoError(t, repo.SetForeignVoices("friend", 0, []domain.Voice{{Id: "f", UserId: "friend", AudioKey: "listened", Title: "secret"}}))

	list := func(userId string, s warpnet.WarpStream) []domain.Voice {
		out, err := StreamGetVoicesHandler(voices.Library, voices.Copies, voices.Foreign, repo, network, network, network)(marshal(t, event.GetVoicesEvent{UserId: userId}), s)
		require.NoError(t, err)
		return out.(event.VoicesResponse).Voices
	}
	require.Len(t, list("me", newOwnStream()), 2)
	require.Len(t, list("me", newStrangerStream()), 1)
	require.Equal(t, "mine", list("me", newStrangerStream())[0].Title)
	require.Empty(t, list("friend", newStrangerStream()))

	getVoice := StreamGetVoiceHandler(voices.Library, voices.Foreign, network, network)
	mine, err := getVoice(marshal(t, event.GetVoiceEvent{UserId: "me", VoiceId: list("me", newOwnStream())[0].Id}), newOwnStream())
	require.NoError(t, err)
	require.Equal(t, "me", mine.(domain.Voice).UserId)
	for _, ev := range []event.GetVoiceEvent{{UserId: "me", VoiceId: "copying"}, {UserId: "friend", VoiceId: "f"}} {
		_, err := getVoice(marshal(t, ev), newStrangerStream())
		require.ErrorIs(t, err, database.ErrVoiceNotFound)
	}
	getSound := StreamGetVoiceAudioHandler(voices.Audio, voices.Downloads, network)
	for _, key := range []string{"half", "listened"} {
		_, err := getSound(marshal(t, event.GetVoiceAudioEvent{UserId: "me", AudioKey: key}), newStrangerStream())
		require.ErrorIs(t, err, database.ErrVoiceNotFound)
	}
	_, err = getSound(marshal(t, event.GetVoiceAudioEvent{UserId: "friend", AudioKey: "listened"}), newOwnStream())
	require.Error(t, err)
	require.NotErrorIs(t, err, database.ErrVoiceNotFound)
	_, err = StreamCopyVoiceHandler(voices.Library, voices.Copies, repo, network, network)(marshal(t, event.CopyVoiceEvent{Voice: domain.Voice{UserId: "me"}}), nil)
	require.ErrorIs(t, err, voice.ErrAlreadyOwn)
}

type searcherDouble struct {
	mx        sync.Mutex
	users     []string
	calls     []string
	responses []string
}

func (s *searcherDouble) respond(kind, query string) (event.FoundVoicesResponse, error) {
	s.calls = append(s.calls, kind+": "+query)
	return event.FoundVoicesResponse{Near: []domain.Voice{{Title: kind}}}, nil
}

func (s *searcherDouble) SearchKnown(query string) (event.FoundVoicesResponse, error) {
	return s.respond("local", query)
}

func (s *searcherDouble) Choose(query string) (users []domain.User, err error) {
	if query == "limited" {
		return nil, voice.ErrTooManySearches
	}
	for _, userId := range s.users {
		users = append(users, domain.User{Id: userId, NodeId: warpnet.WarpPeerID(userId).String()})
	}
	return users, nil
}

func (s *searcherDouble) AddFound(userId string, resp []byte) {
	s.mx.Lock()
	defer s.mx.Unlock()
	s.responses = append(s.responses, userId+": "+string(resp))
}

func (s *searcherDouble) SearchOwn(query string) (event.SearchVoicesResponse, error) {
	_, err := s.respond("own", query)
	return event.SearchVoicesResponse{}, err
}

func respondWith(text string) warpnet.WarpHandlerFunc {
	return func([]byte, warpnet.WarpStream) (any, error) { return text, nil }
}

func TestVoice_SearchAsksTheChosenUsers(t *testing.T) {
	searcher, network := &searcherDouble{}, newVoiceNetwork()
	network.nodes["friend"], network.nodes["stranger"] = respondWith("a"), respondWith("b")
	network.nodes["broken"] = func([]byte, warpnet.WarpStream) (any, error) { return nil, warpnet.ErrNodeIsOffline }
	h := StreamSearchVoicesHandler(searcher, searcher, network)

	_, err := h(marshal(t, event.SearchVoicesEvent{Query: "limited", IsNetwork: true}), newOwnStream())
	require.NoError(t, err)
	searcher.users = []string{"friend", "stranger", "broken"}
	_, err = h(marshal(t, event.SearchVoicesEvent{Query: "маяк"}), newOwnStream())
	require.NoError(t, err)
	require.Empty(t, network.asked)
	found, err := h(marshal(t, event.SearchVoicesEvent{Query: "маяк", IsNetwork: true}), newOwnStream())
	require.NoError(t, err)
	require.False(t, found.(event.FoundVoicesResponse).IsLimited)
	require.ElementsMatch(t, searcher.users, network.asked)
	require.ElementsMatch(t, []string{`friend: "a"`, `stranger: "b"`}, searcher.responses)

	searcher.users = nil
	limited, err := h(marshal(t, event.SearchVoicesEvent{Query: "limited", IsNetwork: true}), newOwnStream())
	require.NoError(t, err)
	require.True(t, limited.(event.FoundVoicesResponse).IsLimited)
	_, err = StreamSearchOwnVoicesHandler(searcher)(marshal(t, event.SearchVoicesEvent{Query: "маяк"}), newStrangerStream())
	require.NoError(t, err)
	require.Equal(t, []string{"local: limited", "local: маяк", "local: маяк", "local: limited", "own: маяк"}, searcher.calls)
	long := marshal(t, event.SearchVoicesEvent{Query: strings.Repeat("я", 201)})
	_, err = h(long, newOwnStream())
	require.ErrorIs(t, err, ErrLongSearchQuery)
	_, err = StreamSearchOwnVoicesHandler(searcher)(long, newStrangerStream())
	require.ErrorIs(t, err, ErrLongSearchQuery)
}

func TestVoice_SearchDoesNotWaitForSilentNodes(t *testing.T) {
	searcher, network := &searcherDouble{users: []string{"stranger", "silent"}}, newVoiceNetwork()
	synctest.Test(t, func(t *testing.T) {
		network.nodes["stranger"] = respondWith("a")
		network.nodes["silent"] = func([]byte, warpnet.WarpStream) (any, error) {
			time.Sleep(time.Minute)
			return nil, warpnet.ErrNodeIsOffline
		}
		started := time.Now()
		_, err := StreamSearchVoicesHandler(searcher, searcher, network)(marshal(t, event.SearchVoicesEvent{Query: "маяк", IsNetwork: true}), nil)
		require.NoError(t, err)
		require.Equal(t, voiceSearchTimeout, time.Since(started))
		require.Equal(t, []string{`stranger: "a"`}, searcher.responses)
		time.Sleep(time.Minute)
	})
}

func newForeignVoice(userId string, data []byte) domain.Voice {
	return domain.Voice{
		Id: ulid.Make().String(), UserId: userId, AudioKey: audio.HashData(data), Speaker: "Артист", Title: "Запись",
		DurationMs: 1000, Size: int64(len(data)),
	}
}

func respondWithAudio(data []byte) warpnet.WarpHandlerFunc {
	return func(buf []byte, _ warpnet.WarpStream) (any, error) {
		var ev event.GetVoiceAudioEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		end := min(ev.Offset+1000, int64(len(data)))
		return event.VoiceAudioResponse{Offset: ev.Offset, Size: int64(len(data)), Data: data[ev.Offset:end]}, nil
	}
}

func TestVoice_ForeignListVoiceAndStatus(t *testing.T) {
	repo, network := newVoiceTestRepo(t), newVoiceNetwork()
	voices := newTestVoices(repo, network)
	theirs := newForeignVoice("friend", []byte("x"))
	network.nodes["friend"] = func([]byte, warpnet.WarpStream) (any, error) {
		return event.VoicesResponse{Voices: []domain.Voice{theirs}, Total: 1, Cursor: event.EndCursor}, nil
	}
	getVoices := StreamGetVoicesHandler(voices.Library, voices.Copies, voices.Foreign, repo, network, network, network)
	for _, isOffline := range []bool{false, true} {
		list, err := getVoices(marshal(t, event.GetVoicesEvent{UserId: "friend"}), newOwnStream())
		require.NoError(t, err)
		require.Equal(t, isOffline, list.(event.VoicesResponse).IsOffline)
		require.Len(t, list.(event.VoicesResponse).Voices, 1)
		delete(network.nodes, "friend")
	}

	getVoice := StreamGetVoiceHandler(voices.Library, voices.Foreign, network, network)
	getStatus := StreamGetVoiceStatusHandler(voices.Status, voices.Foreign, network, network)
	_, err := getVoice(marshal(t, event.GetVoiceEvent{UserId: "friend", VoiceId: theirs.Id}), newOwnStream())
	require.ErrorIs(t, err, voice.ErrOwnerOffline)
	status, err := getStatus(marshal(t, event.GetVoiceStatusEvent{UserId: "friend"}), newOwnStream())
	require.NoError(t, err)
	require.Nil(t, status.(event.VoiceStatusResponse).Voice)

	network.nodes["friend"] = func([]byte, warpnet.WarpStream) (any, error) { return theirs, nil }
	resp, err := getVoice(marshal(t, event.GetVoiceEvent{UserId: "friend", VoiceId: theirs.Id}), newOwnStream())
	require.NoError(t, err)
	require.Equal(t, theirs.Id, resp.(domain.Voice).Id)
	_, err = getVoice(marshal(t, event.GetVoiceEvent{UserId: "friend", VoiceId: "other"}), newOwnStream())
	require.ErrorIs(t, err, voice.ErrWrongVoice)

	network.nodes["friend"] = func([]byte, warpnet.WarpStream) (any, error) {
		return event.VoiceStatusResponse{Voice: &theirs}, nil
	}
	status, err = getStatus(marshal(t, event.GetVoiceStatusEvent{UserId: "friend"}), newOwnStream())
	require.NoError(t, err)
	require.Equal(t, theirs.Id, status.(event.VoiceStatusResponse).Voice.Id)
}

func TestVoice_AudioComesFromAnyHolderAndIsNotKept(t *testing.T) {
	repo, network := newVoiceTestRepo(t), newVoiceNetwork()
	data := bytes.Repeat([]byte("sound"), 500)
	theirs := newForeignVoice("friend", data)
	theirs.SourceUserId = "source"
	require.NoError(t, repo.SetForeignVoices("friend", 0, []domain.Voice{theirs}))
	network.nodes["source"] = respondWithAudio(data)
	voices := newTestVoices(repo, network)
	getAudio := StreamGetVoiceAudioHandler(voices.Audio, voices.Downloads, network)

	var heard []byte
	for len(heard) < len(data) {
		ev := event.GetVoiceAudioEvent{UserId: "friend", AudioKey: theirs.AudioKey, Offset: int64(len(heard))}
		chunk, err := getAudio(marshal(t, ev), newOwnStream())
		require.NoError(t, err)
		heard = append(heard, chunk.(event.VoiceAudioResponse).Data...)
	}
	require.Equal(t, data, heard)
	_, err := repo.GetAudio(theirs.AudioKey)
	require.ErrorIs(t, err, database.ErrAudioNotFound)
	delete(network.nodes, "source")
	_, err = getAudio(marshal(t, event.GetVoiceAudioEvent{UserId: "friend", AudioKey: theirs.AudioKey}), newOwnStream())
	require.ErrorIs(t, err, voice.ErrOwnerOffline)
}

func TestVoice_CopyGoesOnWithEveryCall(t *testing.T) {
	repo, network := newVoiceTestRepo(t), newVoiceNetwork()
	data := bytes.Repeat([]byte("sound"), 500)
	theirs := newForeignVoice("friend", data)
	voices := newTestVoices(repo, network)
	h := StreamCopyVoiceHandler(voices.Library, voices.Copies, repo, network, network)
	askForCopy := func() domain.Voice {
		copied, err := h(marshal(t, event.CopyVoiceEvent{Voice: theirs}), nil)
		require.NoError(t, err)
		return copied.(event.CopyVoiceResponse).Voice
	}
	require.True(t, askForCopy().IsCopying)
	require.Eventually(t, func() bool { return askForCopy().IsWaiting }, 5*time.Second, 10*time.Millisecond)

	network.connect("friend", respondWithAudio(data))
	require.Eventually(t, func() bool { return !askForCopy().IsCopying }, 5*time.Second, 10*time.Millisecond)
	stored, err := repo.GetAudio(theirs.AudioKey)
	require.NoError(t, err)
	require.Equal(t, data, stored)
}

func TestVoice_UnfinishedCopyGoesOnWhenTheOwnerListsTheirVoices(t *testing.T) {
	repo, network := newVoiceTestRepo(t), newVoiceNetwork()
	data := bytes.Repeat([]byte("sound"), 500)
	theirs := newForeignVoice("friend", data)
	_, err := repo.AddVoice(domain.Voice{UserId: "me", AudioKey: theirs.AudioKey, Title: "x", SourceUserId: "friend"}, nil)
	require.NoError(t, err)
	voices := newTestVoices(repo, network) // as after a restart of the node
	h := StreamGetVoicesHandler(voices.Library, voices.Copies, voices.Foreign, repo, network, network, network)
	list := func() domain.Voice {
		listed, err := h(marshal(t, event.GetVoicesEvent{UserId: "me"}), newOwnStream())
		require.NoError(t, err)
		return listed.(event.VoicesResponse).Voices[0]
	}
	require.Eventually(t, func() bool { return list().IsWaiting }, 5*time.Second, 10*time.Millisecond)
	network.connect("friend", respondWithAudio(data))
	require.Eventually(t, func() bool { return !list().IsCopying }, 5*time.Second, 10*time.Millisecond)
	require.False(t, list().IsWaiting)
}

func TestVoice_ListeningFinishesTheCopy(t *testing.T) {
	repo, network := newVoiceTestRepo(t), newVoiceNetwork()
	data := bytes.Repeat([]byte("sound"), 500)
	theirs := newForeignVoice("friend", data)
	copied, err := repo.AddVoice(domain.Voice{UserId: "me", AudioKey: theirs.AudioKey, Title: "x", SourceUserId: "friend"}, nil)
	require.NoError(t, err)
	network.nodes["friend"] = respondWithAudio(data)
	voices := newTestVoices(repo, network)
	getAudio := StreamGetVoiceAudioHandler(voices.Audio, voices.Downloads, network)
	var heard []byte
	for len(heard) < len(data) {
		ev := event.GetVoiceAudioEvent{UserId: "me", AudioKey: theirs.AudioKey, Offset: int64(len(heard))}
		chunk, err := getAudio(marshal(t, ev), newOwnStream())
		require.NoError(t, err)
		heard = append(heard, chunk.(event.VoiceAudioResponse).Data...)
	}
	require.Equal(t, data, heard)
	require.Len(t, network.asked, 3) // no chunk is taken twice
	stored, err := repo.GetVoice("me", copied.Id)
	require.NoError(t, err)
	require.False(t, stored.IsCopying)
}

func TestVoice_ReplacedAudioIsNotCopied(t *testing.T) {
	repo, network := newVoiceTestRepo(t), newVoiceNetwork()
	data := bytes.Repeat([]byte("sound"), 500)
	theirs := newForeignVoice("friend", data)
	network.nodes["friend"] = respondWithAudio(bytes.Repeat([]byte("noise"), 500))
	voices := newTestVoices(repo, network)
	h := StreamCopyVoiceHandler(voices.Library, voices.Copies, repo, network, network)
	require.Eventually(t, func() bool {
		copied, err := h(marshal(t, event.CopyVoiceEvent{Voice: theirs}), nil)
		return err == nil && copied.(event.CopyVoiceResponse).Voice.IsWaiting
	}, 5*time.Second, 10*time.Millisecond)
	_, err := repo.GetAudio(theirs.AudioKey)
	require.ErrorIs(t, err, database.ErrAudioNotFound)
}

// currentVoice is a storage with no database: its goroutines do not get along with synctest.
type currentVoice struct {
	voice domain.Voice
	err   error
}

func (c currentVoice) GetVoice(_, _ string) (domain.Voice, error) { return c.voice, c.err }

func TestVoice_FollowersLearnTheCorrectedName(t *testing.T) {
	network := newVoiceNetwork()
	added := domain.Voice{Id: "v", UserId: "me", Title: "old"}
	corrected := domain.Voice{Id: "v", UserId: "me", Title: "new"}
	synctest.Test(t, func(*testing.T) {
		announceVoice(currentVoice{voice: corrected}, network, added)
		announceVoice(currentVoice{err: database.ErrVoiceNotFound}, network, added)
	})
	require.Len(t, network.published, 1)
	require.Equal(t, "new", network.published[0].Voices[0].Title)
}

func newAttachedVoice(userId string) domain.Voice {
	return domain.Voice{
		Id: ulid.Make().String(), UserId: userId, AudioKey: strings.Repeat("a", 64), Speaker: "Артист", Title: "Запись",
		DurationMs: 1000, Size: 10,
	}
}

func TestVoice_AlbumIsRenamedAndDeletedAsAWhole(t *testing.T) {
	repo, owner := newVoiceTestRepo(t), voiceOwner("me")
	voices := newTestVoices(repo, newVoiceNetwork())
	for i, name := range []string{"Анна - 1.mp3", "Анна - 2.mp3", "Борис - 3.mp3"} {
		voice := uploadTestVoice(t, voices, name, buildMP3(100, byte(i+1))).Voice
		_, err := StreamEditVoiceHandler(owner, repo)(marshal(t, event.EditVoiceEvent{
			VoiceId: voice.Id, Speaker: voice.Speaker, Title: voice.Title, Album: " Сказки ",
		}), nil)
		require.NoError(t, err)
	}
	albums := func() (names []string) {
		page, err := repo.ListVoices("me", nil, nil)
		require.NoError(t, err)
		for _, v := range page.Voices {
			names = append(names, v.Album)
		}
		return names
	}
	require.Equal(t, []string{"Сказки", "Сказки", "Сказки"}, albums())

	rename, remove := StreamRenameAlbumHandler(owner, repo), StreamDeleteAlbumHandler(owner, repo)
	_, err := rename(marshal(t, event.RenameAlbumEvent{Speaker: "анна", Album: "сказки", Title: "На ночь"}), nil)
	require.NoError(t, err)
	require.Equal(t, []string{"На ночь", "На ночь", "Сказки"}, albums())
	_, err = rename(marshal(t, event.RenameAlbumEvent{Speaker: "Анна", Album: "На ночь", Title: " "}), nil)
	require.ErrorIs(t, err, ErrEmptyAlbumTitle)
	_, err = rename(marshal(t, event.RenameAlbumEvent{Speaker: "Анна", Album: "нет", Title: "x"}), nil)
	require.ErrorIs(t, err, database.ErrAlbumNotFound)
	_, err = remove(marshal(t, event.DeleteAlbumEvent{Speaker: "Анна"}), nil)
	require.ErrorIs(t, err, ErrEmptyAlbumTitle)
	_, err = remove(marshal(t, event.DeleteAlbumEvent{Speaker: "Анна", Album: "На ночь"}), nil)
	require.NoError(t, err)
	require.Equal(t, []string{"", "", "Сказки"}, albums())
}

func TestVoice_StatusIsSeenByStrangers(t *testing.T) {
	voices := newTestVoices(newVoiceTestRepo(t), newVoiceNetwork())
	voice := newAttachedVoice("me")
	get := func(userId string) *domain.Voice {
		out, err := StreamGetVoiceStatusHandler(voices.Status, voices.Foreign, newVoiceNetwork(), newVoiceNetwork())(marshal(t, event.GetVoiceStatusEvent{UserId: userId}), newStrangerStream())
		require.NoError(t, err)
		return out.(event.VoiceStatusResponse).Voice
	}
	require.Nil(t, get("me"))
	set := StreamSetVoiceStatusHandler(voices.Status)
	_, err := set(marshal(t, event.SetVoiceStatusEvent{Voice: &voice}), nil)
	require.NoError(t, err)
	require.Equal(t, voice.Id, get("me").Id)
	require.Nil(t, get("friend"))
	_, err = set(marshal(t, event.SetVoiceStatusEvent{}), nil)
	require.NoError(t, err)
	require.Nil(t, get("me"))
}

func TestVoice_UpdateIsTakenOnlyFromItsAuthor(t *testing.T) {
	userRepo, author := authorStream(t)
	voices := newTestVoices(newVoiceTestRepo(t), newVoiceNetwork())
	h := StreamVoiceUpdateHandler(userRepo, voices.Updates)
	update := marshal(t, event.VoiceUpdateEvent{UserId: "author-1", Voices: []domain.Voice{newAttachedVoice("author-1")}})
	_, err := h(update, author)
	require.NoError(t, err)
	_, err = h(update, newStrangerStream())
	require.ErrorIs(t, err, warpnet.ErrForeignAuthor)
}

func TestVoicesInTweets(t *testing.T) {
	auth := stubAuth{owner: domain.Owner{UserId: "me"}}
	var sent event.NewTweetEvent
	followers := stubTweetBroadcaster{publishFn: func(_, _ string, bt []byte) error { return json.Unmarshal(bt, &sent) }}
	repo := stubTweetRepo{createFn: func(_ string, tweet domain.Tweet) (domain.Tweet, error) {
		tweet.Id = "t"
		return tweet, nil
	}}
	h := StreamNewTweetHandler(followers, auth, repo, stubTimelineRepo{}, stubFollowChecker{}, stubTweetUserRepo{}, stubModerationNotifier{}, stubStreamer{nodeInfo: warpnet.NodeInfo{OwnerId: "me"}}, nil)
	out, err := h(marshal(t, event.NewTweetEvent{UserId: "me", Voices: []domain.Voice{newAttachedVoice("me")}}), nil)
	require.NoError(t, err)
	tweet := out.(domain.Tweet)
	require.Empty(t, tweet.Text)
	require.Len(t, tweet.Voices, 1)
	require.Equal(t, "me", tweet.Voices[0].UserId)
	require.Equal(t, tweet.Voices[0].Id, sent.Voices[0].Id)
	require.Empty(t, sent.Text)

	_, err = h(marshal(t, event.NewTweetEvent{UserId: "me", Voices: []domain.Voice{{Id: "x"}}}), nil)
	require.ErrorIs(t, err, voice.ErrForeignVoice)
	paid := event.NewTweetEvent{UserId: "me", Text: "x", Price: sponsoredPrice(), Voices: tweet.Voices}
	require.EqualError(t, validateTweetEvent(paid), "voices: not allowed in a sponsored tweet")
	require.EqualError(t, validateTimelineTweet(paid), "voices: not allowed in a sponsored tweet")
	require.Empty(t, paid.Teaser().Voices)

	userRepo, author := authorStream(t)
	h = StreamTimelineNewTweetHandler(
		newTimeline(repo, stubTimelineRepo{}, stubFollowChecker{following: true}), userRepo, stubPeersRatings{}, &stubImageHashes{},
	)
	tweet.UserId = "author-1"
	_, err = h(marshal(t, tweet), author)
	require.ErrorIs(t, err, voice.ErrForeignVoice)
	tweet.Voices[0].UserId = "author-1"
	out, err = h(marshal(t, tweet), author)
	require.NoError(t, err)
	require.Equal(t, "author-1", out.(domain.Tweet).Voices[0].UserId)
}

func TestRetweetKeepsTheVoices(t *testing.T) {
	f := newOwnRetweetFixture(t)
	source, err := f.tweetRepo.Create("bob", domain.Tweet{UserId: "bob", Voices: []domain.Voice{newAttachedVoice("bob")}, CreatedAt: time.Now()})
	require.NoError(t, err)
	by, later := f.owner, time.Now().Add(time.Minute) // the clock of Windows is too coarse to put it on top
	h := StreamNewReTweetHandler(f.users, f.tweetRepo, f.timeline, stubModerationNotifier{}, f.streamer)
	_, err = h(marshal(t, event.NewRetweetEvent{Id: source.Id, UserId: "bob", Text: source.Text, RetweetedBy: &by, CreatedAt: later}), f.conn)
	require.NoError(t, err)
	feed, _, err := f.timeline.GetTimeline(f.owner, nil, nil)
	require.NoError(t, err)
	require.Equal(t, source.Id, feed[0].Id)
	require.Len(t, feed[0].Voices, 1)
	require.Equal(t, "bob", feed[0].Voices[0].UserId)
}

func TestReplyWithVoicesOnly(t *testing.T) {
	f := newOwnRetweetFixture(t)
	parentId, parentUserId := "parent", "bob"
	reply := event.NewTweetEvent{
		Id: "r", RootId: parentId, ParentId: &parentId, ParentUserId: &parentUserId, UserId: f.owner, Voices: []domain.Voice{newAttachedVoice(f.owner)},
	}
	stored, err := handleNewReply(reply, f.tweetRepo, f.users, stubModerationNotifier{}, f.streamer)
	require.NoError(t, err)
	require.Len(t, stored.(domain.Tweet).Voices, 1)

	_, err = f.tweetRepo.Create("bob", domain.Tweet{Id: "paid", UserId: "bob", Price: sponsoredPrice(), CreatedAt: time.Now()})
	require.NoError(t, err)
	paid := "paid"
	reply.ParentId, reply.RootId, reply.Id = &paid, paid, "r2"
	_, err = handleNewReply(reply, f.tweetRepo, f.users, stubModerationNotifier{}, f.streamer)
	require.EqualError(t, err, "reply: a sponsored tweet takes text-only replies")
}
