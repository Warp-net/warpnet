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
package voicenote

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/database/local-store"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/Warp-net/warpnet/security"
	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/oklog/ulid/v2"
	"github.com/stretchr/testify/require"
)

func matches(query, name string) bool {
	return isMatching(queryWords(query), wordsOf(name), false)
}

func TestWords_Matching(t *testing.T) {
	const greeting = "поздравление с новым годом"
	for _, query := range []string{
		"поздравления новый год", "новым годом поздравление", "ПОЗДРАВЛЕНИЕ С НОВЫМ ГОДОМ", "поздравление_с_новым_годом",
		"поздравление-с-новым-годом", "pozdravlenie s novym godom", "на поздравление", "поздравление",
	} {
		require.True(t, matches(query, greeting), query)
	}
	for _, query := range []string{"поздравить", "новость", "поздравление днём", "с", ""} {
		require.False(t, matches(query, greeting), query)
	}
	require.True(t, matches("поздравление с новым годом", "pozdravlenie_s_novym_godom"))
	require.True(t, matches("новым годом", "pozdravlenie_s_novym_godom"))
	require.False(t, matches("новый год", "pozdravlenie_s_novym_godom"))
	require.True(t, matches("8 марта", "С 8 Марта, мама!"))
	require.False(t, matches("8 марта", "Марта поёт"))
	require.True(t, matches("елка", "Ёлка"))
	require.True(t, matches("Ёлки", "елка"))
	require.True(t, matches("andrei", "Андре\u0438\u0306"))
	for _, same := range [][]string{
		{"Кино", "KINO"}, {"Чёрный", "chernyy", "cherniy"}, {"Цой", "Tsoi", "tsoy"}, {"Björk", "bjork"}, {"Щука", "Shchuka", "schuka"},
		{"Don't", "Don’t", "dont"}, {"Metallica", "metalica"}, {"Макс", "Max"}, {"Хор", "khor"}, {"Юля", "yulya"}, {"Маяк", "Mayak"},
	} {
		for _, name := range same[1:] {
			require.True(t, matches(name, same[0]), name)
		}
	}
}

func TestWords_LastWordMayBeUnfinished(t *testing.T) {
	name := wordsOf("Поздравление с новым годом")
	require.False(t, isMatching(queryWords("новым поздр"), name, false))
	require.True(t, isMatching(queryWords("новым поздр"), name, true))
	require.False(t, isMatching(queryWords("поздр новым"), name, true))
	require.False(t, isLongEnough("ab"))
	require.True(t, isLongEnough("я ты"))
}

func TestWords_TwoHundredTypicalFileNames(t *testing.T) {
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
			if matches(form[1], person+" - "+form[0]+".mp3") {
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

func TestWordSet(t *testing.T) {
	var words []string
	for i := range 2500 {
		words = append(words, fmt.Sprintf("word%d", i))
	}
	set := newWordSet(words)
	require.True(t, set.isValid())
	require.Equal(t, 5000, len(set))
	for _, word := range words {
		require.True(t, set.has(hashWord(word)))
	}
	wrong := 0
	for i := range 10000 {
		if set.has(hashWord(fmt.Sprintf("other%d", i))) {
			wrong++
		}
	}
	require.Less(t, wrong, 20)

	for count := range 200 {
		small := make([]string, count)
		for i := range small {
			small[i] = fmt.Sprintf("%d of %d", i, count)
		}
		require.True(t, newWordSet(small).isValid(), count)
	}
	require.False(t, wordSet(slices.Repeat([]byte{0xFF}, 100)).isValid())
	require.False(t, wordSet{}.isValid())
	require.False(t, make(wordSet, maxWordSet+1).isValid())
}

func TestMergeAndRank(t *testing.T) {
	voice := func(userId, title, audio string) domain.Voice {
		return domain.Voice{UserId: userId, Speaker: "Ветер", Title: title, AudioKey: audio}
	}
	holders := map[string]int{"a": 1, "b": 2, "c": 9, "d": 1, "e": 50}
	ranked := mergeAndRank(queryWords("маяк"), toKnown(
		voice("x", "Старый маяк", "e"),
		voice("x", "Маяк", "a"),
		voice("x", "Свет маяка", "b"),
		voice("y", "Маяк", "b"),
		voice("x", "Маяк (Live)", "c"),
		voice("friend", "Маяк", "d"),
		voice("x", "Маяк", "a"),
	), func(audioKey string) int { return holders[audioKey] }, circle{}.isFriend)
	var got []string
	for _, v := range ranked {
		got = append(got, v.AudioKey)
	}
	require.Equal(t, []string{"b", "d", "a", "e", "c"}, got)
	require.Equal(t, "Маяк", ranked[0].Title)
	require.Equal(t, 2, ranked[0].Holders)
}

type searchNet struct {
	mx     sync.Mutex
	nodes  map[string]*testNode
	order  []string
	topic  []*testNode
	asked  []string
	before func(nodeId string) error
}

type testNode struct {
	*Searcher
	net    *searchNet
	key    ed25519.PrivateKey
	repo   *memoryStore
	isAway atomic.Bool
}

type memoryStore struct {
	mx      sync.Mutex
	onePage bool
	voices  []domain.Voice
	digests map[string][]byte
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

func (r *memoryStore) SetDigest(nodeId string, digest []byte, _ time.Duration) error {
	r.mx.Lock()
	defer r.mx.Unlock()
	r.digests[nodeId] = digest
	return nil
}

func (r *memoryStore) DeleteDigest(nodeId string) error {
	r.mx.Lock()
	defer r.mx.Unlock()
	delete(r.digests, nodeId)
	return nil
}

func (r *memoryStore) ListDigests(after string, isWanted func(string) bool, _ int) (list [][]byte, _ string, _ error) {
	r.mx.Lock()
	defer r.mx.Unlock()
	for _, nodeId := range slices.Sorted(maps.Keys(r.digests)) {
		if nodeId <= after || (isWanted != nil && !isWanted(nodeId)) {
			continue
		}
		list = append(list, r.digests[nodeId])
		if r.onePage {
			return list, nodeId, nil
		}
	}
	return list, event.EndCursor, nil
}

type knownUsers struct {
	mx    sync.Mutex
	users map[string]domain.User
}

func (u *knownUsers) Get(userId string) (domain.User, error) {
	u.mx.Lock()
	defer u.mx.Unlock()
	if user, ok := u.users[userId]; ok {
		return user, nil
	}
	return domain.User{}, database.ErrUserNotFound
}

func (u *knownUsers) Create(user domain.User) (domain.User, error) {
	u.mx.Lock()
	defer u.mx.Unlock()
	u.users[user.Id] = user
	return user, nil
}

type circle struct{}

func (circle) IsFollowing(_, userId string) bool { return strings.HasPrefix(userId, "friend") }

func (circle) isFriend(userId string) bool { return strings.HasPrefix(userId, "friend") }

func (circle) Trust(userId string) domain.Trust {
	return domain.Trust{IsTrusted: strings.HasPrefix(userId, "trusted")}
}

func (circle) IsBlocked(_, userId string) (bool, error) {
	return strings.HasPrefix(userId, "blocked"), nil
}

func (n *testNode) Peers() (ids []warpnet.WarpPeerID) {
	for _, nodeId := range n.net.order {
		if other := n.net.nodes[nodeId]; other != n && !other.isAway.Load() {
			ids = append(ids, warpnet.FromStringToPeerID(nodeId))
		}
	}
	return ids
}

func (n *testNode) Connectedness(id warpnet.WarpPeerID) network.Connectedness {
	if other, ok := n.net.nodes[id.String()]; ok && !other.isAway.Load() {
		return network.Connected
	}
	return network.NotConnected
}

func (n *testNode) Subscribers(string) []warpnet.WarpAddrInfo {
	return make([]warpnet.WarpAddrInfo, len(n.net.topic))
}

func (n *testNode) sign(msg event.Message, sentAt time.Time) []byte {
	msg.NodeId, msg.Timestamp = n.nodeId, sentAt.UTC()
	msg.Signature = security.Sign(n.key, msg.SigningBytes())
	data, _ := json.Marshal(msg)
	return data
}

func (n *testNode) Publish(msg event.Message, _ ...string) error {
	return n.spread(n.sign(msg, time.Now()))
}

func (n *testNode) spread(data []byte) error {
	author := warpnet.FromStringToPeerID(n.nodeId)
	if !n.IsDigestWanted(author, data) {
		return errors.New("not sent")
	}
	for _, other := range n.net.topic {
		if other.IsDigestWanted(author, data) {
			if err := other.AddDigest(data); err != nil {
				return err
			}
		}
	}
	return nil
}

func (n *testNode) IsRouteUnknown(string, stream.WarpRoute) bool { return false }

func (n *testNode) GenericStream(nodeId string, path stream.WarpRoute, data any) ([]byte, error) {
	other, ok := n.net.nodes[nodeId]
	if !ok || other.isAway.Load() {
		return nil, warpnet.ErrNodeIsOffline
	}
	if n.net.before != nil {
		if err := n.net.before(nodeId); err != nil {
			return nil, err
		}
	}
	switch path {
	case event.PUBLIC_GET_VOICE_SEARCH:
		n.net.mx.Lock()
		n.net.asked = append(n.net.asked, other.ownerId)
		n.net.mx.Unlock()
		ev := data.(event.SearchVoicesEvent)
		resp, err := other.SearchOwn(ev.Query, ev.IsLastPartial)
		if err != nil {
			return nil, err
		}
		return json.Marshal(resp)
	case event.PUBLIC_GET_VOICE_DIGESTS:
		ev := data.(event.GetVoiceDigestsEvent)
		resp, err := other.Digests(ev.Since, ev.Cursor)
		if err != nil {
			return nil, err
		}
		return json.Marshal(resp)
	case event.PUBLIC_GET_USER:
		return json.Marshal(domain.User{Id: other.ownerId, Username: other.ownerId})
	}
	return nil, errors.New("unknown route")
}

func newSearchNet() *searchNet { return &searchNet{nodes: map[string]*testNode{}} }

func (s *searchNet) add(t testing.TB, userId string, isListening bool, voices ...domain.Voice) *testNode {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	libKey, err := crypto.UnmarshalEd25519PublicKey(pub)
	require.NoError(t, err)
	id, err := peer.IDFromPublicKey(libKey)
	require.NoError(t, err)

	for i := range voices {
		voices[i].UserId = userId
	}
	n := &testNode{net: s, key: priv, repo: &memoryStore{voices: voices, digests: map[string][]byte{}}}
	n.Searcher = NewSearcher(userId, id.String(), n.repo, &knownUsers{users: map[string]domain.User{}}, circle{}, circle{}, circle{}, n, n, n)
	s.nodes[id.String()] = n
	s.order = append(s.order, id.String())
	if isListening {
		s.topic = append(s.topic, n)
	}
	t.Cleanup(n.Close)
	return n
}

func track(speaker, title string) domain.Voice {
	return domain.Voice{
		Id: ulid.Make().String(), Speaker: speaker, Title: title, DurationMs: 200000, Size: 1000,
		AudioKey: fmt.Sprintf("%064x", rand.Uint64()),
	}
}

func shown(resp event.FoundVoicesResponse) []string {
	return names(append(slices.Clone(resp.Near), resp.Network...))
}

func names(voices []domain.Voice) (list []string) {
	for _, voice := range voices {
		list = append(list, voice.UserId+": "+voice.Title)
	}
	return list
}

func TestDigest_IsSentOnChangeAtMostOnceADayAndRepeatedWeekly(t *testing.T) {
	net := newSearchNet()
	anna := net.add(t, "anna", true)
	boris := net.add(t, "boris", true)
	now := time.Now()

	require.NoError(t, anna.publishDigest(now))
	require.Empty(t, boris.digests)

	anna.repo.voices = []domain.Voice{{UserId: "anna", Title: "Маяк", AudioKey: "k"}, {UserId: "anna", Title: "Copy", AudioKey: "c", IsCopying: true}}
	anna.knownAt = time.Time{}
	require.NoError(t, anna.publishDigest(now))
	got := boris.digests[anna.nodeId]
	require.Equal(t, wordsVersion, got.version)
	require.True(t, got.words.hasAll(hashAsked(wordsOf("маяки"))))
	require.True(t, got.words.has(hashWord("k")))
	require.False(t, got.words.has(hashWord("c")))

	same := anna.digests[anna.nodeId].words
	other := newWordSet([]string{"new"})
	sentAt := anna.digests[anna.nodeId].sentAt
	require.False(t, anna.isDigestDue(1, other, sentAt.Add(23*time.Hour)))
	require.True(t, anna.isDigestDue(1, other, sentAt.Add(24*time.Hour)))
	require.False(t, anna.isDigestDue(1, same, sentAt.Add(6*24*time.Hour)))
	require.True(t, anna.isDigestDue(1, same, sentAt.Add(7*24*time.Hour)))

	boris.dropOldDigests(sentAt.Add(15 * 24 * time.Hour))
	require.Empty(t, boris.digests)
	require.Zero(t, boris.digestsSize)
}

func TestDigest_SurplusAndForgeriesAreNotForwarded(t *testing.T) {
	net := newSearchNet()
	anna := net.add(t, "anna", true)
	boris := net.add(t, "boris", true)
	author := warpnet.FromStringToPeerID(anna.nodeId)
	message := func(words wordSet, destination string) event.Message {
		body, _ := json.Marshal(event.VoiceDigest{UserId: "anna", WordsVersion: wordsVersion, Words: words})
		return event.Message{Body: body, Destination: destination}
	}
	good := message(newWordSet([]string{"a"}), event.VoiceDigestsTopic)
	now := time.Now()

	require.NoError(t, boris.AddDigest(anna.sign(good, now.Add(-19*time.Hour))))
	require.False(t, boris.IsDigestWanted(author, anna.sign(good, now)))
	require.NoError(t, boris.AddDigest(anna.sign(good, now.Add(-30*time.Hour))))
	require.WithinDuration(t, now.Add(-19*time.Hour), boris.digests[anna.nodeId].sentAt, time.Second)

	boris.forgetDigest(anna.nodeId)
	require.True(t, boris.IsDigestWanted(author, anna.sign(good, now)))
	require.False(t, boris.IsDigestWanted(warpnet.FromStringToPeerID(boris.nodeId), anna.sign(good, now)))
	require.False(t, boris.IsDigestWanted(author, anna.sign(good, now.Add(time.Hour))))
	require.False(t, boris.IsDigestWanted(author, anna.sign(good, now.Add(-15*24*time.Hour))))
	require.False(t, boris.IsDigestWanted(author, anna.sign(message(newWordSet([]string{"a"}), event.PUBLIC_POST_VOICE_UPDATE), now)))
	require.False(t, boris.IsDigestWanted(author, anna.sign(message(slices.Repeat([]byte{0xFF}, 64), event.VoiceDigestsTopic), now)))
	forged := strings.Replace(string(anna.sign(good, now)), anna.nodeId, boris.nodeId, 1)
	require.False(t, boris.IsDigestWanted(warpnet.FromStringToPeerID(boris.nodeId), []byte(forged)))
	require.ErrorIs(t, boris.AddDigest([]byte(forged)), ErrMalformedDigest)
}

func TestDigest_NewcomerLearnsFromNeighbours(t *testing.T) {
	net := newSearchNet()
	anna := net.add(t, "anna", true, track("Ветер", "Маяк"))
	boris := net.add(t, "boris", true, track("Дождь", "Осень"))
	require.NoError(t, anna.publishDigest(time.Now()))
	require.NoError(t, boris.publishDigest(time.Now()))
	anna.repo.onePage, boris.repo.onePage = true, true

	clara := net.add(t, "clara", false)
	clara.pagePause = 0
	require.True(t, clara.syncDigests())
	require.Contains(t, clara.digests, anna.nodeId)
	require.Contains(t, clara.digests, boris.nodeId)
	clara.pagePause = time.Hour
	clara.Close()
	require.NoError(t, clara.fetchDigests(anna.nodeId, time.Time{}))

	again := NewSearcher("clara", clara.nodeId, clara.repo, clara.users, circle{}, circle{}, circle{}, clara, clara, clara)
	require.NoError(t, again.loadDigests())
	require.Contains(t, again.digests, anna.nodeId)
	page, err := again.Digests(time.Now(), "")
	require.NoError(t, err)
	require.Empty(t, page.Digests)
}

func TestSearch_FriendsAreAskedFirstAndBlockedNever(t *testing.T) {
	net := newSearchNet()
	seeker := net.add(t, "seeker", true, track("Ветер", "Маяк мой"))
	for _, userId := range []string{"stranger", "blocked", "trusted", "friend", "away"} {
		n := net.add(t, userId, true, track("Ветер "+userId, "Маяк"))
		require.NoError(t, n.publishDigest(time.Now()))
		n.isAway.Store(userId == "away")
	}
	silent := net.add(t, "quiet", true, track("Дождь", "Осень"))
	require.NoError(t, silent.publishDigest(time.Now()))

	var order []string
	for _, d := range seeker.candidates(hashAsked(queryWords("маяк")), 10) {
		order = append(order, d.userId)
	}
	require.Equal(t, []string{"friend", "trusted", "stranger", "away"}, order)

	copied := net.nodes[silent.nodeId].repo.voices[0]
	copied.UserId = "seeker"
	seeker.repo.voices = append(seeker.repo.voices, copied)
	resp, err := seeker.SearchNetwork("осень")
	require.NoError(t, err)
	require.Equal(t, []string{"seeker: Осень"}, shown(resp))
	net.asked = nil

	resp, err = seeker.SearchNetwork("маяк ВЕТЕР")
	require.NoError(t, err)
	require.False(t, resp.IsLimited)
	require.Equal(t, "seeker: Маяк мой", shown(resp)[0])
	require.ElementsMatch(t, []string{"seeker: Маяк мой", "friend: Маяк", "trusted: Маяк", "stranger: Маяк"}, shown(resp))
	require.ElementsMatch(t, []string{"friend", "trusted", "stranger"}, net.asked)
	stranger, err := seeker.users.Get("stranger")
	require.NoError(t, err)
	require.NotEmpty(t, stranger.NodeId)

	_, err = seeker.SearchNetwork("ветер маяк")
	require.NoError(t, err)
	_, err = seeker.SearchNetwork("ма")
	require.NoError(t, err)
	_, err = seeker.SearchNetwork("маяк ВЕТЕР")
	require.NoError(t, err)
	require.Len(t, net.asked, 6)
}

func TestSearch_ForeignAnswersAreChecked(t *testing.T) {
	net := newSearchNet()
	seeker := net.add(t, "seeker", true)
	liar := net.add(t, "liar", true, track("Ветер", "Маяк"))
	require.NoError(t, liar.publishDigest(time.Now()))
	seeker.users.Create(domain.User{Id: "liar", NodeId: "another-node"})
	resp, err := seeker.SearchNetwork("маяк")
	require.NoError(t, err)
	require.Empty(t, shown(resp))
	require.Equal(t, 1, seeker.misses[liar.nodeId])

	net = newSearchNet()
	seeker = net.add(t, "seeker", true)
	liar = net.add(t, "liar", true, track("Ветер", "Маяк"))
	require.NoError(t, liar.publishDigest(time.Now()))
	voices, err := seeker.askNode(seeker.digests[liar.nodeId], event.SearchVoicesEvent{Query: "маяк"}, queryWords("другое"))
	require.NoError(t, err)
	require.Empty(t, voices)
}

func TestSearch_OwnAndForeignSearchesAreLimited(t *testing.T) {
	net := newSearchNet()
	seeker := net.add(t, "seeker", true)
	for i := range 10 {
		resp, err := seeker.SearchNetwork(fmt.Sprintf("query %d", i))
		require.NoError(t, err)
		require.False(t, resp.IsLimited)
	}
	resp, err := seeker.SearchNetwork("one more")
	require.NoError(t, err)
	require.True(t, resp.IsLimited)
	resp, err = seeker.SearchNetwork("query 3")
	require.NoError(t, err)
	require.False(t, resp.IsLimited)

	for range foreignSearches {
		seeker.foreign <- struct{}{}
	}
	own, err := seeker.SearchOwn("query", false)
	require.NoError(t, err)
	require.True(t, own.IsBusy)
}

func TestSearch_SilentNodesDoNotHoldTheAnswerAndGoLast(t *testing.T) {
	net := newSearchNet()
	seeker := net.add(t, "seeker", true)
	seeker.timeout = 200 * time.Millisecond
	var silent []string
	for i := range 6 {
		userId := fmt.Sprintf("friend%d", i)
		n := net.add(t, userId, true, track("Ветер", "Маяк"))
		require.NoError(t, n.publishDigest(time.Now()))
		if i < 3 {
			silent = append(silent, n.nodeId)
		}
	}
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	net.before = func(nodeId string) error {
		if slices.Contains(silent, nodeId) {
			<-release
		}
		return nil
	}
	for i := range missesPerPenalty {
		started := time.Now()
		voices := seeker.askNetwork("маяк", queryWords("маяк"))
		require.Less(t, time.Since(started), time.Second)
		require.Len(t, voices, 3, i)
	}
	order := seeker.candidates(hashAsked(queryWords("маяк")), 6)
	for _, d := range order[:3] {
		require.NotContains(t, silent, d.nodeId)
	}
}

func TestSearch_ModelOfThousandNodes(t *testing.T) {
	const (
		nodesCount = 1000
		catalog    = 30000
		perNode    = 60
		searches   = 300
	)
	random := rand.New(rand.NewPCG(1, 2))
	word := func() string { return fmt.Sprintf("w%d", int(random.ExpFloat64()*700)) }
	voices := make([]domain.Voice, catalog)
	for i := range voices {
		voices[i] = track(fmt.Sprintf("speaker%d %s", i/12, word()), word()+" "+word())
		voices[i].AudioKey = fmt.Sprintf("%064x", i)
	}
	popularity := rand.NewZipf(random, 1.1, 20, catalog-1)

	net := newSearchNet()
	seeker := net.add(t, "seeker", true)
	seeker.limits = nil
	owners := map[string][]*testNode{}
	size := 0
	for i := range nodesCount {
		var own []domain.Voice
		for range perNode {
			own = append(own, voices[popularity.Uint64()])
		}
		n := net.add(t, fmt.Sprintf("user%d", i), false, own...)
		require.NoError(t, n.publishDigest(time.Now()))
		size += len(seeker.digests[n.nodeId].words)
		n.isAway.Store(random.IntN(10) < 4)
		for _, voice := range own {
			owners[voice.AudioKey] = append(owners[voice.AudioKey], n)
		}
	}
	require.Len(t, seeker.digests, nodesCount)

	wanted, found := 0, 0
	var slowest time.Duration
	for wanted < searches {
		voice := voices[random.IntN(catalog)]
		if !slices.ContainsFunc(owners[voice.AudioKey], func(n *testNode) bool { return !n.isAway.Load() }) {
			continue
		}
		wanted++
		started := time.Now()
		resp, err := seeker.SearchNetwork(voice.Speaker + " " + voice.Title)
		require.NoError(t, err)
		slowest = max(slowest, time.Since(started))
		if slices.ContainsFunc(append(resp.Near, resp.Network...), func(s domain.Voice) bool { return s.AudioKey == voice.AudioKey }) {
			found++
		}
	}
	t.Logf("found %d of %d, asked %.1f nodes per search, slowest %s, digests take %d KB",
		found, wanted, float64(len(net.asked))/float64(wanted), slowest, size/1024)
	require.GreaterOrEqual(t, float64(found), 0.95*float64(wanted))
}

func TestSearch_LocalAnswerIsInstantOnTenThousandVoices(t *testing.T) {
	db, err := local_store.New(t.TempDir(), local_store.DefaultOptions())
	require.NoError(t, err)
	t.Cleanup(db.Close)
	require.NoError(t, database.NewAuthRepo(db, "test").Authenticate("test", "test"))
	repo := database.NewVoiceRepo(db)
	const perUser = 1000
	for u := range 10 {
		voices := make([]domain.Voice, perUser)
		for i := range voices {
			voices[i] = track(fmt.Sprintf("Speaker %d", i%50), fmt.Sprintf("Запись номер %d", i))
			voices[i].UserId = fmt.Sprintf("user%d", u)
		}
		require.NoError(t, repo.SetForeignVoices(fmt.Sprintf("user%d", u), 0, voices))
	}
	net := newSearchNet()
	seeker := net.add(t, "seeker", true)
	s := NewSearcher("seeker", seeker.nodeId, repo, seeker.users, circle{}, circle{}, circle{}, seeker, seeker, seeker)
	t.Cleanup(s.Close)
	first := time.Now()
	resp, err := s.SearchLocal("speaker 7 запись")
	require.NoError(t, err)
	require.NotEmpty(t, shown(resp))
	t.Logf("first %s", time.Since(first))
	next := time.Now()
	_, err = s.SearchLocal("speaker 7 запись номер")
	require.NoError(t, err)
	t.Logf("next %s", time.Since(next))
	require.Less(t, time.Since(next), 300*time.Millisecond)
	require.Less(t, next.Sub(first), 1500*time.Millisecond)

	for i := range 10000 {
		nodeId := fmt.Sprintf("node%d", i)
		s.keepDigest(digest{nodeId: nodeId, userId: nodeId, version: wordsVersion, words: newWordSet([]string{nodeId, "запись"})})
	}
	broad := time.Now()
	resp, err = s.SearchLocal("запись")
	require.NoError(t, err)
	require.Len(t, resp.Network, maxFoundVoices)
	t.Logf("everything matches %s", time.Since(broad))
	require.Less(t, time.Since(broad), time.Second)
}

func TestDigest_LargestStrangersAreDroppedFirst(t *testing.T) {
	net := newSearchNet()
	seeker := net.add(t, "seeker", true)
	keep := func(userId string, size int) {
		seeker.keepDigest(digest{nodeId: userId, userId: userId, words: make(wordSet, size)})
	}
	keep("friend", maxDigestsSize/2)
	keep("greedy", maxDigestsSize/2)
	keep("modest", 5000)
	require.NoError(t, seeker.dropExtraDigests())
	require.NotContains(t, seeker.digests, "greedy")
	require.Len(t, seeker.digests, 2)
	require.Equal(t, maxDigestsSize/2+5000, seeker.digestsSize)
}

func TestDigest_FiveHundredVoicesFitNineKilobytes(t *testing.T) {
	random := rand.New(rand.NewPCG(3, 4))
	subjects := []string{"поздравление", "сказка", "рецепт", "дорога", "прогулка", "рассказ", "песня", "разговор", "лекция", "письмо"}
	voices := make([]domain.Voice, 500)
	for i := range voices {
		voices[i] = track("Автор "+string(rune('а'+random.IntN(30)))+"нна", fmt.Sprintf(
			"%s про слово%d и тему%d %d", subjects[random.IntN(len(subjects))], random.IntN(300), random.IntN(300), i,
		))
	}
	set := newWordSet(digestWords(voices))
	t.Logf("%d bytes for %d voices", len(set), len(voices))
	require.LessOrEqual(t, len(set), 9<<10)
}

func TestSearch_UnfinishedLastWordIsCheckedByTheNodes(t *testing.T) {
	net := newSearchNet()
	seeker := net.add(t, "seeker", true)
	anna := net.add(t, "anna", true, track("", "Поздравление с новым годом"), track("", "Новым друзьям"))
	require.NoError(t, anna.publishDigest(time.Now()))
	resp, err := seeker.SearchNetwork("новым поздр")
	require.NoError(t, err)
	require.Equal(t, []string{"anna: Поздравление с новым годом"}, shown(resp))
	resp, err = seeker.SearchNetwork("поздр")
	require.NoError(t, err)
	require.Len(t, net.asked, 1)
	require.Equal(t, []string{"anna: Поздравление с новым годом"}, shown(ignoringError(seeker.SearchLocal("поздравления"))))
}

func ignoringError(resp event.FoundVoicesResponse, _ error) event.FoundVoicesResponse { return resp }

func TestSearch_AnotherWordsVersionIsNotAsked(t *testing.T) {
	net := newSearchNet()
	seeker := net.add(t, "seeker", true)
	seeker.keepDigest(digest{nodeId: "new", userId: "new", version: wordsVersion + 1, words: newWordSet([]string{"maiak"})})
	require.Empty(t, seeker.candidates(hashAsked(queryWords("маяк")), 5))
}
