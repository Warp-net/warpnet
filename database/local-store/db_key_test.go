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
	"os"
	"path/filepath"
	"testing"

	"github.com/Warp-net/warpnet/security"
	"github.com/stretchr/testify/require"
)

func TestChangeEncryptionKeyMovesThePassword(t *testing.T) {
	dir := t.TempDir()
	key := NewPrefixBuilder("/DISK").AddRootID("k").Build()
	oldKey, err := security.DeriveDatabaseKey("user", "forgotten")
	require.NoError(t, err)
	newKey, err := security.DeriveDatabaseKey("user", "renewed")
	require.NoError(t, err)

	db, err := New(dir, DefaultOptions())
	require.NoError(t, err)
	require.NoError(t, db.Run("user", "forgotten"))
	require.NoError(t, db.Set(key, []byte("v")))
	require.ErrorIs(t, db.ChangeEncryptionKey(oldKey, newKey), ErrIsRunning)
	db.Close()
	before, err := os.ReadDir(filepath.Join(dir, version0))
	require.NoError(t, err)

	require.ErrorIs(t, db.ChangeEncryptionKey(newKey, oldKey), ErrWrongPassword)
	require.NoError(t, db.ChangeEncryptionKey(oldKey, newKey))
	after, err := os.ReadDir(filepath.Join(dir, version0))
	require.NoError(t, err)
	require.Equal(t, len(before), len(after), "no file is added next to the store")

	reopened, err := New(dir, DefaultOptions())
	require.NoError(t, err)
	require.ErrorIs(t, reopened.Run("user", "forgotten"), ErrWrongPassword)
	require.NoError(t, reopened.Run("user", "renewed"))
	got, err := reopened.Get(key)
	require.NoError(t, err)
	require.Equal(t, []byte("v"), got)
	reopened.Close()
}

func TestRunWithKeyOpensWithTheMasterKey(t *testing.T) {
	db, err := New(t.TempDir(), DefaultOptions())
	require.NoError(t, err)
	require.NoError(t, db.Run("user", "pass"))
	masterKey, err := db.GetEncryptionKey()
	require.NoError(t, err)
	db.Close()
	_, err = db.GetEncryptionKey()
	require.ErrorIs(t, err, ErrNotRunning)

	require.ErrorIs(t, db.RunWithKey([]byte("fedcba9876543210fedcba9876543210")), ErrWrongPassword)
	require.NoError(t, db.RunWithKey(masterKey))
	require.ErrorIs(t, db.RunWithKey(masterKey), ErrIsRunning)
	db.Close()
}

func TestRunWithKeyNeverCreatesAStore(t *testing.T) {
	dir := t.TempDir()
	db, err := New(dir, DefaultOptions())
	require.NoError(t, err)

	require.ErrorIs(t, db.RunWithKey([]byte("0123456789abcdef0123456789abcdef")), ErrNoKeyRegistry)
	require.ErrorIs(t, db.ChangeEncryptionKey(nil, nil), ErrNoKeyRegistry)
	require.True(t, db.IsFirstRun())
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Empty(t, entries)
}

func TestInMemoryStoreRefusesKeyChanges(t *testing.T) {
	db, err := New("", DefaultOptions().WithInMemory(true))
	require.NoError(t, err)
	require.NoError(t, db.Run("user", "pass"))
	_, err = db.GetEncryptionKey()
	require.NoError(t, err)
	db.Close()

	require.ErrorIs(t, db.RunWithKey(nil), ErrInMemory)
	require.ErrorIs(t, db.ChangeEncryptionKey(nil, nil), ErrInMemory)
}
