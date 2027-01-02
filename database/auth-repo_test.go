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
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/Warp-net/warpnet/database/local-store"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/json"
	"github.com/Warp-net/warpnet/security"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

type AuthRepoTestSuite struct {
	suite.Suite

	db   *local_store.DB
	repo *AuthRepo
}

func (s *AuthRepoTestSuite) SetupSuite() {
	var err error
	s.db, err = local_store.New("", local_store.DefaultOptions().WithInMemory(true))
	s.Require().NoError(err)
	s.repo = NewAuthRepo(s.db, "test")

	err = s.repo.Authenticate("test", "test")
	s.Require().NoError(err)
}

func (s *AuthRepoTestSuite) TearDownSuite() {
	s.db.Close()
}

func (s *AuthRepoTestSuite) TestAuthenticate_Success() {
	assert.NotEmpty(s.T(), s.repo.SessionToken())
	assert.NotNil(s.T(), s.repo.PrivateKey())
}

func (s *AuthRepoTestSuite) TestAuthenticate_InvalidCredentials() {
	err := s.repo.Authenticate("", "")
	assert.Error(s.T(), err)
}

func (s *AuthRepoTestSuite) TestAuthenticate_OpenStoreChecksPassword() {
	assert.ErrorIs(s.T(), s.repo.Authenticate("test", "wrong"), local_store.ErrWrongPassword)
	assert.NoError(s.T(), s.repo.Authenticate("test", "test"))
}

func (s *AuthRepoTestSuite) TestAuthenticate_DBNotInitialized() {
	var repo = &AuthRepo{}
	err := repo.Authenticate("test", "test")
	assert.Error(s.T(), err)
}

func (s *AuthRepoTestSuite) TestSessionTokenAndPrivateKey() {
	assert.NotEmpty(s.T(), s.repo.SessionToken())
	assert.NotNil(s.T(), s.repo.PrivateKey())
}

func (s *AuthRepoTestSuite) TestSessionTokenStablePerInstance() {
	first := s.repo.SessionToken()
	s.Require().NotEmpty(first)

	s.Require().NoError(s.repo.Authenticate("test", "test"))
	assert.Equal(s.T(), first, s.repo.SessionToken())

	other := NewAuthRepo(s.db, "test")
	s.Require().NoError(other.Authenticate("test", "test"))
	assert.NotEqual(s.T(), first, other.SessionToken())
}

func (s *AuthRepoTestSuite) TestPrivateKey_PanicIfNil() {
	defer func() {
		if r := recover(); r == nil {
			s.T().Errorf("expected panic on nil private key")
		}
	}()
	repo := &AuthRepo{}
	_ = repo.PrivateKey()
}

func (s *AuthRepoTestSuite) TestSetAndGetOwner() {
	owner := domain.Owner{UserId: "owner123"}

	saved, err := s.repo.SetOwner(owner)
	assert.NoError(s.T(), err)
	assert.Equal(s.T(), "owner123", saved.UserId)

	fetched := s.repo.GetOwner()
	assert.Equal(s.T(), saved.UserId, fetched.UserId)
}

func (s *AuthRepoTestSuite) TestSetOwner_SetsCreatedAt() {
	owner := domain.Owner{UserId: "john"}

	saved, err := s.repo.SetOwner(owner)
	assert.NoError(s.T(), err)
	assert.False(s.T(), saved.CreatedAt.IsZero())
}

func TestAuthRepoTestSuite(t *testing.T) {
	suite.Run(t, new(AuthRepoTestSuite))
}

func TestRecoveryPhraseRestoresAccessWithANewPair(t *testing.T) {
	db, err := local_store.New(t.TempDir(), local_store.DefaultOptions())
	require.NoError(t, err)
	repo := NewAuthRepo(db, "testnet")
	require.NoError(t, repo.Authenticate("alice", "Old1234$"))
	_, err = repo.SetOwner(domain.Owner{UserId: "user", Login: "alice"})
	require.NoError(t, err)
	nodePrivateKey := repo.PrivateKey()

	_, err = repo.GetRecoveryPhrase("alice", "Wrong1234$")
	require.ErrorIs(t, err, local_store.ErrWrongPassword)
	_, err = repo.GetRecoveryPhrase("bob", "Old1234$")
	require.ErrorIs(t, err, local_store.ErrWrongPassword, "the login is half of the secret")
	phrase, err := repo.GetRecoveryPhrase("alice", "Old1234$")
	require.NoError(t, err)
	require.Len(t, strings.Fields(phrase), 24)
	require.ErrorIs(t, repo.Authenticate("alice", "Guess1234$"), local_store.ErrWrongPassword, "a saved node private key must not let any password in")
	repo.Logout()

	restored := NewAuthRepo(db, "testnet")
	require.ErrorIs(t, restored.RestoreAccess(strings.Repeat("abandon ", 23)+"art", "carol", "New1234$"), ErrWrongRecoveryPhrase)
	require.ErrorIs(t, restored.RestoreAccess("not a phrase", "carol", "New1234$"), security.ErrInvalidMnemonic)
	require.ErrorIs(t, restored.RestoreAccess(phrase, "alice", "Old1234$"), ErrSamePassword, "the old pair would keep the old phrase")
	require.ErrorIs(t, restored.RestoreAccess(phrase, "", "New1234$"), ErrEmptyCredentials)
	require.True(t, db.IsClosed())
	require.NoError(t, restored.RestoreAccess(phrase, "carol", "New1234$"))
	newNodePrivateKey := requireNodeIdChange(t, restored, nodePrivateKey, "carol", "New1234$")
	require.Equal(t, nodePrivateKey, restored.GetFirstNodePrivateKey(), "the wallet stays on the first key")
	require.Equal(t, "alice", restored.GetOwner().Login, "the first login keeps salting the wallet")
	newPhrase, err := restored.GetRecoveryPhrase("carol", "New1234$")
	require.NoError(t, err)
	require.NotEqual(t, phrase, newPhrase, "a new pair gives a new phrase")
	restored.Logout()

	require.ErrorIs(t, NewAuthRepo(db, "testnet").RestoreAccess(phrase, "dave", "Other1234$"), ErrWrongRecoveryPhrase, "the old phrase stops working")
	relogged := NewAuthRepo(db, "testnet")
	require.ErrorIs(t, relogged.Authenticate("alice", "Old1234$"), local_store.ErrWrongPassword)
	require.ErrorIs(t, relogged.Authenticate("alice", "New1234$"), local_store.ErrWrongPassword)
	require.NoError(t, relogged.Authenticate("carol", "New1234$"))
	require.Equal(t, newNodePrivateKey, relogged.PrivateKey())
	relogged.Logout()
}

func TestChangePasswordChangesTheNodeIdAndKeepsTheWallet(t *testing.T) {
	db, err := local_store.New(t.TempDir(), local_store.DefaultOptions())
	require.NoError(t, err)
	repo := NewAuthRepo(db, "testnet")
	require.NoError(t, repo.Authenticate("alice", "Old1234$"))
	_, err = repo.SetOwner(domain.Owner{UserId: "user", Login: "alice"})
	require.NoError(t, err)
	nodePrivateKey := repo.PrivateKey()
	masterKey, err := db.GetEncryptionKey()
	require.NoError(t, err)
	oldPhrase, err := security.EncodeMnemonic(masterKey)
	require.NoError(t, err)
	repo.Logout()

	require.ErrorIs(t, NewAuthRepo(db, "testnet").ChangePassword("alice", "Wrong1234$", "carol", "New1234$"), local_store.ErrWrongPassword)
	require.True(t, db.IsClosed())
	require.ErrorIs(t, NewAuthRepo(db, "testnet").ChangePassword("alice", "Old1234$", "alice", "Old1234$"), ErrSamePassword)
	require.True(t, db.IsClosed())

	changedRepo := NewAuthRepo(db, "testnet")
	require.NoError(t, changedRepo.ChangePassword("alice", "Old1234$", "carol", "Old1234$"), "a new login alone is a new pair")
	require.False(t, db.IsClosed())
	newNodePrivateKey := requireNodeIdChange(t, changedRepo, nodePrivateKey, "carol", "Old1234$")
	require.Equal(t, nodePrivateKey, changedRepo.GetFirstNodePrivateKey())
	require.Equal(t, "alice", changedRepo.GetOwner().Login, "the first login keeps salting the wallet")
	changedRepo.Logout()

	require.ErrorIs(t, NewAuthRepo(db, "testnet").RestoreAccess(oldPhrase, "dave", "Other1234$"), ErrWrongRecoveryPhrase, "a new pair turns the old phrase off")
	relogged := NewAuthRepo(db, "testnet")
	require.ErrorIs(t, relogged.Authenticate("alice", "Old1234$"), local_store.ErrWrongPassword)
	require.NoError(t, relogged.Authenticate("carol", "Old1234$"))
	require.Equal(t, newNodePrivateKey, relogged.PrivateKey(), "the new node private key is stored")
	relogged.Logout()
}

func TestPasswordChangesWaitForAClosedStore(t *testing.T) {
	db, err := local_store.New(t.TempDir(), local_store.DefaultOptions())
	require.NoError(t, err)
	repo := NewAuthRepo(db, "testnet")
	require.NoError(t, repo.Authenticate("alice", "Old1234$"))
	_, err = repo.SetOwner(domain.Owner{UserId: "user", Login: "alice"})
	require.NoError(t, err)
	phrase, err := repo.GetRecoveryPhrase("alice", "Old1234$")
	require.NoError(t, err)

	require.ErrorIs(t, repo.ChangePassword("alice", "Old1234$", "carol", "New1234$"), local_store.ErrIsRunning)
	require.ErrorIs(t, repo.RestoreAccess(phrase, "carol", "New1234$"), local_store.ErrIsRunning)
	require.False(t, db.IsClosed(), "the running node keeps its store")
	repo.Logout()
	require.NoError(t, NewAuthRepo(db, "testnet").Authenticate("alice", "Old1234$"), "the pair is untouched")
	db.Close()
}

func TestChangeNeedsAnAccount(t *testing.T) {
	dir := t.TempDir()
	db, err := local_store.New(dir, local_store.DefaultOptions())
	require.NoError(t, err)

	require.ErrorIs(t, NewAuthRepo(db, "testnet").ChangePassword("alice", "Old1234$", "carol", "New1234$"), ErrNoAccount)
	require.True(t, db.IsFirstRun(), "a change creates no store")
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Empty(t, entries)

	memory, err := local_store.New("", local_store.DefaultOptions().WithInMemory(true))
	require.NoError(t, err)
	t.Cleanup(memory.Close)
	require.ErrorIs(t, NewAuthRepo(memory, "testnet").RestoreAccess("", "alice", "Old1234$"), ErrNoAccount, "demo and echo nodes restore nothing")
}

func TestRestoreByPhraseCreatesTheStoreOnAnEmptyDevice(t *testing.T) {
	oldStoreKey := mustStoreKey(t, "alice", "Old1234$")
	phrase, err := security.EncodeMnemonic(oldStoreKey)
	require.NoError(t, err)
	derivedNodePrivateKey, err := security.DeriveNodePrivateKey(oldStoreKey, "testnet")
	require.NoError(t, err)

	db, err := local_store.New(t.TempDir(), local_store.DefaultOptions())
	require.NoError(t, err)
	t.Cleanup(db.Close)
	repo := NewAuthRepo(db, "testnet")
	require.NoError(t, repo.RestoreAccess(phrase, "carol", "New1234$"))
	requireNodeIdChange(t, repo, derivedNodePrivateKey, "carol", "New1234$")
	require.Equal(t, "carol", repo.GetOwner().Login)
	require.Empty(t, repo.GetOwner().UserId)
	repo.Logout()

	require.ErrorIs(t, NewAuthRepo(db, "testnet").Authenticate("alice", "Old1234$"), local_store.ErrWrongPassword, "the forgotten pair opens nothing")
	relogged := NewAuthRepo(db, "testnet")
	require.NoError(t, relogged.Authenticate("carol", "New1234$"))
	require.Len(t, relogged.ListNodePrivateKeys(), 2, "the phrase's key stays to sign the change")
	relogged.Logout()
}

// newOldAccount makes the store of an account from before a guess was made dear.
func newOldAccount(t *testing.T) (*local_store.DB, ed25519.PrivateKey) {
	t.Helper()
	db, err := local_store.New(t.TempDir(), local_store.DefaultOptions())
	require.NoError(t, err)
	t.Cleanup(db.Close)
	storeKey, err := security.DeriveSimpleDatabaseKey("alice", "Old1234$")
	require.NoError(t, err)
	nodePrivateKey, err := security.DeriveNodePrivateKey(storeKey, "testnet")
	require.NoError(t, err)
	require.NoError(t, db.Run(storeKey))
	require.NoError(t, NewAuthRepo(db, "testnet").SetNodePrivateKey(nodePrivateKey))
	_, err = NewAuthRepo(db, "testnet").SetOwner(domain.Owner{UserId: "user", Login: "alice"})
	require.NoError(t, err)
	db.Close()
	return db, nodePrivateKey
}

func TestAnOldAccountKeepsItsNodeIdUntilItsPairChanges(t *testing.T) {
	db, nodePrivateKey := newOldAccount(t)
	repo := NewAuthRepo(db, "testnet")
	require.ErrorIs(t, repo.Authenticate("alice", "Wrong1234$"), local_store.ErrWrongPassword)
	require.NoError(t, repo.Authenticate("alice", "Old1234$"))
	require.Equal(t, nodePrivateKey, repo.PrivateKey(), "an update moves nobody")
	phrase, err := repo.GetRecoveryPhrase("alice", "Old1234$")
	require.NoError(t, err)
	isSimpleNodeId, err := repo.IsSimpleNodeId("alice", "Old1234$")
	require.NoError(t, err)
	require.True(t, isSimpleNodeId)
	require.NoError(t, repo.Authenticate("alice", "Old1234$"), "a second login into the open store")
	require.ErrorIs(t, repo.Authenticate("alice", "Wrong1234$"), local_store.ErrWrongPassword)
	repo.Logout()

	require.ErrorIs(t, NewAuthRepo(db, "testnet").ChangePassword("alice", "Old1234$", "alice", "Old1234$"), ErrSamePassword,
		"the same pair would stay cheap to guess by the old NodeId")
	require.ErrorIs(t, NewAuthRepo(db, "testnet").RestoreAccess(phrase, "alice", "Old1234$"), ErrSamePassword)

	changedRepo := NewAuthRepo(db, "testnet")
	require.NoError(t, changedRepo.ChangePassword("alice", "Old1234$", "carol", "New1234$"))
	requireNodeIdChange(t, changedRepo, nodePrivateKey, "carol", "New1234$")
	isSimpleNodeId, err = changedRepo.IsSimpleNodeId("carol", "New1234$")
	require.NoError(t, err)
	require.False(t, isSimpleNodeId)
	changedRepo.Logout()
}

func TestTheLoginAndPasswordAloneGiveTheNodeId(t *testing.T) {
	var keys []ed25519.PrivateKey
	for range 2 {
		db, err := local_store.New(t.TempDir(), local_store.DefaultOptions())
		require.NoError(t, err)
		t.Cleanup(db.Close)
		repo := NewAuthRepo(db, "testnet")
		require.True(t, repo.IsFirstLogin())
		require.NoError(t, repo.Authenticate("alice", "Old1234$"))
		require.False(t, repo.IsFirstLogin())
		keys = append(keys, repo.PrivateKey())
		repo.Logout()
	}
	require.Equal(t, keys[0], keys[1], "two devices, one NodeId")

	db, err := local_store.New(t.TempDir(), local_store.DefaultOptions())
	require.NoError(t, err)
	t.Cleanup(db.Close)
	restored := NewAuthRepo(db, "testnet")
	require.NoError(t, restored.RestoreAccess("", "alice", "Old1234$"))
	require.Equal(t, keys[0], restored.PrivateKey(), "a restore starts on it too")
	restored.Logout()
}

func TestRestoreByPairKeepsTheOldNodePrivateKeysApart(t *testing.T) {
	db, err := local_store.New(t.TempDir(), local_store.DefaultOptions())
	require.NoError(t, err)
	t.Cleanup(db.Close)
	repo := NewAuthRepo(db, "testnet")
	require.NoError(t, repo.RestoreAccess("", "alice", "Old1234$"))

	simpleStoreKey, err := security.DeriveSimpleDatabaseKey("alice", "Old1234$")
	require.NoError(t, err)
	simpleNodePrivateKey, err := security.DeriveNodePrivateKey(simpleStoreKey, "testnet")
	require.NoError(t, err)
	identityKey, err := security.DeriveIdentityKey("alice", "Old1234$", "testnet")
	require.NoError(t, err)
	simpleNodePrivateKeys, err := repo.ListSimpleNodePrivateKeys()
	require.NoError(t, err)
	require.Equal(t, []ed25519.PrivateKey{simpleNodePrivateKey, identityKey}, simpleNodePrivateKeys)
	require.NotContains(t, repo.ListNodePrivateKeys(), identityKey, "the node never runs on a NodeId that is cheap to guess")
	require.NotContains(t, repo.ListNodePrivateKeys(), simpleNodePrivateKey)
	require.Equal(t, "alice", repo.GetOwner().Login, "the store is marked as a restore before anything else")
	require.Empty(t, repo.GetOwner().UserId)

	require.NoError(t, repo.SetNodePrivateKey(identityKey))
	repo.Logout()
	relogged := NewAuthRepo(db, "testnet")
	require.NoError(t, relogged.Authenticate("alice", "Old1234$"))
	require.Equal(t, identityKey, relogged.PrivateKey(), "the key peers know stays")
	relogged.Logout()

	require.ErrorIs(t, NewAuthRepo(db, "testnet").RestoreAccess("", "alice", "Old1234$"), ErrAccountExists)
	require.ErrorIs(t, repo.SetNodePrivateKey(nil), ErrNoNodePrivateKey)
}

func TestAFirstStartCutShortStartsAgain(t *testing.T) {
	storeKey := mustStoreKey(t, "alice", "Old1234$")

	db, err := local_store.New(t.TempDir(), local_store.DefaultOptions())
	require.NoError(t, err)
	t.Cleanup(db.Close)
	require.NoError(t, db.Run(bytes.Clone(storeKey)), "the app dies before it writes anything")
	db.Close()
	pairRepo := NewAuthRepo(db, "testnet")
	require.ErrorIs(t, pairRepo.Authenticate("alice", "Wrong1234$"), local_store.ErrWrongPassword)
	require.False(t, pairRepo.IsFirstLogin(), "a wrong password erases nothing")
	require.ErrorIs(t, pairRepo.Authenticate("alice", "Old1234$"), ErrFirstStartCutShort)
	require.True(t, pairRepo.IsFirstLogin(), "the user picks a sign-up or a restore again")
	require.NoError(t, pairRepo.Authenticate("carol", "New1234$"), "and may pick another login")
	pairRepo.Logout()
	require.NoError(t, db.Run(mustStoreKey(t, "carol", "New1234$")))
	deleteNodeKeys(t, db)
	require.NoError(t, db.Set(local_store.NewPrefixBuilder("/TWEETS").AddRootID("kept").Build(), []byte("tweet")))
	db.Close()
	require.NotErrorIs(t, pairRepo.Authenticate("carol", "New1234$"), ErrFirstStartCutShort, "a store with any record is never erased")
	pairRepo.Logout()

	phrase, err := security.EncodeMnemonic(storeKey)
	require.NoError(t, err)
	derivedNodePrivateKey, err := security.DeriveNodePrivateKey(storeKey, "testnet")
	require.NoError(t, err)
	otherDb, err := local_store.New(t.TempDir(), local_store.DefaultOptions())
	require.NoError(t, err)
	t.Cleanup(otherDb.Close)
	require.NoError(t, otherDb.Run(bytes.Clone(storeKey)))
	otherDb.Close()
	phraseRepo := NewAuthRepo(otherDb, "testnet")
	require.NoError(t, phraseRepo.RestoreAccess(phrase, "carol", "New1234$"), "the same phrase works again")
	requireNodeIdChange(t, phraseRepo, derivedNodePrivateKey, "carol", "New1234$")
	require.Equal(t, "carol", phraseRepo.GetOwner().Login)
	require.Empty(t, phraseRepo.GetOwner().UserId)
	phraseRepo.Logout()
}

func TestASignUpCutShortBeforeItsOwnerStillSignsUp(t *testing.T) {
	db, err := local_store.New(t.TempDir(), local_store.DefaultOptions())
	require.NoError(t, err)
	t.Cleanup(db.Close)
	require.NoError(t, NewAuthRepo(db, "testnet").Authenticate("alice", "Old1234$"))
	db.Close()

	repo := NewAuthRepo(db, "testnet")
	require.NoError(t, repo.Authenticate("alice", "Old1234$"))
	require.Empty(t, repo.GetOwner().Login)
	repo.Logout()
}

func TestTheNodeIdChangeKeyStaysOnTheDeviceAndIsDerivedFromNothing(t *testing.T) {
	db, _ := newDiskAccount(t)
	repo := NewAuthRepo(db, "testnet")
	require.NoError(t, repo.Authenticate("alice", "Old1234$"))
	nodeIdChangeKey, err := repo.GetNodeIdChangeKey()
	require.NoError(t, err)
	require.Len(t, nodeIdChangeKey, ed25519.PrivateKeySize)
	repo.Logout()

	repo = NewAuthRepo(db, "testnet")
	require.NoError(t, repo.ChangePassword("alice", "Old1234$", "carol", "New1234$"))
	keyAfterChange, err := repo.GetNodeIdChangeKey()
	require.NoError(t, err)
	require.Equal(t, nodeIdChangeKey, keyAfterChange, "a new login and password keep it")
	repo.Logout()

	otherDb, _ := newDiskAccount(t)
	otherRepo := NewAuthRepo(otherDb, "testnet")
	require.NoError(t, otherRepo.Authenticate("alice", "Old1234$"))
	otherNodeIdChangeKey, err := otherRepo.GetNodeIdChangeKey()
	require.NoError(t, err)
	require.NotEqual(t, nodeIdChangeKey, otherNodeIdChangeKey, "the same login and password on another device give another key")
	otherRepo.Logout()
}

func TestRestoreByPairNeedsBothHalves(t *testing.T) {
	db, err := local_store.New(t.TempDir(), local_store.DefaultOptions())
	require.NoError(t, err)
	t.Cleanup(db.Close)
	require.ErrorIs(t, NewAuthRepo(db, "testnet").RestoreAccess("", "alice", ""), ErrEmptyCredentials)
	require.True(t, db.IsFirstRun())
}

// newDiskAccount signs alice up on an on-disk store and leaves it closed.
func newDiskAccount(t *testing.T) (*local_store.DB, string) {
	t.Helper()
	dir := t.TempDir()
	db, err := local_store.New(dir, local_store.DefaultOptions())
	require.NoError(t, err)
	repo := NewAuthRepo(db, "testnet")
	require.NoError(t, repo.Authenticate("alice", "Old1234$"))
	_, err = repo.SetOwner(domain.Owner{UserId: "user", Login: "alice"})
	require.NoError(t, err)
	repo.Logout()
	t.Cleanup(db.Close)
	return db, dir
}

func walletSeed(t *testing.T, repo *AuthRepo) string {
	t.Helper()
	owner := repo.GetOwner()
	require.NotEmpty(t, owner.Login)
	seed := security.DeriveWalletSeed(repo.GetFirstNodePrivateKey(), "testnet", owner.Login)
	return hex.EncodeToString(seed)
}

func nodeIdOf(t *testing.T, key ed25519.PrivateKey) string {
	t.Helper()
	return hex.EncodeToString(key.Public().(ed25519.PublicKey))
}

// requireNodeIdChange checks that repo changed the NodeId of oldKey to the one
// the new pair derives, with a verified NodeId change as the last link.
func requireNodeIdChange(t *testing.T, repo *AuthRepo, oldKey ed25519.PrivateKey, login, password string) ed25519.PrivateKey {
	t.Helper()
	storeKey, err := security.DeriveDatabaseKey(login, password)
	require.NoError(t, err)
	want, err := security.DeriveNodePrivateKey(storeKey, "testnet")
	require.NoError(t, err)
	require.Equal(t, want, repo.PrivateKey(), "the node follows the pair")

	keys := repo.ListNodePrivateKeys()
	require.GreaterOrEqual(t, len(keys), 2)
	require.Equal(t, oldKey, keys[1], "the old key stays to sign the NodeId change")
	return want
}

func TestRecoveryLifecycleKeepsTheNodeTheWalletAndTheData(t *testing.T) {
	db, _ := newDiskAccount(t)
	repo := NewAuthRepo(db, "testnet")
	require.NoError(t, repo.Authenticate("alice", "Old1234$"))
	firstKey, seed := repo.PrivateKey(), walletSeed(t, repo)
	for i := range 200 {
		require.NoError(t, db.Set(local_store.DatabaseKey(fmt.Sprintf("/DATA/%03d", i)), []byte(fmt.Sprint(i))))
	}

	login, password := "alice", "Old1234$"
	var deadPhrases []string
	for round := range 4 {
		phrase, err := repo.GetRecoveryPhrase(login, password)
		require.NoError(t, err)
		repo.Logout()
		for _, dead := range deadPhrases {
			require.ErrorIs(t, NewAuthRepo(db, "testnet").RestoreAccess(dead, "mallory", "Evil1234$"), ErrWrongRecoveryPhrase, "round %d", round)
		}

		restoredLogin, restoredPassword := fmt.Sprintf("reset%d", round), fmt.Sprintf("Reset%d234$", round)
		previousKey := repo.PrivateKey()
		repo = NewAuthRepo(db, "testnet")
		require.NoError(t, repo.RestoreAccess(phrase, restoredLogin, restoredPassword))
		restoredKey := requireNodeIdChange(t, repo, previousKey, restoredLogin, restoredPassword)
		deadPhrases = append(deadPhrases, phrase)
		repo.Logout()

		login, password = fmt.Sprintf("changed%d", round), fmt.Sprintf("Changed%d234$", round)
		repo = NewAuthRepo(db, "testnet")
		require.NoError(t, repo.ChangePassword(restoredLogin, restoredPassword, login, password))
		requireNodeIdChange(t, repo, restoredKey, login, password)

		require.Equal(t, firstKey, repo.GetFirstNodePrivateKey(), "round %d", round)
		require.Len(t, repo.ListNodePrivateKeys(), 2*(round+1)+1)
		require.Equal(t, "alice", repo.GetOwner().Login, "round %d", round)
		require.Equal(t, seed, walletSeed(t, repo), "the wallet must survive round %d", round)
	}
	for i := range 200 {
		got, err := db.Get(local_store.DatabaseKey(fmt.Sprintf("/DATA/%03d", i)))
		require.NoError(t, err)
		require.Equal(t, []byte(fmt.Sprint(i)), got)
	}
	repo.Logout()
	require.ErrorIs(t, NewAuthRepo(db, "testnet").Authenticate("alice", "Old1234$"), local_store.ErrWrongPassword)
	require.NoError(t, NewAuthRepo(db, "testnet").Authenticate(login, password))
	db.Close()
}

func TestRecoveryPairsAreExactSecrets(t *testing.T) {
	pairs := []struct{ name, login, password string }{
		{"cyrillic", "Алиса", "Пароль1!"},
		{"emoji", "🙂🙃", "Emoji1!🔑"},
		{"spaces inside", "a b c", "With space 1!"},
		{"very long", strings.Repeat("л", 500), strings.Repeat("Р1!", 10)},
		{"null bytes", "nul\x00login", "nul\x00Pass1!"},
		{"looks like json", `{"login":"x"}`, `"},{"password":"1!Aa`},
	}
	for _, pair := range pairs {
		t.Run(pair.name, func(t *testing.T) {
			db, _ := newDiskAccount(t)
			repo := NewAuthRepo(db, "testnet")
			require.NoError(t, repo.ChangePassword("alice", "Old1234$", pair.login, pair.password))
			phrase, err := repo.GetRecoveryPhrase(pair.login, pair.password)
			require.NoError(t, err)
			repo.Logout()

			for name, wrong := range map[string][2]string{
				"swapped halves":    {pair.password, pair.login},
				"trailing space":    {pair.login + " ", pair.password},
				"upper-case login":  {strings.ToUpper(pair.login), pair.password},
				"lower-case secret": {pair.login, strings.ToLower(pair.password)},
			} {
				if wrong[0] == pair.login && wrong[1] == pair.password {
					continue
				}
				require.ErrorIs(t, NewAuthRepo(db, "testnet").Authenticate(wrong[0], wrong[1]), local_store.ErrWrongPassword, name)
			}
			require.NoError(t, NewAuthRepo(db, "testnet").Authenticate(pair.login, pair.password))
			db.Close()

			require.NoError(t, NewAuthRepo(db, "testnet").RestoreAccess(phrase, pair.password, pair.login), "the halves may even swap places")
			db.Close()
		})
	}
}

func TestRestoreAccessTakesThePhraseTheWayPeopleTypeIt(t *testing.T) {
	db, _ := newDiskAccount(t)
	repo := NewAuthRepo(db, "testnet")
	require.NoError(t, repo.Authenticate("alice", "Old1234$"))
	phrase, err := repo.GetRecoveryPhrase("alice", "Old1234$")
	require.NoError(t, err)
	repo.Logout()

	typed := "\n  " + strings.ToUpper(strings.ReplaceAll(phrase, " ", "\u00a0\t\r\n")) + "  \n"
	require.NoError(t, NewAuthRepo(db, "testnet").RestoreAccess(typed, "carol", "New1234$"))
	db.Close()
}

func TestAPhraseFromAnotherAccountOpensNothing(t *testing.T) {
	first, _ := newDiskAccount(t)
	repo := NewAuthRepo(first, "testnet")
	require.NoError(t, repo.Authenticate("alice", "Old1234$"))
	foreign, err := repo.GetRecoveryPhrase("alice", "Old1234$")
	require.NoError(t, err)
	repo.Logout()

	dir := t.TempDir()
	second, err := local_store.New(dir, local_store.DefaultOptions())
	require.NoError(t, err)
	require.NoError(t, NewAuthRepo(second, "testnet").Authenticate("bob", "Bob1234$"))
	second.Close()

	require.ErrorIs(t, NewAuthRepo(second, "testnet").RestoreAccess(foreign, "mallory", "Evil1234$"), ErrWrongRecoveryPhrase)
	require.True(t, second.IsClosed())
	require.NoError(t, NewAuthRepo(second, "testnet").Authenticate("bob", "Bob1234$"), "the other account is untouched")
	second.Close()
}

// The phrase is the key a pair derives, so going back to an old pair brings
// that pair's phrase back to life.
func TestGoingBackToAnOldPairRevivesItsPhrase(t *testing.T) {
	db, _ := newDiskAccount(t)
	repo := NewAuthRepo(db, "testnet")
	require.NoError(t, repo.Authenticate("alice", "Old1234$"))
	oldPhrase, err := repo.GetRecoveryPhrase("alice", "Old1234$")
	require.NoError(t, err)
	repo.Logout()

	require.NoError(t, NewAuthRepo(db, "testnet").ChangePassword("alice", "Old1234$", "carol", "New1234$"))
	db.Close()
	require.ErrorIs(t, NewAuthRepo(db, "testnet").RestoreAccess(oldPhrase, "dave", "Dave1234$"), ErrWrongRecoveryPhrase)

	require.NoError(t, NewAuthRepo(db, "testnet").ChangePassword("carol", "New1234$", "alice", "Old1234$"))
	db.Close()
	require.NoError(t, NewAuthRepo(db, "testnet").RestoreAccess(oldPhrase, "dave", "Dave1234$"))
	db.Close()
}

func TestChangePasswordThatCannotWriteTheNodeIdChangeKeepsTheOldPair(t *testing.T) {
	disk, _ := newDiskAccount(t)
	store := (&faultStore{db: disk, failOn: map[string]int{}, counts: map[string]int{}}).arm("Set", 1)

	require.ErrorIs(t, NewAuthRepo(store, "testnet").ChangePassword("alice", "Old1234$", "carol", "New1234$"), errFault)
	require.True(t, disk.IsClosed())
	require.ErrorIs(t, NewAuthRepo(disk, "testnet").Authenticate("carol", "New1234$"), local_store.ErrWrongPassword)
	require.NoError(t, NewAuthRepo(disk, "testnet").Authenticate("alice", "Old1234$"))
	disk.Close()
}

// A failure after the store moved to the new pair still leaves that pair in
// charge: the user sees an error, but the new login and password work.
func TestRestoreThatFailsAfterTheNewNodeIdLeavesTheNewPairWorking(t *testing.T) {
	phraseOf := func(disk *local_store.DB) (string, ed25519.PrivateKey) {
		repo := NewAuthRepo(disk, "testnet")
		require.NoError(t, repo.Authenticate("alice", "Old1234$"))
		phrase, err := repo.GetRecoveryPhrase("alice", "Old1234$")
		require.NoError(t, err)
		key := repo.PrivateKey()
		repo.Logout()
		return phrase, key
	}

	// Count the reads of a restore that works, then fail the last one: the
	// node private key read of the final login, after the NodeId change.
	probe, _ := newDiskAccount(t)
	probePhrase, _ := phraseOf(probe)
	counting := &faultStore{db: probe, failOn: map[string]int{}, counts: map[string]int{}}
	require.NoError(t, NewAuthRepo(counting, "testnet").RestoreAccess(probePhrase, "carol", "New1234$"))
	reads := counting.counts["db.Get"]

	disk, _ := newDiskAccount(t)
	phrase, nodePrivateKey := phraseOf(disk)
	store := (&faultStore{db: disk, failOn: map[string]int{}, counts: map[string]int{}}).arm("db.Get", reads)
	require.ErrorIs(t, NewAuthRepo(store, "testnet").RestoreAccess(phrase, "carol", "New1234$"), errFault)
	disk.Close()

	require.ErrorIs(t, NewAuthRepo(disk, "testnet").RestoreAccess(phrase, "dave", "Dave1234$"), ErrWrongRecoveryPhrase)
	relogged := NewAuthRepo(disk, "testnet")
	require.NoError(t, relogged.Authenticate("carol", "New1234$"))
	requireNodeIdChange(t, relogged, nodePrivateKey, "carol", "New1234$")
	disk.Close()
}

func TestRestoreThatFailsBeforeTheNewNodeIdChangesNothing(t *testing.T) {
	disk, _ := newDiskAccount(t)
	repo := NewAuthRepo(disk, "testnet")
	require.NoError(t, repo.Authenticate("alice", "Old1234$"))
	phrase, err := repo.GetRecoveryPhrase("alice", "Old1234$")
	require.NoError(t, err)
	repo.Logout()

	store := (&faultStore{db: disk, failOn: map[string]int{}, counts: map[string]int{}}).arm("db.Get", 1)
	require.ErrorIs(t, NewAuthRepo(store, "testnet").RestoreAccess(phrase, "carol", "New1234$"), errFault)
	require.True(t, disk.IsClosed())
	require.ErrorIs(t, NewAuthRepo(disk, "testnet").Authenticate("carol", "New1234$"), local_store.ErrWrongPassword)
	require.NoError(t, NewAuthRepo(disk, "testnet").RestoreAccess(phrase, "carol", "New1234$"), "the phrase still works")
	disk.Close()
}

func TestRestoreSubmittedTwiceRunsOnce(t *testing.T) {
	db, _ := newDiskAccount(t)
	repo := NewAuthRepo(db, "testnet")
	require.NoError(t, repo.Authenticate("alice", "Old1234$"))
	phrase, err := repo.GetRecoveryPhrase("alice", "Old1234$")
	require.NoError(t, err)
	repo.Logout()

	restored := NewAuthRepo(db, "testnet")
	require.NoError(t, restored.RestoreAccess(phrase, "carol", "New1234$"))
	require.ErrorIs(t, restored.RestoreAccess(phrase, "carol", "New1234$"), local_store.ErrIsRunning)
	restored.Logout()
	require.NoError(t, NewAuthRepo(db, "testnet").Authenticate("carol", "New1234$"))
	db.Close()
}

func TestManyWrongLoginsAtOnceOnAnOpenStore(t *testing.T) {
	db, _ := newDiskAccount(t)
	repo := NewAuthRepo(db, "testnet")
	require.NoError(t, repo.Authenticate("alice", "Old1234$"))
	_, err := repo.GetRecoveryPhrase("alice", "Old1234$") // saves the node private key
	require.NoError(t, err)
	nodePrivateKey := repo.PrivateKey()
	t.Cleanup(db.Close)

	var wg sync.WaitGroup
	errs := make([]error, 24)
	for i := range errs {
		wg.Go(func() {
			if i%3 == 0 {
				errs[i] = repo.Authenticate("alice", "Old1234$")
				return
			}
			errs[i] = repo.Authenticate("alice", fmt.Sprintf("Guess%d!x", i))
		})
	}
	wg.Wait()
	for i, err := range errs {
		if i%3 == 0 {
			require.NoError(t, err, i)
		} else {
			require.ErrorIs(t, err, local_store.ErrWrongPassword, i)
		}
	}
	require.Equal(t, nodePrivateKey, repo.PrivateKey())
}

func TestRecoveryCallsOnAClosedOrMissingStoreDoNotPanic(t *testing.T) {
	db, _ := newDiskAccount(t)
	require.NotPanics(t, func() {
		_, err := NewAuthRepo(db, "testnet").GetRecoveryPhrase("alice", "Old1234$")
		require.ErrorIs(t, err, local_store.ErrNotRunning)
		require.ErrorIs(t, NewAuthRepo(db, "testnet").RestoreAccess(strings.Repeat("abandon ", 23)+"art", "carol", ""), ErrEmptyCredentials)
		require.ErrorIs(t, NewAuthRepo(nil, "testnet").RestoreAccess("x", "y", "z"), local_store.ErrNotRunning)
		require.ErrorIs(t, NewAuthRepo(nil, "testnet").ChangePassword("a", "b", "c", "d"), local_store.ErrNotRunning)
		var nilRepo *AuthRepo
		require.ErrorIs(t, nilRepo.RestoreAccess("x", "y", "z"), ErrNilAuthRepo)
		require.ErrorIs(t, nilRepo.ChangePassword("a", "b", "c", "d"), ErrNilAuthRepo)
		_, err = nilRepo.GetRecoveryPhrase("a", "b")
		require.ErrorIs(t, err, ErrNilAuthRepo)
	})
}

func TestNewAccountsTakeTheirNodePrivateKeyFromTheStoreKey(t *testing.T) {
	disk, err := local_store.New(t.TempDir(), local_store.DefaultOptions())
	require.NoError(t, err)
	t.Cleanup(disk.Close)
	repo := NewAuthRepo(disk, "testnet")
	require.NoError(t, repo.Authenticate("alice", "Old1234$"))
	storeKey, err := security.DeriveDatabaseKey("alice", "Old1234$")
	require.NoError(t, err)
	v2, err := security.DeriveNodePrivateKey(storeKey, "testnet")
	require.NoError(t, err)
	require.Equal(t, v2, repo.PrivateKey(), "the phrase alone can rebuild a new account's node")

	memory, err := local_store.New("", local_store.DefaultOptions().WithInMemory(true))
	require.NoError(t, err)
	t.Cleanup(memory.Close)
	inMemory := NewAuthRepo(memory, "testnet")
	require.NoError(t, inMemory.Authenticate("alice", "Old1234$"))
	v1, err := security.DeriveIdentityKey("alice", "Old1234$", "testnet")
	require.NoError(t, err)
	require.Equal(t, v1, inMemory.PrivateKey(), "demo and echo nodes keep the node id they always had")
}

// A store from before Phase 2 has no stored node private key: its node comes
// from the v1 formula until the first change gives it a v2 NodeId, signed by both.
func TestAV1AccountMovesToV2OnItsFirstChange(t *testing.T) {
	db, _ := newDiskAccount(t)
	require.NoError(t, db.Run(mustStoreKey(t, "alice", "Old1234$")))
	deleteNodeKeys(t, db)
	db.Close()

	v1Repo := NewAuthRepo(db, "testnet")
	require.NoError(t, v1Repo.Authenticate("alice", "Old1234$"))
	v1, err := security.DeriveIdentityKey("alice", "Old1234$", "testnet")
	require.NoError(t, err)
	require.Equal(t, v1, v1Repo.PrivateKey())
	v1Repo.Logout()

	changedRepo := NewAuthRepo(db, "testnet")
	require.NoError(t, changedRepo.ChangePassword("alice", "Old1234$", "carol", "New1234$"))
	requireNodeIdChange(t, changedRepo, v1, "carol", "New1234$")
	require.Equal(t, v1, changedRepo.GetFirstNodePrivateKey(), "the v1 wallet stays")
}

// Nothing tells of a change before the store is encrypted anew, and nothing else has to
// be written for the first login under the new pair to finish it.
func TestAChangeCutShortIsFinishedByTheNextLogin(t *testing.T) {
	db, _ := newDiskAccount(t)
	repo := NewAuthRepo(db, "testnet")
	require.NoError(t, repo.Authenticate("alice", "Old1234$"))
	firstKey := repo.PrivateKey()
	repo.Logout()
	require.NoError(t, db.ChangeEncryptionKey(mustStoreKey(t, "alice", "Old1234$"), mustStoreKey(t, "carol", "New1234$")))

	for range 2 {
		relogged := NewAuthRepo(db, "testnet")
		require.NoError(t, relogged.Authenticate("carol", "New1234$"))
		requireNodeIdChange(t, relogged, firstKey, "carol", "New1234$")
		require.Len(t, relogged.ListNodePrivateKeys(), 2, "the key is added once")
		require.Equal(t, firstKey, relogged.GetFirstNodePrivateKey(), "the wallet stays")
		require.NoError(t, relogged.Authenticate("carol", "New1234$"), "also on the open store")
		relogged.Logout()
	}
}

func TestALoginThatCannotAddTheNewKeyIsRepeated(t *testing.T) {
	disk, _ := newDiskAccount(t)
	require.NoError(t, disk.ChangeEncryptionKey(mustStoreKey(t, "alice", "Old1234$"), mustStoreKey(t, "carol", "New1234$")))
	oldKey, err := security.DeriveNodePrivateKey(mustStoreKey(t, "alice", "Old1234$"), "testnet")
	require.NoError(t, err)

	store := (&faultStore{db: disk, failOn: map[string]int{}, counts: map[string]int{}}).arm("Commit", 1)
	repo := NewAuthRepo(store, "testnet")
	require.ErrorIs(t, repo.Authenticate("carol", "New1234$"), errFault)
	require.NoError(t, repo.Authenticate("carol", "New1234$"), "in the same process too")
	requireNodeIdChange(t, repo, oldKey, "carol", "New1234$")
	require.Len(t, repo.ListNodePrivateKeys(), 2)
}

// An account of an older version stays on its key as long as its pair is the same.
func TestALoginNeverMovesAnAccountWithItsOwnPair(t *testing.T) {
	storeKey := mustStoreKey(t, "alice", "Old1234$")
	simpleStoreKey, err := security.DeriveSimpleDatabaseKey("alice", "Old1234$")
	require.NoError(t, err)
	currentKey, err := security.DeriveNodePrivateKey(storeKey, "testnet")
	require.NoError(t, err)
	simpleKey, err := security.DeriveNodePrivateKey(simpleStoreKey, "testnet")
	require.NoError(t, err)
	identityKey, err := security.DeriveIdentityKey("alice", "Old1234$", "testnet")
	require.NoError(t, err)

	for name, tc := range map[string]struct {
		storeKey, stored, want []byte
	}{
		"a new account":                     {storeKey, currentKey, currentKey},
		"a simple store":                    {simpleStoreKey, simpleKey, simpleKey},
		"a simple store on the first key":   {simpleStoreKey, identityKey, identityKey},
		"a simple store that kept no key":   {simpleStoreKey, nil, identityKey},
		"restored on a new device":          {storeKey, simpleKey, simpleKey},
		"the first version restored on one": {storeKey, identityKey, identityKey},
	} {
		t.Run(name, func(t *testing.T) {
			db, err := local_store.New(t.TempDir(), local_store.DefaultOptions().WithSmallFiles())
			require.NoError(t, err)
			t.Cleanup(db.Close)
			require.NoError(t, db.Run(bytes.Clone(tc.storeKey)))
			repo := NewAuthRepo(db, "testnet")
			_, err = repo.SetOwner(domain.Owner{UserId: "user", Login: "alice"})
			require.NoError(t, err)
			if tc.stored != nil {
				require.NoError(t, repo.SetNodePrivateKey(tc.stored))
			}
			db.Close()

			for range 2 {
				relogged := NewAuthRepo(db, "testnet")
				require.NoError(t, relogged.Authenticate("alice", "Old1234$"))
				require.Equal(t, ed25519.PrivateKey(tc.want), relogged.PrivateKey())
				require.Equal(t, []ed25519.PrivateKey{tc.want}, relogged.ListNodePrivateKeys())
				relogged.Logout()
			}

			changed := NewAuthRepo(db, "testnet")
			require.NoError(t, changed.ChangePassword("alice", "Old1234$", "carol", "New1234$"))
			requireNodeIdChange(t, changed, tc.want, "carol", "New1234$")
			require.Equal(t, ed25519.PrivateKey(tc.want), changed.GetFirstNodePrivateKey())
			changed.Logout()
		})
	}
}

// Version 0.8.166 changed the key before the store: a change cut short left the old pair
// on the NodeId of the new one.
func TestAnAccountLeftOnTheNodeIdOfAnotherPairGoesBackToItsOwn(t *testing.T) {
	db, _ := newDiskAccount(t)
	ownKey, err := security.DeriveNodePrivateKey(mustStoreKey(t, "alice", "Old1234$"), "testnet")
	require.NoError(t, err)
	strayKey, err := security.DeriveNodePrivateKey(mustStoreKey(t, "carol", "New1234$"), "testnet")
	require.NoError(t, err)
	require.NoError(t, db.Run(mustStoreKey(t, "alice", "Old1234$")))
	deleteNodeKeys(t, db)
	records := local_store.NewPrefixBuilder(AuthRepoName)
	oldKeys, err := json.Marshal([]ed25519.PrivateKey{ownKey})
	require.NoError(t, err)
	require.NoError(t, db.Set(records.AddRootID("OLD_NODE_KEYS").Build(), oldKeys))
	require.NoError(t, db.Set(records.AddRootID("NODE_KEY").Build(), strayKey))
	db.Close()

	for range 2 {
		repo := NewAuthRepo(db, "testnet")
		require.NoError(t, repo.Authenticate("alice", "Old1234$"))
		require.Equal(t, []ed25519.PrivateKey{ownKey, strayKey, ownKey}, repo.ListNodePrivateKeys())
		require.Equal(t, ownKey, repo.PrivateKey())
		require.Equal(t, ownKey, repo.GetFirstNodePrivateKey())
		repo.Logout()
	}

	changed := NewAuthRepo(db, "testnet")
	require.NoError(t, changed.ChangePassword("alice", "Old1234$", "carol", "New1234$"), "and the change may be made again")
	require.Equal(t, []ed25519.PrivateKey{strayKey, ownKey, strayKey, ownKey}, changed.ListNodePrivateKeys())
	changed.Logout()
}

func TestNodeIdChangesAreKeptInTheStore(t *testing.T) {
	db, _ := newDiskAccount(t)
	repo := NewAuthRepo(db, "testnet")
	require.NoError(t, repo.Authenticate("alice", "Old1234$"))
	chain := buildChain(t, "user", newNodePrivateKey(t), newNodePrivateKey(t))
	require.NoError(t, repo.SetNodeIdChanges(chain))
	repo.Logout()

	relogged := NewAuthRepo(db, "testnet")
	require.NoError(t, relogged.Authenticate("alice", "Old1234$"))
	kept, err := relogged.GetNodeIdChanges()
	require.NoError(t, err)
	require.Equal(t, chain, kept)
	relogged.Logout()
}

// deleteNodeKeys leaves the store as the first versions did, with no key in it.
func deleteNodeKeys(t *testing.T, db *local_store.DB) {
	t.Helper()
	for _, id := range []string{"HEAD", "1"} {
		recordKey := local_store.NewPrefixBuilder(AuthRepoName).AddRootID("NODE_KEYS").AddParentId(id).Build()
		_, err := db.Get(recordKey)
		require.NoError(t, err)
		require.NoError(t, db.Delete(recordKey))
	}
}

func mustStoreKey(t *testing.T, login, password string) []byte {
	t.Helper()
	key, err := security.DeriveDatabaseKey(login, password)
	require.NoError(t, err)
	return key
}
