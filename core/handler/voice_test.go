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
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Warp-net/warpnet/core/audio"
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

type voiceNode struct{ mediaStreamerDouble }

func (voiceNode) NodeInfo() warpnet.NodeInfo {
	return warpnet.NodeInfo{ID: warpnet.FromStringToPeerID(selfNodeID), OwnerId: "me"}
}

type voiceStreamer struct{ mediaStreamerDouble }

type noFollows struct{}

func (noFollows) IsFollowing(_, _ string) bool { return false }

func (noFollows) PublishUpdateToFollowers(_, _ string, _ []byte) error { return nil }

type noHolders struct{}

func (noHolders) FindHolders(string) []string { return nil }

func (noHolders) StartPublishing() {}

type noUsers struct{}

func (noUsers) Get(string) (domain.User, error) { return domain.User{}, database.ErrUserNotFound }

func newOwnStream() warpnet.WarpStream { return streamFrom(warpnet.FromStringToPeerID(selfNodeID)) }

func newStrangerStream() warpnet.WarpStream {
	return streamFrom(warpnet.FromStringToPeerID(remoteNodeID))
}

func newVoiceLibrary(repo *database.VoiceRepo) *voice.Library {
	return voice.NewLibrary("me", selfNodeID, repo, noUsers{}, noFollows{}, &voiceStreamer{}, noFollows{}, noHolders{}, ".")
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

func uploadTestVoice(t *testing.T, library VoiceLibrary, name string, data []byte) event.UploadVoiceResponse {
	t.Helper()
	resp, err := StreamUploadVoiceHandler(library)(marshal(t, event.UploadVoiceEvent{FileName: name, Data: data}), nil)
	require.NoError(t, err)
	return resp.(event.UploadVoiceResponse)
}

func TestVoice_UploadListPlayEditDelete(t *testing.T) {
	repo, owner := newVoiceTestRepo(t), voiceOwner("me")
	library := newVoiceLibrary(repo)
	sound := buildMP3(7000, 7)

	added := uploadTestVoice(t, library, "Северный ветер - Маяк.mp3", addTags(t, sound, "Другое", "Другой"))
	require.False(t, added.IsDuplicate)
	require.Equal(t, "Северный ветер", added.Voice.Speaker)
	require.Equal(t, "Маяк", added.Voice.Title)
	require.Equal(t, audio.HashData(sound), added.Voice.AudioKey)

	again := uploadTestVoice(t, library, "other.mp3", sound)
	require.True(t, again.IsDuplicate)
	require.Equal(t, added.Voice.Id, again.Voice.Id)

	getVoices := StreamGetVoicesHandler(voiceNode{}, repo, library)
	list, err := getVoices(marshal(t, event.GetVoicesEvent{UserId: "me"}), newOwnStream())
	require.NoError(t, err)
	require.Equal(t, 1, list.(event.VoicesResponse).Total)
	list, err = getVoices(marshal(t, event.GetVoicesEvent{UserId: "stranger"}), newStrangerStream())
	require.NoError(t, err)
	require.Empty(t, list.(event.VoicesResponse).Voices)

	getSound := StreamGetVoiceAudioHandler(voiceNode{}, repo, library)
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
	library := newVoiceLibrary(newVoiceTestRepo(t))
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
		voice := uploadTestVoice(t, library, tc.file, sound).Voice
		require.Equal(t, tc.speaker, voice.Speaker)
		require.Equal(t, tc.title, voice.Title)
	}
}

func TestVoice_UploadRefuses(t *testing.T) {
	repo := newVoiceTestRepo(t)
	upload := func(data []byte) error {
		h := StreamUploadVoiceHandler(newVoiceLibrary(repo))
		_, err := h(marshal(t, event.UploadVoiceEvent{FileName: "a.mp3", Data: data}), nil)
		return err
	}
	require.ErrorIs(t, upload(bytes.Repeat([]byte("hello "), 1000)), voice.ErrUnsupportedVoice)
	require.ErrorIs(t, upload(nil), voice.ErrUnsupportedVoice)
	require.ErrorIs(t, upload(make([]byte, audio.MaxSize+1)), voice.ErrTooLargeVoice)
	require.NoError(t, upload(buildMP3(audio.MaxSize/417, 1)))
}

func TestVoice_EmptyIdsAreRefused(t *testing.T) {
	repo, owner := newVoiceTestRepo(t), voiceOwner("me")
	library := newVoiceLibrary(repo)
	for want, h := range map[error][]warpnet.WarpHandlerFunc{
		ErrEmptyVoiceId: {
			StreamEditVoiceHandler(owner, repo), StreamMoveVoiceHandler(owner, repo), StreamDeleteVoiceHandler(owner, repo),
		},
		ErrEmptyVoiceOwner: {StreamGetVoicesHandler(voiceNode{}, repo, library)},
		ErrEmptyVoiceAudio: {StreamGetVoiceAudioHandler(voiceNode{}, repo, library)},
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
	library := newVoiceLibrary(repo)
	uploadTestVoice(t, library, "mine.mp3", buildMP3(100, 1))
	copying, err := repo.AddVoice(domain.Voice{Id: "copying", UserId: "me", AudioKey: "half", Title: "copying", SourceUserId: "friend"}, nil)
	require.NoError(t, err)
	require.True(t, copying.IsCopying)
	require.NoError(t, repo.SetForeignVoices("friend", 0, []domain.Voice{{Id: "f", UserId: "friend", AudioKey: "listened", Title: "secret"}}))

	list := func(userId string, s warpnet.WarpStream) []domain.Voice {
		out, err := StreamGetVoicesHandler(voiceNode{}, repo, library)(marshal(t, event.GetVoicesEvent{UserId: userId}), s)
		require.NoError(t, err)
		return out.(event.VoicesResponse).Voices
	}
	require.Len(t, list("me", newOwnStream()), 2)
	require.Len(t, list("me", newStrangerStream()), 1)
	require.Equal(t, "mine", list("me", newStrangerStream())[0].Title)
	require.Empty(t, list("friend", newStrangerStream()))

	getVoice := StreamGetVoiceHandler(voiceNode{}, repo, library)
	mine, err := getVoice(marshal(t, event.GetVoiceEvent{UserId: "me", VoiceId: list("me", newOwnStream())[0].Id}), newOwnStream())
	require.NoError(t, err)
	require.Equal(t, "me", mine.(domain.Voice).UserId)
	for _, ev := range []event.GetVoiceEvent{{UserId: "me", VoiceId: "copying"}, {UserId: "friend", VoiceId: "f"}} {
		_, err := getVoice(marshal(t, ev), newStrangerStream())
		require.ErrorIs(t, err, database.ErrVoiceNotFound)
	}
	getSound := StreamGetVoiceAudioHandler(voiceNode{}, repo, library)
	for _, key := range []string{"half", "listened"} {
		_, err := getSound(marshal(t, event.GetVoiceAudioEvent{UserId: "me", AudioKey: key}), newStrangerStream())
		require.ErrorIs(t, err, database.ErrVoiceNotFound)
	}
	_, err = getSound(marshal(t, event.GetVoiceAudioEvent{UserId: "friend", AudioKey: "listened"}), newOwnStream())
	require.Error(t, err)
	require.NotErrorIs(t, err, database.ErrVoiceNotFound)
	_, err = StreamCopyVoiceHandler(library)(marshal(t, event.CopyVoiceEvent{Voice: domain.Voice{UserId: "me"}}), nil)
	require.ErrorIs(t, err, voice.ErrAlreadyOwn)
}

type searcherDouble struct {
	calls  []string
	since  time.Time
	cursor string
}

func (s *searcherDouble) answer(kind, query string) (event.FoundVoicesResponse, error) {
	s.calls = append(s.calls, kind+": "+query)
	return event.FoundVoicesResponse{Near: []domain.Voice{{Title: kind}}}, nil
}

func (s *searcherDouble) SearchLocal(query string) (event.FoundVoicesResponse, error) {
	return s.answer("local", query)
}

func (s *searcherDouble) SearchNetwork(query string) (event.FoundVoicesResponse, error) {
	return s.answer("network", query)
}

func (s *searcherDouble) SearchOwn(query string, isLastPartial bool) (event.SearchVoicesResponse, error) {
	_, err := s.answer("own", fmt.Sprint(query, " ", isLastPartial))
	return event.SearchVoicesResponse{}, err
}

func (s *searcherDouble) ListNodeAudioTags(since time.Time, cursor string) (event.NodeAudioTagsResponse, error) {
	s.since, s.cursor = since, cursor
	return event.NodeAudioTagsResponse{Cursor: event.EndCursor}, nil
}

func TestSearchVoicesHandlers(t *testing.T) {
	searcher := &searcherDouble{}
	h := StreamSearchVoicesHandler(searcher)
	_, err := h(marshal(t, event.SearchVoicesEvent{Query: "маяк"}), newOwnStream())
	require.NoError(t, err)
	_, err = h(marshal(t, event.SearchVoicesEvent{Query: "маяк", IsNetwork: true}), newOwnStream())
	require.NoError(t, err)
	_, err = StreamSearchOwnVoicesHandler(searcher)(marshal(t, event.SearchVoicesEvent{Query: "маяк", IsLastPartial: true}), newStrangerStream())
	require.NoError(t, err)
	require.Equal(t, []string{"local: маяк", "network: маяк", "own: маяк true"}, searcher.calls)

	long := marshal(t, event.SearchVoicesEvent{Query: strings.Repeat("я", 201)})
	_, err = h(long, newOwnStream())
	require.ErrorIs(t, err, ErrLongSearchQuery)
	_, err = StreamSearchOwnVoicesHandler(searcher)(long, newStrangerStream())
	require.ErrorIs(t, err, ErrLongSearchQuery)

	since := time.Now().UTC()
	_, err = StreamGetNodeAudioTagsHandler(searcher)(marshal(t, event.GetNodeAudioTagsEvent{Since: since, Cursor: "node"}), newStrangerStream())
	require.NoError(t, err)
	require.True(t, since.Equal(searcher.since))
	require.Equal(t, "node", searcher.cursor)
}

const voiceLine = "Артист — Запись"

func newAttachableVoice() domain.Voice {
	return domain.Voice{
		Id: ulid.Make().String(), UserId: "liar", AudioKey: strings.Repeat("a", 64), Speaker: "Артист", Title: "Запись",
		DurationMs: 1000, Size: 10,
	}
}

func TestVoice_AlbumIsRenamedAndDeletedAsAWhole(t *testing.T) {
	repo, owner := newVoiceTestRepo(t), voiceOwner("me")
	library := newVoiceLibrary(repo)
	for i, name := range []string{"Анна - 1.mp3", "Анна - 2.mp3", "Борис - 3.mp3"} {
		voice := uploadTestVoice(t, library, name, buildMP3(100, byte(i+1))).Voice
		_, err := StreamEditVoiceHandler(owner, repo)(marshal(t, event.EditVoiceEvent{
			VoiceId: voice.Id, Speaker: voice.Speaker, Title: voice.Title, Album: " Сказки ",
		}), nil)
		require.NoError(t, err)
	}
	albums := func() (names []string) {
		voices, _, _, err := repo.ListVoices("me", nil, nil)
		require.NoError(t, err)
		for _, v := range voices {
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
	library := newVoiceLibrary(newVoiceTestRepo(t))
	voice := newAttachableVoice()
	get := func(userId string) *domain.Voice {
		out, err := StreamGetVoiceStatusHandler(voiceNode{}, library)(marshal(t, event.GetVoiceStatusEvent{UserId: userId}), newStrangerStream())
		require.NoError(t, err)
		return out.(event.VoiceStatusResponse).Voice
	}
	require.Nil(t, get("me"))
	set := StreamSetVoiceStatusHandler(library)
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
	h := StreamVoiceUpdateHandler(userRepo, newVoiceLibrary(newVoiceTestRepo(t)))
	update := marshal(t, event.VoiceUpdateEvent{UserId: "author-1", Voices: []domain.Voice{newAttachableVoice()}})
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
	out, err := h(marshal(t, event.NewTweetEvent{UserId: "me", Voices: []domain.Voice{newAttachableVoice(), {Id: "x"}}}), nil)
	require.NoError(t, err)
	tweet := out.(domain.Tweet)
	require.Equal(t, voiceLine, tweet.Text)
	require.Len(t, tweet.Voices, 1)
	require.Equal(t, "me", tweet.Voices[0].UserId)
	require.Equal(t, tweet.Voices[0].Id, sent.Voices[0].Id)
	require.Equal(t, voiceLine, sent.Text)

	_, err = h(marshal(t, event.NewTweetEvent{UserId: "me", Voices: []domain.Voice{{Id: "x"}}}), nil)
	require.EqualError(t, err, "empty tweet text")
	paid := event.NewTweetEvent{UserId: "me", Text: "x", Price: sponsoredPrice(), Voices: tweet.Voices}
	require.EqualError(t, validateTweetEvent(paid), "sponsored tweet: voices are not allowed")
	require.EqualError(t, validateTimelineTweet(paid), "sponsored tweet: voices are not allowed")
	require.Empty(t, paid.Teaser().Voices)

	userRepo, author := authorStream(t)
	tweet.UserId = "author-1"
	tweet.Voices[0].UserId = "me"
	out, err = StreamTimelineNewTweetHandler(
		newTimeline(repo, stubTimelineRepo{}, stubFollowChecker{following: true}), userRepo, stubPeersRatings{}, &stubImageHashes{},
	)(marshal(t, tweet), author)
	require.NoError(t, err)
	require.Equal(t, "author-1", out.(domain.Tweet).Voices[0].UserId)
}

func TestRetweetKeepsTheVoices(t *testing.T) {
	f := newOwnRetweetFixture(t)
	source, err := f.tweetRepo.Create("bob", domain.Tweet{UserId: "bob", Text: voiceLine, Voices: []domain.Voice{newAttachableVoice()}, CreatedAt: time.Now()})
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
		Id: "r", RootId: parentId, ParentId: &parentId, ParentUserId: &parentUserId, UserId: f.owner, Voices: []domain.Voice{newAttachableVoice()},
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
