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

	"github.com/stretchr/testify/require"
)

func TestPhraseKeyResetsThePassword(t *testing.T) {
	dir := t.TempDir()
	storeKey := []byte("0123456789abcdef0123456789abcdef")
	key := NewPrefixBuilder("/DISK").AddRootID("k").Build()

	db, err := New(dir, DefaultOptions())
	require.NoError(t, err)
	require.NoError(t, db.Run("user", "forgotten"))
	require.NoError(t, db.Set(key, []byte("v")))
	require.NoError(t, db.SetPhraseKey(storeKey))
	db.Close()

	require.NoError(t, db.Run("user", "forgotten"), "a phrase wrapper alone keeps the password path")
	db.Close()

	require.ErrorIs(t, db.RunWithPhraseKey([]byte("fedcba9876543210fedcba9876543210")), ErrWrongRecoveryPhrase)
	require.NoError(t, db.RunWithPhraseKey(storeKey))
	require.ErrorIs(t, db.RunWithPhraseKey(storeKey), ErrIsRunning)
	got, err := db.Get(key)
	require.NoError(t, err)
	require.Equal(t, []byte("v"), got)
	require.NoError(t, db.SetPassword("user", "renewed"))
	db.Close()

	reopened, err := New(dir, DefaultOptions())
	require.NoError(t, err)
	require.ErrorIs(t, reopened.Run("user", "forgotten"), ErrWrongPassword)
	require.NoError(t, reopened.Run("user", "renewed"))
	got, err = reopened.Get(key)
	require.NoError(t, err)
	require.Equal(t, []byte("v"), got)
	reopened.Close()

	require.NoError(t, reopened.RunWithPhraseKey(storeKey), "resetting the password keeps the phrase")
	reopened.Close()
}

func TestRunWithPhraseKeyNeedsAPhrase(t *testing.T) {
	db, err := New(t.TempDir(), DefaultOptions())
	require.NoError(t, err)
	require.NoError(t, db.Run("user", "pass"))
	db.Close()

	require.ErrorIs(t, db.RunWithPhraseKey([]byte("0123456789abcdef0123456789abcdef")), ErrNoRecoveryPhrase)
}

func TestDeletePhraseKeyKeepsTheResetPassword(t *testing.T) {
	storeKey := []byte("0123456789abcdef0123456789abcdef")
	db, err := New(t.TempDir(), DefaultOptions())
	require.NoError(t, err)
	require.NoError(t, db.Run("user", "old"))
	isSet, err := db.IsPhraseKeySet()
	require.NoError(t, err)
	require.False(t, isSet)

	require.NoError(t, db.SetPhraseKey(storeKey))
	require.NoError(t, db.SetPassword("user", "new"))
	isSet, err = db.IsPhraseKeySet()
	require.NoError(t, err)
	require.True(t, isSet)

	require.NoError(t, db.DeletePhraseKey())
	require.NoError(t, db.DeletePhraseKey(), "deleting twice is not an error")
	isSet, err = db.IsPhraseKeySet()
	require.NoError(t, err)
	require.False(t, isSet)
	db.Close()

	require.ErrorIs(t, db.DeletePhraseKey(), ErrNotRunning)
	require.ErrorIs(t, db.RunWithPhraseKey(storeKey), ErrNoRecoveryPhrase)
	require.NoError(t, db.Run("user", "new"), "the reset password still opens the store")
	db.Close()
}

func TestKeyWrapTravelsWithTheExport(t *testing.T) {
	storeKey := []byte("0123456789abcdef0123456789abcdef")
	src, err := New(t.TempDir(), DefaultOptions())
	require.NoError(t, err)
	require.NoError(t, src.Run("user", "old"))
	require.NoError(t, src.SetPhraseKey(storeKey))
	require.NoError(t, src.SetPassword("user", "new"))

	archive := filepath.Join(t.TempDir(), "data.zip")
	f, err := os.Create(archive)
	require.NoError(t, err)
	require.NoError(t, src.Export(f))
	require.NoError(t, f.Close())
	src.Close()

	dst, err := New(t.TempDir(), DefaultOptions())
	require.NoError(t, err)
	require.NoError(t, dst.Import(archive))
	require.NoError(t, dst.Run("user", "new"))
	dst.Close()
	require.NoError(t, dst.RunWithPhraseKey(storeKey))
	dst.Close()
}

func TestRunRejectsAnUnknownKeyWrapVersion(t *testing.T) {
	db, err := New(t.TempDir(), DefaultOptions())
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(db.Path(), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(db.Path(), keyWrapFile), []byte(`{"version":2}`), 0o600))

	require.ErrorIs(t, db.Run("user", "pass"), ErrUnsupportedKeyWrap)
}

func TestKeyWrapIsOnDiskOnly(t *testing.T) {
	db, err := New("", DefaultOptions().WithInMemory(true))
	require.NoError(t, err)
	require.ErrorIs(t, db.RunWithPhraseKey([]byte("k")), ErrInMemory)
	require.NoError(t, db.Run("user", "pass"))
	defer db.Close()
	require.ErrorIs(t, db.SetPhraseKey([]byte("k")), ErrInMemory)
	require.ErrorIs(t, db.SetPassword("user", "pass"), ErrInMemory)
	require.ErrorIs(t, db.DeletePhraseKey(), ErrInMemory)
	isSet, err := db.IsPhraseKeySet()
	require.NoError(t, err)
	require.False(t, isSet)
}
