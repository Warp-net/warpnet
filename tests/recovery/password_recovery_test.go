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
	"strings"
	"testing"

	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/event"
	"github.com/stretchr/testify/require"
)

func TestThePhraseSetsANewPasswordAndKeepsTheAccount(t *testing.T) {
	skipUnderLoad(t)
	t.Parallel()
	runOnNetwork(t, func(t *testing.T, n *network) {
		dir := t.TempDir()
		d, friend, acc, oldPhrase := startFriends(t, n, dir)
		oldNodeId := d.nodeId
		d.shutdown()

		d = startDevice(t, n, dir)
		recovered, err := d.login(secondPair.toPhraseRestore(oldPhrase))
		require.NoError(t, err)
		require.Equal(t, acc.userId, recovered.UserId)
		require.NotEqual(t, oldNodeId, d.nodeId)
		require.NotEqual(t, oldPhrase, recovered.RecoveryPhrase)
		requireAccount(t, d, acc)
		requireWallet(t, d, acc)
		requireFollowedTo(t, friend, d, acc)
		viewTweets(t, friend, acc)
		d.shutdown()

		requireRefused(t, n, dir, firstPair.toLogin(), thirdPair.toPhraseRestore(oldPhrase))

		// the new phrase is the one that works now, here and on another device
		d = recoverOnNewDevice(t, n, friend, acc, thirdPair.toPhraseRestore(recovered.RecoveryPhrase), event.RestoreEvent{})
		d.shutdown()
		d = startDevice(t, n, dir)
		_, err = d.login(thirdPair.toPhraseRestore(recovered.RecoveryPhrase))
		require.NoError(t, err)
		requireAccount(t, d, acc)
		requireWallet(t, d, acc)
	})
}

func TestRecoveriesAndChangesInTurnKeepTheAccount(t *testing.T) {
	skipUnderLoad(t)
	t.Parallel()
	runOnNetwork(t, func(t *testing.T, n *network) {
		dir := t.TempDir()
		d, friend, acc, phrase := startFriends(t, n, dir)
		d.shutdown()

		for range 3 {
			d = startDevice(t, n, dir)
			_, err := d.login(secondPair.toPhraseRestore(phrase))
			require.NoError(t, err)
			requireFollowedTo(t, friend, d, acc)
			d.shutdown()

			d = startDevice(t, n, dir)
			_, err = d.login(secondPair.toChange(firstPair))
			require.NoError(t, err)
			requireFollowedTo(t, friend, d, acc)
			requireAccount(t, d, acc)
			requireWallet(t, d, acc)
			phrase = askPhrase(t, d, firstPair).Phrase
			d.shutdown()
		}
	})
}

func TestAWrongPhraseLeavesEverythingAsItWas(t *testing.T) {
	skipUnderLoad(t)
	t.Parallel()
	runOnNetwork(t, func(t *testing.T, n *network) {
		dir := t.TempDir()
		d, friend, acc, phrase := startFriends(t, n, dir)
		nodeId := d.nodeId
		d.shutdown()

		words := strings.Fields(phrase)
		swapped := append([]string{words[len(words)-1]}, words[1:]...)
		swapped[len(words)-1] = words[0]
		requireRefused(t, n, dir,
			secondPair.toPhraseRestore(buildPhrase(t, friendPair)),
			secondPair.toPhraseRestore(strings.Repeat("abandon ", 23)+"art"),
			secondPair.toPhraseRestore(strings.Join(words[:23], " ")),
			secondPair.toPhraseRestore(phrase+" "+words[0]),
			secondPair.toPhraseRestore(strings.Join(swapped, " ")),
			secondPair.toPhraseRestore("not a phrase"),
			firstPair.toPhraseRestore(phrase), // the forgotten pair again
			pair{"", secondPair.password}.toPhraseRestore(phrase),
			pair{secondPair.login, ""}.toPhraseRestore(phrase),
			pair{secondPair.login, "Password123!"}.toPhraseRestore(phrase),
			secondPair.toLogin(),
		)

		d = startDevice(t, n, dir)
		_, err := d.login(firstPair.toLogin())
		require.NoError(t, err)
		require.Equal(t, nodeId, d.nodeId)
		requireAccount(t, d, acc)
		requireWallet(t, d, acc)
		requireFollowedTo(t, friend, d, acc)
		d.shutdown()

		typed := "  " + strings.ToUpper(strings.ReplaceAll(phrase, " ", "  \n")) + "\t"
		d = startDevice(t, n, dir)
		_, err = d.login(secondPair.toPhraseRestore(typed))
		require.NoError(t, err, "the phrase works the way people type it")
		requireAccount(t, d, acc)
	})
}

func TestThePhraseIsShownOnlyToWhoKnowsThePassword(t *testing.T) {
	skipUnderLoad(t)
	t.Parallel()
	runOnNetwork(t, func(t *testing.T, n *network) {
		dir := t.TempDir()
		d := startDevice(t, n, dir)
		_, err := d.login(firstPair.toLogin())
		require.NoError(t, err)
		acc := account{userId: d.repo.GetOwner().UserId}

		for _, wrong := range []pair{{firstPair.login, secondPair.password}, {secondPair.login, firstPair.password}, {"", ""}} {
			var shown event.RecoveryPhraseResponse
			ask := event.GetRecoveryPhraseEvent{Login: wrong.login, Password: wrong.password}
			require.Error(t, d.call(event.PRIVATE_GET_SETTINGS_RECOVERY, ask, &shown))
			require.Empty(t, shown.Phrase)
		}

		shown := askPhrase(t, d, firstPair)
		require.False(t, shown.IsOnlyForThisDevice)
		d.shutdown()

		d = startDevice(t, n, dir)
		_, err = d.login(secondPair.toPhraseRestore(shown.Phrase))
		require.NoError(t, err)
		require.Equal(t, acc.userId, d.repo.GetOwner().UserId)
	})
}

func TestThePhraseOfAnOldAccount(t *testing.T) {
	skipUnderLoad(t)
	t.Parallel()
	runOnNetwork(t, func(t *testing.T, n *network) {
		friend := startDevice(t, n, t.TempDir())
		createAccount(t, friend, friendPair)
		dir := t.TempDir()
		d := startDevice(t, n, dir)
		acc := createOldAccount(t, d, firstPair, nil)
		befriend(t, d, &acc, friend)
		shown := askPhrase(t, d, firstPair)
		require.True(t, shown.IsOnlyForThisDevice, "the user is told that another device does not find the account by it")
		d.shutdown()

		d = startDevice(t, n, dir)
		recovered, err := d.login(secondPair.toPhraseRestore(shown.Phrase))
		require.NoError(t, err)
		requireAccount(t, d, acc)
		requireWallet(t, d, acc)
		requireFollowedTo(t, friend, d, acc)
		require.False(t, askPhrase(t, d, secondPair).IsOnlyForThisDevice)
		d.shutdown()

		recoverOnNewDevice(t, n, friend, acc, thirdPair.toPhraseRestore(recovered.RecoveryPhrase), event.RestoreEvent{})
	})
}

func TestPasswordsCannotBeChangedWithNoAccount(t *testing.T) {
	t.Parallel()
	runOnNetwork(t, func(t *testing.T, n *network) {
		dir := t.TempDir()
		d := startDevice(t, n, dir)
		_, err := d.login(firstPair.toChange(secondPair))
		require.ErrorIs(t, err, database.ErrNoAccount)
		require.True(t, d.disk.IsFirstRun(), "no store is made")
	})
}

func askPhrase(t *testing.T, d *device, p pair) event.RecoveryPhraseResponse {
	t.Helper()
	var shown event.RecoveryPhraseResponse
	ask := event.GetRecoveryPhraseEvent{Login: p.login, Password: p.password}
	require.NoError(t, d.call(event.PRIVATE_GET_SETTINGS_RECOVERY, ask, &shown))
	require.Len(t, strings.Fields(shown.Phrase), 24)
	return shown
}
