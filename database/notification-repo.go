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
	"time"

	"github.com/Warp-net/warpnet/database/local-store"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/json"
	"github.com/oklog/ulid/v2"
)

const (
	NotificationsRepoName = "/NOTIFICATIONS"
)

var ErrNotificationsNotFound = local_store.DBError("notifications not found")

type NotificationsStorer interface {
	NewTxn() (local_store.WarpTransactioner, error)
	NewReadTxn() (local_store.WarpTransactioner, error)
}

type NotificationsRepo struct {
	db NotificationsStorer
}

func NewNotificationsRepo(db NotificationsStorer) *NotificationsRepo {
	return &NotificationsRepo{db: db}
}

func (repo *NotificationsRepo) Add(not domain.Notification) error {
	if not.RecepientId == "" {
		return local_store.DBError("missing user id")
	}

	if not.Id == "" {
		not.Id = ulid.Make().String()
	}
	if not.CreatedAt.IsZero() {
		not.CreatedAt = time.Now()
	}

	notKey := local_store.NewPrefixBuilder(NotificationsRepoName).
		AddRootID(not.RecepientId).
		AddReversedTimestamp(not.CreatedAt).
		AddParentId(not.Type.String()).
		AddId(not.Id).
		Build()

	bt, err := json.Marshal(not)
	if err != nil {
		return err
	}

	txn, err := repo.db.NewTxn()
	if err != nil {
		return err
	}
	defer txn.Rollback()

	if err = txn.SetWithTTL(notKey, bt, time.Hour*24); err != nil {
		return err
	}
	return txn.Commit()
}

// MarkRead flips Notification.IsRead to true for the given notification.
// Notification keys are timestamp-indexed within a per-user prefix, so a
// scan is unavoidable to locate the row from (userId, notificationId).
//
// The scan and the write live in *separate* transactions on purpose.
// Badger's SSI tracks every key the txn reads; doing the prefix scan
// inside the same RW txn that later writes one key would add the entire
// page (~100 sibling notifications) to the read set, and a concurrent
// MarkRead on any of those siblings would commit-conflict the second
// writer. Splitting the work means the write txn's read+write sets are
// both just {targetKey}, so two MarkRead calls on different notifications
// no longer collide. Two MarkRead calls on the *same* notification can
// still race, but IsRead is monotonic, so the loser's view-after-commit
// matches the winner's regardless.
func (repo *NotificationsRepo) MarkRead(userId, notificationId string) error {
	if userId == "" {
		return local_store.DBError("missing user id")
	}
	if notificationId == "" {
		return local_store.DBError("missing notification id")
	}

	key, err := repo.findNotificationKey(userId, notificationId)
	if err != nil {
		return err
	}
	return repo.markKeyRead(key)
}

// MarkAllRead flips IsRead to true for every unread notification the user
// has. Unread keys are collected in a read-only txn (no conflict tracking),
// then each is flipped with the same targeted-write pattern MarkRead uses —
// one small txn per key — so concurrent single MarkRead calls can't
// commit-conflict a whole page. IsRead is monotonic, so racing writers
// converge on the same state. Rows expired by TTL between the scan and the
// write are skipped.
func (repo *NotificationsRepo) MarkAllRead(userId string) error {
	if userId == "" {
		return local_store.DBError("missing user id")
	}

	keys, err := repo.findUnreadKeys(userId)
	if err != nil {
		return err
	}
	for _, key := range keys {
		if err := repo.markKeyRead(key); err != nil {
			if local_store.IsNotFoundError(err) {
				continue
			}
			return err
		}
	}
	return nil
}

// markKeyRead sets IsRead on the row at key in a txn whose read and write
// sets are both just {key}, keeping it disjoint from concurrent writers on
// other keys (see MarkRead).
func (repo *NotificationsRepo) markKeyRead(key local_store.DatabaseKey) error {
	txn, err := repo.db.NewTxn()
	if err != nil {
		return err
	}
	defer txn.Rollback()

	raw, err := txn.Get(key)
	if err != nil {
		return err
	}
	var not domain.Notification
	if err := json.Unmarshal(raw, &not); err != nil {
		return err
	}
	if not.IsRead {
		return nil
	}
	not.IsRead = true
	bt, err := json.Marshal(not)
	if err != nil {
		return err
	}
	if err := txn.SetWithTTL(key, bt, time.Hour*24); err != nil {
		return err
	}
	return txn.Commit()
}

// findUnreadKeys walks the user's prefix in a read-only txn and returns the
// storage keys of every unread notification.
func (repo *NotificationsRepo) findUnreadKeys(userId string) ([]local_store.DatabaseKey, error) {
	prefix := local_store.NewPrefixBuilder(NotificationsRepoName).
		AddRootID(userId).
		Build()

	txn, err := repo.db.NewReadTxn()
	if err != nil {
		return nil, err
	}
	defer txn.Rollback()

	var (
		keys   []local_store.DatabaseKey
		cursor string
		page   = unreadCountPageSize
	)
	for {
		items, next, lerr := txn.List(prefix, &page, &cursor)
		if lerr != nil {
			return nil, lerr
		}
		for _, item := range items {
			var not domain.Notification
			if uerr := json.Unmarshal(item.Value, &not); uerr != nil {
				return nil, uerr
			}
			if !not.IsRead {
				keys = append(keys, local_store.DatabaseKey(item.Key))
			}
		}
		if next == "" || next == local_store.EndCursor || next == cursor || len(items) == 0 {
			break
		}
		cursor = next
	}
	return keys, nil
}

// findNotificationKey scans the per-user prefix in a discardable txn and
// returns the storage key of the row with the matching notification id.
// Discarding the txn (Rollback) drops every key from Badger's conflict
// table for this caller, so the subsequent write txn starts clean.
func (repo *NotificationsRepo) findNotificationKey(userId, notificationId string) (local_store.DatabaseKey, error) {
	prefix := local_store.NewPrefixBuilder(NotificationsRepoName).
		AddRootID(userId).
		Build()

	txn, err := repo.db.NewTxn()
	if err != nil {
		return "", err
	}
	defer txn.Rollback()

	var (
		cursor string
		limit  uint64 = 100
	)
	for {
		items, cur, err := txn.List(prefix, &limit, &cursor)
		if err != nil {
			return "", err
		}
		for _, item := range items {
			var not domain.Notification
			if err := json.Unmarshal(item.Value, &not); err != nil {
				return "", err
			}
			if not.Id == notificationId {
				return local_store.DatabaseKey(item.Key), nil
			}
		}
		if cur == "" || cur == local_store.EndCursor || uint64(len(items)) < limit {
			break
		}
		cursor = cur
	}
	return "", ErrNotificationsNotFound
}

func (repo *NotificationsRepo) Get(userId, notificationId string) (domain.Notification, error) {
	if userId == "" {
		return domain.Notification{}, local_store.DBError("missing user id")
	}
	if notificationId == "" {
		return domain.Notification{}, local_store.DBError("missing notification id")
	}

	prefix := local_store.NewPrefixBuilder(NotificationsRepoName).
		AddRootID(userId).
		Build()

	txn, err := repo.db.NewTxn()
	if err != nil {
		return domain.Notification{}, err
	}
	defer txn.Rollback()

	var (
		cursor string
		limit  uint64 = 100
	)
	for {
		items, cur, err := txn.List(prefix, &limit, &cursor)
		if err != nil {
			return domain.Notification{}, err
		}
		for _, item := range items {
			var not domain.Notification
			if err := json.Unmarshal(item.Value, &not); err != nil {
				return domain.Notification{}, err
			}
			if not.Id == notificationId {
				if err := txn.Commit(); err != nil {
					return domain.Notification{}, err
				}
				return not, nil
			}
		}
		if cur == "" || cur == local_store.EndCursor || uint64(len(items)) < limit {
			break
		}
		cursor = cur
	}

	if err := txn.Commit(); err != nil {
		return domain.Notification{}, err
	}
	return domain.Notification{}, ErrNotificationsNotFound
}

func (repo *NotificationsRepo) List(userId string, limit *uint64, cursor *string) ([]domain.Notification, string, error) {
	if userId == "" {
		return nil, "", local_store.DBError("missing user id")
	}
	prefix := local_store.NewPrefixBuilder(NotificationsRepoName).
		AddRootID(userId).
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

	nots := make([]domain.Notification, 0, len(items))
	for _, item := range items {
		var not domain.Notification
		err = json.Unmarshal(item.Value, &not)
		if err != nil {
			return nil, "", err
		}
		nots = append(nots, not)
	}

	return nots, cur, nil
}

func (repo *NotificationsRepo) ReverseList(userId string, cursor *string, limit *uint64) ([]domain.Notification, string, error) {
	if userId == "" {
		return nil, "", local_store.DBError("missing user id")
	}
	prefix := local_store.NewPrefixBuilder(NotificationsRepoName).
		AddRootID(userId).
		Build()

	txn, err := repo.db.NewReadTxn()
	if err != nil {
		return nil, "", err
	}
	defer txn.Rollback()

	var items []local_store.ListItem
	if cursor == nil || *cursor == "" {
		items, _, err = txn.List(prefix, limit, nil)
	} else {
		items, _, err = txn.ReverseList(prefix, limit, cursor)
		if err == nil && len(items) > 0 && items[0].Key == *cursor {
			items = items[1:]
		}
	}
	if err != nil {
		return nil, "", err
	}

	newCursor := ""
	if cursor != nil {
		newCursor = *cursor
	}
	nots := make([]domain.Notification, 0, len(items))
	for _, item := range items {
		var not domain.Notification
		if uerr := json.Unmarshal(item.Value, &not); uerr != nil {
			return nil, "", uerr
		}
		nots = append(nots, not)
		if newCursor == "" || item.Key < newCursor {
			newCursor = item.Key
		}
	}
	return nots, newCursor, nil
}

// unreadCountPageSize is the per-iteration batch UnreadCount uses to
// walk a user's notifications. Exposed as a package var so tests can
// shrink it to force multiple iterations without having to seed
// hundreds of rows.
var unreadCountPageSize uint64 = 200

// UnreadCount scans every notification under the user's prefix and
// returns the number with IsRead == false. List paginates, so the
// caller can't count "unread across all pages" without doing the full
// scan itself; this method centralises that walk so handlers don't
// derive the unread count from one page (which gave a flickering
// "20 unread" badge that mirrored whatever happened to be on page 1).
// The unread messages come along: they badge the chats, not the bell.
//
// O(N) over the user's stored notifications. The repo's 24 h TTL on
// every Add() bounds N, so a scan per call is acceptable for now; if
// volume grows we'll move to a maintained counter mirrored on Add /
// MarkRead.
func (repo *NotificationsRepo) UnreadCount(userId string) (count uint64, messages []domain.Notification, err error) {
	if userId == "" {
		return 0, nil, local_store.DBError("missing user id")
	}
	prefix := local_store.NewPrefixBuilder(NotificationsRepoName).
		AddRootID(userId).
		Build()

	// Read-only txn: this is a pure scan with no writes, so Badger's
	// read-conflict tracking is pointless overhead — it grows O(N)
	// with the number of keys touched. NewReadTxn opens
	// badger.NewTransaction(false), which skips that tracking.
	txn, err := repo.db.NewReadTxn()
	if err != nil {
		return 0, nil, err
	}
	defer txn.Rollback()

	var (
		cursor string
		page   = unreadCountPageSize
	)
	for {
		items, next, lerr := txn.List(prefix, &page, &cursor)
		if lerr != nil {
			return 0, nil, lerr
		}
		for _, item := range items {
			var not domain.Notification
			if uerr := json.Unmarshal(item.Value, &not); uerr != nil {
				return 0, nil, uerr
			}
			if !not.IsRead {
				count++
				if not.Type == domain.NotificationMessageType {
					messages = append(messages, not)
				}
			}
		}
		if next == "" || next == local_store.EndCursor || next == cursor || len(items) == 0 {
			break
		}
		cursor = next
	}

	// No Commit: this is a read-only txn, the deferred Rollback
	// (Discard under the hood) is the correct close.
	return count, messages, nil
}
