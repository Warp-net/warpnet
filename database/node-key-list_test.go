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
package database

import (
	"crypto/ed25519"
	"testing"

	local_store "github.com/Warp-net/warpnet/database/local-store"
	"github.com/Warp-net/warpnet/json"
	"github.com/stretchr/testify/require"
)

// deleteNodeKeys leaves the store as the first versions did, with no key in it.
func deleteNodeKeys(t *testing.T, db *local_store.DB) {
	t.Helper()
	list := nodeKeyList{db: db}
	require.NoError(t, db.Delete(list.buildHeadKey()))
	require.NoError(t, db.Delete(list.buildLinkKey(1)))
}

func requireNodeKeys(t *testing.T, list nodeKeyList, newestFirst ...ed25519.PrivateKey) {
	t.Helper()
	keys, err := list.list()
	require.NoError(t, err)
	require.Equal(t, newestFirst, keys)
}

func TestNodeKeyListMovesOnlyToTheKeyOfTheOpenStore(t *testing.T) {
	first, second, third := newNodePrivateKey(t), newNodePrivateKey(t), newNodePrivateKey(t)
	db := newTestDB(t)
	list := nodeKeyList{db: db}
	requireNodeKeys(t, list)
	isChanged, err := list.finishChange(first)
	require.NoError(t, err)
	require.False(t, isChanged)

	require.NoError(t, list.setCurrent(first))
	requireNodeKeys(t, list, first)

	require.NoError(t, list.prepareChange(first, second))
	requireNodeKeys(t, list, first)
	for _, other := range []ed25519.PrivateKey{first, third} {
		isChanged, err = list.finishChange(other)
		require.NoError(t, err)
		require.False(t, isChanged, "the store never moved to the prepared pair")
	}
	requireNodeKeys(t, list, first)

	require.NoError(t, list.prepareChange(first, third), "another change takes the place of the one cut short")
	isChanged, err = list.finishChange(second)
	require.NoError(t, err)
	require.False(t, isChanged)
	isChanged, err = list.finishChange(third)
	require.NoError(t, err)
	require.True(t, isChanged)
	requireNodeKeys(t, list, third, first)
	isChanged, err = list.finishChange(third)
	require.NoError(t, err)
	require.False(t, isChanged, "a change finishes once")
}

func TestNodeKeyListNeverRewritesTheOlderKeys(t *testing.T) {
	first, second := newNodePrivateKey(t), newNodePrivateKey(t)
	db := newTestDB(t)
	list := nodeKeyList{db: db}
	require.NoError(t, list.setCurrent(first))
	written, err := db.Get(list.buildLinkKey(1))
	require.NoError(t, err)

	for _, change := range [][2]ed25519.PrivateKey{{first, second}, {second, first}} {
		require.NoError(t, list.prepareChange(change[0], change[1]))
		isChanged, err := list.finishChange(change[1])
		require.NoError(t, err)
		require.True(t, isChanged)
	}
	requireNodeKeys(t, list, first, second, first)

	replaced := newNodePrivateKey(t)
	require.NoError(t, list.setCurrent(replaced))
	requireNodeKeys(t, list, replaced, second, first)
	kept, err := db.Get(list.buildLinkKey(1))
	require.NoError(t, err)
	require.Equal(t, written, kept)
}

func TestNodeKeyListTakesOverTheRecordsOfOlderVersions(t *testing.T) {
	first, second, third, next := newNodePrivateKey(t), newNodePrivateKey(t), newNodePrivateKey(t), newNodePrivateKey(t)
	currentKey := local_store.NewPrefixBuilder(AuthRepoName).AddRootID(nodePrivateKeyName).Build()
	oldKeysKey := local_store.NewPrefixBuilder(AuthRepoName).AddRootID(oldNodePrivateKeysName).Build()

	t.Run("with a history", func(t *testing.T) {
		db := newTestDB(t)
		list := nodeKeyList{db: db}
		oldKeys, err := json.Marshal([]ed25519.PrivateKey{first, second})
		require.NoError(t, err)
		require.NoError(t, db.Set(oldKeysKey, oldKeys))
		require.NoError(t, db.Set(currentKey, third))

		requireNodeKeys(t, list, third, second, first)
		_, err = db.Get(list.buildHeadKey())
		require.True(t, local_store.IsNotFoundError(err), "reading writes nothing")

		require.NoError(t, list.prepareChange(third, next))
		requireNodeKeys(t, list, third, second, first)
		isChanged, err := list.finishChange(next)
		require.NoError(t, err)
		require.True(t, isChanged)
		requireNodeKeys(t, list, next, third, second, first)
	})

	t.Run("with one key", func(t *testing.T) {
		db := newTestDB(t)
		list := nodeKeyList{db: db}
		require.NoError(t, db.Set(currentKey, first))
		requireNodeKeys(t, list, first)
		require.NoError(t, list.setCurrent(first))
		requireNodeKeys(t, list, first)
	})

	t.Run("a list cut short is not half made", func(t *testing.T) {
		store := newFaultStore(t)
		list := nodeKeyList{db: store}
		require.NoError(t, store.db.Set(currentKey, first))
		for _, method := range []string{"Set", "Commit"} {
			require.ErrorIs(t, nodeKeyList{db: store.arm(method, 1)}.prepareChange(first, next), errFault, method)
			requireNodeKeys(t, list, first)
		}
	})
}
