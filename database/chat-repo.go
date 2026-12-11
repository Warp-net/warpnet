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
	"sync"
	"time"

	"github.com/Warp-net/warpnet/database/local-store"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/json"
	"github.com/oklog/ulid/v2"
)

var (
	ErrChatNotFound    = local_store.DBError("chat not found")
	ErrMessageNotFound = local_store.DBError("message not found")
)

const (
	ChatNamespace     = "/CHATS"
	MessageNamespace  = "/MESSAGES"
	NonceSubNamespace = "NONCE"
)

type ChatStorer interface {
	NewTxn() (local_store.WarpTransactioner, error)
}

type ChatRepo struct {
	db ChatStorer
	mx *sync.Mutex
}

func NewChatRepo(db ChatStorer) *ChatRepo {
	return &ChatRepo{db: db, mx: new(sync.Mutex)}
}

func (repo *ChatRepo) CreateChat(chatId *string, ownerId, otherUserId string) (chat domain.Chat, err error) {
	if ownerId == "" || otherUserId == "" {
		return domain.Chat{}, local_store.DBError("user ID or other user ID is empty")
	}

	repo.mx.Lock()
	defer repo.mx.Unlock()

	txn, err := repo.db.NewTxn()
	if err != nil {
		return domain.Chat{}, err
	}
	defer txn.Rollback()

	if chatId == nil || *chatId == "" {
		chatId = new(string)
		*chatId = repo.composeChatId(ownerId, otherUserId)
	}
	fixedUserChatKey := local_store.NewPrefixBuilder(ChatNamespace).
		AddRootID(*chatId).
		AddRange(local_store.FixedRangeKey).
		Build()

	sortableUserChatKey := local_store.NewPrefixBuilder(ChatNamespace).
		AddRootID(*chatId).
		AddReversedTimestamp(time.Now()).
		Build()

	chat.Id = *chatId

	// check if already exist
	existingSortableKey, err := txn.Get(fixedUserChatKey)
	if err != nil && !local_store.IsNotFoundError(err) {
		return chat, err
	}
	if err == nil && len(existingSortableKey) > 0 {
		bt, err := txn.Get(local_store.DatabaseKey(existingSortableKey))
		if err != nil && !local_store.IsNotFoundError(err) {
			return chat, err
		}
		if err == nil {
			if err = json.Unmarshal(bt, &chat); err != nil {
				return chat, err
			}
			return chat, txn.Commit()
		}
	}

	// create new chat
	chat = domain.Chat{
		CreatedAt:   time.Now(),
		Id:          *chatId,
		OtherUserId: otherUserId,
		UpdatedAt:   time.Now(),
		OwnerId:     ownerId,
	}

	data, err := json.Marshal(chat)
	if err != nil {
		return chat, err
	}
	err = txn.Set(fixedUserChatKey, sortableUserChatKey.Bytes())
	if err != nil {
		return chat, err
	}
	err = txn.Set(sortableUserChatKey, data)
	if err != nil {
		return chat, err
	}
	return chat, txn.Commit()
}

func (repo *ChatRepo) DeleteChat(chatId string) error {
	if chatId == "" {
		return local_store.DBError("chat ID is empty")
	}

	txn, err := repo.db.NewTxn()
	if err != nil {
		return err
	}
	defer txn.Rollback()

	fixedUserChatKey := local_store.NewPrefixBuilder(ChatNamespace).
		AddRootID(chatId).
		AddRange(local_store.FixedRangeKey).
		Build()

	sortableKey, err := txn.Get(fixedUserChatKey)
	if err != nil && !local_store.IsNotFoundError(err) {
		return err
	}
	if len(sortableKey) == 0 {
		return ErrChatNotFound
	}
	if err := txn.Delete(fixedUserChatKey); err != nil {
		return err
	}
	if err := txn.Delete(local_store.DatabaseKey(sortableKey)); err != nil {
		return err
	}

	return txn.Commit()
}

func (repo *ChatRepo) GetChat(chatId string) (chat domain.Chat, err error) {
	if chatId == "" {
		return chat, local_store.DBError("chat ID is empty")
	}

	txn, err := repo.db.NewTxn()
	if err != nil {
		return chat, err
	}
	defer txn.Rollback()

	fixedUserChatKey := local_store.NewPrefixBuilder(ChatNamespace).
		AddRootID(chatId).
		AddRange(local_store.FixedRangeKey).
		Build()

	sortableKey, err := txn.Get(fixedUserChatKey)
	if err != nil && !local_store.IsNotFoundError(err) {
		return chat, err
	}
	if len(sortableKey) == 0 {
		return chat, ErrChatNotFound
	}
	bt, err := txn.Get(local_store.DatabaseKey(sortableKey))
	if err != nil && !local_store.IsNotFoundError(err) {
		return chat, err
	}

	if err = json.Unmarshal(bt, &chat); err != nil {
		return chat, err
	}
	return chat, txn.Commit()
}

func (repo *ChatRepo) IsParticipants(ownerId, otherUserId string) bool {
	if ownerId == "" || otherUserId == "" {
		return false
	}
	if len(ownerId) <= ulidRandomPartOffset || len(otherUserId) <= ulidRandomPartOffset {
		return false
	}

	chat, err := repo.GetChat(repo.composeChatId(ownerId, otherUserId))
	if err != nil {
		return false
	}

	// The composed ID carries only the random tail of each ULID, so a hit on
	// the key is not proof of membership on its own.
	return isChatMember(chat, ownerId) && isChatMember(chat, otherUserId)
}

func isChatMember(chat domain.Chat, userId string) bool {
	return chat.OwnerId == userId || chat.OtherUserId == userId
}

func (repo *ChatRepo) GetUserChats(userId string, limit *uint64, cursor *string) ([]domain.Chat, string, error) {
	if userId == "" {
		return []domain.Chat{}, "", local_store.DBError("ID cannot be blank")
	}

	prefix := local_store.NewPrefixBuilder(ChatNamespace).Build()

	txn, err := repo.db.NewTxn()
	if err != nil {
		return []domain.Chat{}, "", err
	}
	defer txn.Rollback()

	items, cur, err := txn.List(prefix, limit, cursor)
	if err != nil {
		return []domain.Chat{}, cur, err
	}

	if err := txn.Commit(); err != nil {
		return []domain.Chat{}, cur, err
	}

	chats := make([]domain.Chat, 0, len(items))
	for _, item := range items {
		var chat domain.Chat
		err = json.Unmarshal(item.Value, &chat)
		if err != nil {
			err = fmt.Errorf(
				"failed to unmarshal chat: key: %s, value: %s, message: %w",
				item.Key, item.Value, err,
			)
			return chats, cur, err
		}
		chats = append(chats, chat)
	}

	return chats, cur, nil
}

func (repo *ChatRepo) CreateMessage(msg domain.ChatMessage) (domain.ChatMessage, error) {
	if msg.IsEmpty() {
		return msg, local_store.DBError("empty message")
	}
	if msg.ChatId == "" {
		return msg, local_store.DBError("chat ID is empty")
	}

	repo.mx.Lock()
	defer repo.mx.Unlock()

	if msg.CreatedAt.IsZero() {
		msg.CreatedAt = time.Now()
	}
	if msg.Id == "" {
		msg.Id = ulid.Make().String()
	}

	fixedKey := local_store.NewPrefixBuilder(MessageNamespace).
		AddRootID(msg.ChatId).
		AddRange(local_store.FixedRangeKey).
		AddParentId(msg.Id).
		Build()

	sortableKey := local_store.NewPrefixBuilder(MessageNamespace).
		AddRootID(msg.ChatId).
		AddReversedTimestamp(msg.CreatedAt).
		AddParentId(msg.Id).
		Build()

	data, err := json.Marshal(msg)
	if err != nil {
		return msg, fmt.Errorf("message: marshal: %w", err)
	}

	txn, err := repo.db.NewTxn()
	if err != nil {
		return msg, err
	}
	defer txn.Rollback()

	existingSortable, err := txn.Get(fixedKey)
	if err != nil && !local_store.IsNotFoundError(err) {
		return msg, err
	}
	if len(existingSortable) > 0 {
		bt, getErr := txn.Get(local_store.DatabaseKey(existingSortable))
		if getErr != nil && !local_store.IsNotFoundError(getErr) {
			return msg, getErr
		}
		var existing domain.ChatMessage
		if getErr == nil {
			if unmErr := json.Unmarshal(bt, &existing); unmErr == nil {
				return existing, txn.Commit()
			}
		}
	}

	if err = txn.Set(fixedKey, sortableKey.Bytes()); err != nil {
		return msg, err
	}
	err = txn.Set(sortableKey, data)
	if err != nil {
		return msg, err
	}
	if err = repo.bumpChatPreview(txn, msg); err != nil {
		return msg, err
	}
	return msg, txn.Commit()
}

const lastMessagePreviewLimit = 128

// bumpChatPreview stores the latest message text and time on the chat record
// so the chat list can render previews and sort by recency.
func (repo *ChatRepo) bumpChatPreview(txn local_store.WarpTransactioner, msg domain.ChatMessage) error {
	fixedChatKey := local_store.NewPrefixBuilder(ChatNamespace).
		AddRootID(msg.ChatId).
		AddRange(local_store.FixedRangeKey).
		Build()

	sortableKey, err := txn.Get(fixedChatKey)
	if err != nil && !local_store.IsNotFoundError(err) {
		return err
	}
	if len(sortableKey) == 0 { // message stored before its chat record exists
		return nil
	}
	bt, err := txn.Get(local_store.DatabaseKey(sortableKey))
	if err != nil {
		if local_store.IsNotFoundError(err) {
			return nil
		}
		return err
	}
	var chat domain.Chat
	if err := json.Unmarshal(bt, &chat); err != nil {
		return err
	}

	preview := msg.Text
	if preview == "" && (len(msg.ImageKeys) > 0 || msg.VideoKey != nil) {
		preview = "Attachment"
	}
	if runes := []rune(preview); len(runes) > lastMessagePreviewLimit {
		preview = string(runes[:lastMessagePreviewLimit])
	}
	chat.LastMessage = preview
	chat.UpdatedAt = msg.CreatedAt

	data, err := json.Marshal(chat)
	if err != nil {
		return err
	}
	return txn.Set(local_store.DatabaseKey(sortableKey), data)
}

func (repo *ChatRepo) ListMessages(chatId string, limit *uint64, cursor *string) ([]domain.ChatMessage, string, error) {
	if chatId == "" {
		return nil, "", local_store.DBError("chat ID cannot be blank")
	}

	prefix := local_store.NewPrefixBuilder(MessageNamespace).
		AddRootID(chatId).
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
		return nil, cur, err
	}

	chatsMsgs := make([]domain.ChatMessage, 0, len(items))
	for _, item := range items {
		var chatMsg domain.ChatMessage
		err = json.Unmarshal(item.Value, &chatMsg)
		if err != nil {
			return nil, "", err
		}
		chatsMsgs = append(chatsMsgs, chatMsg)
	}

	return chatsMsgs, cur, nil
}

func (repo *ChatRepo) GetMessage(chatId, id string) (m domain.ChatMessage, err error) {
	if chatId == "" || id == "" {
		return m, local_store.DBError("chatId or id cannot be blank")
	}
	fixedKey := local_store.NewPrefixBuilder(MessageNamespace).
		AddRootID(chatId).
		AddRange(local_store.FixedRangeKey).
		AddParentId(id).
		Build()

	txn, err := repo.db.NewTxn()
	if err != nil {
		return m, err
	}
	defer txn.Rollback()

	sortableKey, err := txn.Get(fixedKey)
	if err != nil && !local_store.IsNotFoundError(err) {
		return m, err
	}
	if len(sortableKey) == 0 {
		return m, ErrMessageNotFound
	}

	data, err := txn.Get(local_store.DatabaseKey(sortableKey))
	if err != nil && !local_store.IsNotFoundError(err) {
		return m, err
	}

	if err := txn.Commit(); err != nil {
		return m, err
	}

	err = json.Unmarshal(data, &m)
	if err != nil {
		return m, err
	}
	return m, nil
}

func (repo *ChatRepo) SetMessageStatus(chatId, id string, status domain.DeliveryStatus) error {
	if chatId == "" || id == "" {
		return local_store.DBError("chatId or id cannot be blank")
	}
	fixedKey := local_store.NewPrefixBuilder(MessageNamespace).
		AddRootID(chatId).
		AddRange(local_store.FixedRangeKey).
		AddParentId(id).
		Build()

	repo.mx.Lock()
	defer repo.mx.Unlock()

	txn, err := repo.db.NewTxn()
	if err != nil {
		return err
	}
	defer txn.Rollback()

	sortableKey, err := txn.Get(fixedKey)
	if local_store.IsNotFoundError(err) || (err == nil && len(sortableKey) == 0) {
		return ErrMessageNotFound
	}
	if err != nil {
		return err
	}
	data, err := txn.Get(local_store.DatabaseKey(sortableKey))
	if local_store.IsNotFoundError(err) {
		return ErrMessageNotFound
	}
	if err != nil {
		return err
	}

	var m domain.ChatMessage
	if err := json.Unmarshal(data, &m); err != nil {
		return err
	}
	if m.Status == status {
		return txn.Commit()
	}
	m.Status = status
	if data, err = json.Marshal(m); err != nil {
		return err
	}
	if err := txn.Set(local_store.DatabaseKey(sortableKey), data); err != nil {
		return err
	}
	return txn.Commit()
}

func (repo *ChatRepo) DeleteMessage(chatId, id string) error {
	fixedKey := local_store.NewPrefixBuilder(MessageNamespace).
		AddRootID(chatId).
		AddRange(local_store.FixedRangeKey).
		AddParentId(id).
		Build()

	txn, err := repo.db.NewTxn()
	if err != nil {
		return err
	}
	defer txn.Rollback()

	sortableKey, err := txn.Get(fixedKey)
	if err != nil && !local_store.IsNotFoundError(err) {
		return err
	}
	if len(sortableKey) == 0 {
		return ErrMessageNotFound
	}
	if err = txn.Delete(fixedKey); err != nil {
		return err
	}
	if err = txn.Delete(local_store.DatabaseKey(sortableKey)); err != nil {
		return err
	}

	return txn.Commit()
}

const ulidRandomPartOffset = 14

// TODO access this approach
// ULID consist of 26 symbols: first 10 symbols contain timestamp, last ones - random
func (repo *ChatRepo) composeChatId(ownerId, otherUserId string) string {
	randomPartOwnerId := ownerId[ulidRandomPartOffset:]
	randomPartOtherId := otherUserId[ulidRandomPartOffset:]
	if randomPartOwnerId > randomPartOtherId {
		randomPartOwnerId, randomPartOtherId = randomPartOtherId, randomPartOwnerId
	}
	return fmt.Sprintf("%s:%s", randomPartOwnerId, randomPartOtherId)
}
