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
	"encoding/binary"
	"strings"
	"time"

	"github.com/Warp-net/warpnet/database/local-store"
)

var ErrAlreadyFollowed = local_store.DBError("already followed")

const (
	FollowRepoName        = "/FOLLOW"
	followingSubName      = "FOLLOWING"
	followerSubName       = "FOLLOWER"
	followingCountSubName = "FOLLOWINGCOUNT"
	followerCountSubName  = "FOLLOWERCOUNT"
	followRequestSubName  = "REQUEST"
	authorFollowersName   = "AUTHORFOLLOWERS"
	authorFollowingsName  = "AUTHORFOLLOWINGS"

	authorFollowsTTL = 7 * 24 * time.Hour
)

type FollowerStorer interface {
	NewTxn() (local_store.WarpTransactioner, error)
	Set(key local_store.DatabaseKey, value []byte) error
	SetWithTTL(key local_store.DatabaseKey, value []byte, ttl time.Duration) error
	Get(key local_store.DatabaseKey) ([]byte, error)
	Delete(key local_store.DatabaseKey) error
}

type FollowRepo struct {
	db FollowerStorer
}

func NewFollowRepo(db FollowerStorer) *FollowRepo {
	return &FollowRepo{db: db}
}

func (repo *FollowRepo) Follow(fromUserId, toUserId string) error {
	if fromUserId == "" || toUserId == "" {
		return local_store.DBError("invalid follow params")
	}
	if fromUserId == toUserId {
		return local_store.DBError("cannot follow yourself")
	}

	fixedFollowingKey := local_store.NewPrefixBuilder(FollowRepoName).
		AddSubPrefix(followingSubName).
		AddRootID(toUserId).
		AddRange(local_store.FixedRangeKey).
		AddParentId(fromUserId).
		Build()

	fixedFollowerKey := local_store.NewPrefixBuilder(FollowRepoName).
		AddSubPrefix(followerSubName).
		AddRootID(fromUserId).
		AddRange(local_store.FixedRangeKey).
		AddParentId(toUserId).
		Build()

	txn, err := repo.db.NewTxn()
	if err != nil {
		return err
	}
	defer txn.Rollback()

	_, err = txn.Get(fixedFollowingKey)
	if err == nil {
		return ErrAlreadyFollowed
	}

	sortableFollowingKey := local_store.NewPrefixBuilder(FollowRepoName).
		AddSubPrefix(followingSubName).
		AddRootID(toUserId).
		AddReversedTimestamp(time.Now()).
		AddParentId(fromUserId).
		Build()

	sortableFollowerKey := local_store.NewPrefixBuilder(FollowRepoName).
		AddSubPrefix(followerSubName).
		AddRootID(fromUserId).
		AddReversedTimestamp(time.Now()).
		AddParentId(toUserId).
		Build()

	followingsCountKey := local_store.NewPrefixBuilder(FollowRepoName).
		AddSubPrefix(followingCountSubName).
		AddRootID(fromUserId).
		Build()

	followersCountKey := local_store.NewPrefixBuilder(FollowRepoName).
		AddSubPrefix(followerCountSubName).
		AddRootID(toUserId).
		Build()

	if err := txn.Set(sortableFollowerKey, []byte{}); err != nil {
		return err
	}
	if err := txn.Set(sortableFollowingKey, []byte{}); err != nil {
		return err
	}
	if err := txn.Set(fixedFollowerKey, []byte(sortableFollowerKey)); err != nil {
		return err
	}
	if err := txn.Set(fixedFollowingKey, []byte(sortableFollowingKey)); err != nil {
		return err
	}
	if _, err := txn.Increment(followersCountKey); err != nil {
		return err
	}
	if _, err := txn.Increment(followingsCountKey); err != nil {
		return err
	}
	return txn.Commit()
}

func (repo *FollowRepo) IsFollowing(ownerId, otherUserId string) bool {
	key := local_store.NewPrefixBuilder(FollowRepoName).
		AddSubPrefix(followingSubName).
		AddRootID(otherUserId).
		AddRange(local_store.FixedRangeKey).
		AddParentId(ownerId).
		Build()

	_, err := repo.db.Get(key)
	if local_store.IsNotFoundError(err) {
		return false
	}
	if err != nil {
		return false
	}
	return true
}

func (repo *FollowRepo) IsFollower(ownerId, otherUserId string) bool {
	key := local_store.NewPrefixBuilder(FollowRepoName).
		AddSubPrefix(followerSubName).
		AddRootID(otherUserId). // follower
		AddRange(local_store.FixedRangeKey).
		AddParentId(ownerId). // followee
		Build()

	_, err := repo.db.Get(key)
	if local_store.IsNotFoundError(err) {
		return false
	}
	if err != nil {
		return false
	}
	return true
}

func (repo *FollowRepo) Unfollow(fromUserId, toUserId string) error {
	if fromUserId == "" || toUserId == "" {
		return local_store.DBError("invalid unfollow params")
	}

	fixedFollowingKey := local_store.NewPrefixBuilder(FollowRepoName).
		AddSubPrefix(followingSubName).
		AddRootID(toUserId).
		AddRange(local_store.FixedRangeKey).
		AddParentId(fromUserId).
		Build()

	fixedFollowerKey := local_store.NewPrefixBuilder(FollowRepoName).
		AddSubPrefix(followerSubName).
		AddRootID(fromUserId).
		AddRange(local_store.FixedRangeKey).
		AddParentId(toUserId).
		Build()

	followingsCountKey := local_store.NewPrefixBuilder(FollowRepoName).
		AddSubPrefix(followingCountSubName).
		AddRootID(fromUserId).
		Build()

	followersCountKey := local_store.NewPrefixBuilder(FollowRepoName).
		AddSubPrefix(followerCountSubName).
		AddRootID(toUserId).
		Build()

	sortableFollowingKey, err := repo.db.Get(fixedFollowingKey)
	if err != nil && !local_store.IsNotFoundError(err) {
		return err
	}
	sortableFollowerKey, err := repo.db.Get(fixedFollowerKey)
	if err != nil && !local_store.IsNotFoundError(err) {
		return err
	}

	txn, err := repo.db.NewTxn()
	if err != nil {
		return err
	}
	defer txn.Rollback()

	if err := txn.Delete(fixedFollowingKey); err != nil {
		return err
	}
	if len(sortableFollowingKey) != 0 {
		if err := txn.Delete(local_store.DatabaseKey(sortableFollowingKey)); err != nil {
			return err
		}
	}
	if err := txn.Delete(fixedFollowerKey); err != nil {
		return err
	}
	if len(sortableFollowerKey) != 0 {
		if err := txn.Delete(local_store.DatabaseKey(sortableFollowerKey)); err != nil {
			return err
		}
	}
	if _, err := txn.Decrement(followingsCountKey); err != nil {
		return err
	}
	if _, err := txn.Decrement(followersCountKey); err != nil {
		return err
	}

	return txn.Commit()
}

func (repo *FollowRepo) GetFollowersCount(userId string) (uint64, error) {
	if userId == "" {
		return 0, local_store.DBError("followers count: empty userID")
	}
	followersCountKey := local_store.NewPrefixBuilder(FollowRepoName).
		AddSubPrefix(followerCountSubName).
		AddRootID(userId).
		Build()
	txn, err := repo.db.NewTxn()
	if err != nil {
		return 0, err
	}
	defer txn.Rollback()
	bt, err := txn.Get(followersCountKey)
	if local_store.IsNotFoundError(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	count := binary.BigEndian.Uint64(bt)
	return count, txn.Commit()
}

func (repo *FollowRepo) GetFollowingsCount(userId string) (uint64, error) {
	if userId == "" {
		return 0, local_store.DBError("followings count: empty userID")
	}
	followingsCountKey := local_store.NewPrefixBuilder(FollowRepoName).
		AddSubPrefix(followingCountSubName).
		AddRootID(userId).
		Build()
	txn, err := repo.db.NewTxn()
	if err != nil {
		return 0, err
	}
	defer txn.Rollback()
	bt, err := txn.Get(followingsCountKey)
	if local_store.IsNotFoundError(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	count := binary.BigEndian.Uint64(bt)
	return count, txn.Commit()
}

func (repo *FollowRepo) GetFollowers(userId string, limit *uint64, cursor *string) ([]string, string, error) {
	followingPrefix := local_store.NewPrefixBuilder(FollowRepoName).
		AddSubPrefix(followingSubName).
		AddRootID(userId).
		Build()

	txn, err := repo.db.NewTxn()
	if err != nil {
		return nil, "", err
	}
	defer txn.Rollback()

	keys, cur, err := txn.ListKeys(followingPrefix, limit, cursor)
	if err != nil {
		return nil, "", err
	}

	if err := txn.Commit(); err != nil {
		return nil, "", err
	}

	followers := make([]string, 0, len(keys))
	for _, key := range keys {
		splitted := strings.Split(key, local_store.Delimeter)
		if len(splitted) < 2 {
			continue
		}
		// taking a last part of a key
		followers = append(followers, splitted[len(splitted)-1])
	}

	return followers, cur, nil
}

// GetFollowings following - one who is followed (has his/her posts monitored by another user)
func (repo *FollowRepo) GetFollowings(userId string, limit *uint64, cursor *string) ([]string, string, error) {
	followerPrefix := local_store.NewPrefixBuilder(FollowRepoName).
		AddSubPrefix(followerSubName).
		AddRootID(userId).
		Build()

	txn, err := repo.db.NewTxn()
	if err != nil {
		return nil, "", err
	}
	defer txn.Rollback()

	keys, cur, err := txn.ListKeys(followerPrefix, limit, cursor)
	if err != nil {
		return nil, "", err
	}

	if err := txn.Commit(); err != nil {
		return nil, "", err
	}

	followings := make([]string, 0, len(keys))
	for _, key := range keys {
		splitted := strings.Split(key, local_store.Delimeter)
		if len(splitted) < 2 {
			continue
		}
		// taking a last part of a key
		followings = append(followings, splitted[len(splitted)-1])
	}

	return followings, cur, nil
}

// AddFollowRequest records a pending follow request from followerId
// against targetUserId (locked-user flow). On approval the entry
// should be removed via RemoveFollowRequest and re-recorded via Follow;
// on reject it's just removed.
func (repo *FollowRepo) AddFollowRequest(targetUserId, followerId string) error {
	if targetUserId == "" {
		return local_store.DBError("empty target user id")
	}
	if followerId == "" {
		return local_store.DBError("empty follower id")
	}
	key := local_store.NewPrefixBuilder(FollowRepoName).
		AddSubPrefix(followRequestSubName).
		AddRootID(targetUserId).
		AddParentId(followerId).
		Build()
	txn, err := repo.db.NewTxn()
	if err != nil {
		return err
	}
	defer txn.Rollback()
	if err := txn.Set(key, []byte(followerId)); err != nil {
		return err
	}
	return txn.Commit()
}

// RemoveFollowRequest deletes a pending follow request (idempotent).
func (repo *FollowRepo) RemoveFollowRequest(targetUserId, followerId string) error {
	if targetUserId == "" {
		return local_store.DBError("empty target user id")
	}
	if followerId == "" {
		return local_store.DBError("empty follower id")
	}
	key := local_store.NewPrefixBuilder(FollowRepoName).
		AddSubPrefix(followRequestSubName).
		AddRootID(targetUserId).
		AddParentId(followerId).
		Build()
	txn, err := repo.db.NewTxn()
	if err != nil {
		return err
	}
	defer txn.Rollback()
	if err := txn.Delete(key); err != nil && !local_store.IsNotFoundError(err) {
		return err
	}
	return txn.Commit()
}

// HasFollowRequest reports whether followerId has an outstanding pending
// follow request against targetUserId.
func (repo *FollowRepo) HasFollowRequest(targetUserId, followerId string) (bool, error) {
	if targetUserId == "" || followerId == "" {
		return false, nil
	}
	key := local_store.NewPrefixBuilder(FollowRepoName).
		AddSubPrefix(followRequestSubName).
		AddRootID(targetUserId).
		AddParentId(followerId).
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

// ListFollowRequests returns the follower ids waiting for approval on the
// given target user, oldest-first.
func (repo *FollowRepo) ListFollowRequests(targetUserId string, limit *uint64, cursor *string) ([]string, string, error) {
	if targetUserId == "" {
		return nil, "", local_store.DBError("empty target user id")
	}
	prefix := local_store.NewPrefixBuilder(FollowRepoName).
		AddSubPrefix(followRequestSubName).
		AddRootID(targetUserId).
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
	if err := txn.Commit(); err != nil {
		return nil, "", err
	}
	ids := make([]string, 0, len(items))
	for _, item := range items {
		ids = append(ids, string(item.Value))
	}
	return ids, cur, nil
}

func (repo *FollowRepo) SetAuthorFollowers(userId string, cursor *string, page []byte) error {
	if userId == "" {
		return local_store.DBError("author followers: empty user id")
	}
	return repo.db.SetWithTTL(authorFollowsKey(authorFollowersName, userId, cursor), page, authorFollowsTTL)
}

func (repo *FollowRepo) GetAuthorFollowers(userId string, cursor *string) ([]byte, error) {
	if userId == "" {
		return nil, local_store.DBError("author followers: empty user id")
	}
	return repo.db.Get(authorFollowsKey(authorFollowersName, userId, cursor))
}

func (repo *FollowRepo) SetAuthorFollowings(userId string, cursor *string, page []byte) error {
	if userId == "" {
		return local_store.DBError("author followings: empty user id")
	}
	return repo.db.SetWithTTL(authorFollowsKey(authorFollowingsName, userId, cursor), page, authorFollowsTTL)
}

func (repo *FollowRepo) GetAuthorFollowings(userId string, cursor *string) ([]byte, error) {
	if userId == "" {
		return nil, local_store.DBError("author followings: empty user id")
	}
	return repo.db.Get(authorFollowsKey(authorFollowingsName, userId, cursor))
}

func authorFollowsKey(subName, userId string, cursor *string) local_store.DatabaseKey {
	key := local_store.NewPrefixBuilder(FollowRepoName).
		AddSubPrefix(subName).
		AddRootID(userId)
	if cursor == nil || *cursor == "" {
		return key.Build()
	}
	return key.AddParentId(*cursor).Build()
}
