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

func TestRecoveryPhraseRestoresAccessWithANewPassword(t *testing.T) {
	db, err := local_store.New(t.TempDir(), local_store.DefaultOptions())
	require.NoError(t, err)
	repo := NewAuthRepo(db, "testnet")
	require.NoError(t, repo.Authenticate("alice", "Old1234$"))
	_, err = repo.SetOwner(domain.Owner{UserId: "user", Login: "alice"})
	require.NoError(t, err)
	nodeKey := repo.PrivateKey()

	phrase, rootKey, err := repo.NewRecoveryPhrase()
	require.NoError(t, err)
	require.Len(t, strings.Fields(phrase), 12)
	require.Len(t, rootKey, 32)
	repo.Logout()

	restored := NewAuthRepo(db, "testnet")
	_, err = restored.RestoreAccess(strings.Repeat("abandon ", 11)+"about", "New1234$")
	require.ErrorIs(t, err, local_store.ErrWrongRecoveryPhrase)
	_, err = restored.RestoreAccess("not a phrase", "New1234$")
	require.ErrorIs(t, err, security.ErrInvalidMnemonic)
	login, err := restored.RestoreAccess(phrase, "New1234$")
	require.NoError(t, err)
	require.Equal(t, "alice", login)
	require.Equal(t, nodeKey, restored.PrivateKey(), "the node keeps its peer ID")
	restored.Logout()

	relogged := NewAuthRepo(db, "testnet")
	require.ErrorIs(t, relogged.Authenticate("alice", "Old1234$"), local_store.ErrWrongPassword)
	require.NoError(t, relogged.Authenticate("alice", "New1234$"))
	require.Equal(t, nodeKey, relogged.PrivateKey())
	relogged.Logout()
}

func TestRestoreAccessClosesTheStoreWithoutALogin(t *testing.T) {
	db, err := local_store.New(t.TempDir(), local_store.DefaultOptions())
	require.NoError(t, err)
	repo := NewAuthRepo(db, "testnet")
	require.NoError(t, repo.Authenticate("alice", "Old1234$"))
	phrase, _, err := repo.NewRecoveryPhrase()
	require.NoError(t, err)
	repo.Logout()

	_, err = NewAuthRepo(db, "testnet").RestoreAccess(phrase, "New1234$")
	require.ErrorIs(t, err, ErrUnknownLogin)
	require.True(t, db.IsClosed(), "a half-done restore must not leave the store open")
}

func TestDeleteRecoveryPhraseTurnsRecoveryOff(t *testing.T) {
	db, err := local_store.New(t.TempDir(), local_store.DefaultOptions())
	require.NoError(t, err)
	repo := NewAuthRepo(db, "testnet")
	require.NoError(t, repo.Authenticate("alice", "Old1234$"))
	_, err = repo.SetOwner(domain.Owner{UserId: "user", Login: "alice"})
	require.NoError(t, err)
	phrase, _, err := repo.NewRecoveryPhrase()
	require.NoError(t, err)
	isSet, err := repo.IsRecoveryPhraseSet()
	require.NoError(t, err)
	require.True(t, isSet)

	require.NoError(t, repo.DeleteRecoveryPhrase())
	isSet, err = repo.IsRecoveryPhraseSet()
	require.NoError(t, err)
	require.False(t, isSet)
	repo.Logout()

	_, err = NewAuthRepo(db, "testnet").RestoreAccess(phrase, "New1234$")
	require.ErrorIs(t, err, local_store.ErrNoRecoveryPhrase)
	require.NoError(t, NewAuthRepo(db, "testnet").Authenticate("alice", "Old1234$"))
	db.Close()
}

func TestNewRecoveryPhraseOnAnInMemoryStore(t *testing.T) {
	db, err := local_store.New("", local_store.DefaultOptions().WithInMemory(true))
	require.NoError(t, err)
	repo := NewAuthRepo(db, "testnet")
	require.NoError(t, repo.Authenticate("alice", "Old1234$"))
	defer repo.Logout()

	phrase, rootKey, err := repo.NewRecoveryPhrase()
	require.NoError(t, err)
	require.NotEmpty(t, phrase)
	require.NotEmpty(t, rootKey)
	require.NoError(t, repo.DeleteRecoveryPhrase())
}
