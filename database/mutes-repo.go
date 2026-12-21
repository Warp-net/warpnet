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
	"github.com/Warp-net/warpnet/database/local-store"
)

const (
	MutesRepoName = "/MUTES"

	mutedUsersSubName = "USERS"
)

type MutesStorer interface {
	NewTxn() (local_store.WarpTransactioner, error)
}

// MutesRepo persists the set of user ids the local owner has muted.
type MutesRepo struct {
	db MutesStorer
}

func NewMutesRepo(db MutesStorer) *MutesRepo { return &MutesRepo{db: db} }

func (repo *MutesRepo) Mute(userId string) error {
	if userId == "" {
		return local_store.DBError("empty muted user id")
	}
	key := local_store.NewPrefixBuilder(MutesRepoName).
		AddSubPrefix(mutedUsersSubName).
		AddRootID(userId).
		Build()

	txn, err := repo.db.NewTxn()
	if err != nil {
		return err
	}
	defer txn.Rollback()

	if err = txn.Set(key, []byte(userId)); err != nil {
		return err
	}
	return txn.Commit()
}

func (repo *MutesRepo) Unmute(userId string) error {
	if userId == "" {
		return local_store.DBError("empty muted user id")
	}
	key := local_store.NewPrefixBuilder(MutesRepoName).
		AddSubPrefix(mutedUsersSubName).
		AddRootID(userId).
		Build()

	txn, err := repo.db.NewTxn()
	if err != nil {
		return err
	}
	defer txn.Rollback()

	if err = txn.Delete(key); err != nil && !local_store.IsNotFoundError(err) {
		return err
	}
	return txn.Commit()
}

func (repo *MutesRepo) IsMuted(userId string) (bool, error) {
	if userId == "" {
		return false, nil
	}
	key := local_store.NewPrefixBuilder(MutesRepoName).
		AddSubPrefix(mutedUsersSubName).
		AddRootID(userId).
		Build()

	txn, err := repo.db.NewTxn()
	if err != nil {
		return false, err
	}
	defer txn.Rollback()

	_, err = txn.Get(key)
	if local_store.IsNotFoundError(err) {
		return false, txn.Commit()
	}
	if err != nil {
		return false, err
	}
	return true, txn.Commit()
}

func (repo *MutesRepo) List(limit *uint64, cursor *string) ([]string, string, error) {
	prefix := local_store.NewPrefixBuilder(MutesRepoName).
		AddSubPrefix(mutedUsersSubName).
		Build()

	txn, err := repo.db.NewTxn()
	if err != nil {
		return nil, "", err
	}
	defer txn.Rollback()

	items, cur, err := txn.List(prefix, limit, cursor)
	if err != nil {
		return nil, "", err
	}
	if err = txn.Commit(); err != nil {
		return nil, "", err
	}
	ids := make([]string, 0, len(items))
	for _, item := range items {
		ids = append(ids, string(item.Value))
	}
	return ids, cur, nil
}
