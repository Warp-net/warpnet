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
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Warp-net/warpnet/database/local-store"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/json"
	"github.com/oklog/ulid/v2"
)

const (
	VoiceRepoName = "/VOICES"

	voiceSubNamespace         = "VOICE"
	voiceOrderSubNamespace    = "ORDER"
	voiceByAudioSubNamespace  = "BY_AUDIO"
	voiceAudioSubNamespace    = "AUDIO"
	voiceOwnersSubNamespace   = "OWNERS"
	voiceUpdatesSubNamespace  = "UPDATES"
	nodeAudioTagsSubNamespace = "NODE_TAGS"

	foreignVoicesTTL = 7 * 24 * time.Hour
	voiceUpdatesTTL  = 30 * 24 * time.Hour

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

	voiceIds, err := repo.getOrder(txn, voice.UserId)
	if err != nil {
		return voice, err
	}
	voiceIds = append(voiceIds, voice.Id)
	if err := repo.setOrder(txn, voice.UserId, voiceIds, local_store.PermanentTTL); err != nil {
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

func (repo *VoiceRepo) FindVoiceByAudio(userId, audioKey string) (domain.Voice, error) {
	txn, err := repo.db.NewReadTxn()
	if err != nil {
		return domain.Voice{}, err
	}
	defer txn.Rollback()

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

// SetWaiting tells whether the copying waits for a node that has the audio.
func (repo *VoiceRepo) SetWaiting(userId, voiceId string, isWaiting bool) error {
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
	voice.IsWaiting = isWaiting
	if err := repo.setVoice(txn, voice, local_store.PermanentTTL); err != nil {
		return err
	}
	return txn.Commit()
}

func (repo *VoiceRepo) FinishCopying(userId, voiceId string, audio []byte) (domain.Voice, error) {
	if len(audio) == 0 {
		return domain.Voice{}, ErrAudioNotFound
	}
	repo.mx.Lock()
	defer repo.mx.Unlock()

	txn, err := repo.db.NewTxn()
	if err != nil {
		return domain.Voice{}, err
	}
	defer txn.Rollback()

	voice, err := repo.getVoice(txn, userId, voiceId)
	if err != nil {
		return domain.Voice{}, err
	}
	audioKey := local_store.NewPrefixBuilder(VoiceRepoName).
		AddRootID(voiceAudioSubNamespace).
		AddParentId(voice.AudioKey).
		Build()
	if err := txn.Set(audioKey, audio); err != nil {
		return domain.Voice{}, err
	}
	voice.IsCopying, voice.IsWaiting = false, false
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

	voiceIds, err := repo.getOrder(txn, userId)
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
	if err := repo.setOrder(txn, userId, voiceIds, local_store.PermanentTTL); err != nil {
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

	voices, err := repo.listInOrder(txn, userId)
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
	voiceIds, err := repo.getOrder(txn, userId)
	if err != nil {
		return err
	}
	voiceIds = slices.DeleteFunc(voiceIds, func(id string) bool { return id == voiceId })
	if err := repo.setOrder(txn, userId, voiceIds, local_store.PermanentTTL); err != nil {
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

func (repo *VoiceRepo) ListVoices(userId string, limit *uint64, cursor *string) (voices []domain.Voice, total int, next string, err error) {
	voices, err = repo.listBySpeaker(userId)
	if err != nil {
		return nil, 0, "", err
	}
	page, next, err := cutVoicesPage(voices, limit, cursor)
	return page, len(voices), next, err
}

// ListReadyVoices leaves out the voices that are still being copied.
func (repo *VoiceRepo) ListReadyVoices(userId string, limit *uint64, cursor *string) (voices []domain.Voice, total int, next string, err error) {
	voices, err = repo.listBySpeaker(userId)
	if err != nil {
		return nil, 0, "", err
	}
	voices = slices.DeleteFunc(voices, func(voice domain.Voice) bool { return voice.IsCopying })
	page, next, err := cutVoicesPage(voices, limit, cursor)
	return page, len(voices), next, err
}

func (repo *VoiceRepo) ListCopying(userId string) ([]domain.Voice, error) {
	txn, err := repo.db.NewReadTxn()
	if err != nil {
		return nil, err
	}
	defer txn.Rollback()

	voices, err := repo.listInOrder(txn, userId)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(voices, func(voice domain.Voice) bool { return !voice.IsCopying }), nil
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

	updates, err := repo.listUpdates(txn)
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

// SetForeignVoices remembers a page of another user's list, dropping what was known from the offset on.
func (repo *VoiceRepo) SetForeignVoices(userId string, offset int, voices []domain.Voice) error {
	repo.mx.Lock()
	defer repo.mx.Unlock()

	txn, err := repo.db.NewTxn()
	if err != nil {
		return err
	}
	defer txn.Rollback()

	voiceIds, err := repo.getOrder(txn, userId)
	if err != nil {
		return err
	}
	voiceIds = voiceIds[:min(offset, len(voiceIds))]
	for _, voice := range voices {
		voiceIds = append(voiceIds, voice.Id)
		voice.UserId = userId
		if err := repo.setVoice(txn, voice, foreignVoicesTTL); err != nil {
			return err
		}
		owners, err := json.Marshal([]string{userId, voice.SourceUserId})
		if err != nil {
			return err
		}
		ownersKey := local_store.NewPrefixBuilder(VoiceRepoName).
			AddRootID(voiceOwnersSubNamespace).
			AddParentId(voice.AudioKey).
			AddId(userId).
			Build()
		if err := txn.SetWithTTL(ownersKey, owners, foreignVoicesTTL); err != nil {
			return err
		}
	}
	if err := repo.setOrder(txn, userId, voiceIds, foreignVoicesTTL); err != nil {
		return err
	}
	return txn.Commit()
}

// ListVoiceOwners returns the other users who may have the audio.
func (repo *VoiceRepo) ListVoiceOwners(audioKey string) (userIds []string, err error) {
	txn, err := repo.db.NewReadTxn()
	if err != nil {
		return nil, err
	}
	defer txn.Rollback()

	ownersPrefix := local_store.NewPrefixBuilder(VoiceRepoName).
		AddRootID(voiceOwnersSubNamespace).
		AddParentId(audioKey).
		Build()
	limit := local_store.MaxPageLimit
	items, _, err := txn.List(ownersPrefix, &limit, nil)
	if err != nil {
		return nil, err
	}
	for _, item := range items {
		var owners []string
		if err := json.Unmarshal(item.Value, &owners); err != nil {
			return nil, err
		}
		userIds = append(userIds, owners...)
	}
	return slices.DeleteFunc(userIds, func(userId string) bool { return userId == "" }), nil
}

func (repo *VoiceRepo) AddUpdates(authorId string, voices []domain.Voice) error {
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

func (repo *VoiceRepo) ListUpdates(isFollowed func(authorId string) bool, limit *uint64, cursor *string) (voices []domain.Voice, total int, next string, err error) {
	txn, err := repo.db.NewReadTxn()
	if err != nil {
		return nil, 0, "", err
	}
	defer txn.Rollback()

	voices, err = repo.listUpdates(txn)
	if err != nil {
		return nil, 0, "", err
	}
	voices = slices.DeleteFunc(voices, func(voice domain.Voice) bool { return !isFollowed(voice.UserId) })
	slices.SortStableFunc(voices, func(a, b domain.Voice) int { return b.CreatedAt.Compare(a.CreatedAt) })
	page, next, err := cutVoicesPage(voices, limit, cursor)
	return page, len(voices), next, err
}

func (repo *VoiceRepo) SetNodeAudioTags(nodeId string, signed []byte, ttl time.Duration) error {
	if nodeId == "" {
		return local_store.DBError("empty node id")
	}
	txn, err := repo.db.NewTxn()
	if err != nil {
		return err
	}
	defer txn.Rollback()

	key := local_store.NewPrefixBuilder(VoiceRepoName).
		AddRootID(nodeAudioTagsSubNamespace).
		AddParentId(nodeId).
		Build()
	if err := txn.SetWithTTL(key, signed, ttl); err != nil {
		return err
	}
	return txn.Commit()
}

func (repo *VoiceRepo) GetNodeAudioTags(nodeId string) ([]byte, error) {
	key := local_store.NewPrefixBuilder(VoiceRepoName).
		AddRootID(nodeAudioTagsSubNamespace).
		AddParentId(nodeId).
		Build()
	return repo.db.Get(key)
}

func (repo *VoiceRepo) DeleteNodeAudioTags(nodeId string) error {
	txn, err := repo.db.NewTxn()
	if err != nil {
		return err
	}
	defer txn.Rollback()

	key := local_store.NewPrefixBuilder(VoiceRepoName).
		AddRootID(nodeAudioTagsSubNamespace).
		AddParentId(nodeId).
		Build()
	if err := txn.Delete(key); err != nil {
		return err
	}
	return txn.Commit()
}

func (repo *VoiceRepo) ListNodeAudioTags(limit *uint64, cursor *string) (signed [][]byte, next string, err error) {
	txn, err := repo.db.NewReadTxn()
	if err != nil {
		return nil, "", err
	}
	defer txn.Rollback()

	prefix := local_store.NewPrefixBuilder(VoiceRepoName).
		AddRootID(nodeAudioTagsSubNamespace).
		Build()
	items, next, err := txn.List(prefix, limit, cursor)
	if err != nil {
		return nil, "", err
	}
	for _, item := range items {
		signed = append(signed, item.Value)
	}
	return signed, next, nil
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

// getOrder returns the voices of the user in the order set by hand.
func (repo *VoiceRepo) getOrder(txn local_store.WarpTransactioner, userId string) (voiceIds []string, err error) {
	if userId == "" {
		return nil, local_store.DBError("empty user id")
	}
	key := local_store.NewPrefixBuilder(VoiceRepoName).
		AddRootID(voiceOrderSubNamespace).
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

func (repo *VoiceRepo) setOrder(txn local_store.WarpTransactioner, userId string, voiceIds []string, ttl time.Duration) error {
	bt, err := json.Marshal(voiceIds)
	if err != nil {
		return err
	}
	key := local_store.NewPrefixBuilder(VoiceRepoName).
		AddRootID(voiceOrderSubNamespace).
		AddParentId(userId).
		Build()
	return txn.SetWithTTL(key, bt, ttl)
}

func (repo *VoiceRepo) listInOrder(txn local_store.WarpTransactioner, userId string) ([]domain.Voice, error) {
	voiceIds, err := repo.getOrder(txn, userId)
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

// listBySpeaker groups the voices by speaker and album, and keeps the order set by hand inside a group.
func (repo *VoiceRepo) listBySpeaker(userId string) ([]domain.Voice, error) {
	txn, err := repo.db.NewReadTxn()
	if err != nil {
		return nil, err
	}
	defer txn.Rollback()

	voices, err := repo.listInOrder(txn, userId)
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(voices, func(a, b domain.Voice) int {
		return cmp.Or(compareNames(a.Speaker, b.Speaker), compareNames(a.Album, b.Album))
	})
	return voices, nil
}

func (repo *VoiceRepo) listUpdates(txn local_store.WarpTransactioner) (voices []domain.Voice, err error) {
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
func cutVoicesPage(voices []domain.Voice, limit *uint64, cursor *string) (page []domain.Voice, next string, err error) {
	size := defaultVoicesPage
	if limit != nil && *limit > 0 {
		size = int(min(*limit, maxVoicesPage)) //#nosec
	}
	from := 0
	if cursor != nil && *cursor == local_store.EndCursor {
		return []domain.Voice{}, local_store.EndCursor, nil
	}
	if cursor != nil && *cursor != "" {
		from, err = strconv.Atoi(*cursor)
	}
	if err != nil || from < 0 {
		return nil, "", local_store.DBError("malformed cursor")
	}
	from = min(from, len(voices))
	to := min(from+size, len(voices))
	if to == len(voices) {
		return voices[from:to], local_store.EndCursor, nil
	}
	return voices[from:to], strconv.Itoa(to), nil
}
