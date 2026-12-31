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
	"testing"
	"testing/synctest"
	"time"

	"github.com/Warp-net/warpnet/core/bridge"
	"github.com/Warp-net/warpnet/core/identity"
	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/warpnet"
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
func (a *restoreAuthDouble) DeriveNodePrivateKey() (ed25519.PrivateKey, error) {
	return a.derived, nil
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
	*u.writes = append(*u.writes, "user")
	u.created = append(u.created, user)
	return user, nil
}
func (u *restoreUsersDouble) List(_ *uint64, _ *string) ([]domain.User, string, error) {
	return u.members, event.EndCursor, nil
}
func (u *restoreUsersDouble) Get(_ string) (domain.User, error) { return domain.User{}, nil }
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

type restoreMediaDouble struct{ images []string }

func (m *restoreMediaDouble) SetImage(_ string, img domain.Base64Image) (domain.ImageKey, error) {
	m.images = append(m.images, string(img))
	return domain.ImageKey(contentKeyOf(string(img))), nil
}

type restoreFollowsDouble struct{ follows [][2]string }

func (f *restoreFollowsDouble) Follow(fromUserId, toUserId string) error {
	f.follows = append(f.follows, [2]string{fromUserId, toUserId})
	return nil
}

type restorePeersDouble struct {
	users      map[string][]domain.User
	tweets     map[string][]domain.Tweet
	images     map[string]map[string]string
	followUser map[string]bool
	followedBy map[string]bool
	asked      map[string]int
	times      *[]time.Time
}

func (p restorePeersDouble) GenericStream(peer string, path stream.WarpRoute, data any) ([]byte, error) {
	if p.times != nil {
		*p.times = append(*p.times, time.Now())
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
	restore := StreamRestoreHandler(auth, users, tweets, media, &restoreFollowsDouble{}, peers)
	var (
		resp any
		err  error
	)
	synctest.Test(t, func(*testing.T) { resp, err = restore([]byte("{}"), nil) })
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
	require.Equal(t, 2, restored.TweetsCount, "a tweet two peers tell apart is dropped")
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
	chain, err := identity.Chain(nil).Extend("user", first, oldKey)
	require.NoError(t, err)

	writes := []string{}
	auth := &restoreAuthDouble{keys: []ed25519.PrivateKey{newKey, oldKey}, derived: newKey, writes: &writes}
	peers := restorePeersDouble{users: map[string][]domain.User{p1: {{Id: "user", NodeId: oldNodeId, NodeIdChanges: chain}}}}

	_, err, _, _, _ = runRestore(t, auth, []domain.User{{Id: "p1", NodeId: p1}}, peers)
	require.NoError(t, err, "one signed copy is enough")
	require.Nil(t, auth.pinned, "the phrase's key is an old one: the next login signs the change from it")
	require.Len(t, auth.chain, 1)
	require.Equal(t, "user", auth.owner.UserId)

	frozen := &restoreAuthDouble{keys: []ed25519.PrivateKey{newKey, oldKey}, derived: newKey, writes: &[]string{}}
	peers.users[p1][0].IsFrozen = true
	_, err, _, _, _ = runRestore(t, frozen, []domain.User{{Id: "p1", NodeId: p1}}, peers)
	require.ErrorIs(t, err, identity.ErrNodeIdChangeConflict, "a frozen user's NodeId no longer changes")
	require.Empty(t, frozen.owner.UserId)
}

func TestRestoreRefusesWhatPeersDisagreeOn(t *testing.T) {
	derived, _ := newRestoreKey(t)
	_, p1 := newRestoreKey(t)
	_, p2 := newRestoreKey(t)
	members := []domain.User{{Id: "p1", NodeId: p1}, {Id: "p2", NodeId: p2}}
	at := testSignerID.String()

	writes := []string{}
	auth := &restoreAuthDouble{keys: []ed25519.PrivateKey{testSignerKey}, derived: derived, writes: &writes}
	_, err, _, _, _ := runRestore(t, auth, members, restorePeersDouble{users: map[string][]domain.User{
		p1: {{Id: "user", NodeId: at}},
		p2: {{Id: "mallory", NodeId: at}},
	}})
	require.ErrorIs(t, err, identity.ErrUserConflict)
	require.Empty(t, writes, "a refused restore writes nothing")

	next, nextNodeId := newRestoreKey(t)
	moved, err := identity.Chain(nil).Extend("user", testSignerKey, next)
	require.NoError(t, err)
	_, err, _, _, _ = runRestore(t, auth, members, restorePeersDouble{users: map[string][]domain.User{
		p1: {{Id: "user", NodeId: at}},
		p2: {{Id: "user", NodeId: nextNodeId, NodeIdChanges: moved}},
	}})
	require.ErrorIs(t, err, identity.ErrOldNodeId)
	require.Empty(t, writes)

	auth.owner.UserId = "user"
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
	restore := StreamRestoreHandler(auth, users, &restoreTweetsDouble{writes: &writes}, &restoreMediaDouble{}, &restoreFollowsDouble{}, peers)

	var resp any
	synctest.Test(t, func(t *testing.T) {
		var err error
		resp, err = restore([]byte("{}"), nil)
		require.NoError(t, err)
	})
	require.Empty(t, resp.(event.RestoreResponse).User.Id, "no peer knows the account yet")
	require.Equal(t, map[string]int{p1: 1, p3: 1}, peers.asked, "a NodeId the derived key repeats is searched once")
	require.Len(t, times, 2)
	requirePaced(t, times)
	times = times[:0]

	users.members = append(users.members, domain.User{Id: "p2", NodeId: p2})
	synctest.Test(t, func(t *testing.T) {
		var err error
		resp, err = restore([]byte("{}"), nil)
		require.NoError(t, err)
	})
	require.Equal(t, "user", resp.(event.RestoreResponse).User.Id)
	require.Equal(t, map[string]int{p1: 1, p2: 1, p3: 1}, peers.asked, "the next call asks only the peers met since")
	require.Len(t, times, 8, "a search of p2, a page of its tweets, and two follow checks for each of the three members")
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
	restore := StreamRestoreHandler(auth, users, &restoreTweetsDouble{writes: &writes}, &restoreMediaDouble{}, &restoreFollowsDouble{}, restorePeersDouble{})

	synctest.Test(t, func(t *testing.T) {
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, _ = restore([]byte("{}"), nil)
		}()
		synctest.Wait()
		_, err := restore([]byte("{}"), nil)
		require.ErrorIs(t, err, errRestoreRunning)
		<-done
		_, err = restore([]byte("{}"), nil)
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
	restore := StreamRestoreHandler(auth, users, &restoreTweetsDouble{writes: &writes}, &restoreMediaDouble{}, follows, peers)

	var resp any
	synctest.Test(t, func(t *testing.T) {
		var err error
		resp, err = restore([]byte("{}"), nil)
		require.NoError(t, err)
	})
	restored := resp.(event.RestoreResponse)
	require.Equal(t, "user", restored.User.Id)
	require.Equal(t, 1, restored.FollowersCount)
	require.Equal(t, 1, restored.FollowingsCount)
	require.ElementsMatch(t, [][2]string{{"fan", "user"}, {"user", "idol"}}, follows.follows,
		"a member whose owner follows the user is a follower, a member the user follows is a following")
	require.Equal(t, "owner", writes[len(writes)-1], "the owner is still written last")
}
