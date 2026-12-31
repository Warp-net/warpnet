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
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Warp-net/warpnet/database/local-store"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/json"
)

const (
	VoiceRepoName = "/VOICES"

	voiceSubNamespace      = "CARDS"
	voiceOrderSubNamespace = "ORDER"
	voiceAudioSubNamespace = "AUDIO"
	voiceSoundSubNamespace = "SOUND"
	voiceUsageSubNamespace = "USAGE"
	voiceOwnerSubNamespace = "OWNERS"
	updatesSubNamespace    = "UPDATES"
	digestsSubNamespace    = "DIGESTS"

	allVoices     = "all"
	copyingVoices = "copying"

	foreignVoicesTTL = 7 * 24 * time.Hour

	defaultVoicesPage = 50
	maxVoicesPage     = 100
)

var (
	ErrVoiceNotFound = local_store.DBError("voice not found")
	ErrAudioNotFound = local_store.DBError("voice audio not found")
	ErrAlbumNotFound = local_store.DBError("album not found")

	errOrderNotFound = local_store.DBError("voice order not found")
)

type VoiceStorer interface {
	NewTxn() (local_store.WarpTransactioner, error)
	NewReadTxn() (local_store.WarpTransactioner, error)
	Get(key local_store.DatabaseKey) ([]byte, error)
}

type VoiceRepo struct {
	db VoiceStorer
	mx sync.Mutex
}

func NewVoiceRepo(db VoiceStorer) *VoiceRepo {
	return &VoiceRepo{db: db}
}

func voiceKey(userId, voiceId string) local_store.DatabaseKey {
	return local_store.NewPrefixBuilder(VoiceRepoName).
		AddRootID(voiceSubNamespace).AddParentId(userId).AddId(voiceId).Build()
}

func allVoicesPrefix() local_store.DatabaseKey {
	return local_store.NewPrefixBuilder(VoiceRepoName).
		AddRootID(voiceSubNamespace).Build() + local_store.Delimeter
}

func voiceOrderKey(userId, listId string) local_store.DatabaseKey {
	return local_store.NewPrefixBuilder(VoiceRepoName).
		AddRootID(voiceOrderSubNamespace).AddParentId(userId).AddId(listId).Build()
}

func voiceAudioKey(audioKey string) local_store.DatabaseKey {
	return local_store.NewPrefixBuilder(VoiceRepoName).
		AddRootID(voiceAudioSubNamespace).AddParentId(audioKey).Build()
}

func voiceSoundKey(audioKey string) local_store.DatabaseKey {
	return local_store.NewPrefixBuilder(VoiceRepoName).
		AddRootID(voiceSoundSubNamespace).AddParentId(audioKey).Build()
}

func voiceUsagePrefix(audioKey string) local_store.DatabaseKey {
	return local_store.NewPrefixBuilder(VoiceRepoName).
		AddRootID(voiceUsageSubNamespace).AddParentId(audioKey).Build() + local_store.Delimeter
}

func voiceUsageKey(audioKey, voiceId string) local_store.DatabaseKey {
	return voiceUsagePrefix(audioKey) + local_store.DatabaseKey(voiceId)
}

func voiceOwnersPrefix(audioKey string) local_store.DatabaseKey {
	return local_store.NewPrefixBuilder(VoiceRepoName).
		AddRootID(voiceOwnerSubNamespace).AddParentId(audioKey).Build() + local_store.Delimeter
}

func (repo *VoiceRepo) AddSound(audioKey string, sound []byte) error {
	if audioKey == "" || len(sound) == 0 {
		return local_store.DBError("no data for voice sound")
	}
	return repo.update(func(txn local_store.WarpTransactioner) error {
		if err := txn.Set(voiceSoundKey(audioKey), sound); err != nil {
			return err
		}
		return setJSON(txn, voiceAudioKey(audioKey), domain.VoiceSound{Size: int64(len(sound)), PlayedAt: time.Now()})
	})
}

func (repo *VoiceRepo) GetSound(audioKey string) ([]byte, error) {
	if audioKey == "" {
		return nil, ErrAudioNotFound
	}
	sound, err := repo.db.Get(voiceSoundKey(audioKey))
	if local_store.IsNotFoundError(err) {
		return nil, ErrAudioNotFound
	}
	return sound, err
}

func (repo *VoiceRepo) MarkPlayed(audioKey string) error {
	return repo.update(func(txn local_store.WarpTransactioner) error {
		var sound domain.VoiceSound
		if err := getJSON(txn, voiceAudioKey(audioKey), &sound, ErrAudioNotFound); err != nil {
			return err
		}
		sound.PlayedAt = time.Now()
		return setJSON(txn, voiceAudioKey(audioKey), sound)
	})
}

func (repo *VoiceRepo) AddVoice(voice domain.Voice) (domain.Voice, error) {
	if voice.Id == "" || voice.UserId == "" || voice.AudioKey == "" {
		return voice, local_store.DBError("voice has no id, owner or audio")
	}
	err := repo.update(func(txn local_store.WarpTransactioner) error {
		isStored, err := hasSound(txn, voice.AudioKey)
		if err != nil {
			return err
		}
		voice.IsCopying = !isStored
		lists := []string{allVoices}
		if voice.IsCopying {
			lists = append(lists, copyingVoices)
		}
		for _, listId := range lists {
			err := changeOrder(txn, voice.UserId, listId, func(order []string) []string {
				return append(order, voice.Id)
			})
			if err != nil {
				return err
			}
		}
		if err := txn.Set(voiceUsageKey(voice.AudioKey, voice.Id), []byte(voice.UserId)); err != nil {
			return err
		}
		return setJSON(txn, voiceKey(voice.UserId, voice.Id), voice)
	})
	return voice, err
}

func hasSound(txn local_store.WarpTransactioner, audioKey string) (bool, error) {
	var sound domain.VoiceSound
	err := getJSON(txn, voiceAudioKey(audioKey), &sound, ErrAudioNotFound)
	if errors.Is(err, ErrAudioNotFound) {
		return false, nil
	}
	return err == nil, err
}

func (repo *VoiceRepo) FinishCopying(userId, voiceId string) error {
	return repo.update(func(txn local_store.WarpTransactioner) error {
		var voice domain.Voice
		if err := getJSON(txn, voiceKey(userId, voiceId), &voice, ErrVoiceNotFound); err != nil {
			return err
		}
		isStored, err := hasSound(txn, voice.AudioKey)
		if err != nil {
			return err
		}
		if !isStored {
			return ErrAudioNotFound
		}
		voice.IsCopying, voice.IsWaiting = false, false
		if err := setJSON(txn, voiceKey(userId, voiceId), voice); err != nil {
			return err
		}
		return changeOrder(txn, userId, copyingVoices, without(voiceId))
	})
}

func (repo *VoiceRepo) ListCopying(userId string) (voices []domain.Voice, err error) {
	txn, err := repo.db.NewReadTxn()
	if err != nil {
		return nil, err
	}
	defer txn.Rollback()

	order, err := readOrder(txn, userId, copyingVoices)
	if err != nil {
		return nil, err
	}
	return readVoices(txn, userId, order)
}

func (repo *VoiceRepo) SetForeignVoices(userId string, offset int, voices []domain.Voice) error {
	return repo.update(func(txn local_store.WarpTransactioner) error {
		order, err := readOrder(txn, userId, allVoices)
		if err != nil {
			return err
		}
		order = order[:min(offset, len(order))]
		for _, voice := range voices {
			order = append(order, voice.Id)
			if err := setJSONWithTTL(txn, voiceKey(userId, voice.Id), voice, foreignVoicesTTL); err != nil {
				return err
			}
			owner := voiceOwnersPrefix(voice.AudioKey) + local_store.DatabaseKey(userId)
			if err := txn.SetWithTTL(owner, []byte(voice.SourceUserId), foreignVoicesTTL); err != nil {
				return err
			}
		}
		return setJSONWithTTL(txn, voiceOrderKey(userId, allVoices), order, foreignVoicesTTL)
	})
}

func (repo *VoiceRepo) ListVoiceOwners(audioKey string) (userIds []string, err error) {
	txn, err := repo.db.NewReadTxn()
	if err != nil {
		return nil, err
	}
	defer txn.Rollback()

	prefix := voiceOwnersPrefix(audioKey)
	owners, err := listIds(txn, prefix)
	if err != nil {
		return nil, err
	}
	for _, userId := range owners {
		source, err := txn.Get(prefix + local_store.DatabaseKey(userId))
		if err != nil && !local_store.IsNotFoundError(err) {
			return nil, err
		}
		userIds = append(userIds, userId)
		if len(source) > 0 {
			userIds = append(userIds, string(source))
		}
	}
	return userIds, nil
}

func (repo *VoiceRepo) UpdateVoice(userId, voiceId string, change func(voice *domain.Voice)) (voice domain.Voice, err error) {
	if userId == "" || voiceId == "" {
		return voice, ErrVoiceNotFound
	}
	err = repo.update(func(txn local_store.WarpTransactioner) error {
		if err := getJSON(txn, voiceKey(userId, voiceId), &voice, ErrVoiceNotFound); err != nil {
			return err
		}
		change(&voice)
		return setJSON(txn, voiceKey(userId, voiceId), voice)
	})
	return voice, err
}

func (repo *VoiceRepo) GetVoice(userId, voiceId string) (voice domain.Voice, err error) {
	if userId == "" || voiceId == "" {
		return voice, ErrVoiceNotFound
	}
	err = getJSON(repo.db, voiceKey(userId, voiceId), &voice, ErrVoiceNotFound)
	return voice, err
}

func (repo *VoiceRepo) FindVoiceByAudio(userId, audioKey string) (domain.Voice, error) {
	txn, err := repo.db.NewReadTxn()
	if err != nil {
		return domain.Voice{}, err
	}
	defer txn.Rollback()

	voiceIds, err := listUsage(txn, audioKey)
	if err != nil {
		return domain.Voice{}, err
	}
	for _, voiceId := range voiceIds {
		var voice domain.Voice
		err := getJSON(txn, voiceKey(userId, voiceId), &voice, ErrVoiceNotFound)
		if err == nil {
			return voice, nil
		}
		if !errors.Is(err, ErrVoiceNotFound) {
			return domain.Voice{}, err
		}
	}
	return domain.Voice{}, ErrVoiceNotFound
}

func (repo *VoiceRepo) ListVoices(userId string, limit *uint64, cursor *string) (voices []domain.Voice, total int, next string, err error) {
	return repo.listVoices(userId, func(domain.Voice) bool { return true }, limit, cursor)
}

func (repo *VoiceRepo) ListReadyVoices(userId string, limit *uint64, cursor *string) (voices []domain.Voice, total int, next string, err error) {
	return repo.listVoices(userId, func(voice domain.Voice) bool { return !voice.IsCopying }, limit, cursor)
}

func (repo *VoiceRepo) listVoices(
	userId string, isWanted func(voice domain.Voice) bool, limit *uint64, cursor *string,
) (voices []domain.Voice, total int, next string, err error) {
	if userId == "" {
		return nil, 0, "", local_store.DBError("empty user id")
	}
	txn, err := repo.db.NewReadTxn()
	if err != nil {
		return nil, 0, "", err
	}
	defer txn.Rollback()

	order, err := readOrder(txn, userId, allVoices)
	if err != nil {
		return nil, 0, "", err
	}
	voices, err = readVoices(txn, userId, order)
	if err != nil {
		return nil, 0, "", err
	}
	voices = grouped(slices.DeleteFunc(voices, func(voice domain.Voice) bool { return !isWanted(voice) }))
	from, to, next, err := pageBounds(len(voices), limit, cursor)
	if err != nil {
		return nil, 0, "", err
	}
	return voices[from:to], len(voices), next, nil
}

func grouped(voices []domain.Voice) []domain.Voice {
	slices.SortStableFunc(voices, func(a, b domain.Voice) int {
		return cmp.Or(compareNames(a.Speaker, b.Speaker), compareNames(a.Album, b.Album))
	})
	return voices
}

func compareNames(a, b string) int {
	if a == "" || b == "" {
		return cmp.Compare(len(b), len(a))
	}
	a, b = strings.ToLower(a), strings.ToLower(b)
	return cmp.Or(cmp.Compare(alphabetic(a), alphabetic(b)), cmp.Compare(a, b))
}

func alphabetic(name string) string {
	return strings.ReplaceAll(name, "ё", "е")
}

func readVoices(txn local_store.WarpTransactioner, userId string, voiceIds []string) ([]domain.Voice, error) {
	voices := make([]domain.Voice, 0, len(voiceIds))
	for _, voiceId := range voiceIds {
		var voice domain.Voice
		err := getJSON(txn, voiceKey(userId, voiceId), &voice, ErrVoiceNotFound)
		if errors.Is(err, ErrVoiceNotFound) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("voice %s: %w", voiceId, err)
		}
		voices = append(voices, voice)
	}
	return voices, nil
}

func pageBounds(total int, limit *uint64, cursor *string) (from, to int, next string, err error) {
	page := defaultVoicesPage
	if limit != nil && *limit > 0 {
		page = int(min(*limit, maxVoicesPage)) //#nosec
	}
	if cursor != nil && *cursor != "" {
		if *cursor == local_store.EndCursor {
			return total, total, local_store.EndCursor, nil
		}
		if from, err = strconv.Atoi(*cursor); err != nil || from < 0 {
			return 0, 0, "", local_store.DBError("malformed cursor")
		}
	}
	from = min(from, total)
	to = min(from+page, total)
	if to == total {
		return from, to, local_store.EndCursor, nil
	}
	return from, to, strconv.Itoa(to), nil
}

func (repo *VoiceRepo) MoveVoice(userId, voiceId, beforeId string) error {
	return repo.update(func(txn local_store.WarpTransactioner) error {
		order, err := readOrder(txn, userId, allVoices)
		if err != nil {
			return err
		}
		moved, ok := moveBefore(order, voiceId, beforeId)
		if !ok {
			return ErrVoiceNotFound
		}
		return setJSON(txn, voiceOrderKey(userId, allVoices), moved)
	})
}

func moveBefore(order []string, id, beforeId string) ([]string, bool) {
	from := slices.Index(order, id)
	if from < 0 {
		return nil, false
	}
	if id == beforeId {
		return order, true
	}
	moved := slices.Delete(slices.Clone(order), from, from+1)
	to := len(moved)
	if beforeId != "" {
		if to = slices.Index(moved, beforeId); to < 0 {
			return nil, false
		}
	}
	return slices.Insert(moved, to, id), true
}

func (repo *VoiceRepo) RenameAlbum(userId, speaker, album, title string) error {
	return repo.update(func(txn local_store.WarpTransactioner) error {
		order, err := readOrder(txn, userId, allVoices)
		if err != nil {
			return err
		}
		voices, err := readVoices(txn, userId, order)
		if err != nil {
			return err
		}
		isFound := false
		for _, voice := range voices {
			if compareNames(voice.Speaker, speaker) != 0 || compareNames(voice.Album, album) != 0 {
				continue
			}
			isFound = true
			voice.Album = title
			if err := setJSON(txn, voiceKey(userId, voice.Id), voice); err != nil {
				return err
			}
		}
		if !isFound {
			return ErrAlbumNotFound
		}
		return nil
	})
}

func (repo *VoiceRepo) DeleteVoice(userId, voiceId string) error {
	if userId == "" || voiceId == "" {
		return ErrVoiceNotFound
	}
	return repo.update(func(txn local_store.WarpTransactioner) error {
		var voice domain.Voice
		if err := getJSON(txn, voiceKey(userId, voiceId), &voice, ErrVoiceNotFound); err != nil {
			return err
		}
		for _, listId := range []string{allVoices, copyingVoices} {
			if err := changeOrder(txn, userId, listId, without(voiceId)); err != nil {
				return err
			}
		}
		if err := txn.Delete(voiceKey(userId, voiceId)); err != nil {
			return err
		}
		if err := txn.Delete(voiceUsageKey(voice.AudioKey, voiceId)); err != nil {
			return err
		}
		return deleteUnusedSound(txn, voice.AudioKey)
	})
}

type cachedSound struct {
	domain.VoiceSound

	audioKey string
}

func (repo *VoiceRepo) CleanCachedSounds(maxSize int64, maxAge time.Duration) error {
	cached, err := repo.listCachedSounds()
	if err != nil {
		return err
	}
	slices.SortFunc(cached, func(a, b cachedSound) int { return b.PlayedAt.Compare(a.PlayedAt) })
	var size int64
	for _, sound := range cached {
		if size += sound.Size; size <= maxSize && time.Since(sound.PlayedAt) <= maxAge {
			continue
		}
		err := repo.update(func(txn local_store.WarpTransactioner) error {
			return deleteUnusedSound(txn, sound.audioKey)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func (repo *VoiceRepo) listCachedSounds() (cached []cachedSound, err error) {
	txn, err := repo.db.NewReadTxn()
	if err != nil {
		return nil, err
	}
	defer txn.Rollback()

	audioKeys, err := listIds(txn, local_store.NewPrefixBuilder(VoiceRepoName).
		AddRootID(voiceAudioSubNamespace).Build()+local_store.Delimeter)
	if err != nil {
		return nil, err
	}
	for _, audioKey := range audioKeys {
		voiceIds, err := listUsage(txn, audioKey)
		if err != nil {
			return nil, err
		}
		if len(voiceIds) > 0 {
			continue
		}
		sound := cachedSound{audioKey: audioKey}
		if err := getJSON(txn, voiceAudioKey(audioKey), &sound.VoiceSound, ErrAudioNotFound); err != nil {
			return nil, err
		}
		cached = append(cached, sound)
	}
	return cached, nil
}

func deleteUnusedSound(txn local_store.WarpTransactioner, audioKey string) error {
	voiceIds, err := listUsage(txn, audioKey)
	if err != nil || len(voiceIds) > 0 {
		return err
	}
	if err := txn.Delete(voiceSoundKey(audioKey)); err != nil {
		return err
	}
	return txn.Delete(voiceAudioKey(audioKey))
}

func listUsage(txn local_store.WarpTransactioner, audioKey string) (voiceIds []string, err error) {
	return listIds(txn, voiceUsagePrefix(audioKey))
}

func listIds(txn local_store.WarpTransactioner, prefix local_store.DatabaseKey) (ids []string, err error) {
	err = txn.IterateKeys(prefix, func(key string) error {
		ids = append(ids, key[len(prefix):])
		return nil
	})
	return ids, err
}

func (repo *VoiceRepo) update(change func(txn local_store.WarpTransactioner) error) error {
	repo.mx.Lock()
	defer repo.mx.Unlock()

	txn, err := repo.db.NewTxn()
	if err != nil {
		return err
	}
	defer txn.Rollback()

	if err := change(txn); err != nil {
		return err
	}
	return txn.Commit()
}

func readOrder(txn local_store.WarpTransactioner, userId, listId string) (order []string, err error) {
	if userId == "" {
		return nil, local_store.DBError("empty user id")
	}
	err = getJSON(txn, voiceOrderKey(userId, listId), &order, errOrderNotFound)
	if errors.Is(err, errOrderNotFound) {
		return nil, nil
	}
	return order, err
}

func changeOrder(txn local_store.WarpTransactioner, userId, listId string, change func(order []string) []string) error {
	order, err := readOrder(txn, userId, listId)
	if err != nil {
		return err
	}
	return setJSON(txn, voiceOrderKey(userId, listId), change(order))
}

func without(id string) func([]string) []string {
	return func(order []string) []string {
		return slices.DeleteFunc(order, func(other string) bool { return other == id })
	}
}

type valueGetter interface {
	Get(key local_store.DatabaseKey) ([]byte, error)
}

type valueSetter interface {
	Set(key local_store.DatabaseKey, value []byte) error
}

func getJSON(db valueGetter, key local_store.DatabaseKey, out any, notFound error) error {
	bt, err := db.Get(key)
	if local_store.IsNotFoundError(err) {
		return notFound
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(bt, out)
}

func setJSONWithTTL(txn local_store.WarpTransactioner, key local_store.DatabaseKey, value any, ttl time.Duration) error {
	bt, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return txn.SetWithTTL(key, bt, ttl)
}

func setJSON(db valueSetter, key local_store.DatabaseKey, value any) error {
	bt, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return db.Set(key, bt)
}
