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
	"os"
	"strings"
	"testing"

	"github.com/Warp-net/warpnet/database/local-store"
	"github.com/Warp-net/warpnet/domain"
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
	nodeKey := repo.PrivateKey()

	_, err = repo.GetRecoveryPhrase("alice", "Wrong1234$")
	require.ErrorIs(t, err, local_store.ErrWrongPassword)
	_, err = repo.GetRecoveryPhrase("bob", "Old1234$")
	require.ErrorIs(t, err, local_store.ErrWrongPassword, "the login is half of the secret")
	phrase, err := repo.GetRecoveryPhrase("alice", "Old1234$")
	require.NoError(t, err)
	require.Len(t, strings.Fields(phrase), 24)
	require.ErrorIs(t, repo.Authenticate("alice", "Guess1234$"), local_store.ErrWrongPassword, "a saved node key must not let any password in")
	repo.Logout()

	restored := NewAuthRepo(db, "testnet")
	require.ErrorIs(t, restored.RestoreAccess(strings.Repeat("abandon ", 23)+"art", "carol", "New1234$"), ErrWrongRecoveryPhrase)
	require.ErrorIs(t, restored.RestoreAccess("not a phrase", "carol", "New1234$"), security.ErrInvalidMnemonic)
	require.ErrorIs(t, restored.RestoreAccess(phrase, "alice", "Old1234$"), ErrSamePassword, "the old pair would keep the old phrase")
	require.ErrorIs(t, restored.RestoreAccess(phrase, "", "New1234$"), ErrEmptyCredentials)
	require.True(t, db.IsClosed())
	require.NoError(t, restored.RestoreAccess(phrase, "carol", "New1234$"))
	require.Equal(t, nodeKey, restored.PrivateKey(), "the node keeps its peer ID")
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
	require.Equal(t, nodeKey, relogged.PrivateKey())
	relogged.Logout()
}

func TestChangePasswordKeepsTheNode(t *testing.T) {
	db, err := local_store.New(t.TempDir(), local_store.DefaultOptions())
	require.NoError(t, err)
	repo := NewAuthRepo(db, "testnet")
	require.NoError(t, repo.Authenticate("alice", "Old1234$"))
	_, err = repo.SetOwner(domain.Owner{UserId: "user", Login: "alice"})
	require.NoError(t, err)
	nodeKey := repo.PrivateKey()
	masterKey, err := db.GetEncryptionKey()
	require.NoError(t, err)
	oldPhrase, err := security.EncodeMnemonic(masterKey)
	require.NoError(t, err)
	repo.Logout()

	require.ErrorIs(t, NewAuthRepo(db, "testnet").ChangePassword("alice", "Wrong1234$", "carol", "New1234$"), local_store.ErrWrongPassword)
	require.True(t, db.IsClosed())
	require.ErrorIs(t, NewAuthRepo(db, "testnet").ChangePassword("alice", "Old1234$", "alice", "Old1234$"), ErrSamePassword)
	require.True(t, db.IsClosed())

	changed := NewAuthRepo(db, "testnet")
	require.NoError(t, changed.ChangePassword("alice", "Old1234$", "carol", "Old1234$"), "a new login alone is a new pair")
	require.False(t, db.IsClosed())
	require.Equal(t, nodeKey, changed.PrivateKey())
	require.Equal(t, "alice", changed.GetOwner().Login, "the first login keeps salting the wallet")
	changed.Logout()

	require.ErrorIs(t, NewAuthRepo(db, "testnet").RestoreAccess(oldPhrase, "dave", "Other1234$"), ErrWrongRecoveryPhrase, "a new pair turns the old phrase off")
	relogged := NewAuthRepo(db, "testnet")
	require.ErrorIs(t, relogged.Authenticate("alice", "Old1234$"), local_store.ErrWrongPassword)
	require.NoError(t, relogged.Authenticate("carol", "Old1234$"))
	require.Equal(t, nodeKey, relogged.PrivateKey(), "the node key outlives the old pair")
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

func TestResetAndChangeNeedAnAccount(t *testing.T) {
	dir := t.TempDir()
	db, err := local_store.New(dir, local_store.DefaultOptions())
	require.NoError(t, err)

	require.ErrorIs(t, NewAuthRepo(db, "testnet").RestoreAccess(strings.Repeat("abandon ", 23)+"art", "carol", "New1234$"), ErrNoAccount)
	require.ErrorIs(t, NewAuthRepo(db, "testnet").ChangePassword("alice", "Old1234$", "carol", "New1234$"), ErrNoAccount)
	require.True(t, db.IsFirstRun(), "neither creates a store")
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Empty(t, entries)
}
