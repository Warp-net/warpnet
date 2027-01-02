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
	"sync"
	"time"

	local_store "github.com/Warp-net/warpnet/database/local-store"
)

// tappedStore calls its hooks around every operation of the store it stands for, one
// hook at a time.
type tappedStore struct {
	*local_store.DB
	mx     sync.Mutex
	before func(operation string) error
	after  func(operation string)
}

// writes change what a run that stops here leaves on the disk.
var writes = map[string]bool{
	"Run": true, "Set": true, "SetWithTTL": true, "Delete": true, "Commit": true, "ChangeEncryptionKey": true, "Erase": true,
}

func (s *tappedStore) tap(operation string, run func() error) error {
	if err := s.callBefore(operation); err != nil {
		return err
	}
	err := run()
	if s.after != nil {
		s.mx.Lock()
		defer s.mx.Unlock()
		s.after(operation)
	}
	return err
}

func (s *tappedStore) callBefore(operation string) error {
	if s.before == nil {
		return nil
	}
	s.mx.Lock()
	defer s.mx.Unlock()
	return s.before(operation)
}

func (s *tappedStore) Run(encryptionKey []byte) error {
	return s.tap("Run", func() error { return s.DB.Run(encryptionKey) })
}

func (s *tappedStore) Set(key local_store.DatabaseKey, value []byte) error {
	return s.tap("Set", func() error { return s.DB.Set(key, value) })
}

func (s *tappedStore) SetWithTTL(key local_store.DatabaseKey, value []byte, ttl time.Duration) error {
	return s.tap("SetWithTTL", func() error { return s.DB.SetWithTTL(key, value, ttl) })
}

func (s *tappedStore) Delete(key local_store.DatabaseKey) error {
	return s.tap("Delete", func() error { return s.DB.Delete(key) })
}

func (s *tappedStore) ChangeEncryptionKey(oldKey, newKey []byte) error {
	return s.tap("ChangeEncryptionKey", func() error { return s.DB.ChangeEncryptionKey(oldKey, newKey) })
}

func (s *tappedStore) Erase() error {
	return s.tap("Erase", s.DB.Erase)
}

func (s *tappedStore) Get(key local_store.DatabaseKey) (value []byte, err error) {
	err = s.tap("Get", func() error {
		var getErr error
		value, getErr = s.DB.Get(key)
		return getErr
	})
	return value, err
}

func (s *tappedStore) GetEncryptionKey() (key []byte, err error) {
	err = s.tap("GetEncryptionKey", func() error {
		var getErr error
		key, getErr = s.DB.GetEncryptionKey()
		return getErr
	})
	return key, err
}

func (s *tappedStore) IsEmpty() (isEmpty bool, err error) {
	err = s.tap("IsEmpty", func() error {
		var readErr error
		isEmpty, readErr = s.DB.IsEmpty()
		return readErr
	})
	return isEmpty, err
}

func (s *tappedStore) NewTxn() (txn local_store.WarpTransactioner, err error) {
	err = s.tap("NewTxn", func() error {
		var txnErr error
		txn, txnErr = s.DB.NewTxn()
		return txnErr
	})
	if err != nil {
		return nil, err
	}
	return &tappedTxn{WarpTransactioner: txn, store: s}, nil
}

// tappedTxn reports a commit only when it writes: the store reads through them too.
type tappedTxn struct {
	local_store.WarpTransactioner
	store     *tappedStore
	isWriting bool
}

func (t *tappedTxn) Set(key local_store.DatabaseKey, value []byte) error {
	t.isWriting = true
	return t.WarpTransactioner.Set(key, value)
}

func (t *tappedTxn) SetWithTTL(key local_store.DatabaseKey, value []byte, ttl time.Duration) error {
	t.isWriting = true
	return t.WarpTransactioner.SetWithTTL(key, value, ttl)
}

func (t *tappedTxn) Delete(key local_store.DatabaseKey) error {
	t.isWriting = true
	return t.WarpTransactioner.Delete(key)
}

func (t *tappedTxn) Increment(key local_store.DatabaseKey) (uint64, error) {
	t.isWriting = true
	return t.WarpTransactioner.Increment(key)
}

func (t *tappedTxn) Commit() error {
	if !t.isWriting {
		return t.WarpTransactioner.Commit()
	}
	return t.store.tap("Commit", t.WarpTransactioner.Commit)
}
