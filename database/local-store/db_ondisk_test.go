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
	"archive/zip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestNewOnDiskLifecycle drives the on-disk branch of New/Run/Close that the
// in-memory suite never reaches: the first-run lock file, the background GC
// loop, a real Sync, and reopening the same directory.
func TestNewOnDiskLifecycle(t *testing.T) {
	dir := t.TempDir()

	db, err := New(dir, DefaultOptions().
		WithIntervalGC(10*time.Millisecond).
		WithSleepGC(time.Millisecond).
		WithDiscardRatioGC(0.5))
	require.NoError(t, err)
	require.True(t, db.IsFirstRun())
	require.NotEmpty(t, db.Path())

	require.NoError(t, db.Run(testKey("user", "pass")))
	require.False(t, db.IsClosed())
	require.False(t, db.IsFirstRun(), "the lock file marks the store as already initialised")

	key := NewPrefixBuilder("/DISK").AddRootID("k").Build()
	require.NoError(t, db.Set(key, []byte("v")))
	require.NoError(t, db.Sync())

	got, err := db.Get(key)
	require.NoError(t, err)
	require.Equal(t, []byte("v"), got)

	// let the GC ticker fire at least once
	time.Sleep(40 * time.Millisecond)
	db.GC()

	require.NotNil(t, db.InnerDB())
	require.NotEmpty(t, db.Stats())

	db.Close()
	require.True(t, db.IsClosed())

	// a second store over the same directory sees the first-run flag
	reopened, err := New(dir, DefaultOptions())
	require.NoError(t, err)
	require.False(t, reopened.IsFirstRun())

	require.NoError(t, reopened.Run(testKey("user", "pass")))
	defer reopened.Close()

	got, err = reopened.Get(key)
	require.NoError(t, err)
	require.Equal(t, []byte("v"), got)
}

func TestRunRejectsWrongPassword(t *testing.T) {
	dir := t.TempDir()

	db, err := New(dir, DefaultOptions())
	require.NoError(t, err)
	require.NoError(t, db.Run(testKey("user", "pass")))
	db.Close()

	wrong, err := New(dir, DefaultOptions())
	require.NoError(t, err)
	require.ErrorIs(t, wrong.Run(testKey("user", "not-the-password")), ErrWrongPassword)
}

func TestNewFillsInZeroGCOptions(t *testing.T) {
	db, err := New("", &Options{isInMemory: true})
	require.NoError(t, err)
	require.Equal(t, defaultIntervalGC, db.intervalGC)
	require.Equal(t, defaultDiscardRatioGC, db.discardRatioGC)
	require.Equal(t, defaultSleepGC, db.sleepGC)
}

func TestGCOnDeadStore(t *testing.T) {
	db, err := New("", DefaultOptions().WithInMemory(true))
	require.NoError(t, err)
	// not running yet: GC returns rather than touching a nil badger handle
	db.GC()

	var nilDB *DB
	require.Panics(t, func() { nilDB.GC() })
	require.Panics(t, func() { nilDB.InnerDB() })
	require.Empty(t, nilDB.Path())
	require.True(t, nilDB.IsClosed())
}

func TestPageLimitClamps(t *testing.T) {
	require.Equal(t, defaultLimit, *pageLimit(nil))

	zero := uint64(0)
	require.Equal(t, defaultLimit, *pageLimit(&zero))

	over := MaxPageLimit + 1
	require.Equal(t, MaxPageLimit, *pageLimit(&over))

	exact := uint64(7)
	require.Equal(t, exact, *pageLimit(&exact))
}

func TestTxnBatchSet(t *testing.T) {
	db, err := New("", DefaultOptions().WithInMemory(true))
	require.NoError(t, err)
	require.NoError(t, db.Run(testKey("user", "pass")))
	defer db.Close()

	txn, err := db.NewTxn()
	require.NoError(t, err)

	items := make([]ListItem, 0, 3)
	for _, id := range []string{"a", "b", "c"} {
		items = append(items, ListItem{
			Key:   NewPrefixBuilder("/BATCH").AddRootID(id).Build().String(),
			Value: []byte(id),
		})
	}
	require.NoError(t, txn.BatchSet(items))
	require.NoError(t, txn.Commit())

	read, err := db.NewReadTxn()
	require.NoError(t, err)
	defer read.Rollback()

	got, err := read.BatchGet(
		DatabaseKey(items[0].Key),
		DatabaseKey(items[1].Key),
		NewPrefixBuilder("/BATCH").AddRootID("absent").Build(),
	)
	require.NoError(t, err)
	require.Len(t, got, 2, "missing keys are skipped, not reported")

	require.NoError(t, txn.BatchSet(nil))
}

func TestTxnMissingKeyErrors(t *testing.T) {
	db, err := New("", DefaultOptions().WithInMemory(true))
	require.NoError(t, err)
	require.NoError(t, db.Run(testKey("user", "pass")))
	defer db.Close()

	txn, err := db.NewTxn()
	require.NoError(t, err)
	defer txn.Rollback()

	absent := NewPrefixBuilder("/MISS").AddRootID("nope").Build()

	_, err = txn.Get(absent)
	require.True(t, IsNotFoundError(err))

	_, err = txn.GetExpiration(absent)
	require.True(t, IsNotFoundError(err))

	_, err = db.GetExpiration(absent)
	require.True(t, IsNotFoundError(err))

	_, err = db.GetSize(absent)
	require.True(t, IsNotFoundError(err))

	// deleting a key that was never written is not an error
	require.NoError(t, txn.Delete(absent))
	require.NoError(t, db.Delete(absent))
}

func TestNewPrefixBuilderRejectsBadNamespace(t *testing.T) {
	require.Panics(t, func() { NewPrefixBuilder("") })
	require.Panics(t, func() { NewPrefixBuilder("NO-LEADING-SLASH") })
	require.NotPanics(t, func() { NewPrefixBuilder("/OK") })
}

func TestExportImportRoundTrip(t *testing.T) {
	src, err := New(t.TempDir(), DefaultOptions())
	require.NoError(t, err)
	require.NoError(t, src.Run(testKey("user", "pass")))
	key := NewPrefixBuilder("/DISK").AddRootID("k").Build()
	require.NoError(t, src.Set(key, []byte("v")))

	archive := filepath.Join(t.TempDir(), "data.zip")
	f, err := os.Create(archive)
	require.NoError(t, err)
	require.NoError(t, src.Export(f))
	require.NoError(t, f.Close())
	src.Close()

	dstDir := t.TempDir()
	dst, err := New(dstDir, DefaultOptions())
	require.NoError(t, err)
	require.NoError(t, dst.Run(testKey("other", "secret")))
	require.ErrorIs(t, dst.Import(archive), ErrIsRunning)
	dst.Close()
	require.NoError(t, dst.Import(archive))

	backups, err := filepath.Glob(filepath.Join(dstDir, version0+".*"))
	require.NoError(t, err)
	require.Len(t, backups, 1, "the replaced data stays next to the new one")

	imported, err := New(dstDir, DefaultOptions())
	require.NoError(t, err)
	require.False(t, imported.IsFirstRun())
	require.ErrorIs(t, imported.Run(testKey("other", "secret")), ErrWrongPassword)
	require.NoError(t, imported.Run(testKey("user", "pass")))
	defer imported.Close()
	got, err := imported.Get(key)
	require.NoError(t, err)
	require.Equal(t, []byte("v"), got)
}

func TestImportRejectsForeignArchive(t *testing.T) {
	archive := filepath.Join(t.TempDir(), "foreign.zip")
	f, err := os.Create(archive)
	require.NoError(t, err)
	zw := zip.NewWriter(f)
	_, err = zw.Create("../escape")
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	require.NoError(t, f.Close())

	dir := t.TempDir()
	db, err := New(dir, DefaultOptions())
	require.NoError(t, err)
	require.ErrorIs(t, db.Import(archive), ErrBadArchive)
	_, err = os.Stat(db.Path() + ".import")
	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestEraseRemovesDataAndBackups(t *testing.T) {
	dir := t.TempDir()
	db, err := New(dir, DefaultOptions())
	require.NoError(t, err)
	require.NoError(t, db.Run(testKey("user", "pass")))
	require.ErrorIs(t, db.Erase(), ErrIsRunning)
	db.Close()

	backup := filepath.Join(dir, version0+".20260101-000000")
	require.NoError(t, os.Mkdir(backup, 0o700))
	keep := filepath.Join(dir, "ws-noise.key")
	require.NoError(t, os.WriteFile(keep, nil, 0o600))

	require.NoError(t, db.Erase())
	for _, gone := range []string{db.Path(), backup} {
		_, err = os.Stat(gone)
		require.ErrorIs(t, err, os.ErrNotExist)
	}
	_, err = os.Stat(keep)
	require.NoError(t, err)

	fresh, err := New(dir, DefaultOptions())
	require.NoError(t, err)
	require.True(t, fresh.IsFirstRun())
}

// A logout closes the store while a request still holds a transaction.
func TestListingInAClosedStoreFailsInsteadOfPanicking(t *testing.T) {
	prefix := NewPrefixBuilder("/LATE").AddRootID("user").Build()
	skipKey := func(string) error { return nil }
	for name, list := range map[string]func(txn WarpTransactioner) error{
		"list":                 func(txn WarpTransactioner) error { _, _, err := txn.List(prefix, nil, nil); return err },
		"reverse list":         func(txn WarpTransactioner) error { _, _, err := txn.ReverseList(prefix, nil, nil); return err },
		"list keys":            func(txn WarpTransactioner) error { _, _, err := txn.ListKeys(prefix, nil, nil); return err },
		"iterate keys":         func(txn WarpTransactioner) error { return txn.IterateKeys(prefix, skipKey) },
		"reverse iterate keys": func(txn WarpTransactioner) error { return txn.ReverseIterateKeys(prefix, skipKey) },
	} {
		t.Run(name, func(t *testing.T) {
			db, err := New(t.TempDir(), DefaultOptions())
			require.NoError(t, err)
			require.NoError(t, db.Run(testKey("user", "password")))
			txn, err := db.NewTxn()
			require.NoError(t, err)
			defer txn.Rollback()
			db.Close()

			require.NotPanics(t, func() { require.ErrorIs(t, list(txn), ErrNotRunning) })
		})
	}
}

func TestAStoreReservesNoMoreThanItsValueLogSize(t *testing.T) {
	const size = 8 << 20
	dir := t.TempDir()
	db, err := New(dir, DefaultOptions().WithValueLogSize(size))
	require.NoError(t, err)
	require.NoError(t, db.Run(testKey("user", "password")))
	t.Cleanup(db.Close)

	logs, err := filepath.Glob(filepath.Join(db.Path(), "*.vlog"))
	require.NoError(t, err)
	require.NotEmpty(t, logs)
	for _, log := range logs {
		info, err := os.Stat(log)
		require.NoError(t, err)
		require.LessOrEqual(t, info.Size(), int64(2*size))
	}
}
