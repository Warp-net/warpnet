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
	"os"
	"path/filepath"
	"testing"

	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/stretchr/testify/require"
)

func TestTheAccountComesBackOnAnEmptyDevice(t *testing.T) {
	skipUnderLoad(t)
	t.Parallel()
	for name, getSecret := range map[string]func(phrase string) event.LoginEvent{
		"by the login and password": func(string) event.LoginEvent { return firstPair.toPairRestore() },
		"by the phrase":             secondPair.toPhraseRestore,
	} {
		t.Run(name, func(t *testing.T) {
			runOnNetwork(t, func(t *testing.T, n *network) {
				d, friend, acc, phrase := startFriends(t, n, t.TempDir())
				d.shutdown()
				recoverOnNewDevice(t, n, friend, acc, getSecret(phrase), event.RestoreEvent{})
			})
		})
	}
}

// Every device dies in turn, and each is replaced in another way.
func TestTheAccountMovesThroughManyDevices(t *testing.T) {
	skipUnderLoad(t)
	t.Parallel()
	runOnNetwork(t, func(t *testing.T, n *network) {
		d, friend, acc, phrase := startFriends(t, n, t.TempDir())
		d.shutdown()

		d = recoverOnNewDevice(t, n, friend, acc, secondPair.toPhraseRestore(phrase), event.RestoreEvent{})
		d.shutdown()

		d = recoverOnNewDevice(t, n, friend, acc, secondPair.toPairRestore(), event.RestoreEvent{})
		dir := filepath.Dir(d.disk.Path())
		d.shutdown()
		d = startDevice(t, n, dir)
		_, err := d.login(secondPair.toChange(thirdPair))
		require.NoError(t, err)
		requireFollowedTo(t, friend, d, acc)
		phrase = askPhrase(t, d, thirdPair).Phrase
		viewTweets(t, friend, acc)
		d.shutdown()

		d = recoverOnNewDevice(t, n, friend, acc, firstPair.toPhraseRestore(phrase), event.RestoreEvent{})
		own, err := d.users.Get(acc.userId)
		require.NoError(t, err)
		require.Len(t, own.NodeIdChanges, 3)
	})
}

func TestAnOldAccountComesBackOnTheUsersWord(t *testing.T) {
	skipUnderLoad(t)
	t.Parallel()
	runOnNetwork(t, func(t *testing.T, n *network) {
		friend := startDevice(t, n, t.TempDir())
		createAccount(t, friend, friendPair)
		d := startDevice(t, n, t.TempDir())
		acc := createOldAccount(t, d, firstPair, nil)
		oldNodeId := d.nodeId
		befriend(t, d, &acc, friend)
		d.shutdown()

		d = startDevice(t, n, t.TempDir())
		_, err := d.login(firstPair.toPairRestore())
		require.NoError(t, err)
		require.NoError(t, d.discover(friend))
		var found event.RestoreResponse
		require.NoError(t, d.call(event.PRIVATE_POST_RESTORE, event.RestoreEvent{}, &found))
		require.Empty(t, found.Candidates, "its old NodeId is not searched unasked")
		d.shutdown()

		d = recoverOnNewDevice(t, n, friend, acc, firstPair.toPairRestore(), event.RestoreEvent{IsOldAccount: true})
		require.Equal(t, oldNodeId, d.nodeId)
		dir := filepath.Dir(d.disk.Path())
		d.shutdown()

		d = startDevice(t, n, dir)
		_, err = d.login(firstPair.toChange(secondPair))
		require.NoError(t, err)
		requireAccount(t, d, acc)
		requireFollowedTo(t, friend, d, acc)
	})
}

func TestARestoreWaitsUntilAPeerKnowsTheAccount(t *testing.T) {
	skipUnderLoad(t)
	t.Parallel()
	runOnNetwork(t, func(t *testing.T, n *network) {
		old, friend, acc, _ := startFriends(t, n, t.TempDir())
		old.shutdown()
		stranger := startDevice(t, n, t.TempDir())
		createAccount(t, stranger, thirdPair)

		dir := t.TempDir()
		d := startDevice(t, n, dir)
		_, err := d.login(firstPair.toPairRestore())
		require.NoError(t, err)
		require.NoError(t, d.discover(stranger))
		for range 2 {
			var found event.RestoreResponse
			require.NoError(t, d.call(event.PRIVATE_POST_RESTORE, event.RestoreEvent{}, &found))
			require.Empty(t, found.Candidates)
			require.Empty(t, d.repo.GetOwner().UserId, "no new account is made instead")
			d.shutdown()

			d = startDevice(t, n, dir)
			resumed, err := d.login(firstPair.toLogin())
			require.NoError(t, err)
			require.Empty(t, resumed.UserId, "the login goes on with the restore")
		}

		restoreFromPeers(t, d, friend, acc, event.RestoreEvent{})
		d.shutdown()
		d = startDevice(t, n, dir)
		_, err = d.login(firstPair.toLogin())
		require.NoError(t, err)
		requireAccount(t, d, acc)
	})
}

func TestARestoreNeverReplacesTheAccountOfTheDevice(t *testing.T) {
	skipUnderLoad(t)
	t.Parallel()
	runOnNetwork(t, func(t *testing.T, n *network) {
		dir := t.TempDir()
		d, friend, acc, _ := startFriends(t, n, dir)
		var resp event.RestoreResponse
		require.Error(t, d.call(event.PRIVATE_POST_RESTORE, event.RestoreEvent{}, &resp))
		require.Error(t, d.call(event.PRIVATE_POST_RESTORE, event.RestoreEvent{UserId: acc.friendId}, &resp))
		requireAccount(t, d, acc)
		d.shutdown()

		requireRefused(t, n, dir, secondPair.toPairRestore(), firstPair.toPairRestore())
		d = startDevice(t, n, dir)
		_, err := d.login(firstPair.toPairRestore())
		require.ErrorIs(t, err, database.ErrAccountExists)
		_, err = d.login(firstPair.toLogin())
		require.NoError(t, err)
		requireAccount(t, d, acc)
		requireWallet(t, d, acc)
		requireFollowedTo(t, friend, d, acc)
	})
}

func TestAMistypedRestoreStartsOverOnceTheDataIsDeleted(t *testing.T) {
	skipUnderLoad(t)
	t.Parallel()
	runOnNetwork(t, func(t *testing.T, n *network) {
		old, friend, acc, _ := startFriends(t, n, t.TempDir())
		old.shutdown()

		dir := t.TempDir()
		d := startDevice(t, n, dir)
		_, err := d.login(pair{firstPair.login, secondPair.password}.toPairRestore())
		require.NoError(t, err)
		require.NoError(t, d.discover(friend))
		var found event.RestoreResponse
		require.NoError(t, d.call(event.PRIVATE_POST_RESTORE, event.RestoreEvent{}, &found))
		require.Empty(t, found.Candidates)
		d.shutdown()
		require.NoError(t, d.disk.Erase())

		recoverOnNewDevice(t, n, friend, acc, firstPair.toPairRestore(), event.RestoreEvent{})
	})
}

func TestWhatOneFriendMissedComesFromAnotherLater(t *testing.T) {
	skipUnderLoad(t)
	t.Parallel()
	runOnNetwork(t, func(t *testing.T, n *network) {
		old, friend, acc, _ := startFriends(t, n, t.TempDir())
		late, err := old.tweets.Create(acc.userId, domain.Tweet{
			UserId: acc.userId, Username: acc.username, Text: "the first friend never saw it",
		})
		require.NoError(t, err)
		acc.tweetIds = append(acc.tweetIds, late.Id)
		secondFriend := startDevice(t, n, t.TempDir())
		createAccount(t, secondFriend, thirdPair)
		meet(t, old, secondFriend)
		viewTweets(t, secondFriend, acc)
		old.shutdown()

		dir := t.TempDir()
		d := startDevice(t, n, dir)
		_, err = d.login(firstPair.toPairRestore())
		require.NoError(t, err)
		restoreFromPeers(t, d, friend, acc, event.RestoreEvent{})
		d.shutdown()

		d = startDevice(t, n, dir)
		_, err = d.login(firstPair.toLogin())
		require.NoError(t, err)
		require.NoError(t, d.discover(secondFriend))
		var resp event.RestoreResponse
		require.NoError(t, d.call(event.PRIVATE_POST_RESTORE, event.RestoreEvent{UserId: acc.userId}, &resp))
		require.Equal(t, 1, resp.TweetsCount)
		requireAccount(t, d, acc)
	})
}

// A node that is being restored does not know its owner yet, so it gives the tweets
// it already has unsigned.
func TestAFriendWhoLooksDuringARestoreKeepsTheSignedTweets(t *testing.T) {
	skipUnderLoad(t)
	t.Parallel()
	runOnNetwork(t, func(t *testing.T, n *network) {
		d, friend, acc, _ := startFriends(t, n, t.TempDir())
		d.shutdown()

		d = startDevice(t, n, t.TempDir())
		_, err := d.login(firstPair.toPairRestore())
		require.NoError(t, err)

		// the restore asks about the followers once it has the tweets
		answer, hasLooked := friend.handlers[event.PUBLIC_POST_IS_FOLLOWING], false
		friend.handlers[event.PUBLIC_POST_IS_FOLLOWING] = func(buf []byte, s warpnet.WarpStream) (any, error) {
			require.Empty(t, d.repo.GetOwner().UserId)
			_, err := d.tweets.Get(acc.userId, acc.tweetIds[0])
			require.NoError(t, err)
			viewTweets(t, friend, acc)
			hasLooked = true
			return answer(buf, s)
		}
		restoreFromPeers(t, d, friend, acc, event.RestoreEvent{})
		require.True(t, hasLooked)
		friend.handlers[event.PUBLIC_POST_IS_FOLLOWING] = answer
		d.shutdown() // and this device is lost too

		recoverOnNewDevice(t, n, friend, acc, firstPair.toPairRestore(), event.RestoreEvent{})
	})
}

// A backup keeps the account with the login and password it had that day.
func TestABackupOpensWithThePairOfItsDay(t *testing.T) {
	skipUnderLoad(t)
	t.Parallel()
	runOnNetwork(t, func(t *testing.T, n *network) {
		dir := t.TempDir()
		d, _, acc, _ := startFriends(t, n, dir)
		archivePath := filepath.Join(t.TempDir(), "backup.zip")
		archive, err := os.Create(archivePath)
		require.NoError(t, err)
		require.NoError(t, d.disk.Export(archive))
		require.NoError(t, archive.Close())
		d.shutdown()

		d = startDevice(t, n, dir)
		_, err = d.login(firstPair.toChange(secondPair))
		require.NoError(t, err)
		d.shutdown()

		newDir := t.TempDir()
		d = startDevice(t, n, newDir)
		require.NoError(t, d.disk.Import(archivePath))
		d.shutdown()
		requireRefused(t, n, newDir, secondPair.toLogin())
		d = startDevice(t, n, newDir)
		_, err = d.login(firstPair.toLogin())
		require.NoError(t, err)
		requireAccount(t, d, acc)
		requireWallet(t, d, acc)
	})
}
