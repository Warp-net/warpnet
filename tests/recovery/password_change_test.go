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
	"testing"

	"github.com/Warp-net/warpnet/core/identity"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/event"
	"github.com/stretchr/testify/require"
)

func TestChangedPasswordKeepsTheAccount(t *testing.T) {
	t.Parallel()
	runOnNetwork(t, func(t *testing.T, n *network) {
		dir := t.TempDir()
		d, friend, acc, oldPhrase := startFriends(t, n, dir)
		oldNodeId := d.nodeId
		d.shutdown()

		d = startDevice(t, n, dir)
		changed, err := d.login(firstPair.toChange(secondPair))
		require.NoError(t, err)
		require.Equal(t, acc.userId, changed.UserId)
		require.NotEqual(t, oldNodeId, d.nodeId)
		requireAccount(t, d, acc)
		requireWallet(t, d, acc)
		requireFollowedTo(t, friend, d, acc)
		viewTweets(t, friend, acc)
		d.shutdown()

		requireRefused(t, n, dir, firstPair.toLogin(), thirdPair.toPhraseRestore(oldPhrase))

		d = startDevice(t, n, dir)
		_, err = d.login(secondPair.toLogin())
		require.NoError(t, err)
		requireAccount(t, d, acc)
		requireWallet(t, d, acc)
		d.shutdown()

		recoverOnNewDevice(t, n, friend, acc, secondPair.toPairRestore(), event.RestoreEvent{})
	})
}

func TestAFriendWhoMissedSeveralChangesCatchesUp(t *testing.T) {
	t.Parallel()
	runOnNetwork(t, func(t *testing.T, n *network) {
		dir := t.TempDir()
		d, friend, acc, _ := startFriends(t, n, dir)
		d.shutdown()

		steps := []pair{firstPair, secondPair, thirdPair, firstPair, secondPair} // back to an old pair too
		for i, current := range steps[:len(steps)-1] {
			d = startDevice(t, n, dir)
			_, err := d.login(current.toChange(steps[i+1]))
			require.NoError(t, err)
			requireAccount(t, d, acc)
			requireWallet(t, d, acc)
			own, err := d.users.Get(acc.userId)
			require.NoError(t, err)
			require.Len(t, own.NodeIdChanges, i+1)
			d.shutdown()
		}

		d = startDevice(t, n, dir)
		_, err := d.login(secondPair.toLogin())
		require.NoError(t, err)
		requireFollowedTo(t, friend, d, acc)
	})
}

func TestARefusedChangeLeavesEverythingAsItWas(t *testing.T) {
	t.Parallel()
	refused := map[string]event.LoginEvent{
		"wrong password":    pair{firstPair.login, secondPair.password}.toChange(secondPair),
		"wrong login":       pair{secondPair.login, firstPair.password}.toChange(thirdPair),
		"the same pair":     firstPair.toChange(firstPair),
		"no new login":      firstPair.toChange(pair{"", secondPair.password}),
		"no new password":   firstPair.toChange(pair{secondPair.login, ""}),
		"weak password":     firstPair.toChange(pair{secondPair.login, "short1!"}),
		"guessable":         firstPair.toChange(pair{secondPair.login, "Password123!"}),
		"login as password": firstPair.toChange(pair{"Winter2027!", "Winter2027!"}),
	}
	runOnNetwork(t, func(t *testing.T, n *network) {
		dir := t.TempDir()
		d, friend, acc, phrase := startFriends(t, n, dir)
		nodeId := d.nodeId
		d.shutdown()

		for name, ev := range refused {
			requireRefused(t, n, dir, ev)

			d = startDevice(t, n, dir)
			_, err := d.login(firstPair.toLogin())
			require.NoError(t, err, name)
			require.Equal(t, nodeId, d.nodeId, name)
			requireAccount(t, d, acc)
			requireWallet(t, d, acc)
			requireFollowedTo(t, friend, d, acc)
			d.shutdown()
		}

		d = startDevice(t, n, dir)
		_, err := d.login(secondPair.toPhraseRestore(phrase))
		require.NoError(t, err, "the phrase from the sign-up still works")
		requireAccount(t, d, acc)
	})
}

func TestAChangeOnARunningNodeIsRefused(t *testing.T) {
	t.Parallel()
	runOnNetwork(t, func(t *testing.T, n *network) {
		dir := t.TempDir()
		d, _, acc, phrase := startFriends(t, n, dir)
		_, err := d.login(firstPair.toChange(secondPair))
		require.Error(t, err)
		_, err = d.login(secondPair.toPhraseRestore(phrase))
		require.Error(t, err)
		requireAccount(t, d, acc)
		d.shutdown()

		d = startDevice(t, n, dir)
		_, err = d.login(firstPair.toLogin())
		require.NoError(t, err)
		requireAccount(t, d, acc)
	})
}

func TestAnOldAccountChangesItsPassword(t *testing.T) {
	t.Parallel()
	runOnNetwork(t, func(t *testing.T, n *network) {
		friend := startDevice(t, n, t.TempDir())
		createAccount(t, friend, friendPair)
		dir := t.TempDir()
		d := startDevice(t, n, dir)
		acc := createOldAccount(t, d, firstPair)
		befriend(t, d, &acc, friend)
		d.shutdown()

		d = startDevice(t, n, dir)
		_, err := d.login(firstPair.toChange(secondPair))
		require.NoError(t, err)
		requireAccount(t, d, acc)
		requireWallet(t, d, acc)
		requireFollowedTo(t, friend, d, acc)
		d.shutdown()

		requireRefused(t, n, dir, firstPair.toLogin())
		recoverOnNewDevice(t, n, friend, acc, secondPair.toPairRestore(), event.RestoreEvent{})
	})
}

// The device is lost before a friend hears of the change: the friend still knows the
// account by the old login and password.
func TestAChangeNobodyHeardOfIsRecoveredByTheOldPair(t *testing.T) {
	t.Parallel()
	runOnNetwork(t, func(t *testing.T, n *network) {
		dir := t.TempDir()
		d, friend, acc, _ := startFriends(t, n, dir)
		d.shutdown()
		d = startDevice(t, n, dir)
		_, err := d.login(firstPair.toChange(secondPair))
		require.NoError(t, err)
		d.shutdown()

		recoverOnNewDevice(t, n, friend, acc, firstPair.toPairRestore(), event.RestoreEvent{})
	})
}

func TestOldSecretsDoNotBringBackAStaleAccount(t *testing.T) {
	t.Parallel()
	runOnNetwork(t, func(t *testing.T, n *network) {
		dir := t.TempDir()
		d, friend, acc, phrase := startFriends(t, n, dir)
		d.shutdown()
		d = startDevice(t, n, dir)
		_, err := d.login(firstPair.toChange(secondPair))
		require.NoError(t, err)
		requireFollowedTo(t, friend, d, acc)

		for _, old := range []event.LoginEvent{firstPair.toPairRestore(), thirdPair.toPhraseRestore(phrase)} {
			other := startDevice(t, n, t.TempDir())
			_, err = other.login(old)
			require.NoError(t, err)
			require.NoError(t, other.discover(friend))
			var found event.RestoreResponse
			require.ErrorIs(t, other.call(event.PRIVATE_POST_RESTORE, event.RestoreEvent{}, &found), identity.ErrOldNodeId)
			require.Empty(t, other.repo.GetOwner().UserId)
			_, err = other.users.Get(acc.userId)
			require.ErrorIs(t, err, database.ErrUserNotFound)
			other.shutdown()
		}
		requireAccount(t, d, acc)
	})
}

// Version 0.8.166 could leave an account on the NodeId of a pair its user never got.
func TestAnAccountStuckInVersion08166IsFreedByALogin(t *testing.T) {
	t.Parallel()
	runOnNetwork(t, func(t *testing.T, n *network) {
		dir := t.TempDir()
		d, friend, acc, phrase := startFriends(t, n, dir)
		ownNodeId := d.nodeId
		leaveOnStrayNodeId(t, d, friend, acc)
		d.shutdown()

		// as it was: the friend answers that both secrets are old ones
		for _, secret := range []event.LoginEvent{firstPair.toPairRestore(), thirdPair.toPhraseRestore(phrase)} {
			other := startDevice(t, n, t.TempDir())
			_, err := other.login(secret)
			require.NoError(t, err)
			require.NoError(t, other.discover(friend))
			var found event.RestoreResponse
			require.ErrorIs(t, other.call(event.PRIVATE_POST_RESTORE, event.RestoreEvent{}, &found), identity.ErrOldNodeId)
			other.shutdown()
		}

		d = startDevice(t, n, dir)
		_, err := d.login(firstPair.toLogin())
		require.NoError(t, err)
		require.Equal(t, ownNodeId, d.nodeId)
		requireAccount(t, d, acc)
		requireWallet(t, d, acc)
		requireFollowedTo(t, friend, d, acc)
		viewTweets(t, friend, acc)
		require.False(t, askPhrase(t, d, firstPair).IsOnlyForThisDevice)
		d.shutdown()

		d = recoverOnNewDevice(t, n, friend, acc, firstPair.toPairRestore(), event.RestoreEvent{})
		d.shutdown()
		recoverOnNewDevice(t, n, friend, acc, thirdPair.toPhraseRestore(phrase), event.RestoreEvent{})
	})
}
