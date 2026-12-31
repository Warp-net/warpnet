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

package database

import (
	"errors"
	"slices"
	"time"

	"github.com/Warp-net/warpnet/database/local-store"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/json"
)

const (
	maxAuthorUpdates = 50
	updatesTTL       = 30 * 24 * time.Hour
)

var errNoUpdates = local_store.DBError("no voice updates")

func voiceUpdatesPrefix() local_store.DatabaseKey {
	return local_store.NewPrefixBuilder(VoiceRepoName).
		AddRootID(updatesSubNamespace).Build() + local_store.Delimeter
}

func (repo *VoiceRepo) AddUpdates(authorId string, voices []domain.Voice) error {
	if authorId == "" {
		return local_store.DBError("empty user id")
	}
	key := voiceUpdatesPrefix() + local_store.DatabaseKey(authorId)
	return repo.update(func(txn local_store.WarpTransactioner) error {
		var known []domain.Voice
		if err := getJSON(txn, key, &known, errNoUpdates); err != nil && !errors.Is(err, errNoUpdates) {
			return err
		}
		known = slices.DeleteFunc(known, func(old domain.Voice) bool {
			return slices.ContainsFunc(voices, func(voice domain.Voice) bool { return voice.Id == old.Id })
		})
		fresh := append(slices.Clone(voices), known...)
		bt, err := json.Marshal(fresh[:min(len(fresh), maxAuthorUpdates)])
		if err != nil {
			return err
		}
		return txn.SetWithTTL(key, bt, updatesTTL)
	})
}

func (repo *VoiceRepo) ListUpdates(isWanted func(authorId string) bool, limit *uint64, cursor *string) (voices []domain.Voice, total int, next string, err error) {
	txn, err := repo.db.NewReadTxn()
	if err != nil {
		return nil, 0, "", err
	}
	defer txn.Rollback()

	prefix := voiceUpdatesPrefix()
	authorIds, err := listIds(txn, prefix)
	if err != nil {
		return nil, 0, "", err
	}
	all := []domain.Voice{}
	for _, authorId := range authorIds {
		if !isWanted(authorId) {
			continue
		}
		var added []domain.Voice
		err := getJSON(txn, prefix+local_store.DatabaseKey(authorId), &added, errNoUpdates)
		if err != nil && !errors.Is(err, errNoUpdates) {
			return nil, 0, "", err
		}
		all = append(all, added...)
	}
	slices.SortStableFunc(all, func(a, b domain.Voice) int { return b.CreatedAt.Compare(a.CreatedAt) })
	from, to, next, err := pageBounds(len(all), limit, cursor)
	if err != nil {
		return nil, 0, "", err
	}
	return all[from:to], len(all), next, nil
}
