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

func TestNodeKeyListKeepsEveryKey(t *testing.T) {
	first, second := newNodeKey(t), newNodeKey(t)
	db := newTestDB(t)
	list := NewNodeKeyList(db, nodeKeyNamespace)
	keys, err := list.List()
	require.NoError(t, err)
	require.Empty(t, keys)

	require.NoError(t, list.Append(first))
	requireNodeKeys(t, list, first)
	written, err := db.Get(list.buildLinkKey(1))
	require.NoError(t, err)
	require.NoError(t, list.Append(second))
	require.NoError(t, list.Append(first), "an account may go back to an older key")
	requireNodeKeys(t, list, first, second, first)

	replaced := newNodeKey(t)
	require.NoError(t, list.SetCurrent(replaced))
	requireNodeKeys(t, list, replaced, second, first)
	kept, err := db.Get(list.buildLinkKey(1))
	require.NoError(t, err)
	require.Equal(t, written, kept, "the first key is never written again")

	other := NewNodeKeyList(db, "/OTHER")
	require.NoError(t, other.SetCurrent(second), "the current key also starts a list")
	requireNodeKeys(t, other, second)
	requireNodeKeys(t, list, replaced, second, first)
}

func TestNodeKeyListIsReadAgainFromTheDisk(t *testing.T) {
	first, second := newNodeKey(t), newNodeKey(t)
	db, err := New(t.TempDir(), DefaultOptions().WithSmallFiles())
	require.NoError(t, err)
	t.Cleanup(db.Close)
	key := testKey("user", "password")
	require.NoError(t, db.Run(key))
	list := NewNodeKeyList(db, nodeKeyNamespace)
	require.NoError(t, list.Append(first))
	require.NoError(t, list.Append(second))
	db.Close()
	_, err = list.List()
	require.ErrorIs(t, err, ErrNotRunning)
	require.ErrorIs(t, list.Append(first), ErrNotRunning)
	require.ErrorIs(t, list.SetCurrent(first), ErrNotRunning)

	require.NoError(t, db.Run(testKey("user", "password")))
	requireNodeKeys(t, list, second, first)
}

func TestNodeKeyListTakesOverTheRecordsOfOlderVersions(t *testing.T) {
	first, second, third, next := newNodeKey(t), newNodeKey(t), newNodeKey(t), newNodeKey(t)
	currentKey := NewPrefixBuilder(nodeKeyNamespace).AddRootID(nodePrivateKeyName).Build()
	oldKeysKey := NewPrefixBuilder(nodeKeyNamespace).AddRootID(oldNodePrivateKeysName).Build()
	newOldStore := func(t *testing.T) *DB {
		t.Helper()
		db := newTestDB(t)
		oldKeys, err := json.Marshal([]ed25519.PrivateKey{first, second})
		require.NoError(t, err)
		require.NoError(t, db.Set(oldKeysKey, oldKeys))
		require.NoError(t, db.Set(currentKey, third))
		return db
	}

	t.Run("reading writes nothing", func(t *testing.T) {
		db := newOldStore(t)
		list := NewNodeKeyList(db, nodeKeyNamespace)
		requireNodeKeys(t, list, third, second, first)
		_, err := db.Get(list.buildHeadKey())
		require.True(t, IsNotFoundError(err))
	})

	t.Run("with the next key", func(t *testing.T) {
		list := NewNodeKeyList(newOldStore(t), nodeKeyNamespace)
		require.NoError(t, list.Append(next))
		requireNodeKeys(t, list, next, third, second, first)
	})

	t.Run("with another current key", func(t *testing.T) {
		list := NewNodeKeyList(newOldStore(t), nodeKeyNamespace)
		require.NoError(t, list.SetCurrent(next))
		requireNodeKeys(t, list, next, second, first)
	})

	t.Run("with no history", func(t *testing.T) {
		db := newTestDB(t)
		list := NewNodeKeyList(db, nodeKeyNamespace)
		require.NoError(t, db.Set(currentKey, first))
		requireNodeKeys(t, list, first)
		require.NoError(t, list.SetCurrent(first))
		requireNodeKeys(t, list, first)
	})

	t.Run("all at once or not at all", func(t *testing.T) {
		db := newOldStore(t)
		list := NewNodeKeyList(db, nodeKeyNamespace)
		for _, method := range []string{"Set", "Commit"} {
			broken := NewNodeKeyList(brokenTxnStore{DB: db, method: method}, nodeKeyNamespace)
			require.ErrorIs(t, broken.Append(next), errBrokenTxn, method)
			require.ErrorIs(t, broken.SetCurrent(next), errBrokenTxn, method)
			requireNodeKeys(t, list, third, second, first)
			_, err := db.Get(list.buildHeadKey())
			require.True(t, IsNotFoundError(err), method)
		}
	})
}

func TestNodeKeyListTellsABrokenListFromAnEmptyOne(t *testing.T) {
	db := newTestDB(t)
	list := NewNodeKeyList(db, nodeKeyNamespace)
	require.NoError(t, list.Append(newNodeKey(t)))
	require.NoError(t, list.Append(newNodeKey(t)))

	require.NoError(t, db.Delete(list.buildLinkKey(1)))
	_, err := list.List()
	require.Error(t, err, "a lost key must not pass for the end of the list")
	require.NoError(t, db.Set(list.buildHeadKey(), []byte("not a number")))
	_, err = list.List()
	require.Error(t, err)
	require.Error(t, list.Append(newNodeKey(t)))
}
