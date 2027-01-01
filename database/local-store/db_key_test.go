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
	"bytes"
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	"github.com/Warp-net/warpnet/security"
	"github.com/dgraph-io/badger/v4"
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
	require.NoError(t, db.Run(oldKey))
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
	require.ErrorIs(t, reopened.Run(oldKey), ErrWrongPassword)
	require.NoError(t, reopened.Run(newKey))
	got, err := reopened.Get(key)
	require.NoError(t, err)
	require.Equal(t, []byte("v"), got)
	reopened.Close()
}

func TestRunChecksTheKeyOfAnOpenStore(t *testing.T) {
	db, err := New(t.TempDir(), DefaultOptions())
	require.NoError(t, err)
	key := testKey("user", "pass")
	require.NoError(t, db.Run(key))
	masterKey, err := db.GetEncryptionKey()
	require.NoError(t, err)
	require.Equal(t, key, masterKey)

	require.ErrorIs(t, db.Run(testKey("user", "guess")), ErrWrongPassword)
	require.NoError(t, db.Run(masterKey))
	db.Close()
	_, err = db.GetEncryptionKey()
	require.ErrorIs(t, err, ErrNotRunning)
	require.ErrorIs(t, db.Run(testKey("user", "guess")), ErrWrongPassword)
}

func TestChangeEncryptionKeyNeedsAStore(t *testing.T) {
	dir := t.TempDir()
	db, err := New(dir, DefaultOptions())
	require.NoError(t, err)

	require.ErrorIs(t, db.ChangeEncryptionKey(nil, nil), ErrNoKeyRegistry)
	require.True(t, db.IsFirstRun())
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Empty(t, entries)
}

func TestInMemoryStoreRefusesKeyChanges(t *testing.T) {
	db, err := New("", DefaultOptions().WithInMemory(true))
	require.NoError(t, err)
	require.NoError(t, db.Run(testKey("user", "pass")))
	_, err = db.GetEncryptionKey()
	require.NoError(t, err)
	db.Close()

	require.ErrorIs(t, db.ChangeEncryptionKey(nil, nil), ErrInMemory)
}

func randomKey(t *testing.T) []byte {
	t.Helper()
	key := make([]byte, 32)
	_, err := rand.Read(key)
	require.NoError(t, err)
	return key
}

func TestChangeEncryptionKeyManyTimesKeepsEveryValue(t *testing.T) {
	dir := t.TempDir()
	db, err := New(dir, DefaultOptions())
	require.NoError(t, err)
	key := randomKey(t)
	require.NoError(t, db.Run(key))

	for round := range 15 {
		require.NoError(t, db.Set(DatabaseKey(fmt.Sprintf("/ROUND/%02d", round)), []byte{byte(round)}))
		db.Close()
		next := randomKey(t)
		require.NoError(t, db.ChangeEncryptionKey(key, next))
		require.ErrorIs(t, db.Run(key), ErrWrongPassword, "round %d", round)
		require.NoError(t, db.Run(next), "round %d", round)
		key = next
	}
	for round := range 15 {
		got, err := db.Get(DatabaseKey(fmt.Sprintf("/ROUND/%02d", round)))
		require.NoError(t, err)
		require.Equal(t, []byte{byte(round)}, got)
	}
	db.Close()
	require.NoFileExists(t, filepath.Join(dir, version0, badger.KeyRegistryRewriteFileName))
}

func TestChangeEncryptionKeyCanGoBackToAnOldKey(t *testing.T) {
	db, err := New(t.TempDir(), DefaultOptions())
	require.NoError(t, err)
	first, second := randomKey(t), randomKey(t)
	require.NoError(t, db.Run(first))
	db.Close()

	require.NoError(t, db.ChangeEncryptionKey(first, second))
	require.NoError(t, db.ChangeEncryptionKey(second, first))
	require.ErrorIs(t, db.Run(second), ErrWrongPassword)
	require.NoError(t, db.Run(first))
	db.Close()
}

// The master key only wraps the data keys, as with `badger rotate`: an old copy
// of the registry still opens the data with the old key.
func TestAnOldRegistryCopyStillOpensWithTheOldKey(t *testing.T) {
	dir := t.TempDir()
	registry := filepath.Join(dir, version0, badger.KeyRegistryFileName)
	db, err := New(dir, DefaultOptions())
	require.NoError(t, err)
	oldKey, newKey := randomKey(t), randomKey(t)
	require.NoError(t, db.Run(oldKey))
	require.NoError(t, db.Set(DatabaseKey("/A/before"), []byte("before")))
	db.Close()
	oldCopy, err := os.ReadFile(registry)
	require.NoError(t, err)

	require.NoError(t, db.ChangeEncryptionKey(oldKey, newKey))
	require.NoError(t, db.Run(newKey))
	require.NoError(t, db.Set(DatabaseKey("/A/after"), []byte("after")))
	db.Close()

	require.NoError(t, os.WriteFile(registry, oldCopy, 0o600))
	require.NoError(t, db.Run(oldKey))
	for _, name := range []string{"before", "after"} {
		got, err := db.Get(DatabaseKey("/A/" + name))
		require.NoError(t, err)
		require.Equal(t, []byte(name), got)
	}
	db.Close()
}

func TestARotationCutShortLeavesTheOldKeyWorking(t *testing.T) {
	dir := t.TempDir()
	db, err := New(dir, DefaultOptions())
	require.NoError(t, err)
	oldKey, newKey := randomKey(t), randomKey(t)
	require.NoError(t, db.Run(oldKey))
	db.Close()

	// A crash between writing the new registry and renaming it over the old one.
	leftover := filepath.Join(dir, version0, badger.KeyRegistryRewriteFileName)
	require.NoError(t, os.WriteFile(leftover, []byte("half written"), 0o600))
	require.NoError(t, db.Run(oldKey))
	db.Close()

	require.NoError(t, db.ChangeEncryptionKey(oldKey, newKey))
	require.NoFileExists(t, leftover)
	require.NoError(t, db.Run(newKey))
	db.Close()
}

func TestChangeEncryptionKeyRefusesAKeyAESCannotUse(t *testing.T) {
	dir := t.TempDir()
	db, err := New(dir, DefaultOptions())
	require.NoError(t, err)
	key := randomKey(t)
	require.NoError(t, db.Run(key))
	db.Close()

	require.ErrorIs(t, db.ChangeEncryptionKey(key, nil), ErrEmptyKey, "an empty key would leave the data keys in the clear")
	for _, size := range []int{7, 31, 33} {
		require.Error(t, db.ChangeEncryptionKey(key, make([]byte, size)), size)
	}
	require.NoFileExists(t, filepath.Join(dir, version0, badger.KeyRegistryRewriteFileName))
	require.NoError(t, db.Run(key), "a refused key leaves the store as it was")
	db.Close()
}

func TestRunRefusesKeysAESCannotUseWithoutCreatingAStore(t *testing.T) {
	dir := t.TempDir()
	db, err := New(dir, DefaultOptions())
	require.NoError(t, err)

	for _, size := range []int{1, 15, 31, 33, 64} {
		require.Error(t, db.Run(make([]byte, size)), size)
		require.True(t, db.IsClosed())
	}
	require.True(t, db.IsFirstRun())
}

func TestABrokenRegistryFailsWithoutPanicking(t *testing.T) {
	cases := map[string]func(t *testing.T, path string){
		"empty": func(t *testing.T, path string) { require.NoError(t, os.Truncate(path, 0)) },
		"garbage": func(t *testing.T, path string) {
			require.NoError(t, os.WriteFile(path, bytes.Repeat([]byte{0x42}, 200), 0o600))
		},
		"cut in half": func(t *testing.T, path string) {
			data, err := os.ReadFile(path)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(path, data[:len(data)/2], 0o600))
		},
		"a directory": func(t *testing.T, path string) {
			require.NoError(t, os.Remove(path))
			require.NoError(t, os.Mkdir(path, 0o700))
		},
	}
	for name, breakIt := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			db, err := New(dir, DefaultOptions())
			require.NoError(t, err)
			key := randomKey(t)
			require.NoError(t, db.Run(key))
			db.Close()
			breakIt(t, filepath.Join(dir, version0, badger.KeyRegistryFileName))

			require.NotPanics(t, func() {
				require.Error(t, db.Run(key))
				require.True(t, db.IsClosed())
				require.Error(t, db.ChangeEncryptionKey(key, randomKey(t)))
			})
		})
	}
}

func TestChangeEncryptionKeyOnAReadOnlyStoreKeepsTheOldKey(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("windows and root write into read-only directories")
	}
	dir := t.TempDir()
	db, err := New(dir, DefaultOptions())
	require.NoError(t, err)
	oldKey, newKey := randomKey(t), randomKey(t)
	require.NoError(t, db.Run(oldKey))
	db.Close()

	storeDir := filepath.Join(dir, version0)
	require.NoError(t, os.Chmod(storeDir, 0o500))
	err = db.ChangeEncryptionKey(oldKey, newKey)
	require.NoError(t, os.Chmod(storeDir, 0o700))
	require.Error(t, err)

	require.ErrorIs(t, db.Run(newKey), ErrWrongPassword)
	require.NoError(t, db.Run(oldKey))
	db.Close()
}

func TestRunOnAnOpenStoreRefusesAnyOtherKey(t *testing.T) {
	db, err := New("", DefaultOptions().WithInMemory(true))
	require.NoError(t, err)
	key := randomKey(t)
	require.NoError(t, db.Run(key))
	t.Cleanup(db.Close)

	flipped := bytes.Clone(key)
	flipped[31] ^= 1
	for name, other := range map[string][]byte{
		"one bit off": flipped,
		"prefix":      key[:16],
		"longer":      append(bytes.Clone(key), 0),
		"zeros":       make([]byte, 32),
	} {
		require.ErrorIs(t, db.Run(other), ErrWrongPassword, name)
	}
	require.Error(t, db.Run(nil))
	require.NoError(t, db.Run(bytes.Clone(key)))
}

func TestGetEncryptionKeyHandsOutACopy(t *testing.T) {
	db, err := New("", DefaultOptions().WithInMemory(true))
	require.NoError(t, err)
	key := randomKey(t)
	require.NoError(t, db.Run(bytes.Clone(key)))
	t.Cleanup(db.Close)

	got, err := db.GetEncryptionKey()
	require.NoError(t, err)
	security.Wipe(got)
	require.NoError(t, db.Run(key), "wiping the copy must not change the store's key")
}

func TestManyLoginsAtOnceOnAnOpenStore(t *testing.T) {
	db, err := New(t.TempDir(), DefaultOptions())
	require.NoError(t, err)
	key := randomKey(t)
	require.NoError(t, db.Run(bytes.Clone(key)))
	t.Cleanup(db.Close)

	var wg sync.WaitGroup
	errs := make([]error, 64)
	for i := range errs {
		wg.Go(func() {
			attempt := bytes.Clone(key)
			if i%2 == 1 {
				attempt[i%32] ^= 0xff
			}
			errs[i] = db.Run(attempt)
		})
	}
	wg.Wait()
	for i, err := range errs {
		if i%2 == 1 {
			require.ErrorIs(t, err, ErrWrongPassword, i)
		} else {
			require.NoError(t, err, i)
		}
	}
}

func TestLoginsRacingToOpenTheStoreLeaveItUsable(t *testing.T) {
	db, err := New(t.TempDir(), DefaultOptions())
	require.NoError(t, err)
	key := randomKey(t)
	require.NoError(t, db.Run(bytes.Clone(key)))
	db.Close()

	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := range errs {
		wg.Go(func() { errs[i] = db.Run(bytes.Clone(key)) })
	}
	wg.Wait()
	t.Cleanup(db.Close)

	var opened int
	for _, err := range errs {
		if err == nil {
			opened++
		}
	}
	require.GreaterOrEqual(t, opened, 1)
	require.False(t, db.IsClosed())
	require.NotPanics(t, func() {
		require.NoError(t, db.Set(DatabaseKey("/RACE/key"), []byte("value")))
		got, err := db.Get(DatabaseKey("/RACE/key"))
		require.NoError(t, err)
		require.Equal(t, []byte("value"), got)
	}, "a losing login must not take the winner's handle away")
}
