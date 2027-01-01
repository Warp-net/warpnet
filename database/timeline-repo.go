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
	"sort"
	"time"

	"github.com/Warp-net/warpnet/domain"

	"github.com/Warp-net/warpnet/database/local-store"
	"github.com/Warp-net/warpnet/json"
)

const TimelineRepoName = "/TIMELINE"

type TimelineStorer interface {
	Set(key local_store.DatabaseKey, value []byte) error
	NewTxn() (local_store.WarpTransactioner, error)
	Delete(key local_store.DatabaseKey) error
}

type TimelineRepo struct {
	db TimelineStorer
}

func NewTimelineRepo(db TimelineStorer) *TimelineRepo {
	return &TimelineRepo{db: db}
}

func (repo *TimelineRepo) AddTweetToTimeline(userId string, tweet domain.Tweet) error {
	if userId == "" {
		return local_store.DBError("userID cannot be blank")
	}
	if tweet.Id == "" {
		return local_store.DBError("tweet id should not be empty")
	}
	if tweet.CreatedAt.IsZero() {
		tweet.CreatedAt = time.Now()
	}

	fixedKey := local_store.NewPrefixBuilder(TimelineRepoName).
		AddRootID(userId).
		AddRange(local_store.FixedRangeKey).
		AddParentId(tweet.Id).
		Build()

	sortableKey := local_store.NewPrefixBuilder(TimelineRepoName).
		AddRootID(userId).
		AddReversedTimestamp(tweet.CreatedAt).
		AddParentId(tweet.Id).
		Build()

	data, err := json.Marshal(tweet)
	if err != nil {
		return fmt.Errorf("timeline marshal: %w", err)
	}

	txn, err := repo.db.NewTxn()
	if err != nil {
		return fmt.Errorf("creating transaction: %w", err)
	}
	defer txn.Rollback()

	// A tweet added again, such as a retweet, has a new time and so a new
	// sortable key: without deleting the old row the feed shows the tweet twice.
	oldSortableKey, err := txn.Get(fixedKey)
	if err != nil && !local_store.IsNotFoundError(err) {
		return fmt.Errorf("getting old timeline sortable key: %w", err)
	}
	if err == nil {
		if err := txn.Delete(local_store.DatabaseKey(oldSortableKey)); err != nil {
			return fmt.Errorf("deleting old timeline data: %w", err)
		}
	}

	if err := txn.Set(fixedKey, sortableKey.Bytes()); err != nil {
		return fmt.Errorf("adding timeline sortable key: %w", err)
	}
	if err := txn.Set(sortableKey, data); err != nil {
		return fmt.Errorf("adding timeline data: %w", err)
	}
	return txn.Commit()
}

func (repo *TimelineRepo) DeleteTweetFromTimeline(userID, tweetID string) error {
	if userID == "" {
		return local_store.DBError("user ID cannot be blank")
	}

	fixedKey := local_store.NewPrefixBuilder(TimelineRepoName).
		AddRootID(userID).
		AddRange(local_store.FixedRangeKey).
		AddParentId(tweetID).
		Build()

	txn, err := repo.db.NewTxn()
	if err != nil {
		return fmt.Errorf("creating transaction: %w", err)
	}
	defer txn.Rollback()

	sortableKeyBytes, err := txn.Get(fixedKey)
	if local_store.IsNotFoundError(err) {
		return nil
	}
	if err != nil {
		return err
	}

	if err := txn.Delete(fixedKey); err != nil {
		return err
	}
	if err := txn.Delete(local_store.DatabaseKey(sortableKeyBytes)); err != nil {
		return err
	}
	return txn.Commit()
}

// SetModeration marks a tweet of the timeline as hidden by moderators and leaves it
// in its place. A tweet that is not in the timeline is skipped.
func (repo *TimelineRepo) SetModeration(userId, tweetId string, moderation domain.TweetModeration) error {
	if userId == "" {
		return local_store.DBError("user ID cannot be blank")
	}

	fixedKey := local_store.NewPrefixBuilder(TimelineRepoName).
		AddRootID(userId).
		AddRange(local_store.FixedRangeKey).
		AddParentId(tweetId).
		Build()

	txn, err := repo.db.NewTxn()
	if err != nil {
		return fmt.Errorf("creating transaction: %w", err)
	}
	defer txn.Rollback()

	sortableKey, err := txn.Get(fixedKey)
	if local_store.IsNotFoundError(err) {
		return nil
	}
	if err != nil {
		return err
	}
	data, err := txn.Get(local_store.DatabaseKey(sortableKey))
	if err != nil {
		return err
	}

	var tweet domain.Tweet
	if err := json.Unmarshal(data, &tweet); err != nil {
		return fmt.Errorf("timeline unmarshal: %w", err)
	}
	tweet.Moderation = &moderation
	data, err = json.Marshal(tweet)
	if err != nil {
		return fmt.Errorf("timeline marshal: %w", err)
	}
	if err := txn.Set(local_store.DatabaseKey(sortableKey), data); err != nil {
		return fmt.Errorf("setting timeline data: %w", err)
	}
	return txn.Commit()
}

func (repo *TimelineRepo) Exists(userID, tweetID string) (bool, error) {
	if userID == "" {
		return false, local_store.DBError("user ID cannot be blank")
	}

	fixedKey := local_store.NewPrefixBuilder(TimelineRepoName).
		AddRootID(userID).
		AddRange(local_store.FixedRangeKey).
		AddParentId(tweetID).
		Build()

	txn, err := repo.db.NewTxn()
	if err != nil {
		return false, fmt.Errorf("creating transaction: %w", err)
	}
	defer txn.Rollback()

	_, err = txn.Get(fixedKey)
	if local_store.IsNotFoundError(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, txn.Commit()
}

// GetTimeline retrieves a user's timeline sorted from newest to oldest
func (repo *TimelineRepo) GetTimeline(userId string, limit *uint64, cursor *string) ([]domain.Tweet, string, error) {
	if userId == "" {
		return nil, "", local_store.DBError("user ID cannot be blank")
	}

	prefix := local_store.NewPrefixBuilder(TimelineRepoName).AddRootID(userId).Build()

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

	tweets := make([]domain.Tweet, 0, len(items))
	for _, item := range items {
		var t domain.Tweet
		err = json.Unmarshal(item.Value, &t)
		if err != nil {
			return nil, "", err
		}
		tweets = append(tweets, t)
	}
	sort.SliceStable(tweets, func(i, j int) bool {
		return tweets[i].CreatedAt.After(tweets[j].CreatedAt)
	})

	return tweets, cur, nil
}
