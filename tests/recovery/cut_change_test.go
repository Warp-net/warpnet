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
	"crypto/ed25519"
	"path/filepath"
	"testing"

	"github.com/Warp-net/warpnet/core/identity"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/security"
	"github.com/stretchr/testify/require"
)

// cutChange stops a change right after the store is encrypted anew, before the login
// with the new pair. The device is off.
func cutChange(t *testing.T, d *device, from, to pair) {
	t.Helper()
	oldStoreKey, err := security.DeriveDatabaseKey(from.login, from.password)
	require.NoError(t, err)
	newStoreKey, err := security.DeriveDatabaseKey(to.login, to.password)
	require.NoError(t, err)
	require.NoError(t, d.disk.ChangeEncryptionKey(oldStoreKey, newStoreKey))
}

// skipWhenShort leaves out the variants: a login under the race detector takes seconds.
func skipWhenShort(t *testing.T) {
	t.Helper()
	if testing.Short() {
		t.Skip("another variant of a test that runs")
	}
}

func requireNodeIdChanges(t *testing.T, d *device, acc account, count int) {
	t.Helper()
	own, err := d.users.Get(acc.userId)
	require.NoError(t, err)
	require.Len(t, own.NodeIdChanges, count)
}

func TestTheNextLoginFinishesACutChange(t *testing.T) {
	t.Parallel()
	runOnNetwork(t, func(t *testing.T, n *network) {
		dir := t.TempDir()
		d, friend, acc, phrase := startFriends(t, n, dir)
		oldNodeId := d.nodeId
		d.shutdown()
		cutChange(t, d, firstPair, secondPair)
		requireRefused(t, n, dir, firstPair.toLogin(), thirdPair.toPhraseRestore(phrase))

		var nodeId string
		for range 3 {
			d = startDevice(t, n, dir)
			_, err := d.login(secondPair.toLogin())
			require.NoError(t, err)
			require.NotEqual(t, oldNodeId, d.nodeId)
			if nodeId != "" {
				require.Equal(t, nodeId, d.nodeId, "the NodeId changes once")
			}
			nodeId = d.nodeId
			requireNodeIdChanges(t, d, acc, 1)
			requireAccount(t, d, acc)
			requireWallet(t, d, acc)
			requireFollowedTo(t, friend, d, acc)
			viewTweets(t, friend, acc)
			d.shutdown()
		}
		recoverOnNewDevice(t, n, friend, acc, secondPair.toPairRestore(), event.RestoreEvent{})
	})
}

func TestTheUserGoesOnAfterACutChange(t *testing.T) {
	skipWhenShort(t)
	t.Parallel()
	for name, tc := range map[string]struct {
		next         func(t *testing.T) event.LoginEvent
		changesCount int
	}{
		"with another change": {
			func(*testing.T) event.LoginEvent { return secondPair.toChange(thirdPair) }, 2,
		},
		"with the phrase, never having logged in": {
			func(t *testing.T) event.LoginEvent { return thirdPair.toPhraseRestore(buildPhrase(t, secondPair)) }, 1,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			runOnNetwork(t, func(t *testing.T, n *network) {
				dir := t.TempDir()
				d, friend, acc, _ := startFriends(t, n, dir)
				d.shutdown()
				cutChange(t, d, firstPair, secondPair)

				d = startDevice(t, n, dir)
				_, err := d.login(tc.next(t))
				require.NoError(t, err)
				requireNodeIdChanges(t, d, acc, tc.changesCount)
				requireAccount(t, d, acc)
				requireWallet(t, d, acc)
				requireFollowedTo(t, friend, d, acc)
				viewTweets(t, friend, acc)
				d.shutdown()

				requireRefused(t, n, dir, firstPair.toLogin(), secondPair.toLogin())
				recoverOnNewDevice(t, n, friend, acc, thirdPair.toPairRestore(), event.RestoreEvent{})
			})
		})
	}
}

// Logins tell a new pair by the key it gives, and every older version gave another one.
func TestAccountsOfEveryVersionStayOnTheirNodeId(t *testing.T) {
	skipWhenShort(t)
	t.Parallel()
	simpleStoreKey, err := security.DeriveSimpleDatabaseKey(firstPair.login, firstPair.password)
	require.NoError(t, err)
	simpleKey, err := security.DeriveNodePrivateKey(simpleStoreKey, networkName)
	require.NoError(t, err)
	identityKey, err := security.DeriveIdentityKey(firstPair.login, firstPair.password, networkName)
	require.NoError(t, err)

	for name, storedKey := range map[string]ed25519.PrivateKey{
		"the first version, no key kept": nil,
		"the first version, key kept":    identityKey,
		"the simple store key":           simpleKey,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			runOnNetwork(t, func(t *testing.T, n *network) {
				friend := startDevice(t, n, t.TempDir())
				createAccount(t, friend, friendPair)
				dir := t.TempDir()
				d := startDevice(t, n, dir)
				acc := createOldAccount(t, d, firstPair, storedKey)
				befriend(t, d, &acc, friend)
				nodeId := d.nodeId
				d.shutdown()

				loginAgain := func() {
					d = startDevice(t, n, dir)
					_, err := d.login(firstPair.toLogin())
					require.NoError(t, err)
					require.Equal(t, nodeId, d.nodeId)
					requireNodeIdChanges(t, d, acc, 0)
					requireAccount(t, d, acc)
					requireWallet(t, d, acc)
					requireFollowedTo(t, friend, d, acc)
				}
				loginAgain()
				askPhrase(t, d, firstPair) // it writes the key down
				d.shutdown()
				loginAgain()
				viewTweets(t, friend, acc)
				d.shutdown()

				// the same on another device, where the store has the new key and the node the old one
				d = recoverOnNewDevice(t, n, friend, acc, firstPair.toPairRestore(), event.RestoreEvent{IsOldAccount: true})
				require.Equal(t, nodeId, d.nodeId)
				dir = filepath.Dir(d.disk.Path())
				d.shutdown()
				loginAgain()
				d.shutdown()

				d = startDevice(t, n, dir)
				_, err := d.login(firstPair.toChange(secondPair))
				require.NoError(t, err)
				requireNodeIdChanges(t, d, acc, 1)
				requireAccount(t, d, acc)
				requireWallet(t, d, acc)
				requireFollowedTo(t, friend, d, acc)
				viewTweets(t, friend, acc)
				d.shutdown()
				recoverOnNewDevice(t, n, friend, acc, secondPair.toPairRestore(), event.RestoreEvent{})
			})
		})
	}
}

// Version 0.8.166 could leave an account on the NodeId of a pair its user never got.
func TestAnAccountStuckInVersion08166IsFreedByALogin(t *testing.T) {
	t.Parallel()
	runOnNetwork(t, func(t *testing.T, n *network) {
		dir := t.TempDir()
		d, friend, acc, phrase := startFriends(t, n, dir)
		ownNodeId := d.nodeId
		leaveOnStrayNodeId(t, d, acc, friend)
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

func TestAStuckAccountGoesOnInAnyWay(t *testing.T) {
	skipWhenShort(t)
	t.Parallel()
	for name, tc := range map[string]struct {
		login        func(phrase string) event.LoginEvent
		next         pair
		isFriendTold bool
	}{
		"a login the friend hears first": {func(string) event.LoginEvent { return firstPair.toLogin() }, firstPair, false},
		"the same change again":          {func(string) event.LoginEvent { return firstPair.toChange(secondPair) }, secondPair, true},
		"another change":                 {func(string) event.LoginEvent { return firstPair.toChange(thirdPair) }, thirdPair, true},
		"the phrase":                     {thirdPair.toPhraseRestore, thirdPair, true},
		"the phrase with the cut pair":   {secondPair.toPhraseRestore, secondPair, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			runOnNetwork(t, func(t *testing.T, n *network) {
				dir := t.TempDir()
				d, friend, acc, phrase := startFriends(t, n, dir)
				if tc.isFriendTold {
					leaveOnStrayNodeId(t, d, acc, friend)
				} else {
					leaveOnStrayNodeId(t, d, acc)
				}
				d.shutdown()

				d = startDevice(t, n, dir)
				_, err := d.login(tc.login(phrase))
				require.NoError(t, err)
				requireAccount(t, d, acc)
				requireWallet(t, d, acc)
				requireFollowedTo(t, friend, d, acc)
				viewTweets(t, friend, acc)
				nodeId := d.nodeId
				d.shutdown()

				d = startDevice(t, n, dir)
				_, err = d.login(tc.next.toLogin())
				require.NoError(t, err)
				require.Equal(t, nodeId, d.nodeId)
				requireAccount(t, d, acc)
				requireWallet(t, d, acc)
				d.shutdown()
				recoverOnNewDevice(t, n, friend, acc, tc.next.toPairRestore(), event.RestoreEvent{})
			})
		})
	}
}

// The device dies before it gets this version: only the pair of the cut change is left.
func TestAStuckAccountOfALostDeviceComesBackByTheCutPair(t *testing.T) {
	skipWhenShort(t)
	t.Parallel()
	runOnNetwork(t, func(t *testing.T, n *network) {
		d, friend, acc, _ := startFriends(t, n, t.TempDir())
		leaveOnStrayNodeId(t, d, acc, friend)
		d.shutdown()
		recoverOnNewDevice(t, n, friend, acc, secondPair.toPairRestore(), event.RestoreEvent{})
	})
}
