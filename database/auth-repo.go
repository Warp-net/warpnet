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
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/Warp-net/warpnet/database/local-store"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/json"
	"github.com/Warp-net/warpnet/security"
)

const (
	AuthRepoName           = "/AUTH"
	DefaultOwnerKey        = "OWNER"
	nodePrivateKeyName     = "NODE_KEY"
	nextNodePrivateKeyName = "NEXT_NODE_KEY"
	oldNodePrivateKeysName = "OLD_NODE_KEYS"
	nodeIdChangesName      = "NODE_ID_CHANGES"
	nodeIdChangeKeyName    = "NODE_ID_CHANGE_KEY"
	simpleNodeKeysName     = "SIMPLE_NODE_KEYS"

	sessionTokenSize = 32
)

var (
	ErrNilAuthRepo         = local_store.DBError("auth repo is nil")
	ErrEmptyCredentials    = local_store.DBError("login or password is empty")
	ErrWrongPassword       = local_store.ErrWrongPassword
	ErrWrongRecoveryPhrase = local_store.DBError("wrong recovery phrase")
	ErrNoAccount           = local_store.DBError("there is no account on this device")
	ErrSamePassword        = local_store.DBError("the new login and password must differ from the old ones")
	ErrNoNodePrivateKey    = local_store.DBError("the store has no node private key to change")
	ErrAccountExists       = local_store.DBError("this device already has an account: log in")
	ErrFirstStartCutShort  = local_store.DBError("the first start on this device was cut short: sign up or restore the account again")
)

type AuthStorer interface {
	Run(encryptionKey []byte) error
	IsFirstRun() bool
	IsInMemory() bool
	IsClosed() bool
	GetEncryptionKey() ([]byte, error)
	ChangeEncryptionKey(oldKey, newKey []byte) error
	Set(key local_store.DatabaseKey, value []byte) error
	Get(key local_store.DatabaseKey) ([]byte, error)
	NewTxn() (local_store.WarpTransactioner, error)
	IsEmpty() (bool, error)
	Erase() error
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
	isNewStore := repo.IsFirstLogin()
	storeKey, err := repo.openStore(username, password)
	if err != nil {
		return err
	}
	if isNewStore {
		// A new account takes its node private key from the store key, so the
		// recovery phrase brings the node back on any device.
		nodePrivateKey, err := security.DeriveNodePrivateKey(storeKey, repo.network)
		if err != nil {
			return err
		}
		if err = repo.db.Set(local_store.NewPrefixBuilder(AuthRepoName).AddRootID(nodePrivateKeyName).Build(), nodePrivateKey); err != nil {
			return err
		}
	}
	if !isNewStore && !repo.db.IsInMemory() {
		// a store with no records is a first start cut short: nothing tells whether
		// it was a sign-up or a restore, so the user picks again
		isEmpty, err := repo.db.IsEmpty()
		if err != nil {
			return err
		}
		if isEmpty {
			repo.db.Close()
			if err = repo.db.Erase(); err != nil {
				return err
			}
			return ErrFirstStartCutShort
		}
	}
	return repo.startSession(username, password)
}

// RestoreAccess moves the store from the master key a recovery phrase holds
// to the key a new login and password derive, changes the NodeId with it, and
// opens the store. On an empty device it first creates the store: from the
// phrase, or with no phrase from the login and password the account has now.
// Such a store gets an owner with no UserId at once, so a login into it goes on
// restoring and never signs up.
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
	if repo.db.IsInMemory() {
		return ErrNoAccount
	}
	if phrase == "" && !repo.db.IsFirstRun() {
		return ErrAccountExists
	}
	if phrase == "" && (login == "" || password == "") {
		return ErrEmptyCredentials
	}
	if phrase == "" {
		storeKey, err := repo.openStore(login, password)
		if err != nil {
			return err
		}
		if err = repo.prepareRestore(storeKey, login, password); err != nil {
			repo.db.Close()
			return err
		}
		return repo.startSession(login, password)
	}
	oldStoreKey, err := security.DecodeMnemonic(phrase)
	if err != nil {
		return err
	}
	defer security.Wipe(oldStoreKey)
	newStoreKey, err := deriveNewStoreKey(oldStoreKey, login, password)
	if err != nil {
		return err
	}
	defer security.Wipe(newStoreKey)

	err = repo.db.Run(bytes.Clone(oldStoreKey))
	if errors.Is(err, local_store.ErrWrongPassword) {
		return ErrWrongRecoveryPhrase
	}
	if err != nil {
		return err
	}
	oldKey, err := repo.readNodePrivateKey()
	owner := repo.GetOwner()
	// an empty device, or a restore on one cut short
	if err == nil && owner.UserId == "" && len(oldKey) == 0 {
		if oldKey, err = security.DeriveNodePrivateKey(oldStoreKey, repo.network); err == nil {
			recordKey := local_store.NewPrefixBuilder(AuthRepoName).AddRootID(nodePrivateKeyName).Build()
			err = repo.db.Set(recordKey, oldKey)
		}
	}
	if err == nil && owner.UserId == "" && owner.Login == "" {
		_, err = repo.SetOwner(domain.Owner{Login: login})
	}
	if err == nil && len(oldKey) != ed25519.PrivateKeySize {
		err = ErrNoNodePrivateKey
	}
	if err == nil {
		err = repo.prepareNodePrivateKeyChange(oldKey, newStoreKey)
	}
	repo.db.Close()
	if err != nil {
		return err
	}
	if err = repo.db.ChangeEncryptionKey(oldStoreKey, newStoreKey); err != nil {
		return err
	}
	return repo.Authenticate(login, password)
}

// ChangePassword moves the store to the key a new login and password derive,
// and changes the NodeId with it. The store must be closed: a running node can't have
// it swapped underneath.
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
	oldStoreKey, err := repo.db.GetEncryptionKey()
	if err != nil {
		repo.db.Close()
		return err
	}
	defer security.Wipe(oldStoreKey)
	newStoreKey, err := deriveNewStoreKey(oldStoreKey, newLogin, newPassword)
	if err == nil {
		defer security.Wipe(newStoreKey)
		err = repo.prepareNodePrivateKeyChange(repo.PrivateKey(), newStoreKey)
	}
	repo.db.Close()
	if err != nil {
		return err
	}
	if err = repo.db.ChangeEncryptionKey(oldStoreKey, newStoreKey); err != nil {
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
	simpleStoreKey, err := security.DeriveSimpleDatabaseKey(login, password)
	if err != nil {
		return "", err
	}
	defer security.Wipe(simpleStoreKey)
	storeKey, err := security.DeriveDatabaseKey(login, password)
	if err != nil {
		return "", err
	}
	defer security.Wipe(storeKey)
	isPasswordRight := subtle.ConstantTimeCompare(masterKey, storeKey) == 1 ||
		subtle.ConstantTimeCompare(masterKey, simpleStoreKey) == 1
	if !isPasswordRight {
		return "", local_store.ErrWrongPassword
	}
	if err = repo.saveNodePrivateKey(); err != nil {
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

	if err := repo.finishNodePrivateKeyChange(); err != nil {
		return fmt.Errorf("change node private key: %w", err)
	}
	storedKey, err := repo.db.Get(local_store.NewPrefixBuilder(AuthRepoName).AddRootID(nodePrivateKeyName).Build())
	if err != nil && !local_store.IsNotFoundError(err) {
		return fmt.Errorf("read node private key: %w", err)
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

// saveNodePrivateKey keeps the node private key in the store: once the password
// changes, it no longer derives this key, and the node and its wallet would change.
func (repo *AuthRepo) saveNodePrivateKey() error {
	return repo.db.Set(local_store.NewPrefixBuilder(AuthRepoName).AddRootID(nodePrivateKeyName).Build(), repo.PrivateKey())
}

// deriveNewStoreKey derives the store key of the new login and password. The old
// pair is refused, also when it derives another key now.
func deriveNewStoreKey(oldStoreKey []byte, login, password string) ([]byte, error) {
	if login == "" || password == "" {
		return nil, ErrEmptyCredentials
	}
	newStoreKey, err := security.DeriveDatabaseKey(login, password)
	if err != nil {
		return nil, err
	}
	simpleStoreKey, err := security.DeriveSimpleDatabaseKey(login, password)
	if err != nil {
		return nil, err
	}
	defer security.Wipe(simpleStoreKey)
	isSamePassword := subtle.ConstantTimeCompare(oldStoreKey, newStoreKey) == 1 ||
		subtle.ConstantTimeCompare(oldStoreKey, simpleStoreKey) == 1
	if isSamePassword {
		security.Wipe(newStoreKey)
		return nil, ErrSamePassword
	}
	return newStoreKey, nil
}

// prepareNodePrivateKeyChange writes down the node private key newStoreKey derives,
// while the store is still open under the old store key. The account stays on oldKey
// until the store opens with newStoreKey: a change cut short must leave the old login
// and password able to find the account from another device.
func (repo *AuthRepo) prepareNodePrivateKeyChange(oldKey ed25519.PrivateKey, newStoreKey []byte) error {
	newKey, err := security.DeriveNodePrivateKey(newStoreKey, repo.network)
	if err != nil {
		return err
	}
	if oldKey.Equal(newKey) {
		return nil // a change cut short has already changed the NodeId
	}

	txn, err := repo.db.NewTxn()
	if err != nil {
		return err
	}
	defer txn.Rollback()
	if err = txn.Set(local_store.NewPrefixBuilder(AuthRepoName).AddRootID(nodePrivateKeyName).Build(), oldKey); err != nil {
		return err
	}
	if err = txn.Set(local_store.NewPrefixBuilder(AuthRepoName).AddRootID(nextNodePrivateKeyName).Build(), newKey); err != nil {
		return err
	}
	return txn.Commit()
}

// finishNodePrivateKeyChange moves the account to the prepared node private key once
// the store is open under the store key that derives it. The old key stays for the
// wallet, for the sponsored copies sold before, and for signing the change to the new
// NodeId.
func (repo *AuthRepo) finishNodePrivateKeyChange() error {
	nextRecordKey := local_store.NewPrefixBuilder(AuthRepoName).AddRootID(nextNodePrivateKeyName).Build()
	nextKey, err := repo.db.Get(nextRecordKey)
	if local_store.IsNotFoundError(err) {
		return nil
	}
	if err != nil {
		return err
	}
	derivedKey, err := repo.DeriveNodePrivateKey()
	if err != nil {
		return err
	}
	if !derivedKey.Equal(ed25519.PrivateKey(nextKey)) {
		return nil // the store never moved to the new login and password
	}
	oldKey, err := repo.readNodePrivateKey()
	if err != nil {
		return err
	}
	oldKeys, err := repo.readOldNodePrivateKeys()
	if err != nil {
		return err
	}
	oldKeysData, err := json.Marshal(append(oldKeys, oldKey))
	if err != nil {
		return err
	}

	txn, err := repo.db.NewTxn()
	if err != nil {
		return err
	}
	defer txn.Rollback()
	if err = txn.Set(local_store.NewPrefixBuilder(AuthRepoName).AddRootID(oldNodePrivateKeysName).Build(), oldKeysData); err != nil {
		return err
	}
	if err = txn.Set(local_store.NewPrefixBuilder(AuthRepoName).AddRootID(nodePrivateKeyName).Build(), nextKey); err != nil {
		return err
	}
	if err = txn.Delete(nextRecordKey); err != nil {
		return err
	}
	if err = txn.Commit(); err != nil {
		return err
	}
	repo.mx.Lock()
	repo.privateKey = nextKey
	repo.mx.Unlock()
	return nil
}

// DeriveNodePrivateKey returns the node private key of the open store's key, the
// one the recovery phrase gives.
func (repo *AuthRepo) DeriveNodePrivateKey() (ed25519.PrivateKey, error) {
	storeKey, err := repo.db.GetEncryptionKey()
	if err != nil {
		return nil, err
	}
	defer security.Wipe(storeKey)
	return security.DeriveNodePrivateKey(storeKey, repo.network)
}

// ListSimpleNodePrivateKeys returns the node private keys an older account has.
func (repo *AuthRepo) ListSimpleNodePrivateKeys() ([]ed25519.PrivateKey, error) {
	recordKey := local_store.NewPrefixBuilder(AuthRepoName).AddRootID(simpleNodeKeysName).Build()
	data, err := repo.db.Get(recordKey)
	if local_store.IsNotFoundError(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var keys []ed25519.PrivateKey
	return keys, json.Unmarshal(data, &keys)
}

// IsSimpleNodeId reports whether the node private key comes from the simple store
// key, or an even older one.
func (repo *AuthRepo) IsSimpleNodeId(login, password string) (bool, error) {
	storeKey, err := security.DeriveDatabaseKey(login, password)
	if err != nil {
		return false, err
	}
	defer security.Wipe(storeKey)
	nodePrivateKey, err := security.DeriveNodePrivateKey(storeKey, repo.network)
	return !nodePrivateKey.Equal(repo.PrivateKey()), err
}

// IsFirstLogin reports whether this device has no account yet.
func (repo *AuthRepo) IsFirstLogin() bool {
	return repo.db.IsFirstRun() && !repo.db.IsInMemory()
}

// SetNodePrivateKey makes key the node private key, as a restore does once
// peers show which key's NodeId the account is on.
func (repo *AuthRepo) SetNodePrivateKey(key ed25519.PrivateKey) error {
	if len(key) != ed25519.PrivateKeySize {
		return ErrNoNodePrivateKey
	}
	if err := repo.db.Set(local_store.NewPrefixBuilder(AuthRepoName).AddRootID(nodePrivateKeyName).Build(), key); err != nil {
		return err
	}
	repo.mx.Lock()
	repo.privateKey = key
	repo.mx.Unlock()
	return nil
}

// GetNodeIdChangeKey returns the key that signs this device's NodeId changes and
// makes it on the first call. It is random: the login, the password and the
// recovery phrase don't give it.
func (repo *AuthRepo) GetNodeIdChangeKey() (ed25519.PrivateKey, error) {
	recordKey := local_store.NewPrefixBuilder(AuthRepoName).AddRootID(nodeIdChangeKeyName).Build()
	nodeIdChangeKey, err := repo.db.Get(recordKey)
	if err == nil {
		return nodeIdChangeKey, nil
	}
	if !local_store.IsNotFoundError(err) {
		return nil, err
	}
	_, newNodeIdChangeKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	return newNodeIdChangeKey, repo.db.Set(recordKey, newNodeIdChangeKey)
}

// SetNodeIdChanges keeps the signed changes of the account's NodeId.
func (repo *AuthRepo) SetNodeIdChanges(chain []domain.NodeIdChange) error {
	data, err := json.Marshal(chain)
	if err != nil {
		return err
	}
	return repo.db.Set(local_store.NewPrefixBuilder(AuthRepoName).AddRootID(nodeIdChangesName).Build(), data)
}

// GetNodeIdChanges returns every change of the account's NodeId, oldest first.
func (repo *AuthRepo) GetNodeIdChanges() ([]domain.NodeIdChange, error) {
	data, err := repo.db.Get(local_store.NewPrefixBuilder(AuthRepoName).AddRootID(nodeIdChangesName).Build())
	if local_store.IsNotFoundError(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var chain []domain.NodeIdChange
	return chain, json.Unmarshal(data, &chain)
}

// GetFirstNodePrivateKey returns the first node private key the account had on
// this device. The wallet derives from it, so a new login and password keep the
// same wallet.
func (repo *AuthRepo) GetFirstNodePrivateKey() ed25519.PrivateKey {
	if oldKeys, err := repo.readOldNodePrivateKeys(); err == nil && len(oldKeys) > 0 {
		return oldKeys[0]
	}
	return repo.PrivateKey()
}

// ListNodePrivateKeys returns the current node private key, then the older ones,
// newest first: copies sold before a change were sealed with the key of that time.
func (repo *AuthRepo) ListNodePrivateKeys() []ed25519.PrivateKey {
	keys := []ed25519.PrivateKey{repo.PrivateKey()}
	oldKeys, err := repo.readOldNodePrivateKeys()
	if err != nil {
		return keys
	}
	for _, key := range slices.Backward(oldKeys) {
		keys = append(keys, key)
	}
	return keys
}

func (repo *AuthRepo) readNodePrivateKey() (ed25519.PrivateKey, error) {
	data, err := repo.db.Get(local_store.NewPrefixBuilder(AuthRepoName).AddRootID(nodePrivateKeyName).Build())
	if local_store.IsNotFoundError(err) {
		return nil, nil
	}
	return data, err
}

func (repo *AuthRepo) readOldNodePrivateKeys() ([]ed25519.PrivateKey, error) {
	data, err := repo.db.Get(local_store.NewPrefixBuilder(AuthRepoName).AddRootID(oldNodePrivateKeysName).Build())
	if local_store.IsNotFoundError(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var oldKeys []ed25519.PrivateKey
	return oldKeys, json.Unmarshal(data, &oldKeys)
}

// openStore opens the store with the key the login and password derive. Older
// stores and stores in memory have the simple one. An opened store keeps the key,
// so it is not wiped.
func (repo *AuthRepo) openStore(login, password string) ([]byte, error) {
	if !repo.IsFirstLogin() {
		simpleStoreKey, err := security.DeriveSimpleDatabaseKey(login, password)
		if err != nil {
			return nil, err
		}
		err = repo.db.Run(simpleStoreKey)
		if repo.db.IsInMemory() || !errors.Is(err, local_store.ErrWrongPassword) {
			return simpleStoreKey, err
		}
	}
	storeKey, err := security.DeriveDatabaseKey(login, password)
	if err != nil {
		return nil, err
	}
	return storeKey, repo.db.Run(storeKey)
}

// prepareRestore writes what a restore by the login and password needs: the node
// private keys and an owner with no UserId. The simple keys are kept apart until
// the user says the account is an old one.
func (repo *AuthRepo) prepareRestore(storeKey []byte, login, password string) error {
	nodePrivateKey, err := security.DeriveNodePrivateKey(storeKey, repo.network)
	if err != nil {
		return err
	}
	simpleStoreKey, err := security.DeriveSimpleDatabaseKey(login, password)
	if err != nil {
		return err
	}
	defer security.Wipe(simpleStoreKey)
	simpleNodePrivateKey, err := security.DeriveNodePrivateKey(simpleStoreKey, repo.network)
	if err != nil {
		return err
	}
	identityKey, err := security.DeriveIdentityKey(login, password, repo.network)
	if err != nil {
		return err
	}
	simpleNodePrivateKeysData, err := json.Marshal([]ed25519.PrivateKey{simpleNodePrivateKey, identityKey})
	if err != nil {
		return err
	}
	ownerData, err := json.Marshal(domain.Owner{Login: login, CreatedAt: time.Now()})
	if err != nil {
		return err
	}

	txn, err := repo.db.NewTxn()
	if err != nil {
		return err
	}
	defer txn.Rollback()
	for name, data := range map[string][]byte{
		nodePrivateKeyName: nodePrivateKey,
		simpleNodeKeysName: simpleNodePrivateKeysData,
		DefaultOwnerKey:    ownerData,
	} {
		recordKey := local_store.NewPrefixBuilder(AuthRepoName).AddRootID(name).Build()
		if err = txn.Set(recordKey, data); err != nil {
			return err
		}
	}
	return txn.Commit()
}
