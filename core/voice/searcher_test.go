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
	"fmt"
	"math/rand/v2"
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

func isNameMatching(query, name string) bool {
	return isMatching(newQueryTags(query), newAudioTags(name))
}

func TestAudioTags_Matching(t *testing.T) {
	const greeting = "поздравление с новым годом"
	for _, query := range []string{
		"поздравления новый год", "новым годом поздравление", "ПОЗДРАВЛЕНИЕ С НОВЫМ ГОДОМ", "поздравление_с_новым_годом",
		"поздравление-с-новым-годом", "pozdravlenie s novym godom", "на поздравление", "поздравление",
	} {
		require.True(t, isNameMatching(query, greeting), query)
	}
	for _, query := range []string{"поздравить", "новость", "поздравление днём", "с", ""} {
		require.False(t, isNameMatching(query, greeting), query)
	}
	require.True(t, isNameMatching("поздравление с новым годом", "pozdravlenie_s_novym_godom"))
	require.True(t, isNameMatching("новым годом", "pozdravlenie_s_novym_godom"))
	require.False(t, isNameMatching("новый год", "pozdravlenie_s_novym_godom"))
	require.True(t, isNameMatching("8 марта", "С 8 Марта, мама!"))
	require.False(t, isNameMatching("8 марта", "Марта поёт"))
	require.True(t, isNameMatching("елка", "Ёлка"))
	require.True(t, isNameMatching("Ёлки", "елка"))
	require.True(t, isNameMatching("andrei", "Андре\u0438\u0306"))
	for _, same := range [][]string{
		{"Кино", "KINO"}, {"Чёрный", "chernyy", "cherniy"}, {"Цой", "Tsoi", "tsoy"}, {"Björk", "bjork"}, {"Щука", "Shchuka", "schuka"},
		{"Don't", "Don’t", "dont"}, {"Metallica", "metalica"}, {"Макс", "Max"}, {"Хор", "khor"}, {"Юля", "yulya"}, {"Маяк", "Mayak"},
	} {
		for _, name := range same[1:] {
			require.True(t, isNameMatching(name, same[0]), name)
		}
	}
}

func TestAudioTags_LastWordMayBeUnfinished(t *testing.T) {
	name := newAudioTags("Поздравление с новым годом")
	require.True(t, isMatching(newQueryTags("новым поздр"), name))
	require.False(t, isMatching(newQueryTags("поздр новым"), name))
	require.False(t, isLongEnough("ab"))
	require.True(t, isLongEnough("я ты"))
}

func TestAudioTags_TwoHundredTypicalFileNames(t *testing.T) {
	people := []string{"мама", "папа", "бабушка", "дедушка", "сестра", "брат", "подруга", "коллега", "учитель", "сосед"}
	forms := [][2]string{
		{"поздравление с днём рождения", "поздравления день рождения"},
		{"поздравление с новым годом", "поздравления новый год"},
		{"сказка на ночь", "сказки ночь"},
		{"рецепт яблочного пирога", "рецепты яблочный пирог"},
		{"напоминание про лекарства", "напоминания лекарство"},
		{"дорога до дачи", "дороги дача"},
		{"прогулка к старому маяку", "прогулки старый маяк"},
		{"рассказ о детстве", "рассказы детство"},
		{"колыбельная песня", "колыбельные песни"},
		{"инструкция к стиральной машине", "инструкции стиральная машина"},
		{"стихи для школьного концерта", "стихи школьный концерт"},
		{"голосовое из отпуска", "голосовые отпуск"},
		{"разговор о работе", "разговоры работа"},
		{"привет с моря", "приветы море"},
		{"первые слова ребёнка", "первое слово ребенок"},
		{"тост на свадьбу", "тосты свадьба"},
		{"лекция по истории", "лекции история"},
		{"интервью с соседом", "интервью соседи"},
		{"молитва перед сном", "молитвы сон"},
		{"объявление для жильцов", "объявления жильцы"},
	}
	total, found := 0, 0
	var missed []string
	for _, person := range people {
		for _, form := range forms {
			total++
			if isNameMatching(form[1], person+" - "+form[0]+".mp3") {
				found++
			} else if person == people[0] {
				missed = append(missed, form[1])
			}
		}
	}
	t.Logf("found %d of %d by other word forms, missed: %v", found, total, missed)
	require.Equal(t, 200, total)
	require.GreaterOrEqual(t, found, 170)
}

func TestMergeAndRank(t *testing.T) {
	voice := func(userId, title, audioKey string) domain.Voice {
		return domain.Voice{UserId: userId, Speaker: "Ветер", Title: title, AudioKey: audioKey}
	}
	ranked := mergeAndRank(newQueryTags("маяк"), indexVoices([]domain.Voice{
		voice("x", "Старый маяк", "long"),
		voice("y", "Старый маяк", "long"),
		voice("z", "Старый маяк", "long"),
		voice("x", "Маяк", "one"),
		voice("x", "Свет маяка", "two"),
		voice("y", "Маяк", "two"),
		voice("friend", "Маяк", "of a friend"),
		voice("x", "Маяк", "one"),
	}), testCircle{}.isFriend)
	var got []string
	for _, v := range ranked {
		got = append(got, v.AudioKey)
	}
	require.Equal(t, []string{"two", "of a friend", "one", "long"}, got)
	require.Equal(t, "Маяк", ranked[0].Title)
	require.Equal(t, 2, ranked[0].Holders)
}

type memoryStore struct {
	voices []domain.Voice
}

func (r *memoryStore) ListKnownVoices() ([]domain.Voice, error) { return r.voices, nil }

func (r *memoryStore) FindVoiceByAudio(userId, audioKey string) (domain.Voice, error) {
	for _, voice := range r.voices {
		if voice.UserId == userId && voice.AudioKey == audioKey {
			return voice, nil
		}
	}
	return domain.Voice{}, database.ErrVoiceNotFound
}

type testCircle struct{}

// peersOf gives the connected nodes, those of users have the names of the users.
type peersOf []string

func (p peersOf) Peers() (ids []warpnet.WarpPeerID) {
	for _, name := range p {
		ids = append(ids, warpnet.WarpPeerID(name))
	}
	return ids
}

func (p peersOf) Get(userId string) (domain.User, error) { return domain.User{Id: userId}, nil }

func (p peersOf) GetByNodeID(nodeId string) (domain.User, error) {
	for _, name := range p {
		if name != "relay" && warpnet.WarpPeerID(name).String() == nodeId {
			return domain.User{Id: name, NodeId: nodeId}, nil
		}
	}
	return domain.User{}, database.ErrUserNotFound
}

func (testCircle) IsFollowing(_, userId string) bool { return strings.HasPrefix(userId, "friend") }

func (testCircle) isFriend(userId string) bool { return strings.HasPrefix(userId, "friend") }

func (testCircle) IsBlocked(_, userId string) (bool, error) {
	return strings.HasPrefix(userId, "blocked"), nil
}

func newTestSearcher(voices ...domain.Voice) *searcher {
	repo := &memoryStore{voices: voices}
	return newSearcher("me", repo, newCircle("me", testCircle{}, testCircle{}), newOwnMarks("me", repo, newCopiedVoices("me", nil)))
}

func newTestPeers(connected ...string) *searchPeers {
	peers := peersOf(connected)
	return newSearchPeers(peers, peers, newCircle("me", testCircle{}, testCircle{}))
}

func newNamedVoice(userId, speaker, title string) domain.Voice {
	return domain.Voice{
		Id: ulid.Make().String(), UserId: userId, Speaker: speaker, Title: title, DurationMs: 200000, Size: 1000,
		AudioKey: fmt.Sprintf("%064x", rand.Uint64()),
	}
}

func listNames(voices []domain.Voice) (list []string) {
	for _, voice := range voices {
		list = append(list, voice.UserId+": "+voice.Title)
	}
	return list
}

func TestSearcher_FriendsApartFromStrangersAndNoBlocked(t *testing.T) {
	s := newTestSearcher(
		newNamedVoice("me", "Ветер", "Маяк мой"), newNamedVoice("friend", "Ветер", "Маяк"),
		newNamedVoice("stranger", "Ветер", "Маяк"), newNamedVoice("blocked", "Ветер", "Маяк"), newNamedVoice("me", "Дождь", "Осень"),
	)
	found, err := s.SearchKnown("маяки ВЕТЕР")
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"me: Маяк мой", "friend: Маяк"}, listNames(found.Near))
	require.Equal(t, []string{"stranger: Маяк"}, listNames(found.Network))
}

func TestSearcher_FoundOnOtherNodesIsCheckedAndRemembered(t *testing.T) {
	mine := newNamedVoice("me", "Ветер", "Маяк")
	s := newTestSearcher(mine)
	other := newNamedVoice("liar", "Ветер", "Старый маяк")
	copied := mine
	copied.Id = ulid.Make().String()
	resp, err := json.Marshal(event.SearchVoicesResponse{Voices: []domain.Voice{other, {Id: "../x", Title: "Маяк"}, copied}})
	require.NoError(t, err)
	s.AddFound("stranger", resp)
	s.AddFound("stranger", []byte(`{"message":"no"}`))
	for range 2 {
		found, err := s.SearchKnown("маяк")
		require.NoError(t, err)
		require.Equal(t, []string{"me: Маяк"}, listNames(found.Near))
		require.Equal(t, []string{"stranger: Старый маяк"}, listNames(found.Network))
	}
	found, err := s.SearchKnown("осень")
	require.NoError(t, err)
	require.Empty(t, found.Near)
	require.Empty(t, found.Network)
}

func TestSearcher_OthersFindOnlyReadyOwnVoices(t *testing.T) {
	copying := newNamedVoice("me", "Ветер", "Маяк недокачанный")
	copying.IsCopying = true
	s := newTestSearcher(newNamedVoice("me", "Ветер", "Маяк"), copying, newNamedVoice("friend", "Ветер", "Маяк"))
	found, err := s.SearchOwn("маяк")
	require.NoError(t, err)
	require.Equal(t, []string{"me: Маяк"}, listNames(found.Voices))
}

func TestSearchPeers_FollowedUsersGoFirst(t *testing.T) {
	connected := []string{"me", "relay", "blocked"}
	for i := range maxAskedUsers {
		connected = append(connected, fmt.Sprintf("stranger%d", i))
	}
	connected = append(connected, "friend1", "friend2", "friend3")
	users, err := newTestPeers(connected...).ChooseSearchPeers("маяк")
	require.NoError(t, err)
	require.Len(t, users, maxAskedUsers)
	for i, user := range users {
		prefix := "stranger"
		if i < 3 {
			prefix = "friend"
		}
		require.True(t, strings.HasPrefix(user.Id, prefix), user.Id)
	}
}

func TestSearchPeers_AskingIsLimited(t *testing.T) {
	peers := newTestPeers("friend")
	for _, query := range []string{"ма", "на из"} {
		_, err := peers.ChooseSearchPeers(query)
		require.ErrorIs(t, err, ErrShortQuery)
	}
	for range ownSearchesBurst {
		users, err := peers.ChooseSearchPeers("маяк")
		require.NoError(t, err)
		require.Len(t, users, 1)
	}
	_, err := peers.ChooseSearchPeers("маяк")
	require.ErrorIs(t, err, ErrTooManySearches)
}

func TestSearcher_TenThousandVoices(t *testing.T) {
	voices := make([]domain.Voice, 0, 10000)
	for i := range 10000 {
		voices = append(voices, newNamedVoice(fmt.Sprintf("user%d", i%10), fmt.Sprintf("Speaker %d", i%50), fmt.Sprintf("Запись номер %d", i)))
	}
	s := newTestSearcher(voices...)
	started := time.Now()
	found, err := s.SearchKnown("запись")
	require.NoError(t, err)
	require.Len(t, found.Network, maxFoundVoices)
	t.Logf("everything matches in %s", time.Since(started))
	require.Less(t, time.Since(started), 15*time.Second)
}
