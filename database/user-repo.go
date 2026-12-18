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
	"fmt"
	"github.com/Warp-net/warpnet/core/bridge"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/oklog/ulid/v2"
	"maps"
	"math"
	"strings"
	"time"

	"github.com/Warp-net/warpnet/domain"
	log "github.com/sirupsen/logrus"

	"github.com/Warp-net/warpnet/database/local-store"
	"github.com/Warp-net/warpnet/json"
)

var networkNamespaces = map[string]string{
	warpnet.WarpnetName:    warpnetNamespace,
	bridge.MastodonNetwork: mastodonNamespace,
	bridge.ThreadsNetwork:  threadsNamespace,
	bridge.NostrNetwork:    nostrNamespace,
}

var (
	ErrUserNotFound      = local_store.DBError("user not found")
	ErrUserAlreadyExists = local_store.DBError("user already exists")
	ErrUserOfAnotherNode = local_store.DBError("user is bound to another node")
	ErrConflict          = local_store.ErrConflict
)

const (
	UsersRepoName    = "/USERS"
	userSubNamespace = "USER"
	nodeSubNamespace = "NODE"

	noneNamespace     = "None"
	warpnetNamespace  = warpnet.WarpnetName + "/"
	mastodonNamespace = bridge.MastodonNetwork + "/"
	threadsNamespace  = bridge.ThreadsNetwork + "/"
	nostrNamespace    = bridge.NostrNetwork + "/"

	defaultAverageRTT int64 = 125000

	DefaultWarpnetUserNetwork = "warpnet"
)

type UserStorer interface {
	NewTxn() (local_store.WarpTransactioner, error)
	Set(key local_store.DatabaseKey, value []byte) error
	Get(key local_store.DatabaseKey) ([]byte, error)
	Delete(key local_store.DatabaseKey) error
}

// NewUserNotifier records a "new user discovered" notification for the local
// owner when a previously-unknown user is first stored.
type NewUserNotifier interface {
	Add(not domain.Notification) error
}

type UserRepo struct {
	db UserStorer

	notifier    NewUserNotifier
	ownerUserId string
}

func NewUserRepo(db UserStorer) *UserRepo {
	return &UserRepo{db: db}
}

// NewUserRepoNotifying returns a UserRepo that, on first storing a genuinely
// new (non-owner) user, records a "new user discovered" notification for the
// owner via notifier.
func NewUserRepoNotifying(db UserStorer, notifier NewUserNotifier, ownerUserId string) *UserRepo {
	return &UserRepo{db: db, notifier: notifier, ownerUserId: ownerUserId}
}

// Create adds a new user to the database
func (repo *UserRepo) Create(user domain.User) (domain.User, error) {
	return repo.CreateWithTTL(user, math.MaxInt64)
}

func (repo *UserRepo) CreateWithTTL(user domain.User, ttl time.Duration) (domain.User, error) {
	if user.Id == "" {
		return user, local_store.DBError("user id is empty")
	}
	if user.CreatedAt.IsZero() {
		user.CreatedAt = time.Now()
	}
	data, err := json.Marshal(user)
	if err != nil {
		return user, err
	}

	network := resolveNetwork(user)
	root, ok := networkNamespaces[network]
	if !ok || user.Network == "" {
		root = noneNamespace
	}
	if user.RoundTripTime == 0 {
		user.RoundTripTime = defaultAverageRTT
	}
	if user.Network == "" {
		user.Network = DefaultWarpnetUserNetwork
	}

	fixedKey := local_store.NewPrefixBuilder(UsersRepoName).
		AddSubPrefix(userSubNamespace).
		AddRootID(noneNamespace).
		AddRange(local_store.FixedRangeKey).
		AddParentId(user.Id).
		Build()

	_, err = repo.db.Get(fixedKey)
	if !local_store.IsNotFoundError(err) {
		return user, ErrUserAlreadyExists
	}

	sortableKey := local_store.NewPrefixBuilder(UsersRepoName).
		AddSubPrefix(userSubNamespace).
		AddRootID(root).
		AddRange(rttRange(user.RoundTripTime)).
		AddParentId(user.Id).
		Build()

	txn, err := repo.db.NewTxn()
	if err != nil {
		return user, err
	}
	defer txn.Rollback()

	// A short-lived record never claims its node: the node index would expire
	// with it and lose the node's lasting owner.
	if user.NodeId != "" && ttl == math.MaxInt64 {
		nodeUserKey := local_store.NewPrefixBuilder(UsersRepoName).
			AddSubPrefix(nodeSubNamespace).
			AddRootID(user.NodeId).
			Build()
		if err = txn.SetWithTTL(nodeUserKey, sortableKey.Bytes(), ttl); err != nil {
			return user, err
		}
	}

	if err = txn.SetWithTTL(fixedKey, sortableKey.Bytes(), ttl); err != nil {
		return user, err
	}
	if err = txn.SetWithTTL(sortableKey, data, ttl); err != nil {
		return user, err
	}
	if err = txn.Commit(); err != nil {
		return user, err
	}
	repo.notifyNewUser(user)
	return user, nil
}

// notifyNewUser records a "new user discovered" notification for the owner.
// No-op on a plain repo (nil notifier) or for the owner's own record.
// Best-effort: a store error is logged, not returned.
func (repo *UserRepo) notifyNewUser(user domain.User) {
	if repo.notifier == nil || user.Id == repo.ownerUserId {
		return
	}
	if bridge.IsBridged(user.Network) {
		return
	}
	name := user.Username
	if name == "" {
		name = user.Id
	}
	if err := repo.notifier.Add(domain.Notification{
		Type:        domain.NotificationNewUserType,
		Text:        name + " joined Warpnet",
		RecepientId: repo.ownerUserId,
		ActorId:     user.Id,
	}); err != nil {
		log.Warnf("user repo: notify new user: %v", err)
	}
}

func (repo *UserRepo) Update(userId string, newUser domain.User) (domain.User, error) {
	var existingUser domain.User

	fixedKey := local_store.NewPrefixBuilder(UsersRepoName).
		AddSubPrefix(userSubNamespace).
		AddRootID(noneNamespace).
		AddRange(local_store.FixedRangeKey).
		AddParentId(userId).
		Build()

	txn, err := repo.db.NewTxn()
	if err != nil {
		return existingUser, err
	}
	defer txn.Rollback()

	sortableKeyBytes, err := txn.Get(fixedKey) // GET IS HERE!
	if err != nil {
		return existingUser, err
	}

	data, err := txn.Get(local_store.DatabaseKey(sortableKeyBytes))
	if local_store.IsNotFoundError(err) {
		return existingUser, ErrUserNotFound
	}
	if err != nil {
		return existingUser, err
	}

	err = json.Unmarshal(data, &existingUser)
	if err != nil {
		return existingUser, err
	}
	oldNetwork := resolveNetwork(existingUser)
	oldRoot, ok := networkNamespaces[oldNetwork]
	if !ok || existingUser.Network == "" {
		oldRoot = noneNamespace
	}
	// A user id is not bound to a key, so any node can claim one: the node a
	// user was first bound to keeps it.
	if newUser.NodeId != "" && existingUser.NodeId != "" && newUser.NodeId != existingUser.NodeId {
		return existingUser, ErrUserOfAnotherNode
	}

	if newUser.Birthdate != "" {
		existingUser.Birthdate = newUser.Birthdate
	}
	if newUser.IsBioCleared {
		existingUser.Bio = ""
	} else if newUser.Bio != "" {
		existingUser.Bio = newUser.Bio
	}
	if newUser.AvatarKey != "" {
		existingUser.AvatarKey = newUser.AvatarKey
	}
	if newUser.Username != "" {
		existingUser.Username = newUser.Username
	}
	if newUser.BackgroundImageKey != "" {
		existingUser.BackgroundImageKey = newUser.BackgroundImageKey
	}
	if newUser.Website != nil {
		existingUser.Website = newUser.Website
	}
	if newUser.LinkedAccounts != nil {
		existingUser.LinkedAccounts = newUser.LinkedAccounts
	}
	if newUser.NodeId != "" {
		existingUser.NodeId = newUser.NodeId
	}
	if newUser.Network != "" {
		existingUser.Network = newUser.Network
	}
	if newUser.Moderation != nil {
		if existingUser.Moderation == nil {
			existingUser.Moderation = newUser.Moderation
		} else {
			existingUser.Moderation.IsModerated = newUser.Moderation.IsModerated
			existingUser.Moderation.Reason = newUser.Moderation.Reason
			existingUser.Moderation.IsOk = newUser.Moderation.IsOk
			existingUser.Moderation.TimeAt = newUser.Moderation.TimeAt

			existingUser.Moderation.Strikes += newUser.Moderation.Strikes
		}
	}

	if len(newUser.Metadata) > 0 {
		if existingUser.Metadata == nil {
			existingUser.Metadata = make(map[string]string, len(newUser.Metadata))
		}
		maps.Copy(existingUser.Metadata, newUser.Metadata)
	}
	// Counts refreshed from the user's own node (see updateOtherUser). Only a
	// non-zero value overwrites: a partial update — a profile edit carrying just
	// a username and an avatar — leaves them at zero, and copying that would
	// wipe the real numbers. A count that genuinely falls to zero therefore
	// lingers until it rises again, which is the cheaper of the two mistakes.
	if newUser.FollowersCount > 0 {
		existingUser.FollowersCount = newUser.FollowersCount
	}
	if newUser.FollowingsCount > 0 {
		existingUser.FollowingsCount = newUser.FollowingsCount
	}
	if newUser.TweetsCount > 0 {
		existingUser.TweetsCount = newUser.TweetsCount
	}
	existingUser.RoundTripTime = newUser.RoundTripTime
	existingUser.IsOffline = newUser.IsOffline
	if newUser.LastSeen != nil {
		existingUser.LastSeen = newUser.LastSeen
	}
	now := time.Now()
	existingUser.UpdatedAt = &now

	bt, err := json.Marshal(existingUser)
	if err != nil {
		return existingUser, err
	}
	network := resolveNetwork(existingUser)
	root, ok := networkNamespaces[network]
	if !ok || existingUser.Network == "" {
		root = noneNamespace
	}
	isMoved := root != oldRoot
	if isMoved {
		rtt := existingUser.RoundTripTime
		if rtt == 0 {
			rtt = defaultAverageRTT
		}
		movedKey := local_store.NewPrefixBuilder(UsersRepoName).
			AddSubPrefix(userSubNamespace).
			AddRootID(root).
			AddRange(rttRange(rtt)).
			AddParentId(userId).
			Build()
		if err = txn.Delete(local_store.DatabaseKey(sortableKeyBytes)); err != nil {
			return existingUser, err
		}
		sortableKeyBytes = movedKey.Bytes()
	}
	if err = txn.Set(fixedKey, sortableKeyBytes); err != nil {
		return existingUser, err
	}
	if err = txn.Set(local_store.DatabaseKey(sortableKeyBytes), bt); err != nil {
		return existingUser, err
	}

	if existingUser.NodeId != "" && (newUser.NodeId != "" || isMoved) {
		nodeUserKey := local_store.NewPrefixBuilder(UsersRepoName).
			AddSubPrefix(nodeSubNamespace).
			AddRootID(existingUser.NodeId).
			Build()
		if err = txn.Set(nodeUserKey, sortableKeyBytes); err != nil {
			return existingUser, err
		}
	}
	return existingUser, txn.Commit()
}

// Get retrieves a user by their ID
func (repo *UserRepo) Get(userId string) (user domain.User, err error) {
	if userId == "" {
		return user, ErrUserNotFound
	}
	fixedKey := local_store.NewPrefixBuilder(UsersRepoName).
		AddSubPrefix(userSubNamespace).
		AddRootID(noneNamespace).
		AddRange(local_store.FixedRangeKey).
		AddParentId(userId).
		Build()
	sortableKeyBytes, err := repo.db.Get(fixedKey)
	if local_store.IsNotFoundError(err) {
		return user, ErrUserNotFound
	}
	if err != nil {
		return user, err
	}

	data, err := repo.db.Get(local_store.DatabaseKey(sortableKeyBytes))
	if local_store.IsNotFoundError(err) {
		return user, ErrUserNotFound
	}
	if err != nil {
		return user, err
	}

	err = json.Unmarshal(data, &user)
	if err != nil {
		return user, err
	}

	return user, nil
}

func (repo *UserRepo) GetByNodeID(nodeID string) (user domain.User, err error) {
	if nodeID == "" {
		return user, ErrUserNotFound
	}
	nodeUserKey := local_store.NewPrefixBuilder(UsersRepoName).
		AddSubPrefix(nodeSubNamespace).
		AddRootID(nodeID).
		Build()

	sortableKeyBytes, err := repo.db.Get(nodeUserKey)
	if local_store.IsNotFoundError(err) {
		return user, ErrUserNotFound
	}
	if err != nil {
		return user, err
	}

	data, err := repo.db.Get(local_store.DatabaseKey(sortableKeyBytes))
	if local_store.IsNotFoundError(err) {
		return user, ErrUserNotFound
	}
	if err != nil {
		return user, err
	}

	err = json.Unmarshal(data, &user)
	if err != nil {
		return user, err
	}

	return user, nil
}

// Delete removes a user by their ID
func (repo *UserRepo) Delete(userId string) error {
	fixedKey := local_store.NewPrefixBuilder(UsersRepoName).
		AddSubPrefix(userSubNamespace).
		AddRootID(noneNamespace).
		AddRange(local_store.FixedRangeKey).
		AddParentId(userId).
		Build()

	txn, err := repo.db.NewTxn()
	if err != nil {
		return err
	}
	defer txn.Rollback()

	sortableKeyBytes, err := txn.Get(fixedKey)
	if local_store.IsNotFoundError(err) {
		return nil
	}
	if err != nil {
		return err
	}

	data, err := txn.Get(local_store.DatabaseKey(sortableKeyBytes))
	if err != nil {
		return err
	}

	var u domain.User
	err = json.Unmarshal(data, &u)
	if err != nil {
		return err
	}

	if err = txn.Delete(fixedKey); err != nil {
		return err
	}
	if err = txn.Delete(local_store.DatabaseKey(sortableKeyBytes)); err != nil {
		return err
	}
	if u.NodeId != "" {
		nodeUserKey := local_store.NewPrefixBuilder(UsersRepoName).
			AddSubPrefix(nodeSubNamespace).
			AddRootID(u.NodeId).
			Build()

		if err = txn.Delete(nodeUserKey); err != nil {
			return err
		}
	}
	return txn.Commit()
}

func (repo *UserRepo) List(limit *uint64, cursor *string) ([]domain.User, string, error) {
	prefix := local_store.NewPrefixBuilder(UsersRepoName).
		AddSubPrefix(userSubNamespace).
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

	users := make([]domain.User, 0, len(items))
	for _, item := range items {
		var u domain.User
		err = json.Unmarshal(item.Value, &u)
		if err != nil {
			return nil, "", err
		}
		users = append(users, u)
	}

	return users, cur, nil
}

// Search returns users whose Username, Bio, or NodeId contains the
// (lower-cased) query. This is a server-side scan-and-filter — it
// preserves the cursor for incremental pages but still touches every
// matching record in the prefix range. A true substring index belongs
// here later; the API shape is forward-compatible.
func (repo *UserRepo) Search(query string, limit *uint64, cursor *string) ([]domain.User, string, error) {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return nil, "", local_store.DBError("empty search query")
	}

	prefix := local_store.NewPrefixBuilder(UsersRepoName).
		AddSubPrefix(userSubNamespace).
		Build()

	want := uint64(20)
	if limit != nil && *limit > 0 {
		want = min(*limit, local_store.MaxPageLimit)
	}

	txn, err := repo.db.NewTxn()
	if err != nil {
		return nil, "", err
	}
	defer txn.Rollback()

	scanPage := want * 4

	hits := make([]domain.User, 0, want)
	pageCursor := ""
	if cursor != nil {
		pageCursor = *cursor
	}

	for {
		c := pageCursor
		items, next, err := txn.List(prefix, &scanPage, &c)
		if err != nil {
			return nil, "", err
		}

		for i, item := range items {
			var u domain.User
			if err := json.Unmarshal(item.Value, &u); err != nil {
				return nil, "", err
			}
			if !matchesUserQuery(u, q) {
				continue
			}
			hits = append(hits, u)
			if uint64(len(hits)) >= want {
				// Resume right after this hit: `next` skips the rest of the scanned chunk.
				if i+1 < len(items) {
					return hits, items[i+1].Key, nil
				}
				return hits, next, nil
			}
		}

		if next == local_store.EndCursor || next == "" || len(items) == 0 {
			return hits, local_store.EndCursor, nil
		}
		pageCursor = next
	}
}

func matchesUserQuery(u domain.User, q string) bool {
	if strings.Contains(strings.ToLower(u.Id), q) {
		return true
	}
	if strings.Contains(strings.ToLower(u.Username), q) {
		return true
	}
	if strings.Contains(strings.ToLower(u.Bio), q) {
		return true
	}
	if strings.Contains(strings.ToLower(u.NodeId), q) {
		return true
	}
	return false
}

// Bounds one recommendation scan, so a large bridged import cannot turn it into
// a full table scan.
const (
	maxRecommendedScan  = 5000
	recommendedScanPage = uint64(200)
)

// resolveNetwork works out which network a user is on. Rows written before the
// network tag existed carry none; a ULID id is what marks those as Warpnet.
func resolveNetwork(u domain.User) string {
	if u.Network != "" && bridge.IsBridged(u.Network) {
		return u.Network
	}
	if u.Network != "" || isULID(u.Id) {
		return warpnet.WarpnetName
	}
	return ""
}

func (repo *UserRepo) WhoToFollow(network string, limit *uint64, cursor *string) ([]domain.User, string, error) {
	want := uint64(20)
	if limit != nil && *limit > 0 {
		want = min(*limit, local_store.MaxPageLimit)
	}
	from := ""
	if cursor != nil {
		from = *cursor
	}

	users := local_store.NewPrefixBuilder(UsersRepoName).
		AddSubPrefix(userSubNamespace)
	none := users.AddRootID(noneNamespace).Build()
	roots := []local_store.DatabaseKey{none}
	own, ok := networkNamespaces[network]
	switch {
	case from == local_store.EndCursor:
		roots = nil
	case ok && !strings.HasPrefix(from, none.String()):
		ownRoot := users.AddRootID(own).Build()
		roots = []local_store.DatabaseKey{ownRoot, none}
	}

	txn, err := repo.db.NewTxn()
	if err != nil {
		return nil, "", err
	}
	defer txn.Rollback()

	found := make([]domain.User, 0, want)
	page := recommendedScanPage
	scanned := 0
	for i, root := range roots {
		if i > 0 {
			from = root.String()
		}
		for {
			if scanned >= maxRecommendedScan {
				return found, from, nil
			}
			items, next, err := txn.List(root, &page, &from)
			if err != nil {
				return nil, "", err
			}
			for _, item := range items {
				if uint64(len(found)) == want {
					return found, item.Key, nil
				}
				scanned++
				var u domain.User
				if err := json.Unmarshal(item.Value, &u); err != nil {
					return nil, "", err
				}
				if !u.IsOffline && resolveNetwork(u) == network {
					found = append(found, u)
				}
			}
			if next == local_store.EndCursor {
				break
			}
			from = next
		}
	}
	return found, local_store.EndCursor, nil
}

func (repo *UserRepo) GetBatch(userIDs ...string) (users []domain.User, err error) {
	if len(userIDs) == 0 {
		return users, nil
	}

	txn, err := repo.db.NewTxn()
	if err != nil {
		return nil, err
	}
	defer txn.Rollback()

	users = make([]domain.User, 0, len(userIDs))

	for _, userID := range userIDs {
		fixedKey := local_store.NewPrefixBuilder(UsersRepoName).
			AddSubPrefix(userSubNamespace).
			AddRootID(noneNamespace).
			AddRange(local_store.FixedRangeKey).
			AddParentId(userID).
			Build()
		sortableKey, err := txn.Get(fixedKey)
		if local_store.IsNotFoundError(err) {
			continue
		}
		if err != nil {
			return nil, err
		}

		data, err := txn.Get(local_store.DatabaseKey(sortableKey))
		if local_store.IsNotFoundError(err) {
			continue
		}
		if err != nil {
			return nil, err
		}

		var u domain.User
		err = json.Unmarshal(data, &u)
		if err != nil {
			log.Errorln("cannot unmarshal batch user data:", string(data))
			return nil, err
		}
		users = append(users, u)
	}

	return users, txn.Commit()
}

// rttRange zero-pads the RTT so the range sorts numerically: unpadded,
// "45000" sorted after "125000".
func rttRange(rtt int64) local_store.RangePrefix {
	return local_store.RangePrefix(fmt.Sprintf("%019d", rtt))
}

const pruneScanPage = uint64(500)

// PruneNodeUsers deletes every user bound to nodeId whose id keep rejects and
// returns how many it deleted. The node index is left alone unless it points
// at a deleted row.
func (repo *UserRepo) PruneNodeUsers(nodeId string, keep func(userId string) bool) (int, error) {
	if nodeId == "" {
		return 0, ErrUserNotFound
	}
	prefix := local_store.NewPrefixBuilder(UsersRepoName).
		AddSubPrefix(userSubNamespace).
		Build()

	var (
		victims = map[string]string{} // user id -> row key
		cursor  string
		page    = pruneScanPage
	)
	for cursor != local_store.EndCursor {
		txn, err := repo.db.NewTxn()
		if err != nil {
			return 0, err
		}
		items, next, err := txn.List(prefix, &page, &cursor)
		txn.Rollback()
		if err != nil {
			return 0, err
		}
		for _, item := range items {
			var u domain.User
			if err := json.Unmarshal(item.Value, &u); err != nil {
				continue
			}
			if u.NodeId == nodeId && !keep(u.Id) {
				victims[u.Id] = item.Key
			}
		}
		if next == "" || len(items) == 0 {
			break
		}
		cursor = next
	}

	nodeUserKey := local_store.NewPrefixBuilder(UsersRepoName).
		AddSubPrefix(nodeSubNamespace).
		AddRootID(nodeId).
		Build()
	deleted := 0
	for userId, rowKey := range victims {
		if err := repo.deleteRow(userId, rowKey, nodeUserKey); err != nil {
			return deleted, err
		}
		deleted++
	}
	return deleted, nil
}

func (repo *UserRepo) deleteRow(userId, rowKey string, nodeUserKey local_store.DatabaseKey) error {
	fixedKey := local_store.NewPrefixBuilder(UsersRepoName).
		AddSubPrefix(userSubNamespace).
		AddRootID(noneNamespace).
		AddRange(local_store.FixedRangeKey).
		AddParentId(userId).
		Build()

	txn, err := repo.db.NewTxn()
	if err != nil {
		return err
	}
	defer txn.Rollback()

	if pointed, err := txn.Get(fixedKey); err == nil && string(pointed) == rowKey {
		if err = txn.Delete(fixedKey); err != nil {
			return err
		}
	}
	if err = txn.Delete(local_store.DatabaseKey(rowKey)); err != nil {
		return err
	}
	if pointed, err := txn.Get(nodeUserKey); err == nil && string(pointed) == rowKey {
		if err = txn.Delete(nodeUserKey); err != nil {
			return err
		}
	}
	return txn.Commit()
}

func isULID(id string) bool {
	_, err := ulid.ParseStrict(id)
	return err == nil
}
