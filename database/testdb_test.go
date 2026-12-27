// Copyright 2025 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package database

import (
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"

	local_store "github.com/Warp-net/warpnet/database/local-store"
	"github.com/Warp-net/warpnet/security"
	"github.com/dgraph-io/badger/v4"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

var (
	spareDBsMx sync.Mutex
	spareDBs   []*local_store.DB
)

func TestMain(m *testing.M) {
	code := m.Run()
	for _, db := range spareDBs {
		db.Close()
	}
	if err := goleak.Find(); code == 0 && err != nil {
		fmt.Fprintln(os.Stderr, err)
		code = 1
	}
	os.Exit(code)
}

// newTestDB hands out an empty running store. Opening one costs an Argon2 pass
// and a 64 MiB memtable, so a store is emptied and reused, not reopened.
func newTestDB(t *testing.T) *local_store.DB {
	t.Helper()
	spareDBsMx.Lock()
	defer spareDBsMx.Unlock()

	var db *local_store.DB
	if last := len(spareDBs) - 1; last >= 0 {
		db, spareDBs = spareDBs[last], spareDBs[:last]
	} else {
		var err error
		db, err = local_store.New("", local_store.DefaultOptions().WithInMemory(true))
		require.NoError(t, err)
		key, err := security.DeriveDatabaseKey("test", "test")
		require.NoError(t, err)
		require.NoError(t, db.Run(key))
	}
	t.Cleanup(func() {
		if db.IsClosed() {
			return
		}
		emptyDB(t, db)
		spareDBsMx.Lock()
		defer spareDBsMx.Unlock()
		spareDBs = append(spareDBs, db)
	})
	return db
}

// emptyDB deletes a few keys one by one and drops many at once: a drop costs a
// new memtable, while deleted keys stay in the scans of the tests that follow.
// Either way the sequence stays, the open store holds a lease on it.
func emptyDB(t *testing.T, db *local_store.DB) {
	t.Helper()
	const (
		sequenceKey = "/SEQUENCE"
		maxDeletes  = 100
	)
	var keys [][]byte
	require.NoError(t, db.InnerDB().View(func(txn *local_store.Txn) error {
		it := txn.NewIterator(badger.IteratorOptions{})
		defer it.Close()
		for it.Rewind(); it.Valid(); it.Next() {
			if key := it.Item().KeyCopy(nil); string(key) != sequenceKey {
				keys = append(keys, key)
			}
		}
		return nil
	}))
	if len(keys) > maxDeletes {
		sequence, err := db.Get(sequenceKey)
		require.NoError(t, err)
		require.NoError(t, db.InnerDB().DropAll())
		require.NoError(t, db.Set(sequenceKey, sequence))
		return
	}
	require.NoError(t, db.InnerDB().Update(func(txn *local_store.Txn) error {
		for _, key := range keys {
			if err := txn.Delete(key); err != nil {
				return err
			}
		}
		return nil
	}))
}

type fakeNodeIds struct{}

func (fakeNodeIds) BuildNodeId(key ed25519.PublicKey) (string, error) {
	if len(key) != ed25519.PublicKeySize {
		return "", errors.New("fake node ids: not an ed25519 key")
	}
	return hex.EncodeToString(key), nil
}

func (fakeNodeIds) VerifyNodeIdSignature(nodeId string, body, sig []byte) error {
	key, err := hex.DecodeString(nodeId)
	if err != nil || hex.EncodeToString(key) != nodeId || len(key) != ed25519.PublicKeySize || !ed25519.Verify(key, body, sig) {
		return errors.New("fake node ids: bad signature")
	}
	return nil
}

func (fakeNodeIds) ReadNodeId(b []byte) (string, error) {
	return hex.EncodeToString(b), nil
}
