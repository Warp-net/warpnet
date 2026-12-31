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
	"crypto/ed25519"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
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
	}), circle{}.isFriend)
	var got []string
	for _, v := range ranked {
		got = append(got, v.AudioKey)
	}
	require.Equal(t, []string{"two", "of a friend", "one", "long"}, got)
	require.Equal(t, "Маяк", ranked[0].Title)
	require.Equal(t, 2, ranked[0].Holders)
}

type searchNet struct {
	mx     sync.Mutex
	nodes  map[string]*testNode // by the node id
	asked  []string
	before func(nodeId string)
}

type testNode struct {
	*Searcher
	net *searchNet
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

type circle struct{}

func (circle) IsFollowing(_, userId string) bool { return strings.HasPrefix(userId, "friend") }

func (circle) isFriend(userId string) bool { return strings.HasPrefix(userId, "friend") }

func (circle) IsBlocked(_, userId string) (bool, error) {
	return strings.HasPrefix(userId, "blocked"), nil
}

func (n *testNode) Peers() (ids []warpnet.WarpPeerID) {
	for nodeId, other := range n.net.nodes {
		if other != n {
			ids = append(ids, warpnet.FromStringToPeerID(nodeId))
		}
	}
	return ids
}

func (n *testNode) GetByNodeID(nodeId string) (domain.User, error) {
	other := n.net.nodes[nodeId]
	if other.ownerId == "relay" {
		return domain.User{}, database.ErrUserNotFound
	}
	return domain.User{Id: other.ownerId, NodeId: nodeId}, nil
}

func (n *testNode) GenericStream(nodeId string, _ stream.WarpRoute, data any) ([]byte, error) {
	other := n.net.nodes[nodeId]
	n.net.mx.Lock()
	n.net.asked = append(n.net.asked, other.ownerId)
	n.net.mx.Unlock()
	if n.net.before != nil {
		n.net.before(nodeId)
	}
	if other.ownerId == "away" {
		return nil, warpnet.ErrNodeIsOffline
	}
	resp, err := other.SearchOwn(data.(event.SearchVoicesEvent).Query)
	if err != nil {
		return nil, err
	}
	return json.Marshal(resp)
}

func newSearchNet() *searchNet { return &searchNet{nodes: map[string]*testNode{}} }

func (s *searchNet) add(t testing.TB, userId string, voices ...domain.Voice) *testNode {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	libKey, err := crypto.UnmarshalEd25519PublicKey(pub)
	require.NoError(t, err)
	id, err := peer.IDFromPublicKey(libKey)
	require.NoError(t, err)

	for i := range voices {
		voices[i].UserId = userId
	}
	n := &testNode{net: s}
	n.Searcher = NewSearcher(userId, &memoryStore{voices: voices}, n, circle{}, circle{}, n, n)
	s.nodes[id.String()] = n
	t.Cleanup(n.Close)
	return n
}

func newTrackVoice(speaker, title string) domain.Voice {
	return domain.Voice{
		Id: ulid.Make().String(), Speaker: speaker, Title: title, DurationMs: 200000, Size: 1000,
		AudioKey: fmt.Sprintf("%064x", rand.Uint64()),
	}
}

func listShown(resp event.FoundVoicesResponse) (list []string) {
	for _, voice := range slices.Concat(resp.Near, resp.Network) {
		list = append(list, voice.UserId+": "+voice.Title)
	}
	return list
}

func TestSearch_AsksConnectedUsersAndNobodyElse(t *testing.T) {
	net := newSearchNet()
	seeker := net.add(t, "seeker", newTrackVoice("Ветер", "Маяк мой"))
	for _, userId := range []string{"stranger", "blocked", "friend", "away", "relay"} {
		net.add(t, userId, newTrackVoice("Ветер", "Маяк"), newTrackVoice("Дождь", "Осень"))
	}
	resp, err := seeker.SearchNetwork("маяки ВЕТЕР")
	require.NoError(t, err)
	require.False(t, resp.IsLimited)
	require.ElementsMatch(t, []string{"stranger", "friend", "away"}, net.asked)
	require.Len(t, resp.Near, 2)
	require.Equal(t, []string{"stranger: Маяк"}, listShown(event.FoundVoicesResponse{Network: resp.Network}))
	require.ElementsMatch(t, []string{"seeker: Маяк мой", "friend: Маяк", "stranger: Маяк"}, listShown(resp))

	_, err = seeker.SearchNetwork("ма")
	require.NoError(t, err)
	_, err = seeker.SearchNetwork(" маяки ветер ")
	require.NoError(t, err)
	require.Len(t, net.asked, 3)
	local, err := seeker.SearchLocal("маяк")
	require.NoError(t, err)
	require.Len(t, listShown(local), 3)
}

func TestSearch_FriendsAreAskedFirst(t *testing.T) {
	net := newSearchNet()
	seeker := net.add(t, "seeker")
	for i := range maxAskedNodes {
		net.add(t, fmt.Sprintf("stranger%d", i))
	}
	for i := range 3 {
		net.add(t, fmt.Sprintf("friend%d", i))
	}
	users := seeker.chooseUsers()
	require.Len(t, users, maxAskedNodes)
	for i, user := range users {
		require.Equal(t, i < 3, strings.HasPrefix(user.Id, "friend"), i)
	}
}

func TestSearch_AnswersAreChecked(t *testing.T) {
	net := newSearchNet()
	seeker := net.add(t, "seeker")
	liar := net.add(t, "liar", newTrackVoice("Ветер", "Маяк"))
	answers := make(chan []domain.Voice, 1)
	seeker.askNode(domain.User{Id: "liar", NodeId: findNodeId(net, liar)}, "маяк", newQueryTags("другое"), answers)
	require.Empty(t, <-answers)

	seeker.askNode(domain.User{Id: "another", NodeId: findNodeId(net, liar)}, "маяк", newQueryTags("маяк"), answers)
	require.Equal(t, "another", (<-answers)[0].UserId)
}

func findNodeId(net *searchNet, wanted *testNode) string {
	for nodeId, node := range net.nodes {
		if node == wanted {
			return nodeId
		}
	}
	return ""
}

func TestSearch_OnlyFoundVoicesAreRemembered(t *testing.T) {
	net := newSearchNet()
	seeker := net.add(t, "seeker")
	resp, err := seeker.SearchNetwork("маяк")
	require.NoError(t, err)
	require.Empty(t, listShown(resp))

	net.add(t, "stranger", newTrackVoice("Ветер", "Маяк"))
	for range 2 {
		resp, err = seeker.SearchNetwork("маяк")
		require.NoError(t, err)
		require.Equal(t, []string{"stranger: Маяк"}, listShown(resp))
	}
	require.Len(t, net.asked, 1)
}

func TestSearch_OwnSearchesAreLimited(t *testing.T) {
	seeker := newSearchNet().add(t, "seeker")
	for range 10 {
		resp, err := seeker.SearchNetwork("маяк")
		require.NoError(t, err)
		require.False(t, resp.IsLimited)
	}
	resp, err := seeker.SearchNetwork("маяк")
	require.NoError(t, err)
	require.True(t, resp.IsLimited)
}

func TestSearch_SilentNodesDoNotHoldTheAnswer(t *testing.T) {
	net := newSearchNet()
	seeker := net.add(t, "seeker")
	seeker.askTimeout = 200 * time.Millisecond
	silent := map[string]bool{}
	for i := range 6 {
		n := net.add(t, fmt.Sprintf("friend%d", i), newTrackVoice("Ветер", "Маяк"))
		silent[findNodeId(net, n)] = i < 3
	}
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	net.before = func(nodeId string) {
		if silent[nodeId] {
			<-release
		}
	}
	started := time.Now()
	voices := seeker.askNodes("маяк", newQueryTags("маяк"))
	require.Less(t, time.Since(started), 2*time.Second)
	require.Len(t, voices, 3)
}

func TestSearch_LocalAnswerOnTenThousandVoices(t *testing.T) {
	voices := make([]domain.Voice, 0, 10000)
	for u := range 10 {
		for i := range 1000 {
			voice := newTrackVoice(fmt.Sprintf("Speaker %d", i%50), fmt.Sprintf("Запись номер %d", i))
			voice.UserId = fmt.Sprintf("user%d", u)
			voices = append(voices, voice)
		}
	}
	s := NewSearcher("seeker", &memoryStore{voices: voices}, nil, circle{}, circle{}, nil, nil)
	t.Cleanup(s.Close)
	started := time.Now()
	resp, err := s.SearchLocal("запись")
	require.NoError(t, err)
	require.Len(t, resp.Network, maxFoundVoices)
	t.Logf("everything matches in %s", time.Since(started))
	require.Less(t, time.Since(started), 15*time.Second)
}
