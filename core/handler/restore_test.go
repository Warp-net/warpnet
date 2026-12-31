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
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Warp-net/warpnet/core/bridge"
	"github.com/Warp-net/warpnet/core/identity"
	"github.com/Warp-net/warpnet/core/restore"
	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/stretchr/testify/require"
)

type restoreAuthDouble struct {
	owner   domain.Owner
	keys    []ed25519.PrivateKey
	derived ed25519.PrivateKey
	pinned  ed25519.PrivateKey
	chain   []domain.NodeIdChange
	writes  *[]string
}

func (a *restoreAuthDouble) GetOwner() domain.Owner { return a.owner }
func (a *restoreAuthDouble) SetOwner(o domain.Owner) (domain.Owner, error) {
	*a.writes = append(*a.writes, "owner")
	a.owner = o
	return o, nil
}
func (a *restoreAuthDouble) SetNodeIdChanges(chain []domain.NodeIdChange) error {
	*a.writes = append(*a.writes, "chain")
	a.chain = chain
	return nil
}
func (a *restoreAuthDouble) ListNodePrivateKeys() []ed25519.PrivateKey { return a.keys }
func (a *restoreAuthDouble) ListSimpleNodePrivateKeys() ([]ed25519.PrivateKey, error) {
	return []ed25519.PrivateKey{a.derived}, nil
}
func (a *restoreAuthDouble) SetNodePrivateKey(key ed25519.PrivateKey) error {
	*a.writes = append(*a.writes, "key")
	a.pinned = key
	return nil
}

type restoreUsersDouble struct {
	members []domain.User
	created []domain.User
	writes  *[]string
}

func (u *restoreUsersDouble) Create(user domain.User) (domain.User, error) {
	if slices.ContainsFunc(u.created, func(known domain.User) bool { return known.Id == user.Id }) {
		return user, database.ErrUserAlreadyExists
	}
	*u.writes = append(*u.writes, "user")
	u.created = append(u.created, user)
	return user, nil
}
func (u *restoreUsersDouble) Delete(userId string) error {
	u.created = slices.DeleteFunc(u.created, func(known domain.User) bool { return known.Id == userId })
	return nil
}
func (u *restoreUsersDouble) List(_ *uint64, _ *string) ([]domain.User, string, error) {
	return u.members, event.EndCursor, nil
}
func (u *restoreUsersDouble) Get(userId string) (domain.User, error) {
	for _, known := range u.created {
		if known.Id == userId {
			return known, nil
		}
	}
	return domain.User{}, database.ErrUserNotFound
}
func (u *restoreUsersDouble) UpdateNodeId(_, _ string, user domain.User) (domain.User, error) {
	return user, nil
}

type restoreTweetsDouble struct {
	created []domain.Tweet
	writes  *[]string
}

func (r *restoreTweetsDouble) Create(_ string, tweet domain.Tweet) (domain.Tweet, error) {
	*r.writes = append(*r.writes, "tweet")
	r.created = append(r.created, tweet)
	return tweet, nil
}

func (r *restoreTweetsDouble) Get(_, tweetId string) (domain.Tweet, error) {
	for _, known := range r.created {
		if known.Id == tweetId {
			return known, nil
		}
	}
	return domain.Tweet{}, database.ErrTweetNotFound
}

type restoreMediaDouble struct{ images []string }

func (m *restoreMediaDouble) GetImage(_, key string) (domain.Base64Image, error) {
	for _, img := range m.images {
		if contentKeyOf(img) == key {
			return domain.Base64Image(img), nil
		}
	}
	return "", database.ErrMediaNotFound
}

func (m *restoreMediaDouble) SetImage(_ string, img domain.Base64Image) (domain.ImageKey, error) {
	m.images = append(m.images, string(img))
	return domain.ImageKey(contentKeyOf(string(img))), nil
}

type restoreFollowsDouble struct{ follows [][2]string }

func (f *restoreFollowsDouble) Follow(fromUserId, toUserId string) error {
	f.follows = append(f.follows, [2]string{fromUserId, toUserId})
	return nil
}

func (f *restoreFollowsDouble) IsFollowing(ownerId, otherUserId string) bool {
	return slices.Contains(f.follows, [2]string{ownerId, otherUserId})
}

type restorePeersDouble struct {
	users      map[string][]domain.User
	tweets     map[string][]domain.Tweet
	images     map[string]map[string]string
	followUser map[string]bool
	followedBy map[string]bool
	asked      map[string]int
	times      *[]time.Time
	// answer, when set and answering, stands in for the peer
	answer func(peer string, path stream.WarpRoute, data any) (any, error)
}

func (p restorePeersDouble) GenericStream(peer string, path stream.WarpRoute, data any) ([]byte, error) {
	if p.times != nil {
		*p.times = append(*p.times, time.Now())
	}
	if p.answer != nil {
		if resp, err := p.answer(peer, path, data); resp != nil || err != nil {
			bt, _ := json.Marshal(resp)
			return bt, err
		}
	}
	switch path {
	case event.PUBLIC_GET_USERS_SEARCH:
		if p.asked != nil {
			p.asked[peer]++
		}
		return json.Marshal(event.SearchUsersResponse{Users: p.users[peer], Cursor: event.EndCursor})
	case event.PUBLIC_GET_TWEETS:
		return json.Marshal(event.TweetsResponse{Tweets: p.tweets[peer], Cursor: event.EndCursor})
	case event.PUBLIC_GET_IMAGE:
		return json.Marshal(event.GetImageResponse{File: p.images[peer][data.(event.GetImageEvent).Key]})
	case event.PUBLIC_POST_IS_FOLLOWING:
		return json.Marshal(event.IsFollowingResponse{IsFollowing: p.followUser[peer]})
	case event.PUBLIC_POST_IS_FOLLOWER:
		return json.Marshal(event.IsFollowerResponse{IsFollower: p.followedBy[peer]})
	}
	return nil, warpnet.ErrNodeIsOffline
}

const (
	restoreSearchTime   = 2 * time.Minute
	restoreRequestDelay = time.Second
	restoreTweetPages   = 100
)

func newRestoreHandler(
	auth *restoreAuthDouble, users *restoreUsersDouble, tweets *restoreTweetsDouble,
	media *restoreMediaDouble, follows *restoreFollowsDouble, peers restorePeersDouble,
) warpnet.WarpHandlerFunc {
	restorer := restore.NewRestorer(auth, users, tweets, media, follows, peers)
	return StreamRestoreHandler(auth, restorer)
}

func newRestoreKey(t *testing.T) (ed25519.PrivateKey, string) {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	id, err := warpnet.IDFromPublicKey(key.Public().(ed25519.PublicKey))
	require.NoError(t, err)
	return key, id.String()
}

func runRestore(t *testing.T, auth *restoreAuthDouble, members []domain.User, peers restorePeersDouble) (any, error, *restoreUsersDouble, *restoreTweetsDouble, *restoreMediaDouble) {
	t.Helper()
	users := &restoreUsersDouble{members: members, writes: auth.writes}
	tweets := &restoreTweetsDouble{writes: auth.writes}
	media := &restoreMediaDouble{}
	restoreAccount := newRestoreHandler(auth, users, tweets, media, &restoreFollowsDouble{}, peers)
	var (
		resp any
		err  error
	)
	synctest.Test(t, func(*testing.T) { resp, err = restoreAccount([]byte(`{"user_id":"user"}`), nil) })
	return resp, err, users, tweets, media
}

func TestRestoreTakesTheAccountFromPeersThatAgree(t *testing.T) {
	_, strangerNodeId := newRestoreKey(t)
	derived, _ := newRestoreKey(t)
	_, p1 := newRestoreKey(t)
	_, p2 := newRestoreKey(t)
	avatar, avatarKey := imageWithMetadata(t, "user")
	forged := testImagePNG

	writes := []string{}
	auth := &restoreAuthDouble{keys: []ed25519.PrivateKey{testSignerKey}, derived: derived, writes: &writes}
	members := []domain.User{
		{Id: "p1", NodeId: p1},
		{Id: "p2", NodeId: p2},
		{Id: "gw", NodeId: bridge.GatewayNodeID()},
		{Id: "masto", NodeId: strangerNodeId, Network: "mastodon"},
		{Id: "gone", NodeId: strangerNodeId, IsOffline: true},
	}
	at := time.Now().UTC()
	account := domain.User{Id: "user", NodeId: testSignerID.String(), Username: "alice", AvatarKey: avatarKey, CreatedAt: at.Add(-time.Hour)}
	peers := restorePeersDouble{
		users: map[string][]domain.User{p1: {account}, p2: {account}},
		tweets: map[string][]domain.Tweet{
			p1: {{Id: "t1", UserId: "user", Text: "one", CreatedAt: at}, {Id: "t2", UserId: "user", Text: "two", CreatedAt: at}},
			p2: {{Id: "t1", UserId: "user", Text: "one", CreatedAt: at}, {Id: "t2", UserId: "user", Text: "forged", CreatedAt: at}, {Id: "t3", UserId: "user", Text: "three", CreatedAt: at}, {Id: "x", UserId: "mallory", Text: "not ours", CreatedAt: at}},
		},
		images: map[string]map[string]string{p1: {avatarKey: forged}, p2: {avatarKey: avatar}},
	}

	resp, err, users, tweets, media := runRestore(t, auth, members, peers)
	require.NoError(t, err)
	restored := resp.(event.RestoreResponse)
	require.Equal(t, "user", restored.User.Id)
	require.Equal(t, 2, restored.TweetsCount, "a tweet peers tell apart one to one is dropped")
	ids := []string{tweets.created[0].Id, tweets.created[1].Id}
	require.ElementsMatch(t, []string{"t1", "t3"}, ids)
	require.Equal(t, []string{avatar}, media.images, "only an image signed by the user's NodeId is kept")
	require.Len(t, users.created, 1)
	require.Equal(t, "alice", users.created[0].Username)
	require.Equal(t, testSignerKey, auth.pinned, "the key peers know stays the node's key")
	require.Equal(t, "user", auth.owner.UserId)
	require.Equal(t, account.CreatedAt, auth.owner.CreatedAt)
	require.Equal(t, "owner", writes[len(writes)-1], "the owner is written last: until then a login goes on restoring")
}

func TestRestoreByPhraseKeepsTheNewKeyAndTheChain(t *testing.T) {
	first, _ := newRestoreKey(t)
	oldKey, oldNodeId := newRestoreKey(t)
	newKey, _ := newRestoreKey(t)
	_, p1 := newRestoreKey(t)
	chain, err := identity.Chain(nil).Extend("user", nil, first, oldKey)
	require.NoError(t, err)

	writes := []string{}
	auth := &restoreAuthDouble{keys: []ed25519.PrivateKey{newKey, oldKey}, derived: newKey, writes: &writes}
	peers := restorePeersDouble{users: map[string][]domain.User{p1: {{Id: "user", NodeId: oldNodeId, NodeIdChanges: chain}}}}

	_, err, _, _, _ = runRestore(t, auth, []domain.User{{Id: "p1", NodeId: p1}}, peers)
	require.NoError(t, err, "one signed copy is enough")
	require.Nil(t, auth.pinned, "the phrase's key is an old one: the next login signs the change from it")
	require.Len(t, auth.chain, 1)
	require.Equal(t, "user", auth.owner.UserId)

	peers.users[p1][0].IsFrozen = true
	unproven := &restoreAuthDouble{keys: []ed25519.PrivateKey{newKey, oldKey}, derived: newKey, writes: &[]string{}}
	_, err, _, _, _ = runRestore(t, unproven, []domain.User{{Id: "p1", NodeId: p1}}, peers)
	require.NoError(t, err, "a peer's word freezes nobody")

	thief, thiefNodeId := newRestoreKey(t)
	stolen, err := identity.Chain(nil).Extend("user", nil, first, oldKey, thief)
	require.NoError(t, err)
	third, _ := newRestoreKey(t)
	ours, err := identity.Chain(nil).Extend("user", nil, first, oldKey, third, oldKey)
	require.NoError(t, err)
	_, p2 := newRestoreKey(t)
	peers.users = map[string][]domain.User{
		p1: {{Id: "user", NodeId: oldNodeId, NodeIdChanges: ours}},
		p2: {{Id: "user", NodeId: thiefNodeId, NodeIdChanges: stolen}},
	}
	frozen := &restoreAuthDouble{keys: []ed25519.PrivateKey{newKey, oldKey}, derived: newKey, writes: &[]string{}}
	_, err, _, _, _ = runRestore(t, frozen, []domain.User{{Id: "p1", NodeId: p1}, {Id: "p2", NodeId: p2}}, peers)
	require.ErrorIs(t, err, identity.ErrNodeIdChangeConflict, "two signed chains that part do")
	require.Empty(t, frozen.owner.UserId)
}

func TestRestoreLetsTheUserPickWhenPeersDisagree(t *testing.T) {
	derived, _ := newRestoreKey(t)
	_, p1 := newRestoreKey(t)
	_, p2 := newRestoreKey(t)
	members := []domain.User{{Id: "p1", NodeId: p1}, {Id: "p2", NodeId: p2}}
	at := testSignerID.String()

	writes := []string{}
	auth := &restoreAuthDouble{keys: []ed25519.PrivateKey{testSignerKey}, derived: derived, writes: &writes}
	disputed := restorePeersDouble{users: map[string][]domain.User{
		p1: {{Id: "user", NodeId: at}},
		p2: {{Id: "mallory", NodeId: at}},
	}}
	users := &restoreUsersDouble{members: members, writes: &writes}
	restoreAccount := newRestoreHandler(auth, users, &restoreTweetsDouble{writes: &writes}, &restoreMediaDouble{}, &restoreFollowsDouble{}, disputed)
	synctest.Test(t, func(t *testing.T) {
		resp, err := restoreAccount([]byte("{}"), nil)
		require.NoError(t, err)
		require.Len(t, resp.(event.RestoreResponse).Candidates, 2)
		_, err = restoreAccount([]byte(`{"user_id":"nobody"}`), nil)
		require.ErrorIs(t, err, restore.ErrUnknownCandidate)
	})
	require.Empty(t, writes, "nothing is written before the user picks")

	next, nextNodeId := newRestoreKey(t)
	moved, err := identity.Chain(nil).Extend("user", nil, testSignerKey, next)
	require.NoError(t, err)
	_, err, _, _, _ = runRestore(t, auth, members, restorePeersDouble{users: map[string][]domain.User{
		p1: {{Id: "user", NodeId: at}},
		p2: {{Id: "user", NodeId: nextNodeId, NodeIdChanges: moved}},
	}})
	require.ErrorIs(t, err, identity.ErrOldNodeId)
	require.Empty(t, writes)

	auth.owner.UserId = "someone else"
	_, err, _, _, _ = runRestore(t, auth, members, restorePeersDouble{})
	require.ErrorIs(t, err, errAccountRestored)
}

func TestRestoreAsksEveryPeerOnceAndSlowly(t *testing.T) {
	_, p1 := newRestoreKey(t)
	_, p2 := newRestoreKey(t)
	_, p3 := newRestoreKey(t)
	at := time.Now().UTC()
	account := domain.User{Id: "user", NodeId: testSignerID.String()}
	times := []time.Time{}
	peers := restorePeersDouble{
		users:  map[string][]domain.User{p2: {account}},
		tweets: map[string][]domain.Tweet{p2: {{Id: "t1", UserId: "user", Text: "one", CreatedAt: at}}},
		asked:  map[string]int{},
		times:  &times,
	}
	writes := []string{}
	auth := &restoreAuthDouble{keys: []ed25519.PrivateKey{testSignerKey}, derived: testSignerKey, writes: &writes}
	users := &restoreUsersDouble{members: []domain.User{{Id: "p1", NodeId: p1}, {Id: "p3", NodeId: p3}}, writes: &writes}
	restoreAccount := newRestoreHandler(auth, users, &restoreTweetsDouble{writes: &writes}, &restoreMediaDouble{}, &restoreFollowsDouble{}, peers)

	var resp any
	synctest.Test(t, func(t *testing.T) {
		var err error
		resp, err = restoreAccount([]byte("{}"), nil)
		require.NoError(t, err)
	})
	require.Empty(t, resp.(event.RestoreResponse).Candidates, "no peer knows the account yet")
	require.Equal(t, map[string]int{p1: 1, p3: 1}, peers.asked, "a NodeId the derived key repeats is searched once")
	require.Len(t, times, 2)
	requirePaced(t, times)
	times = times[:0]

	users.members = append(users.members, domain.User{Id: "p2", NodeId: p2})
	synctest.Test(t, func(t *testing.T) {
		var err error
		resp, err = restoreAccount([]byte("{}"), nil)
		require.NoError(t, err)
	})
	require.Equal(t, "user", resp.(event.RestoreResponse).Candidates[0].User.Id)
	require.Equal(t, map[string]int{p1: 1, p2: 1, p3: 1}, peers.asked, "the next call asks only the peers met since")
	require.Len(t, times, 1, "only the search of p2")
	synctest.Test(t, func(t *testing.T) {
		started := time.Now()
		var err error
		resp, err = restoreAccount([]byte(`{"user_id":"user"}`), nil)
		require.NoError(t, err)
		require.Less(t, time.Since(started), restoreSearchTime, "the picked user is not searched again")
	})
	require.Equal(t, "user", resp.(event.RestoreResponse).User.Id)
	times = times[1:]
	require.Len(t, times, 7, "a page of p2's tweets and two follow checks for each of the three members")
	requirePaced(t, times)
}

func requirePaced(t *testing.T, times []time.Time) {
	t.Helper()
	for i := 1; i < len(times); i++ {
		require.GreaterOrEqual(t, times[i].Sub(times[i-1]), restoreRequestDelay, "requests to peers keep a pause")
	}
}

func TestRestoreRunsOneAtATime(t *testing.T) {
	_, p1 := newRestoreKey(t)
	writes := []string{}
	auth := &restoreAuthDouble{keys: []ed25519.PrivateKey{testSignerKey}, derived: testSignerKey, writes: &writes}
	users := &restoreUsersDouble{members: []domain.User{{Id: "p1", NodeId: p1}}, writes: &writes}
	restoreAccount := newRestoreHandler(auth, users, &restoreTweetsDouble{writes: &writes}, &restoreMediaDouble{}, &restoreFollowsDouble{}, restorePeersDouble{})

	synctest.Test(t, func(t *testing.T) {
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, _ = restoreAccount([]byte("{}"), nil)
		}()
		synctest.Wait()
		_, err := restoreAccount([]byte("{}"), nil)
		require.ErrorIs(t, err, errRestoreRunning)
		<-done
		_, err = restoreAccount([]byte("{}"), nil)
		require.NoError(t, err, "the next restore starts once the first is over")
	})
}

func TestRestoreBringsBackFollowersAndFollowings(t *testing.T) {
	_, fan := newRestoreKey(t)
	_, idol := newRestoreKey(t)
	_, stranger := newRestoreKey(t)
	account := domain.User{Id: "user", NodeId: testSignerID.String()}
	peers := restorePeersDouble{
		users:      map[string][]domain.User{fan: {account}, idol: {account}},
		followUser: map[string]bool{fan: true},
		followedBy: map[string]bool{idol: true},
	}
	writes := []string{}
	auth := &restoreAuthDouble{keys: []ed25519.PrivateKey{testSignerKey}, derived: testSignerKey, writes: &writes}
	users := &restoreUsersDouble{members: []domain.User{
		{Id: "fan", NodeId: fan},
		{Id: "idol", NodeId: idol},
		{Id: "stranger", NodeId: stranger},
		{Id: "gw", NodeId: bridge.GatewayNodeID()},
	}, writes: &writes}
	follows := &restoreFollowsDouble{}
	restoreAccount := newRestoreHandler(auth, users, &restoreTweetsDouble{writes: &writes}, &restoreMediaDouble{}, follows, peers)

	var resp any
	synctest.Test(t, func(t *testing.T) {
		var err error
		resp, err = restoreAccount([]byte(`{"user_id":"user"}`), nil)
		require.NoError(t, err)
	})
	restored := resp.(event.RestoreResponse)
	require.Equal(t, "user", restored.User.Id)
	require.Equal(t, 1, restored.FollowersCount)
	require.Len(t, restored.Followings, 1)
	require.Equal(t, "idol", restored.Followings[0].User.Id)
	require.False(t, restored.Followings[0].IsSigned)
	require.Equal(t, [][2]string{{"fan", "user"}}, follows.follows,
		"a member says itself that the user follows it, so the following waits for the user's word")
	require.Equal(t, "owner", writes[len(writes)-1], "the owner is still written last")
}

func newRestoreMembers(t *testing.T, count int) []domain.User {
	t.Helper()
	var members []domain.User
	for i := range count {
		_, nodeId := newRestoreKey(t)
		members = append(members, domain.User{Id: fmt.Sprintf("p%d", i), NodeId: nodeId})
	}
	return members
}

func TestRestoreAsksThePeersBehindACrowdOfLiars(t *testing.T) {
	members := newRestoreMembers(t, 62)
	slices.SortFunc(members, func(a, b domain.User) int { return strings.Compare(a.NodeId, b.NodeId) })
	peers := restorePeersDouble{users: map[string][]domain.User{}}
	for _, liar := range members[:61] {
		peers.users[liar.NodeId] = []domain.User{{Id: "attackers-choice", NodeId: testSignerID.String()}}
	}
	peers.users[members[61].NodeId] = []domain.User{{Id: "user", NodeId: testSignerID.String()}}

	writes := []string{}
	auth := &restoreAuthDouble{keys: []ed25519.PrivateKey{testSignerKey}, derived: testSignerKey, writes: &writes}
	restoreAccount := newRestoreHandler(auth, &restoreUsersDouble{members: members, writes: &writes}, &restoreTweetsDouble{writes: &writes}, &restoreMediaDouble{}, &restoreFollowsDouble{}, peers)
	synctest.Test(t, func(t *testing.T) {
		resp, err := restoreAccount([]byte("{}"), nil)
		require.NoError(t, err)
		candidates := resp.(event.RestoreResponse).Candidates
		require.Len(t, candidates, 2, "the honest peer is heard")
		require.Equal(t, 61, candidates[0].PeersCount)
		require.False(t, candidates[0].IsSigned, "and the user is told that nobody signed it")
	})
	require.Empty(t, writes)
}

func TestRestoreCountsOnePeerOnce(t *testing.T) {
	members := newRestoreMembers(t, 1)
	liar := domain.User{Id: "user", NodeId: testSignerID.String()}
	peers := restorePeersDouble{users: map[string][]domain.User{members[0].NodeId: {liar, liar, liar}}}
	auth := &restoreAuthDouble{keys: []ed25519.PrivateKey{testSignerKey}, derived: testSignerKey, writes: &[]string{}}
	restoreAccount := newRestoreHandler(auth, &restoreUsersDouble{members: members, writes: auth.writes}, &restoreTweetsDouble{writes: auth.writes}, &restoreMediaDouble{}, &restoreFollowsDouble{}, peers)
	synctest.Test(t, func(t *testing.T) {
		resp, err := restoreAccount([]byte("{}"), nil)
		require.NoError(t, err)
		require.Equal(t, 1, resp.(event.RestoreResponse).Candidates[0].PeersCount)
	})
}

func TestRestoreAsksAPeerThatFailedAgain(t *testing.T) {
	members := newRestoreMembers(t, 1)
	for name, failure := range map[string]func() (any, error){
		"a broken connection": func() (any, error) { return nil, warpnet.ErrNodeIsOffline },
		"a rate limit": func() (any, error) {
			return event.ResponseError{Code: event.RateLimitErrorCode, Message: "slow down"}, nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			var asked int
			peers := restorePeersDouble{
				users: map[string][]domain.User{members[0].NodeId: {{Id: "user", NodeId: testSignerID.String()}}},
				answer: func(string, stream.WarpRoute, any) (any, error) {
					if asked++; asked <= 2 {
						return failure()
					}
					return nil, nil
				},
			}
			auth := &restoreAuthDouble{keys: []ed25519.PrivateKey{testSignerKey}, derived: testSignerKey, writes: &[]string{}}
			restoreAccount := newRestoreHandler(auth, &restoreUsersDouble{members: members, writes: auth.writes}, &restoreTweetsDouble{writes: auth.writes}, &restoreMediaDouble{}, &restoreFollowsDouble{}, peers)
			synctest.Test(t, func(t *testing.T) {
				resp, err := restoreAccount([]byte("{}"), nil)
				require.NoError(t, err)
				require.Len(t, resp.(event.RestoreResponse).Candidates, 1, "one failure does not hide the account")
				require.Equal(t, 3, asked, "the pause grows")
			})
		})
	}
}

func TestRestoreSearchesPastProfilesThatNameTheNodeId(t *testing.T) {
	members := newRestoreMembers(t, 1)
	peers := restorePeersDouble{answer: func(_ string, path stream.WarpRoute, data any) (any, error) {
		if path != event.PUBLIC_GET_USERS_SEARCH {
			return nil, nil
		}
		if *data.(event.SearchUsersEvent).Cursor == "" {
			return event.SearchUsersResponse{Cursor: "next", Users: []domain.User{{Id: "decoy", NodeId: "other", Bio: testSignerID.String()}}}, nil
		}
		return event.SearchUsersResponse{Cursor: event.EndCursor, Users: []domain.User{{Id: "user", NodeId: testSignerID.String()}}}, nil
	}}
	auth := &restoreAuthDouble{keys: []ed25519.PrivateKey{testSignerKey}, derived: testSignerKey, writes: &[]string{}}
	resp, err, _, _, _ := runRestore(t, auth, members, peers)
	require.NoError(t, err)
	require.Equal(t, "user", resp.(event.RestoreResponse).User.Id)
}

func TestRestoreSharesTheTimeAmongPeers(t *testing.T) {
	members := newRestoreMembers(t, 2)
	liar, honest := members[0].NodeId, members[1].NodeId
	at := time.Now().UTC()
	account := domain.User{Id: "user", NodeId: testSignerID.String()}
	var liarPages int
	peers := restorePeersDouble{
		users:      map[string][]domain.User{liar: {account}, honest: {account}},
		tweets:     map[string][]domain.Tweet{honest: {{Id: "mine", UserId: "user", Text: "mine", CreatedAt: at}}},
		followUser: map[string]bool{honest: true},
		answer: func(peer string, path stream.WarpRoute, _ any) (any, error) {
			if peer != liar || path != event.PUBLIC_GET_TWEETS {
				return nil, nil
			}
			liarPages++
			return event.TweetsResponse{
				Cursor: fmt.Sprint(liarPages),
				Tweets: []domain.Tweet{{Id: fmt.Sprint("junk", liarPages), UserId: "user", Text: "junk", CreatedAt: at}},
			}, nil
		},
	}
	auth := &restoreAuthDouble{keys: []ed25519.PrivateKey{testSignerKey}, derived: testSignerKey, writes: &[]string{}}
	resp, err, _, tweets, _ := runRestore(t, auth, members, peers)
	require.NoError(t, err)
	require.Equal(t, restoreTweetPages, liarPages, "endless pages end")
	require.True(t, slices.ContainsFunc(tweets.created, func(tweet domain.Tweet) bool { return tweet.Id == "mine" }))
	require.Equal(t, 1, resp.(event.RestoreResponse).FollowersCount)
}

func TestRestoreKeepsTheTweetVersionOfMostPeers(t *testing.T) {
	members := newRestoreMembers(t, 3)
	at := time.Now().UTC()
	account := domain.User{Id: "user", NodeId: testSignerID.String(), Username: "alice"}
	tweet := domain.Tweet{Id: "t1", UserId: "user", Text: "one", CreatedAt: at, Username: "alice", Network: "warpnet"}
	forged, swapped := tweet, tweet
	forged.Text = "forged"
	swapped.Id, swapped.ImageKeys, swapped.Network, swapped.Moderation = "t2", []string{"swapped"}, "mastodon", &domain.TweetModeration{}
	second := tweet
	second.Id = "t2"
	sold := domain.Tweet{Id: "sold", UserId: "user", CreatedAt: at, Price: &domain.Price{}}

	peers := restorePeersDouble{users: map[string][]domain.User{}, tweets: map[string][]domain.Tweet{
		members[0].NodeId: {forged, forged, forged, swapped},
		members[1].NodeId: {tweet, second, sold},
		members[2].NodeId: {tweet, second},
	}}
	for _, m := range members {
		peers.users[m.NodeId] = []domain.User{account}
	}
	auth := &restoreAuthDouble{keys: []ed25519.PrivateKey{testSignerKey}, derived: testSignerKey, writes: &[]string{}}
	_, err, _, tweets, _ := runRestore(t, auth, members, peers)
	require.NoError(t, err)
	require.Len(t, tweets.created, 2, "one peer neither forges nor hides a tweet, and a sponsored one has no content to restore")
	for _, restored := range tweets.created {
		require.Equal(t, "one", restored.Text)
		require.Empty(t, restored.ImageKeys)
		require.Empty(t, restored.Network)
		require.Nil(t, restored.Moderation)
	}
}

func TestRestoreChecksImagesOfAUserPeersCallBridged(t *testing.T) {
	members := newRestoreMembers(t, 1)
	_, avatarKey := imageWithMetadata(t, "user")
	peers := restorePeersDouble{
		users:  map[string][]domain.User{members[0].NodeId: {{Id: "user", NodeId: testSignerID.String(), Network: bridge.MastodonNetwork, AvatarKey: avatarKey}}},
		images: map[string]map[string]string{members[0].NodeId: {avatarKey: testImagePNG}},
	}
	auth := &restoreAuthDouble{keys: []ed25519.PrivateKey{testSignerKey}, derived: testSignerKey, writes: &[]string{}}
	_, err, users, _, media := runRestore(t, auth, members, peers)
	require.NoError(t, err)
	require.Empty(t, users.created[0].Network)
	require.Empty(t, media.images, "an unsigned image is refused")
}

func TestRestoreTellsThatTheOldDeviceStillAnswers(t *testing.T) {
	first, firstNodeId := newRestoreKey(t)
	newKey, _ := newRestoreKey(t)
	members := newRestoreMembers(t, 1)
	peers := restorePeersDouble{
		users: map[string][]domain.User{members[0].NodeId: {{Id: "user", NodeId: firstNodeId}}},
		answer: func(peer string, path stream.WarpRoute, _ any) (any, error) {
			if peer == firstNodeId && path == event.PUBLIC_GET_INFO {
				return warpnet.NodeInfo{ID: warpnet.FromStringToPeerID(firstNodeId), OwnerId: "user"}, nil
			}
			return nil, nil
		},
	}
	auth := &restoreAuthDouble{keys: []ed25519.PrivateKey{newKey, first}, derived: newKey, writes: &[]string{}}
	restoreAccount := newRestoreHandler(auth, &restoreUsersDouble{members: members, writes: auth.writes}, &restoreTweetsDouble{writes: auth.writes}, &restoreMediaDouble{}, &restoreFollowsDouble{}, peers)
	synctest.Test(t, func(t *testing.T) {
		resp, err := restoreAccount([]byte("{}"), nil)
		require.NoError(t, err)
		require.True(t, resp.(event.RestoreResponse).Candidates[0].IsOnline)
	})
}

func TestRestoreReplacesARecordGivenUnderTheSameUserId(t *testing.T) {
	members := newRestoreMembers(t, 1)
	writes := []string{}
	auth := &restoreAuthDouble{keys: []ed25519.PrivateKey{testSignerKey}, derived: testSignerKey, writes: &writes}
	users := &restoreUsersDouble{members: members, created: []domain.User{{Id: "user", NodeId: "stranger", Username: "forged"}}, writes: &writes}
	peers := restorePeersDouble{users: map[string][]domain.User{members[0].NodeId: {{Id: "user", NodeId: testSignerID.String(), Username: "alice"}}}}
	restoreAccount := newRestoreHandler(auth, users, &restoreTweetsDouble{writes: &writes}, &restoreMediaDouble{}, &restoreFollowsDouble{}, peers)
	synctest.Test(t, func(t *testing.T) {
		_, err := restoreAccount([]byte(`{"user_id":"user"}`), nil)
		require.NoError(t, err)
	})
	require.Len(t, users.created, 1)
	require.Equal(t, "alice", users.created[0].Username)
	require.Equal(t, testSignerID.String(), users.created[0].NodeId)
}

func TestRestoreBringsWhatIsMissingToANodeWithTheAccount(t *testing.T) {
	members := newRestoreMembers(t, 1)
	peer := members[0].NodeId
	at := time.Now().UTC()
	writes := []string{}
	auth := &restoreAuthDouble{owner: domain.Owner{UserId: "user"}, keys: []ed25519.PrivateKey{testSignerKey}, derived: testSignerKey, writes: &writes}
	own := domain.User{Id: "user", NodeId: testSignerID.String(), Username: "alice"}
	users := &restoreUsersDouble{members: members, created: []domain.User{own}, writes: &writes}
	image, imageKey := imageWithMetadata(t, "user")
	kept := domain.Tweet{Id: "kept", UserId: "user", Text: "edited here", CreatedAt: at, ImageKeys: []string{imageKey}}
	tweets := &restoreTweetsDouble{created: []domain.Tweet{kept}, writes: &writes}
	stale := kept
	stale.Text = "before the edit"
	peers := restorePeersDouble{
		users:      map[string][]domain.User{peer: {{Id: "user", NodeId: testSignerID.String(), Username: "forged"}}},
		tweets:     map[string][]domain.Tweet{peer: {stale, {Id: "missing", UserId: "user", Text: "two", CreatedAt: at}}},
		images:     map[string]map[string]string{peer: {imageKey: image}},
		followedBy: map[string]bool{peer: true},
	}
	media := &restoreMediaDouble{}
	restoreAccount := newRestoreHandler(auth, users, tweets, media, &restoreFollowsDouble{}, peers)
	var resp any
	synctest.Test(t, func(t *testing.T) {
		var err error
		resp, err = restoreAccount([]byte(`{"user_id":"user"}`), nil)
		require.NoError(t, err)
		require.Zero(t, resp.(event.RestoreResponse).TweetsCount)
		require.Equal(t, 1, resp.(event.RestoreResponse).UnsignedTweetsCount, "only a tweet the node lacks is counted")
		resp, err = restoreAccount([]byte(`{"user_id":"user","is_unsigned_allowed":true}`), nil)
		require.NoError(t, err)
	})
	require.Equal(t, 1, resp.(event.RestoreResponse).TweetsCount)
	require.Len(t, resp.(event.RestoreResponse).Followings, 1)
	require.Equal(t, "edited here", tweets.created[0].Text, "what the node has stays")
	require.Equal(t, []string{image}, media.images, "a tweet the node has gets its missing image")
	require.Equal(t, []domain.User{own}, users.created)
	require.Equal(t, []string{"tweet"}, writes, "the owner, the key and the chain stay")
}

// signedRestore restores an account whose profile is signed, with one honest
// peer against liars, and answers what came back.
func signedRestore(t *testing.T, request string, members []domain.User, peers restorePeersDouble) (event.RestoreResponse, *restoreTweetsDouble) {
	t.Helper()
	auth := &restoreAuthDouble{keys: []ed25519.PrivateKey{testSignerKey}, derived: testSignerKey, writes: &[]string{}}
	tweets := &restoreTweetsDouble{writes: auth.writes}
	restoreAccount := newRestoreHandler(auth, &restoreUsersDouble{members: members, writes: auth.writes}, tweets, &restoreMediaDouble{}, &restoreFollowsDouble{}, peers)
	var resp any
	synctest.Test(t, func(t *testing.T) {
		var err error
		resp, err = restoreAccount([]byte(request), nil)
		require.NoError(t, err)
	})
	return resp.(event.RestoreResponse), tweets
}

func signedAccount(t *testing.T) domain.User {
	t.Helper()
	account := domain.User{Id: "user", NodeId: testSignerID.String(), Username: "alice"}
	signed, err := identity.SignProfile(testSignerKey, account)
	require.NoError(t, err)
	account.SignedRecord = signed
	return account
}

func signedTweet(t *testing.T, key ed25519.PrivateKey, tweet domain.Tweet) domain.Tweet {
	t.Helper()
	signed, err := identity.SignTweet(key, tweet)
	require.NoError(t, err)
	tweet.SignedRecord = signed
	return tweet
}

func TestRestoreTrustsOneSignedTweetAgainstAnyNumberOfLiars(t *testing.T) {
	members := newRestoreMembers(t, 5)
	stranger, _ := newRestoreKey(t)
	created := time.Now().UTC().Add(-time.Hour)
	edited := created.Add(time.Minute)
	first := domain.Tweet{Id: "t1", UserId: "user", Text: "one", CreatedAt: created}
	second := first
	second.Text, second.UpdatedAt = "one, edited", &edited
	forged := first
	forged.Text = "send USDT"
	junk := domain.Tweet{Id: "junk", UserId: "user", Text: "junk", CreatedAt: created}
	carrier := signedTweet(t, testSignerKey, second)
	carrier.Text, carrier.ImageKeys = "a peer's own words", []string{"swapped"}
	borrowed := junk
	borrowed.SignedRecord = carrier.SignedRecord // a signature of another tweet

	peers := restorePeersDouble{users: map[string][]domain.User{}, tweets: map[string][]domain.Tweet{
		members[0].NodeId: {signedTweet(t, testSignerKey, first)},
		members[1].NodeId: {carrier},
	}}
	for i, m := range members {
		peers.users[m.NodeId] = []domain.User{signedAccount(t)}
		if i > 1 {
			peers.tweets[m.NodeId] = []domain.Tweet{signedTweet(t, stranger, forged), borrowed}
		}
	}

	resp, tweets := signedRestore(t, `{"user_id":"user"}`, members, peers)
	require.Len(t, tweets.created, 1)
	require.Equal(t, "one, edited", tweets.created[0].Text, "the newest signed version wins")
	require.Empty(t, tweets.created[0].ImageKeys)
	require.Equal(t, "alice", tweets.created[0].Username)
	require.Nil(t, tweets.created[0].SignedRecord)
	require.Equal(t, 1, resp.UnsignedTweetsCount, "an unsigned tweet is only counted")

	resp, tweets = signedRestore(t, `{"user_id":"user","is_unsigned_allowed":true}`, members, peers)
	require.Len(t, tweets.created, 2, "and comes when the user allows it")
	require.Zero(t, resp.UnsignedTweetsCount)
}

func TestRestoreMarksOnlyTheFollowsTheUserSigned(t *testing.T) {
	members := newRestoreMembers(t, 5)
	friend, impostor, unsigned, moved, thief := members[0], members[1], members[2], members[3], members[4]
	_, realNodeId := newRestoreKey(t)
	oldFriendKey, oldFriendNodeId := newRestoreKey(t)
	newFriendKey, newFriendNodeId := newRestoreKey(t)
	moved.NodeId = newFriendNodeId
	var err error
	moved.NodeIdChanges, err = identity.Chain(nil).Extend(moved.Id, nil, oldFriendKey, newFriendKey)
	require.NoError(t, err)
	members[3] = moved

	sign := func(key ed25519.PrivateKey, followingId, nodeId string) *domain.SignedRecord {
		signed, err := identity.SignFollow(key, domain.Follow{FollowerId: "user", FollowingId: followingId, FollowingNodeId: nodeId})
		require.NoError(t, err)
		return signed
	}
	follows := map[string]*domain.SignedRecord{
		friend.NodeId:   sign(testSignerKey, friend.Id, friend.NodeId),
		impostor.NodeId: sign(testSignerKey, impostor.Id, realNodeId), // the real friend's, replayed
		moved.NodeId:    sign(testSignerKey, moved.Id, oldFriendNodeId),
		thief.NodeId:    sign(oldFriendKey, thief.Id, thief.NodeId), // signed by a stranger
	}
	peers := restorePeersDouble{users: map[string][]domain.User{friend.NodeId: {signedAccount(t)}}, answer: func(peer string, path stream.WarpRoute, _ any) (any, error) {
		if path == event.PUBLIC_POST_IS_FOLLOWER {
			return event.IsFollowerResponse{IsFollower: true, SignedRecord: follows[peer]}, nil
		}
		return nil, nil
	}}

	resp, _ := signedRestore(t, `{"user_id":"user"}`, members, peers)
	got := map[string]bool{}
	for _, f := range resp.Followings {
		got[f.User.Id] = f.IsSigned
	}
	require.Equal(t, map[string]bool{friend.Id: true, moved.Id: true, unsigned.Id: false, thief.Id: false}, got,
		"a node that shows a follow of another node is left out")
}

func TestRestoreAsksForOldNodeIdsOnlyWhenTheUserSaysSo(t *testing.T) {
	newKey, newNodeId := newRestoreKey(t)
	oldKey, oldNodeId := newRestoreKey(t)
	members := newRestoreMembers(t, 1)
	asked := map[string]bool{}
	peers := restorePeersDouble{
		users: map[string][]domain.User{members[0].NodeId: {{Id: "user", NodeId: oldNodeId}}},
		answer: func(_ string, path stream.WarpRoute, data any) (any, error) {
			if path == event.PUBLIC_GET_USERS_SEARCH {
				asked[data.(event.SearchUsersEvent).Query] = true
			}
			return nil, nil
		},
	}
	auth := &restoreAuthDouble{keys: []ed25519.PrivateKey{newKey}, derived: oldKey, writes: &[]string{}}
	restoreAccount := newRestoreHandler(auth, &restoreUsersDouble{members: members, writes: auth.writes}, &restoreTweetsDouble{writes: auth.writes}, &restoreMediaDouble{}, &restoreFollowsDouble{}, peers)
	synctest.Test(t, func(t *testing.T) {
		resp, err := restoreAccount([]byte("{}"), nil)
		require.NoError(t, err)
		require.Empty(t, resp.(event.RestoreResponse).Candidates)
		require.Equal(t, map[string]bool{newNodeId: true}, asked, "the old NodeId would make the login and password cheap to guess")

		resp, err = restoreAccount([]byte(`{"is_old_account":true}`), nil)
		require.NoError(t, err)
		require.Len(t, resp.(event.RestoreResponse).Candidates, 1, "a peer asked before is asked again about the other NodeIds")
		require.True(t, asked[oldNodeId])

		_, err = restoreAccount([]byte(`{"user_id":"user","is_old_account":true}`), nil)
		require.NoError(t, err)
	})
	require.Equal(t, oldKey, auth.pinned, "the account stays on the NodeId peers know")
}
