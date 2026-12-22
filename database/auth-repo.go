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
	ErrNilAuthRepo  = local_store.DBError("auth repo is nil")
	ErrUnknownLogin = local_store.DBError("the account login is unknown")
)

type AuthStorer interface {
	Run(username, password string) (err error)
	RunWithPhraseKey(storeKey []byte) error
	SetPassword(username, password string) error
	SetPhraseKey(storeKey []byte) error
	DeletePhraseKey() error
	IsPhraseKeySet() (bool, error)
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

	err = repo.db.Run(username, password)
	if err != nil {
		return err
	}
	return repo.startSession(username, password)
}

func (repo *AuthRepo) RestoreAccess(phrase, password string) (login string, err error) {
	if repo == nil {
		return "", ErrNilAuthRepo
	}
	if repo.db == nil {
		return "", local_store.ErrNotRunning
	}
	seed, err := security.DeriveMnemonicSeed(phrase)
	if err != nil {
		return "", err
	}
	defer security.Wipe(seed)
	storeKey, err := security.DeriveStoreKey(seed)
	if err != nil {
		return "", err
	}
	defer security.Wipe(storeKey)

	if err = repo.db.RunWithPhraseKey(storeKey); err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			repo.db.Close()
		}
	}()

	login = repo.GetOwner().Login
	if login == "" {
		return "", ErrUnknownLogin
	}
	if err = repo.db.SetPassword(login, password); err != nil {
		return "", err
	}
	if err = repo.startSession(login, password); err != nil {
		return "", err
	}
	return login, nil
}

func (repo *AuthRepo) NewRecoveryPhrase() (phrase string, rootKey ed25519.PublicKey, err error) {
	if repo == nil {
		return "", nil, ErrNilAuthRepo
	}
	phrase, err = security.NewMnemonic()
	if err != nil {
		return "", nil, err
	}
	seed, err := security.DeriveMnemonicSeed(phrase)
	if err != nil {
		return "", nil, err
	}
	defer security.Wipe(seed)
	storeKey, err := security.DeriveStoreKey(seed)
	if err != nil {
		return "", nil, err
	}
	defer security.Wipe(storeKey)
	root, err := security.DeriveRootKey(seed)
	if err != nil {
		return "", nil, err
	}
	defer security.Wipe(root)

	nodeKey := local_store.NewPrefixBuilder(AuthRepoName).AddRootID(nodeKeyName).Build()
	if err = repo.db.Set(nodeKey, repo.PrivateKey()); err != nil {
		return "", nil, err
	}
	if err = repo.db.SetPhraseKey(storeKey); err != nil && !errors.Is(err, local_store.ErrInMemory) {
		return "", nil, err
	}
	return phrase, root.Public().(ed25519.PublicKey), nil
}

func (repo *AuthRepo) DeleteRecoveryPhrase() error {
	if repo == nil {
		return ErrNilAuthRepo
	}
	if err := repo.db.DeletePhraseKey(); err != nil && !errors.Is(err, local_store.ErrInMemory) {
		return err
	}
	return nil
}

func (repo *AuthRepo) IsRecoveryPhraseSet() (bool, error) {
	if repo == nil {
		return false, ErrNilAuthRepo
	}
	return repo.db.IsPhraseKeySet()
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
