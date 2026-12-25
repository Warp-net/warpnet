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
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/Warp-net/warpnet/database/local-store"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/json"
	"github.com/Warp-net/warpnet/security"
)

const (
	AuthRepoName    = "/AUTH"
	DefaultOwnerKey = "OWNER"
	nodeKeyName     = "NODE_KEY"

	sessionTokenSize = 32
)

var (
	ErrNilAuthRepo         = local_store.DBError("auth repo is nil")
	ErrEmptyCredentials    = local_store.DBError("login or password is empty")
	ErrWrongRecoveryPhrase = local_store.DBError("wrong recovery phrase")
	ErrNoAccount           = local_store.DBError("there is no account on this device")
	ErrSamePassword        = local_store.DBError("the new login and password must differ from the old ones")
)

type AuthStorer interface {
	Run(encryptionKey []byte) error
	IsFirstRun() bool
	IsClosed() bool
	GetEncryptionKey() ([]byte, error)
	ChangeEncryptionKey(oldKey, newKey []byte) error
	Set(key local_store.DatabaseKey, value []byte) error
	Get(key local_store.DatabaseKey) ([]byte, error)
	NewTxn() (local_store.WarpTransactioner, error)
	Close()
}

type AuthRepo struct {
	db           AuthStorer
	owner        domain.Owner
	mx           sync.RWMutex
	sessionToken string
	network      string
	privateKey   ed25519.PrivateKey
}

func NewAuthRepo(db AuthStorer, network string) *AuthRepo {
	return &AuthRepo{db: db, privateKey: nil, network: network}
}

func (repo *AuthRepo) Authenticate(username, password string) (err error) {
	defer func() {
		if r := recover(); r != nil {
			fmt.Println("panic:", r)
		}
	}()
	if repo == nil {
		return ErrNilAuthRepo
	}
	if repo.db == nil {
		return local_store.ErrNotRunning
	}

	if username == "" || password == "" {
		return ErrEmptyCredentials
	}
	key, err := security.DeriveDatabaseKey(username, password)
	if err != nil {
		return err
	}
	if err = repo.db.Run(key); err != nil { // an opened store keeps key, so it is not wiped
		return err
	}
	return repo.startSession(username, password)
}

// RestoreAccess moves the store from the master key a recovery phrase holds
// to the key a new login and password derive, and opens it.
func (repo *AuthRepo) RestoreAccess(phrase, login, password string) error {
	if repo == nil {
		return ErrNilAuthRepo
	}
	if repo.db == nil {
		return local_store.ErrNotRunning
	}
	if !repo.db.IsClosed() {
		return local_store.ErrIsRunning
	}
	if repo.db.IsFirstRun() {
		return ErrNoAccount
	}
	oldKey, err := security.DecodeMnemonic(phrase)
	if err != nil {
		return err
	}
	defer security.Wipe(oldKey)

	err = repo.changeStoreKey(oldKey, login, password)
	if errors.Is(err, local_store.ErrWrongPassword) {
		return ErrWrongRecoveryPhrase
	}
	if err != nil {
		return err
	}
	return repo.Authenticate(login, password)
}

// ChangePassword moves the store to the key a new login and password derive.
// The store must be closed: a running node can't have it swapped underneath.
func (repo *AuthRepo) ChangePassword(login, password, newLogin, newPassword string) error {
	if repo == nil {
		return ErrNilAuthRepo
	}
	if repo.db == nil {
		return local_store.ErrNotRunning
	}
	if !repo.db.IsClosed() {
		return local_store.ErrIsRunning
	}
	if repo.db.IsFirstRun() {
		return ErrNoAccount
	}
	if err := repo.Authenticate(login, password); err != nil {
		return err
	}
	err := repo.saveNodeKey()
	var oldKey []byte
	if err == nil {
		oldKey, err = repo.db.GetEncryptionKey()
	}
	repo.db.Close()
	if err != nil {
		return err
	}
	defer security.Wipe(oldKey)
	if err = repo.changeStoreKey(oldKey, newLogin, newPassword); err != nil {
		return err
	}
	return repo.Authenticate(newLogin, newPassword)
}

// GetRecoveryPhrase writes the store's master key as words once the login and
// password prove it is the owner asking.
func (repo *AuthRepo) GetRecoveryPhrase(login, password string) (string, error) {
	if repo == nil {
		return "", ErrNilAuthRepo
	}
	masterKey, err := repo.db.GetEncryptionKey()
	if err != nil {
		return "", err
	}
	defer security.Wipe(masterKey)
	passwordKey, err := security.DeriveDatabaseKey(login, password)
	if err != nil {
		return "", err
	}
	defer security.Wipe(passwordKey)
	if subtle.ConstantTimeCompare(masterKey, passwordKey) != 1 {
		return "", local_store.ErrWrongPassword
	}
	if err = repo.saveNodeKey(); err != nil {
		return "", err
	}
	return security.EncodeMnemonic(masterKey)
}

func (repo *AuthRepo) SessionToken() string {
	repo.mx.RLock()
	defer repo.mx.RUnlock()
	return repo.sessionToken
}

func (repo *AuthRepo) PrivateKey() ed25519.PrivateKey {
	if repo == nil {
		return nil
	}
	repo.mx.RLock()
	pk := repo.privateKey
	repo.mx.RUnlock()
	if pk == nil {
		panic("private key is nil")
	}
	return pk
}

func (repo *AuthRepo) GetOwner() domain.Owner {
	if repo == nil {
		panic(ErrNilAuthRepo)
	}
	if repo.owner.UserId != "" {
		return repo.owner
	}

	ownerKey := local_store.NewPrefixBuilder(AuthRepoName).
		AddRootID(DefaultOwnerKey).
		Build()

	data, err := repo.db.Get(ownerKey)
	if err != nil && !local_store.IsNotFoundError(err) {
		panic(err)
	}
	if len(data) == 0 {
		return domain.Owner{}
	}

	var owner domain.Owner
	err = json.Unmarshal(data, &owner)
	if err != nil {
		panic(err)
	}

	if owner.RedundantUserID == "" {
		owner.RedundantUserID = owner.UserId
	}
	return owner
}

func (repo *AuthRepo) SetOwner(o domain.Owner) (_ domain.Owner, err error) {
	ownerKey := local_store.NewPrefixBuilder(AuthRepoName).
		AddRootID(DefaultOwnerKey).
		Build()

	if o.CreatedAt.IsZero() {
		o.CreatedAt = time.Now()
	}
	data, err := json.Marshal(o)
	if err != nil {
		return o, err
	}

	if err = repo.db.Set(ownerKey, data); err != nil {
		return o, err
	}
	repo.owner = o
	return o, nil
}

func (repo *AuthRepo) Logout() {
	repo.db.Close()
}

func (repo *AuthRepo) startSession(username, password string) error {
	tokenSeed := make([]byte, sessionTokenSize)
	if _, err := rand.Read(tokenSeed); err != nil {
		return fmt.Errorf("generate session token: %w", err)
	}
	token := base64.StdEncoding.EncodeToString(tokenSeed)

	nodeKey := local_store.NewPrefixBuilder(AuthRepoName).AddRootID(nodeKeyName).Build()
	storedKey, err := repo.db.Get(nodeKey)
	if err != nil && !local_store.IsNotFoundError(err) {
		return fmt.Errorf("read node key: %w", err)
	}
	privateKey := ed25519.PrivateKey(storedKey)
	if len(privateKey) != ed25519.PrivateKeySize {
		if privateKey, err = security.DeriveIdentityKey(username, password, repo.network); err != nil {
			return fmt.Errorf("derive identity key: %w", err)
		}
	}

	repo.mx.Lock()
	defer repo.mx.Unlock()
	if repo.privateKey != nil && !repo.privateKey.Equal(privateKey) {
		return local_store.ErrWrongPassword
	}
	if repo.sessionToken == "" {
		repo.sessionToken = token
	}
	repo.privateKey = privateKey
	return nil
}

// saveNodeKey keeps the node key in the store: once the password changes, it
// no longer derives this key, and the node and its wallet would change.
func (repo *AuthRepo) saveNodeKey() error {
	nodeKey := local_store.NewPrefixBuilder(AuthRepoName).AddRootID(nodeKeyName).Build()
	return repo.db.Set(nodeKey, repo.PrivateKey())
}

// changeStoreKey moves the closed store from oldKey to the key the login and
// password derive. The old pair gives the old key and keeps the old phrase
// working, so it is refused.
func (repo *AuthRepo) changeStoreKey(oldKey []byte, login, password string) error {
	if login == "" || password == "" {
		return ErrEmptyCredentials
	}
	newKey, err := security.DeriveDatabaseKey(login, password)
	if err != nil {
		return err
	}
	defer security.Wipe(newKey)
	if subtle.ConstantTimeCompare(oldKey, newKey) == 1 {
		return ErrSamePassword
	}
	return repo.db.ChangeEncryptionKey(oldKey, newKey)
}
