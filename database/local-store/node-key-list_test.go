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
package local_store

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"testing"

	"github.com/Warp-net/warpnet/json"
	"github.com/stretchr/testify/require"
)

const nodeKeyNamespace = "/KEYS"

func newNodeKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	return key
}

var errBrokenTxn = errors.New("the transaction failed")

// brokenTxnStore gives transactions that fail on the named method.
type brokenTxnStore struct {
	*DB
	method string
}

type brokenTxn struct {
	WarpTransactioner
	method string
}

func (s brokenTxnStore) NewTxn() (WarpTransactioner, error) {
	txn, err := s.DB.NewTxn()
	return brokenTxn{WarpTransactioner: txn, method: s.method}, err
}

func (t brokenTxn) Set(key DatabaseKey, value []byte) error {
	if t.method == "Set" {
		return errBrokenTxn
	}
	return t.WarpTransactioner.Set(key, value)
}

func (t brokenTxn) Commit() error {
	if t.method == "Commit" {
		return errBrokenTxn
	}
	return t.WarpTransactioner.Commit()
}

func requireNodeKeys(t *testing.T, list NodeKeyList, newestFirst ...ed25519.PrivateKey) {
	t.Helper()
	keys, err := list.List()
	require.NoError(t, err)
	require.Equal(t, newestFirst, keys)
}

func TestNodeKeyListMovesOnlyToTheKeyOfTheOpenStore(t *testing.T) {
	first, second, third := newNodeKey(t), newNodeKey(t), newNodeKey(t)
	db := newTestDB(t)
	list := NewNodeKeyList(db, nodeKeyNamespace)
	requireNodeKeys(t, list)
	isChanged, err := list.FinishChange(first)
	require.NoError(t, err)
	require.False(t, isChanged)

	require.NoError(t, list.SetCurrent(first))
	requireNodeKeys(t, list, first)

	require.NoError(t, list.PrepareChange(first, second))
	requireNodeKeys(t, list, first)
	for _, other := range []ed25519.PrivateKey{first, third} {
		isChanged, err = list.FinishChange(other)
		require.NoError(t, err)
		require.False(t, isChanged, "the store never moved to the prepared pair")
	}
	requireNodeKeys(t, list, first)

	require.NoError(t, list.PrepareChange(first, third), "another change takes the place of the one cut short")
	isChanged, err = list.FinishChange(second)
	require.NoError(t, err)
	require.False(t, isChanged)
	isChanged, err = list.FinishChange(third)
	require.NoError(t, err)
	require.True(t, isChanged)
	requireNodeKeys(t, list, third, first)
	isChanged, err = list.FinishChange(third)
	require.NoError(t, err)
	require.False(t, isChanged, "a change finishes once")
}

func TestNodeKeyListNeverRewritesTheOlderKeys(t *testing.T) {
	first, second := newNodeKey(t), newNodeKey(t)
	db := newTestDB(t)
	list := NewNodeKeyList(db, nodeKeyNamespace)
	require.NoError(t, list.SetCurrent(first))
	written, err := db.Get(list.buildLinkKey(1))
	require.NoError(t, err)

	for _, change := range [][2]ed25519.PrivateKey{{first, second}, {second, first}} {
		require.NoError(t, list.PrepareChange(change[0], change[1]))
		isChanged, err := list.FinishChange(change[1])
		require.NoError(t, err)
		require.True(t, isChanged)
	}
	requireNodeKeys(t, list, first, second, first)

	replaced := newNodeKey(t)
	require.NoError(t, list.SetCurrent(replaced))
	requireNodeKeys(t, list, replaced, second, first)
	kept, err := db.Get(list.buildLinkKey(1))
	require.NoError(t, err)
	require.Equal(t, written, kept)
}

func TestNodeKeyListTakesOverTheRecordsOfOlderVersions(t *testing.T) {
	first, second, third, next := newNodeKey(t), newNodeKey(t), newNodeKey(t), newNodeKey(t)
	currentKey := NewPrefixBuilder(nodeKeyNamespace).AddRootID(nodePrivateKeyName).Build()
	oldKeysKey := NewPrefixBuilder(nodeKeyNamespace).AddRootID(oldNodePrivateKeysName).Build()

	t.Run("with a history", func(t *testing.T) {
		db := newTestDB(t)
		list := NewNodeKeyList(db, nodeKeyNamespace)
		oldKeys, err := json.Marshal([]ed25519.PrivateKey{first, second})
		require.NoError(t, err)
		require.NoError(t, db.Set(oldKeysKey, oldKeys))
		require.NoError(t, db.Set(currentKey, third))

		requireNodeKeys(t, list, third, second, first)
		_, err = db.Get(list.buildHeadKey())
		require.True(t, IsNotFoundError(err), "reading writes nothing")

		require.NoError(t, list.PrepareChange(third, next))
		requireNodeKeys(t, list, third, second, first)
		isChanged, err := list.FinishChange(next)
		require.NoError(t, err)
		require.True(t, isChanged)
		requireNodeKeys(t, list, next, third, second, first)
	})

	t.Run("with one key", func(t *testing.T) {
		db := newTestDB(t)
		list := NewNodeKeyList(db, nodeKeyNamespace)
		require.NoError(t, db.Set(currentKey, first))
		requireNodeKeys(t, list, first)
		require.NoError(t, list.SetCurrent(first))
		requireNodeKeys(t, list, first)
	})

	t.Run("a list cut short is not half made", func(t *testing.T) {
		db := newTestDB(t)
		list := NewNodeKeyList(db, nodeKeyNamespace)
		require.NoError(t, db.Set(currentKey, first))
		for _, method := range []string{"Set", "Commit"} {
			broken := NewNodeKeyList(brokenTxnStore{DB: db, method: method}, nodeKeyNamespace)
			require.ErrorIs(t, broken.PrepareChange(first, next), errBrokenTxn, method)
			requireNodeKeys(t, list, first)
		}
	})
}
