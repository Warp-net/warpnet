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
	"strings"
	"testing"
	"time"

	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/oklog/ulid/v2"
	"github.com/stretchr/testify/require"
)

const voiceLine = "Артист — Запись"

func attachable() domain.Voice {
	return domain.Voice{
		Id: ulid.Make().String(), UserId: "liar", AudioKey: strings.Repeat("a", 64), Speaker: "Артист", Title: "Запись",
		DurationMs: 1000, Size: 10,
	}
}

func TestVoice_AlbumIsRenamedAndDeletedAsAWhole(t *testing.T) {
	repo, owner := newVoiceTestRepo(t), voiceOwner("me")
	library := newVoiceLibrary(repo, plentyOfSpace)
	for i, name := range []string{"Анна - 1.mp3", "Анна - 2.mp3", "Борис - 3.mp3"} {
		voice := uploadTestVoice(t, library, name, testMP3(100, byte(i+1))).Voice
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
	library := newVoiceLibrary(newVoiceTestRepo(t), plentyOfSpace)
	voice := attachable()
	get := func(userId string) *domain.Voice {
		out, err := StreamGetVoiceStatusHandler(voiceNode{}, library)(marshal(t, event.GetVoiceStatusEvent{UserId: userId}), strangerStream())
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
	h := StreamVoiceUpdateHandler(userRepo, newVoiceLibrary(newVoiceTestRepo(t), plentyOfSpace))
	update := marshal(t, event.VoiceUpdateEvent{UserId: "author-1", Voices: []domain.Voice{attachable()}})
	_, err := h(update, author)
	require.NoError(t, err)
	_, err = h(update, strangerStream())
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
	out, err := h(marshal(t, event.NewTweetEvent{UserId: "me", Voices: []domain.Voice{attachable(), {Id: "x"}}}), nil)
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
	source, err := f.tweetRepo.Create("bob", domain.Tweet{UserId: "bob", Text: voiceLine, Voices: []domain.Voice{attachable()}, CreatedAt: time.Now()})
	require.NoError(t, err)
	by := f.owner
	h := StreamNewReTweetHandler(f.users, f.tweetRepo, f.timeline, stubModerationNotifier{}, f.streamer)
	_, err = h(marshal(t, event.NewRetweetEvent{Id: source.Id, UserId: "bob", Text: source.Text, RetweetedBy: &by, CreatedAt: time.Now()}), f.conn)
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
		Id: "r", RootId: parentId, ParentId: &parentId, ParentUserId: &parentUserId, UserId: f.owner, Voices: []domain.Voice{attachable()},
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
