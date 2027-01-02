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
package recovery

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"fmt"
	"image"
	"image/png"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Warp-net/warpnet/core/identity"
	media_meta "github.com/Warp-net/warpnet/core/media-meta"
	"github.com/Warp-net/warpnet/database"
	local_store "github.com/Warp-net/warpnet/database/local-store"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/security"
	"github.com/oklog/ulid/v2"
	"github.com/stretchr/testify/require"
)

const tweetsCount = 3

// pair is a login and password.
type pair struct{ login, password string }

var (
	firstPair  = pair{"alice", "Olive-Tunnel-83-Fabric"}
	secondPair = pair{"carol", "Nylon-Rocket-19-Winter"}
	thirdPair  = pair{"dave", "Dove-Kitchen-57-Rapid"}
	friendPair = pair{"bob", "Copper-Island-24-Vivid"}
)

func (p pair) toLogin() event.LoginEvent {
	return event.LoginEvent{Username: p.login, Password: p.password}
}

func (p pair) toSignUp() event.LoginEvent {
	return event.LoginEvent{Username: p.login, Password: p.password, IsRecoverable: true}
}

func (p pair) toChange(next pair) event.LoginEvent {
	return event.LoginEvent{Username: p.login, Password: p.password, NewLogin: next.login, NewPassword: next.password}
}

func (p pair) toPhraseRestore(phrase string) event.LoginEvent {
	return event.LoginEvent{Username: p.login, Password: p.password, RecoveryPhrase: phrase}
}

func (p pair) toPairRestore() event.LoginEvent {
	return event.LoginEvent{Username: p.login, Password: p.password, IsRestore: true}
}

// account is everything the owner must never lose.
type account struct {
	userId      string
	username    string
	avatarKey   string
	tweetIds    []string
	friendId    string
	walletKey   ed25519.PrivateKey
	walletLogin string
}

// createAccount signs up and fills the account the way its owner would.
func createAccount(t *testing.T, d *device, p pair) (acc account, phrase string) {
	t.Helper()
	signUp, err := d.login(p.toSignUp())
	require.NoError(t, err)
	require.NotEmpty(t, signUp.RecoveryPhrase)

	acc = account{
		userId:      signUp.UserId,
		username:    "Name of " + p.login,
		walletKey:   d.repo.GetFirstNodePrivateKey(),
		walletLogin: p.login,
	}
	fillAccount(t, d, &acc)
	return acc, signUp.RecoveryPhrase
}

func uploadAvatar(t *testing.T, d *device, userId string) (key string) {
	t.Helper()
	var encoded bytes.Buffer
	require.NoError(t, png.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, 8, 8))))
	file := "data:image/png;base64," + base64.StdEncoding.EncodeToString(encoded.Bytes())
	metadata, err := media_meta.BuildMetadata(d.NodeInfo(), d.repo.PrivateKey(), domain.User{Id: userId}, file)
	require.NoError(t, err)
	avatar, err := media_meta.SignUploadedImage(file, metadata)
	require.NoError(t, err)
	stored, err := d.media.SetImage(userId, avatar)
	require.NoError(t, err)
	return string(stored)
}

// befriend makes two accounts follow each other, and the friend keep what it saw.
func befriend(t *testing.T, d *device, acc *account, friend *device) {
	t.Helper()
	acc.friendId = friend.repo.GetOwner().UserId
	meet(t, d, friend)
	for _, side := range []*device{d, friend} {
		require.NoError(t, side.follows.Follow(acc.userId, acc.friendId))
		require.NoError(t, side.follows.Follow(acc.friendId, acc.userId))
	}
	viewTweets(t, friend, *acc)
	var avatar event.GetImageResponse
	require.NoError(t, friend.call(event.PUBLIC_GET_IMAGE, event.GetImageEvent{UserId: acc.userId, Key: acc.avatarKey}, &avatar))
	require.NotEmpty(t, avatar.File)
}

// createOldAccount makes the store an early version left, under the simple store key. The
// first version kept no node private key in it: then storedKey is nil, and the node runs
// on the key that version derived.
func createOldAccount(t *testing.T, d *device, p pair, storedKey ed25519.PrivateKey) account {
	t.Helper()
	storeKey, err := security.DeriveSimpleDatabaseKey(p.login, p.password)
	require.NoError(t, err)
	require.NoError(t, d.disk.Run(storeKey))
	acc := account{userId: ulid.Make().String(), username: "Name of " + p.login, walletLogin: p.login}
	_, err = d.repo.SetOwner(domain.Owner{UserId: acc.userId, Login: p.login, CreatedAt: time.Now()})
	require.NoError(t, err)
	_, err = d.users.Create(domain.User{Id: acc.userId, Username: acc.username, CreatedAt: time.Now()})
	require.NoError(t, err)
	if storedKey != nil {
		recordKey := local_store.NewPrefixBuilder(database.AuthRepoName).AddRootID("NODE_KEY").Build()
		require.NoError(t, d.disk.Set(recordKey, storedKey))
	}
	d.disk.Close()

	_, err = d.login(p.toLogin())
	require.NoError(t, err)
	acc.walletKey = storedKey
	if storedKey == nil {
		acc.walletKey, err = security.DeriveIdentityKey(p.login, p.password, networkName)
		require.NoError(t, err)
	}
	require.Equal(t, acc.walletKey, d.repo.PrivateKey(), "an old account stays on its NodeId")
	fillAccount(t, d, &acc)
	return acc
}

// fillAccount gives the account a profile and tweets.
func fillAccount(t *testing.T, d *device, acc *account) {
	t.Helper()
	acc.avatarKey = uploadAvatar(t, d, acc.userId)
	var profile domain.User
	require.NoError(t, d.call(event.PRIVATE_POST_USER, domain.User{Username: acc.username, AvatarKey: acc.avatarKey}, &profile))
	for i := range tweetsCount {
		tweet, err := d.tweets.Create(acc.userId, domain.Tweet{
			UserId: acc.userId, Username: acc.username, Text: fmt.Sprintf("tweet %d", i), CreatedAt: time.Now(),
		})
		require.NoError(t, err)
		time.Sleep(time.Minute)
		acc.tweetIds = append(acc.tweetIds, tweet.Id)
	}
}

// requireAccount checks that d runs the account with all of its public content.
func requireAccount(t *testing.T, d *device, acc account) {
	t.Helper()
	require.Equal(t, acc.userId, d.repo.GetOwner().UserId)

	own, err := d.users.Get(acc.userId)
	require.NoError(t, err)
	require.Equal(t, acc.username, own.Username)
	require.Equal(t, acc.avatarKey, own.AvatarKey)
	require.Equal(t, d.nodeId, own.NodeId)
	require.False(t, own.IsFrozen)
	byNode, err := d.users.GetByNodeID(d.nodeId)
	require.NoError(t, err)
	require.Equal(t, acc.userId, byNode.Id)

	require.NoError(t, identity.Chain(own.NodeIdChanges).Verify(acc.userId))
	if len(own.NodeIdChanges) > 0 {
		require.Equal(t, d.nodeId, own.NodeIdChanges[len(own.NodeIdChanges)-1].To)
	}

	avatar, err := d.media.GetImage(acc.userId, acc.avatarKey)
	require.NoError(t, err)
	require.NoError(t, media_meta.VerifyForeignImage(own, acc.avatarKey, string(avatar)), "the owner's NodeIds still sign the avatar")

	for _, tweetId := range acc.tweetIds {
		_, err := d.tweets.Get(acc.userId, tweetId)
		require.NoError(t, err)
	}
	require.True(t, d.follows.IsFollowing(acc.friendId, acc.userId), "the follower stays")
}

// requireWallet checks what the wallet seed derives from.
func requireWallet(t *testing.T, d *device, acc account) {
	t.Helper()
	require.Equal(t, acc.walletKey, d.repo.GetFirstNodePrivateKey())
	require.Equal(t, acc.walletLogin, d.repo.GetOwner().Login)
}

// requireRefused checks that none of the secrets opens the store.
func requireRefused(t *testing.T, n *network, dir string, secrets ...event.LoginEvent) {
	t.Helper()
	for _, secret := range secrets {
		d := startDevice(t, n, dir)
		_, err := d.login(secret)
		require.Error(t, err, "%+v", secret)
		require.False(t, d.auth.IsAuthenticated())
		d.shutdown()
	}
}

// startFriends makes an owner with an account on dir and a friend who keeps a copy.
func startFriends(t *testing.T, n *network, dir string) (d, friend *device, acc account, phrase string) {
	t.Helper()
	friend = startDevice(t, n, t.TempDir())
	createAccount(t, friend, friendPair)
	d = startDevice(t, n, dir)
	acc, phrase = createAccount(t, d, firstPair)
	befriend(t, d, &acc, friend)
	return d, friend, acc, phrase
}

// requireFollowedTo checks that a peer finds the account on the node it runs on now.
func requireFollowedTo(t *testing.T, peer, d *device, acc account) {
	t.Helper()
	require.NoError(t, peer.discover(d))
	known, err := peer.users.Get(acc.userId)
	require.NoError(t, err)
	require.Equal(t, d.nodeId, known.NodeId)
	require.False(t, known.IsFrozen)
}

// restoreFromPeers does what the login form does once a restore began: it looks for
// the account and picks it. options go with both requests.
func restoreFromPeers(t *testing.T, d, friend *device, acc account, options event.RestoreEvent) event.RestoreResponse {
	t.Helper()
	require.NoError(t, d.discover(friend))
	var found, restored event.RestoreResponse
	require.NoError(t, d.call(event.PRIVATE_POST_RESTORE, options, &found))
	require.NotEmpty(t, found.Candidates, "no peer knows the account")
	require.Equal(t, acc.userId, found.Candidates[0].User.Id)

	options.UserId = acc.userId
	require.NoError(t, d.call(event.PRIVATE_POST_RESTORE, options, &restored))
	return restored
}

// recoverOnNewDevice brings the account back on an empty device and logs in again,
// as the login form does. The old device must be off.
func recoverOnNewDevice(t *testing.T, n *network, friend *device, acc account, restoreBy event.LoginEvent, options event.RestoreEvent) *device {
	t.Helper()
	dir := t.TempDir()
	d := startDevice(t, n, dir)
	restoring, err := d.login(restoreBy)
	require.NoError(t, err)
	require.Empty(t, restoring.UserId, "the account is unknown until peers answer")
	restored := restoreFromPeers(t, d, friend, acc, options)
	require.Equal(t, len(acc.tweetIds), restored.TweetsCount)
	require.Zero(t, restored.SkippedTweetsCount)
	require.Equal(t, 1, restored.FollowersCount)
	require.Len(t, restored.Followings, 1, "the user confirms the followings")
	d.shutdown()

	d = startDevice(t, n, dir)
	relogged, err := d.login(pair{restoreBy.Username, restoreBy.Password}.toLogin())
	require.NoError(t, err)
	require.Equal(t, acc.userId, relogged.UserId)
	requireAccount(t, d, acc)
	requireFollowedTo(t, friend, d, acc)
	viewTweets(t, friend, acc)
	return d
}

// viewTweets opens the account's profile on a peer, which refreshes its copies.
func viewTweets(t *testing.T, peer *device, acc account) {
	t.Helper()
	var seen event.TweetsResponse
	require.NoError(t, peer.call(event.PUBLIC_GET_TWEETS, event.GetAllTweetsEvent{UserId: acc.userId}, &seen))
	require.Len(t, seen.Tweets, len(acc.tweetIds))
	synctest.Wait()
}
