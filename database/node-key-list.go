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

package database

import (
	"crypto/ed25519"
	"slices"
	"strconv"

	"github.com/Warp-net/warpnet/database/local-store"
	"github.com/Warp-net/warpnet/json"
)

const (
	nodeKeyListName = "NODE_KEYS"
	nodeKeyHeadName = "HEAD"

	// the records older versions keep the keys in
	nodePrivateKeyName     = "NODE_KEY"
	oldNodePrivateKeysName = "OLD_NODE_KEYS"
)

type NodeKeyStorer interface {
	Get(key local_store.DatabaseKey) ([]byte, error)
	Set(key local_store.DatabaseKey, value []byte) error
	NewTxn() (local_store.WarpTransactioner, error)
}

type recordGetter interface {
	Get(key local_store.DatabaseKey) ([]byte, error)
}

// nodeKeyList is a linked list of the node private keys the account had on this
// device. The head is the current key. A link after the head is a change of the login
// and password that has not finished: the head moves to it once the store opens under
// the new pair.
type nodeKeyList struct {
	db NodeKeyStorer
}

type nodeKeyLink struct {
	Key  ed25519.PrivateKey `json:"key"`
	Prev uint64             `json:"prev"` // 0 before the first key
}

// list returns the keys from the current one to the first.
func (l nodeKeyList) list() ([]ed25519.PrivateKey, error) {
	head, err := l.readHead(l.db)
	if err != nil {
		return nil, err
	}
	if head == 0 {
		keys, err := l.readOldRecords(l.db)
		slices.Reverse(keys)
		return keys, err
	}
	var keys []ed25519.PrivateKey
	for number := head; number != 0; {
		link, err := l.readLink(l.db, number)
		if err != nil {
			return nil, err
		}
		keys = append(keys, link.Key)
		number = link.Prev
	}
	return keys, nil
}

// setCurrent replaces the current key, or starts the list with it.
func (l nodeKeyList) setCurrent(key ed25519.PrivateKey) error {
	txn, err := l.db.NewTxn()
	if err != nil {
		return err
	}
	defer txn.Rollback()
	if _, err = l.writeCurrent(txn, key); err != nil {
		return err
	}
	return txn.Commit()
}

// prepareChange adds next after the current key. The head stays.
func (l nodeKeyList) prepareChange(current, next ed25519.PrivateKey) error {
	txn, err := l.db.NewTxn()
	if err != nil {
		return err
	}
	defer txn.Rollback()
	head, err := l.writeCurrent(txn, current)
	if err != nil {
		return err
	}
	if err = l.writeLink(txn, head+1, nodeKeyLink{Key: next, Prev: head}); err != nil {
		return err
	}
	return txn.Commit()
}

// finishChange moves the head to the prepared key if it is the one the open store
// derives. Any other prepared key is left of a change that was cut short.
func (l nodeKeyList) finishChange(derivedKey ed25519.PrivateKey) (isChanged bool, err error) {
	head, err := l.readHead(l.db)
	if err != nil || head == 0 {
		return false, err
	}
	next, err := l.readLink(l.db, head+1)
	if local_store.IsNotFoundError(err) {
		return false, nil
	}
	if err != nil || !derivedKey.Equal(next.Key) {
		return false, err
	}
	err = l.db.Set(l.buildHeadKey(), []byte(strconv.FormatUint(head+1, 10)))
	return err == nil, err
}

// writeCurrent makes key the current one and returns the number of its link. Keys of
// an older version move into the list first.
func (l nodeKeyList) writeCurrent(txn local_store.WarpTransactioner, key ed25519.PrivateKey) (head uint64, err error) {
	if head, err = l.readHead(txn); err != nil {
		return 0, err
	}
	if head > 0 {
		current, err := l.readLink(txn, head)
		if err != nil {
			return 0, err
		}
		return head, l.writeLink(txn, head, nodeKeyLink{Key: key, Prev: current.Prev})
	}

	keys, err := l.readOldRecords(txn)
	if err != nil {
		return 0, err
	}
	if len(keys) == 0 {
		keys = []ed25519.PrivateKey{nil}
	}
	keys[len(keys)-1] = key
	for _, oldKey := range keys {
		if err = l.writeLink(txn, head+1, nodeKeyLink{Key: oldKey, Prev: head}); err != nil {
			return 0, err
		}
		head++
	}
	return head, txn.Set(l.buildHeadKey(), []byte(strconv.FormatUint(head, 10)))
}

// readHead returns 0 when there is no list yet.
func (l nodeKeyList) readHead(db recordGetter) (uint64, error) {
	data, err := db.Get(l.buildHeadKey())
	if local_store.IsNotFoundError(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return strconv.ParseUint(string(data), 10, 64)
}

func (l nodeKeyList) readLink(db recordGetter, number uint64) (link nodeKeyLink, err error) {
	data, err := db.Get(l.buildLinkKey(number))
	if err != nil {
		return link, err
	}
	return link, json.Unmarshal(data, &link)
}

func (l nodeKeyList) writeLink(txn local_store.WarpTransactioner, number uint64, link nodeKeyLink) error {
	data, err := json.Marshal(link)
	if err != nil {
		return err
	}
	return txn.Set(l.buildLinkKey(number), data)
}

// readOldRecords returns the keys an older version kept, the first one first.
func (l nodeKeyList) readOldRecords(db recordGetter) ([]ed25519.PrivateKey, error) {
	current, err := db.Get(local_store.NewPrefixBuilder(AuthRepoName).AddRootID(nodePrivateKeyName).Build())
	if local_store.IsNotFoundError(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	keys := make([]ed25519.PrivateKey, 0, 1)
	data, err := db.Get(local_store.NewPrefixBuilder(AuthRepoName).AddRootID(oldNodePrivateKeysName).Build())
	if err != nil && !local_store.IsNotFoundError(err) {
		return nil, err
	}
	if err == nil {
		if err = json.Unmarshal(data, &keys); err != nil {
			return nil, err
		}
	}
	return append(keys, current), nil
}

func (l nodeKeyList) buildHeadKey() local_store.DatabaseKey {
	return local_store.NewPrefixBuilder(AuthRepoName).AddRootID(nodeKeyListName).AddParentId(nodeKeyHeadName).Build()
}

func (l nodeKeyList) buildLinkKey(number uint64) local_store.DatabaseKey {
	return local_store.NewPrefixBuilder(AuthRepoName).AddRootID(nodeKeyListName).AddParentId(strconv.FormatUint(number, 10)).Build()
}
