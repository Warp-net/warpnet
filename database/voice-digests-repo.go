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
	"errors"
	"slices"
	"time"

	"github.com/Warp-net/warpnet/database/local-store"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/json"
)

func voiceDigestsPrefix() local_store.DatabaseKey {
	return local_store.NewPrefixBuilder(VoiceRepoName).
		AddRootID(digestsSubNamespace).Build() + local_store.Delimeter
}

func (repo *VoiceRepo) SetDigest(nodeId string, digest []byte, ttl time.Duration) error {
	if nodeId == "" {
		return local_store.DBError("empty node id")
	}
	return repo.update(func(txn local_store.WarpTransactioner) error {
		return txn.SetWithTTL(voiceDigestsPrefix()+local_store.DatabaseKey(nodeId), digest, ttl)
	})
}

func (repo *VoiceRepo) DeleteDigest(nodeId string) error {
	return repo.update(func(txn local_store.WarpTransactioner) error {
		return txn.Delete(voiceDigestsPrefix() + local_store.DatabaseKey(nodeId))
	})
}

func (repo *VoiceRepo) ListDigests(after string, isWanted func(nodeId string) bool, maxSize int) (digests [][]byte, next string, err error) {
	txn, err := repo.db.NewReadTxn()
	if err != nil {
		return nil, "", err
	}
	defer txn.Rollback()

	nodeIds, err := listIds(txn, voiceDigestsPrefix())
	if err != nil {
		return nil, "", err
	}
	slices.Sort(nodeIds)
	size := 0
	for _, nodeId := range nodeIds {
		if nodeId <= after || (isWanted != nil && !isWanted(nodeId)) {
			continue
		}
		if size >= maxSize {
			return digests, after, nil
		}
		digest, err := txn.Get(voiceDigestsPrefix() + local_store.DatabaseKey(nodeId))
		if err != nil && !local_store.IsNotFoundError(err) {
			return nil, "", err
		}
		if err == nil {
			digests = append(digests, digest)
			size += len(digest)
		}
		after = nodeId
	}
	return digests, local_store.EndCursor, nil
}

func (repo *VoiceRepo) ListKnownVoices() (voices []domain.Voice, err error) {
	txn, err := repo.db.NewReadTxn()
	if err != nil {
		return nil, err
	}
	defer txn.Rollback()

	known := map[string]bool{}
	add := func(voice domain.Voice) {
		if key := voice.UserId + voice.Id; !known[key] {
			known[key] = true
			voices = append(voices, voice)
		}
	}

	limit, cursor := local_store.MaxPageLimit, ""
	for cursor != local_store.EndCursor {
		items, next, err := txn.List(allVoicesPrefix(), &limit, &cursor)
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			var voice domain.Voice
			if err := json.Unmarshal(item.Value, &voice); err != nil {
				return nil, err
			}
			add(voice)
		}
		cursor = next
	}

	authorIds, err := listIds(txn, voiceUpdatesPrefix())
	if err != nil {
		return nil, err
	}
	for _, authorId := range authorIds {
		var added []domain.Voice
		err := getJSON(txn, voiceUpdatesPrefix()+local_store.DatabaseKey(authorId), &added, errNoUpdates)
		if err != nil && !errors.Is(err, errNoUpdates) {
			return nil, err
		}
		for _, voice := range added {
			add(voice)
		}
	}
	return voices, nil
}
