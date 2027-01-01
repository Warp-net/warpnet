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
	"encoding/hex"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Warp-net/warpnet/database/local-store"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/json"
	"github.com/Warp-net/warpnet/security"
	"github.com/oklog/ulid/v2"
)

const (
	VoiceRepoName = "/VOICES"

	voiceSubNamespace          = "VOICE"
	voiceSortedIdsSubNamespace = "SORTED_IDS"
	voiceByAudioSubNamespace   = "BY_AUDIO"
	voiceAudioSubNamespace     = "AUDIO"
	voiceOthersSubNamespace    = "OTHERS"
	voiceUpdatesSubNamespace   = "UPDATES"

	othersVoicesTTL = 7 * 24 * time.Hour
	voiceUpdatesTTL = 30 * 24 * time.Hour
	// new voices of an author that come within it are one update
	voiceUpdatesWindow = 10 * time.Minute

	defaultVoicesPage = 50
	maxVoicesPage     = 100
	maxAuthorUpdates  = 50
)

var (
	ErrVoiceNotFound = local_store.DBError("voice not found")
	ErrAudioNotFound = local_store.DBError("voice audio not found")
	ErrAlbumNotFound = local_store.DBError("album not found")
)

type VoiceStorer interface {
	NewTxn() (local_store.WarpTransactioner, error)
	NewReadTxn() (local_store.WarpTransactioner, error)
	Get(key local_store.DatabaseKey) ([]byte, error)
}

// VoiceRepo keeps the voices of the owner with their audio, and only the names of the others' ones.
type VoiceRepo struct {
	db VoiceStorer
	mx sync.Mutex
}

func NewVoiceRepo(db VoiceStorer) *VoiceRepo {
	return &VoiceRepo{db: db}
}

func (repo *VoiceRepo) GetAudio(audioKey string) ([]byte, error) {
	if audioKey == "" {
		return nil, ErrAudioNotFound
	}
	key := local_store.NewPrefixBuilder(VoiceRepoName).
		AddRootID(voiceAudioSubNamespace).
		AddParentId(audioKey).
		Build()
	data, err := repo.db.Get(key)
	if local_store.IsNotFoundError(err) {
		return nil, ErrAudioNotFound
	}
	return data, err
}

// AddVoice stores the voice with its audio. Without the audio the voice waits to be copied.
func (repo *VoiceRepo) AddVoice(voice domain.Voice, audio []byte) (domain.Voice, error) {
	if voice.UserId == "" || voice.AudioKey == "" {
		return voice, local_store.DBError("voice has no owner or audio")
	}
	if voice.Id == "" {
		voice.Id = ulid.Make().String()
	}
	if voice.CreatedAt.IsZero() {
		voice.CreatedAt = time.Now()
	}
	voice.IsCopying = len(audio) == 0

	repo.mx.Lock()
	defer repo.mx.Unlock()

	txn, err := repo.db.NewTxn()
	if err != nil {
		return voice, err
	}
	defer txn.Rollback()

	voiceIds, err := repo.getSortedIds(txn, voice.UserId)
	if err != nil {
		return voice, err
	}
	voiceIds = append(voiceIds, voice.Id)
	if err := repo.setSortedIds(txn, voice.UserId, voiceIds, local_store.PermanentTTL); err != nil {
		return voice, err
	}
	byAudioKey := local_store.NewPrefixBuilder(VoiceRepoName).
		AddRootID(voiceByAudioSubNamespace).
		AddParentId(voice.UserId).
		AddId(voice.AudioKey).
		Build()
	if err := txn.Set(byAudioKey, []byte(voice.Id)); err != nil {
		return voice, err
	}
	if err := repo.setVoice(txn, voice, local_store.PermanentTTL); err != nil {
		return voice, err
	}
	if voice.IsCopying {
		return voice, txn.Commit()
	}
	audioKey := local_store.NewPrefixBuilder(VoiceRepoName).
		AddRootID(voiceAudioSubNamespace).
		AddParentId(voice.AudioKey).
		Build()
	if err := txn.Set(audioKey, audio); err != nil {
		return voice, err
	}
	return voice, txn.Commit()
}

func (repo *VoiceRepo) GetVoice(userId, voiceId string) (domain.Voice, error) {
	txn, err := repo.db.NewReadTxn()
	if err != nil {
		return domain.Voice{}, err
	}
	defer txn.Rollback()

	return repo.getVoice(txn, userId, voiceId)
}

// FindVoiceByAudio returns an empty voice if the user has none with this audio.
func (repo *VoiceRepo) FindVoiceByAudio(userId, audioKey string) (domain.Voice, error) {
	txn, err := repo.db.NewReadTxn()
	if err != nil {
		return domain.Voice{}, err
	}
	defer txn.Rollback()

	voice, err := repo.findVoiceByAudio(txn, userId, audioKey)
	if errors.Is(err, ErrVoiceNotFound) {
		return domain.Voice{}, nil
	}
	return voice, err
}

func (repo *VoiceRepo) EditVoice(edited domain.Voice) (domain.Voice, error) {
	repo.mx.Lock()
	defer repo.mx.Unlock()

	txn, err := repo.db.NewTxn()
	if err != nil {
		return domain.Voice{}, err
	}
	defer txn.Rollback()

	voice, err := repo.getVoice(txn, edited.UserId, edited.Id)
	if err != nil {
		return domain.Voice{}, err
	}
	voice.Speaker, voice.Title, voice.Album = edited.Speaker, edited.Title, edited.Album
	if err := repo.setVoice(txn, voice, local_store.PermanentTTL); err != nil {
		return domain.Voice{}, err
	}
	return voice, txn.Commit()
}

// SetAudio stores the audio of a voice that was added without it.
func (repo *VoiceRepo) SetAudio(userId string, audio []byte) (domain.Voice, error) {
	if len(audio) == 0 {
		return domain.Voice{}, ErrAudioNotFound
	}
	hash := security.ConvertToSHA256(audio)
	key := hex.EncodeToString(hash)

	repo.mx.Lock()
	defer repo.mx.Unlock()

	txn, err := repo.db.NewTxn()
	if err != nil {
		return domain.Voice{}, err
	}
	defer txn.Rollback()

	voice, err := repo.findVoiceByAudio(txn, userId, key)
	if err != nil {
		return domain.Voice{}, err
	}
	audioKey := local_store.NewPrefixBuilder(VoiceRepoName).
		AddRootID(voiceAudioSubNamespace).
		AddParentId(key).
		Build()
	if err := txn.Set(audioKey, audio); err != nil {
		return domain.Voice{}, err
	}
	voice.IsCopying = false
	if err := repo.setVoice(txn, voice, local_store.PermanentTTL); err != nil {
		return domain.Voice{}, err
	}
	return voice, txn.Commit()
}

// MoveVoice puts the voice before the other one, or at the end when beforeId is empty.
func (repo *VoiceRepo) MoveVoice(userId, voiceId, beforeId string) error {
	if voiceId == beforeId {
		return nil
	}
	repo.mx.Lock()
	defer repo.mx.Unlock()

	txn, err := repo.db.NewTxn()
	if err != nil {
		return err
	}
	defer txn.Rollback()

	voiceIds, err := repo.getSortedIds(txn, userId)
	if err != nil {
		return err
	}
	from := slices.Index(voiceIds, voiceId)
	if from < 0 {
		return ErrVoiceNotFound
	}
	voiceIds = slices.Delete(voiceIds, from, from+1)
	to := len(voiceIds)
	if beforeId != "" {
		to = slices.Index(voiceIds, beforeId)
	}
	if to < 0 {
		return ErrVoiceNotFound
	}
	voiceIds = slices.Insert(voiceIds, to, voiceId)
	if err := repo.setSortedIds(txn, userId, voiceIds, local_store.PermanentTTL); err != nil {
		return err
	}
	return txn.Commit()
}

func (repo *VoiceRepo) RenameAlbum(userId, speaker, album, title string) error {
	repo.mx.Lock()
	defer repo.mx.Unlock()

	txn, err := repo.db.NewTxn()
	if err != nil {
		return err
	}
	defer txn.Rollback()

	voices, err := repo.listSorted(txn, userId)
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
		if err := repo.setVoice(txn, voice, local_store.PermanentTTL); err != nil {
			return err
		}
	}
	if !isFound {
		return ErrAlbumNotFound
	}
	return txn.Commit()
}

func (repo *VoiceRepo) DeleteVoice(userId, voiceId string) error {
	repo.mx.Lock()
	defer repo.mx.Unlock()

	txn, err := repo.db.NewTxn()
	if err != nil {
		return err
	}
	defer txn.Rollback()

	voice, err := repo.getVoice(txn, userId, voiceId)
	if err != nil {
		return err
	}
	voiceIds, err := repo.getSortedIds(txn, userId)
	if err != nil {
		return err
	}
	voiceIds = slices.DeleteFunc(voiceIds, func(id string) bool { return id == voiceId })
	if err := repo.setSortedIds(txn, userId, voiceIds, local_store.PermanentTTL); err != nil {
		return err
	}

	voiceKey := local_store.NewPrefixBuilder(VoiceRepoName).
		AddRootID(voiceSubNamespace).
		AddParentId(userId).
		AddId(voiceId).
		Build()
	byAudioKey := local_store.NewPrefixBuilder(VoiceRepoName).
		AddRootID(voiceByAudioSubNamespace).
		AddParentId(userId).
		AddId(voice.AudioKey).
		Build()
	audioKey := local_store.NewPrefixBuilder(VoiceRepoName).
		AddRootID(voiceAudioSubNamespace).
		AddParentId(voice.AudioKey).
		Build()
	for _, key := range []local_store.DatabaseKey{voiceKey, byAudioKey, audioKey} {
		if err := txn.Delete(key); err != nil {
			return err
		}
	}
	return txn.Commit()
}

func (repo *VoiceRepo) ListVoices(userId string, limit *uint64, cursor *string) (domain.VoicesPage, error) {
	voices, err := repo.listBySpeaker(userId)
	if err != nil {
		return domain.VoicesPage{}, err
	}
	return cutVoicesPage(voices, limit, cursor)
}

// ListReadyVoices leaves out the voices that are still being copied.
func (repo *VoiceRepo) ListReadyVoices(userId string, limit *uint64, cursor *string) (domain.VoicesPage, error) {
	voices, err := repo.listBySpeaker(userId)
	if err != nil {
		return domain.VoicesPage{}, err
	}
	voices = slices.DeleteFunc(voices, func(voice domain.Voice) bool { return voice.IsCopying })
	return cutVoicesPage(voices, limit, cursor)
}

// ListKnownVoices returns the voices of the owner and of everybody whose voices have been seen lately.
func (repo *VoiceRepo) ListKnownVoices() (voices []domain.Voice, err error) {
	txn, err := repo.db.NewReadTxn()
	if err != nil {
		return nil, err
	}
	defer txn.Rollback()

	isAdded := map[string]bool{}
	limit, cursor := local_store.MaxPageLimit, ""
	voicesPrefix := local_store.NewPrefixBuilder(VoiceRepoName).
		AddRootID(voiceSubNamespace).
		Build()
	for cursor != local_store.EndCursor {
		items, next, err := txn.List(voicesPrefix, &limit, &cursor)
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			var voice domain.Voice
			if err := json.Unmarshal(item.Value, &voice); err != nil {
				return nil, err
			}
			isAdded[voice.UserId+voice.Id] = true
			voices = append(voices, voice)
		}
		cursor = next
	}

	updates, err := repo.listVoiceUpdates(txn)
	if err != nil {
		return nil, err
	}
	for _, voice := range updates {
		if !isAdded[voice.UserId+voice.Id] {
			voices = append(voices, voice)
		}
	}
	return voices, nil
}

// SetOthersVoicesWithTTL remembers a page of another user's list, dropping what was known from the offset on.
func (repo *VoiceRepo) SetOthersVoicesWithTTL(userId string, offset int, voices []domain.Voice) error {
	repo.mx.Lock()
	defer repo.mx.Unlock()

	txn, err := repo.db.NewTxn()
	if err != nil {
		return err
	}
	defer txn.Rollback()

	voiceIds, err := repo.getSortedIds(txn, userId)
	if err != nil {
		return err
	}
	voiceIds = voiceIds[:min(offset, len(voiceIds))]
	for _, voice := range voices {
		voiceIds = append(voiceIds, voice.Id)
		voice.UserId = userId
		if err := repo.setVoice(txn, voice, othersVoicesTTL); err != nil {
			return err
		}
		others, err := json.Marshal([]string{userId, voice.SourceUserId})
		if err != nil {
			return err
		}
		othersKey := local_store.NewPrefixBuilder(VoiceRepoName).
			AddRootID(voiceOthersSubNamespace).
			AddParentId(voice.AudioKey).
			AddId(userId).
			Build()
		if err := txn.SetWithTTL(othersKey, others, othersVoicesTTL); err != nil {
			return err
		}
	}
	if err := repo.setSortedIds(txn, userId, voiceIds, othersVoicesTTL); err != nil {
		return err
	}
	return txn.Commit()
}

// ListOthersByAudio returns the other users who may have the audio.
func (repo *VoiceRepo) ListOthersByAudio(audioKey string) (userIds []string, err error) {
	txn, err := repo.db.NewReadTxn()
	if err != nil {
		return nil, err
	}
	defer txn.Rollback()

	othersPrefix := local_store.NewPrefixBuilder(VoiceRepoName).
		AddRootID(voiceOthersSubNamespace).
		AddParentId(audioKey).
		Build()
	limit := local_store.MaxPageLimit
	items, _, err := txn.List(othersPrefix, &limit, nil)
	if err != nil {
		return nil, err
	}
	for _, item := range items {
		var others []string
		if err := json.Unmarshal(item.Value, &others); err != nil {
			return nil, err
		}
		userIds = append(userIds, others...)
	}
	return slices.DeleteFunc(userIds, func(userId string) bool { return userId == "" }), nil
}

// AddVoiceUpdates puts the new voices of the author before the earlier ones. Voices come one by one, and the
// clients show those of the same time as one update.
func (repo *VoiceRepo) AddVoiceUpdates(authorId string, voices []domain.Voice) error {
	if authorId == "" {
		return local_store.DBError("empty user id")
	}
	repo.mx.Lock()
	defer repo.mx.Unlock()

	txn, err := repo.db.NewTxn()
	if err != nil {
		return err
	}
	defer txn.Rollback()

	updatesKey := local_store.NewPrefixBuilder(VoiceRepoName).
		AddRootID(voiceUpdatesSubNamespace).
		AddParentId(authorId).
		Build()
	bt, err := txn.Get(updatesKey)
	if err != nil && !local_store.IsNotFoundError(err) {
		return err
	}
	var earlier []domain.Voice
	if err == nil {
		if err := json.Unmarshal(bt, &earlier); err != nil {
			return err
		}
	}

	updates := slices.Clone(voices)
	for i := range updates {
		if len(earlier) > 0 && updates[i].CreatedAt.Sub(earlier[0].CreatedAt) < voiceUpdatesWindow {
			updates[i].CreatedAt = earlier[0].CreatedAt
		}
	}
	for _, voice := range earlier {
		if !slices.ContainsFunc(voices, func(added domain.Voice) bool { return added.Id == voice.Id }) {
			updates = append(updates, voice)
		}
	}
	bt, err = json.Marshal(updates[:min(len(updates), maxAuthorUpdates)])
	if err != nil {
		return err
	}
	if err := txn.SetWithTTL(updatesKey, bt, voiceUpdatesTTL); err != nil {
		return err
	}
	return txn.Commit()
}

func (repo *VoiceRepo) ListVoiceUpdates(isFollowed func(authorId string) bool, limit *uint64, cursor *string) (domain.VoicesPage, error) {
	txn, err := repo.db.NewReadTxn()
	if err != nil {
		return domain.VoicesPage{}, err
	}
	defer txn.Rollback()

	voices, err := repo.listVoiceUpdates(txn)
	if err != nil {
		return domain.VoicesPage{}, err
	}
	voices = slices.DeleteFunc(voices, func(voice domain.Voice) bool { return !isFollowed(voice.UserId) })
	slices.SortStableFunc(voices, func(a, b domain.Voice) int { return b.CreatedAt.Compare(a.CreatedAt) })
	return cutVoicesPage(voices, limit, cursor)
}

func (repo *VoiceRepo) findVoiceByAudio(txn local_store.WarpTransactioner, userId, audioKey string) (domain.Voice, error) {
	byAudioKey := local_store.NewPrefixBuilder(VoiceRepoName).
		AddRootID(voiceByAudioSubNamespace).
		AddParentId(userId).
		AddId(audioKey).
		Build()
	voiceId, err := txn.Get(byAudioKey)
	if local_store.IsNotFoundError(err) {
		return domain.Voice{}, ErrVoiceNotFound
	}
	if err != nil {
		return domain.Voice{}, err
	}
	return repo.getVoice(txn, userId, string(voiceId))
}

func (repo *VoiceRepo) getVoice(txn local_store.WarpTransactioner, userId, voiceId string) (voice domain.Voice, err error) {
	if userId == "" || voiceId == "" {
		return voice, ErrVoiceNotFound
	}
	key := local_store.NewPrefixBuilder(VoiceRepoName).
		AddRootID(voiceSubNamespace).
		AddParentId(userId).
		AddId(voiceId).
		Build()
	bt, err := txn.Get(key)
	if local_store.IsNotFoundError(err) {
		return voice, ErrVoiceNotFound
	}
	if err != nil {
		return voice, err
	}
	err = json.Unmarshal(bt, &voice)
	return voice, err
}

func (repo *VoiceRepo) setVoice(txn local_store.WarpTransactioner, voice domain.Voice, ttl time.Duration) error {
	bt, err := json.Marshal(voice)
	if err != nil {
		return err
	}
	key := local_store.NewPrefixBuilder(VoiceRepoName).
		AddRootID(voiceSubNamespace).
		AddParentId(voice.UserId).
		AddId(voice.Id).
		Build()
	return txn.SetWithTTL(key, bt, ttl)
}

// getSortedIds returns the ids of the voices as the user has sorted them.
func (repo *VoiceRepo) getSortedIds(txn local_store.WarpTransactioner, userId string) (voiceIds []string, err error) {
	if userId == "" {
		return nil, local_store.DBError("empty user id")
	}
	key := local_store.NewPrefixBuilder(VoiceRepoName).
		AddRootID(voiceSortedIdsSubNamespace).
		AddParentId(userId).
		Build()
	bt, err := txn.Get(key)
	if local_store.IsNotFoundError(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	err = json.Unmarshal(bt, &voiceIds)
	return voiceIds, err
}

func (repo *VoiceRepo) setSortedIds(txn local_store.WarpTransactioner, userId string, voiceIds []string, ttl time.Duration) error {
	bt, err := json.Marshal(voiceIds)
	if err != nil {
		return err
	}
	key := local_store.NewPrefixBuilder(VoiceRepoName).
		AddRootID(voiceSortedIdsSubNamespace).
		AddParentId(userId).
		Build()
	return txn.SetWithTTL(key, bt, ttl)
}

func (repo *VoiceRepo) listSorted(txn local_store.WarpTransactioner, userId string) ([]domain.Voice, error) {
	voiceIds, err := repo.getSortedIds(txn, userId)
	if err != nil {
		return nil, err
	}
	voices := make([]domain.Voice, 0, len(voiceIds))
	for _, voiceId := range voiceIds {
		voice, err := repo.getVoice(txn, userId, voiceId)
		if errors.Is(err, ErrVoiceNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		voices = append(voices, voice)
	}
	return voices, nil
}

// listBySpeaker groups the voices by speaker and album, and keeps them as the user has sorted them inside a group.
func (repo *VoiceRepo) listBySpeaker(userId string) ([]domain.Voice, error) {
	txn, err := repo.db.NewReadTxn()
	if err != nil {
		return nil, err
	}
	defer txn.Rollback()

	voices, err := repo.listSorted(txn, userId)
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(voices, func(a, b domain.Voice) int {
		return cmp.Or(compareNames(a.Speaker, b.Speaker), compareNames(a.Album, b.Album))
	})
	return voices, nil
}

func (repo *VoiceRepo) listVoiceUpdates(txn local_store.WarpTransactioner) (voices []domain.Voice, err error) {
	prefix := local_store.NewPrefixBuilder(VoiceRepoName).
		AddRootID(voiceUpdatesSubNamespace).
		Build()
	limit, cursor := local_store.MaxPageLimit, ""
	for cursor != local_store.EndCursor {
		items, next, err := txn.List(prefix, &limit, &cursor)
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			var updates []domain.Voice
			if err := json.Unmarshal(item.Value, &updates); err != nil {
				return nil, err
			}
			voices = append(voices, updates...)
		}
		cursor = next
	}
	return voices, nil
}

// compareNames ignores the case, sorts "ё" next to "е" and puts the nameless last.
func compareNames(a, b string) int {
	if a == "" || b == "" {
		return cmp.Compare(len(b), len(a))
	}
	a, b = strings.ToLower(a), strings.ToLower(b)
	sortableA, sortableB := strings.ReplaceAll(a, "ё", "е"), strings.ReplaceAll(b, "ё", "е")
	return cmp.Or(cmp.Compare(sortableA, sortableB), cmp.Compare(a, b))
}

// cutVoicesPage pages a list that is sorted in memory, so its cursor is a position and not a database key.
func cutVoicesPage(voices []domain.Voice, limit *uint64, cursor *string) (domain.VoicesPage, error) {
	page := domain.VoicesPage{Voices: []domain.Voice{}, Total: len(voices), Cursor: local_store.EndCursor}
	if cursor != nil && *cursor == local_store.EndCursor {
		return page, nil
	}
	from := 0
	if cursor != nil && *cursor != "" {
		offset, err := strconv.ParseUint(*cursor, 10, 31)
		if err != nil {
			return domain.VoicesPage{}, local_store.DBError("malformed cursor")
		}
		from = min(int(offset), len(voices)) //#nosec
	}
	size := defaultVoicesPage
	if limit != nil && *limit > 0 {
		size = int(min(*limit, maxVoicesPage)) //#nosec
	}
	to := min(from+size, len(voices))
	page.Voices = voices[from:to]
	if to < len(voices) {
		page.Cursor = strconv.Itoa(to)
	}
	return page, nil
}
