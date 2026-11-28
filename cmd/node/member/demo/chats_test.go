// Copyright 2025 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"testing"
	"time"

	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	ownerId = "01M8J6NJXQ4TQ29YQ7B54KFQ9Q"
	otherId = "01M7SYABCDEFGHJKMNPQRSTVWX"
)

// chatNode stores one chat with one message someone else sent.
type chatNode struct{ fakeNode }

var storedAt = time.Now().Add(-time.Minute)

func (n *chatNode) SelfStream(from, to warpnet.WarpPeerID, path stream.WarpRoute, data any) ([]byte, error) {
	_, _ = n.fakeNode.SelfStream(from, to, path, data)
	id, _ := chatId(ownerId, otherId)
	switch path {
	case event.PRIVATE_GET_CHATS:
		return json.Marshal(event.ChatsResponse{Cursor: "end", Chats: []domain.Chat{
			{Id: id, OwnerId: otherId, OtherUserId: ownerId, LastMessage: "hi demo", UpdatedAt: storedAt},
		}})
	case event.PRIVATE_GET_MESSAGES:
		return json.Marshal(event.ChatMessagesResponse{ChatId: id, Cursor: "end", Messages: []domain.ChatMessage{
			{Id: "stored", ChatId: id, SenderId: otherId, ReceiverId: ownerId, Text: "hi demo", CreatedAt: storedAt},
		}})
	}
	return []byte(`{"ok":true}`), nil
}

func ask(t *testing.T, n Node, path stream.WarpRoute, body, out any) {
	t.Helper()
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	resp, err := n.SelfStream("", "", path, event.Message{Body: raw})
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(resp, out))
}

func TestNode_VisitorsMessagesNeverLeaveTheDemo(t *testing.T) {
	inner := &chatNode{}
	n := NewNode(inner, ownerId)

	var chat domain.Chat
	ask(t, n, event.PUBLIC_POST_CHAT, event.NewChatEvent{OwnerId: ownerId, OtherUserId: otherId}, &chat)
	id, _ := chatId(ownerId, otherId)
	assert.Equal(t, id, chat.Id, "the id the node would give the chat")

	var sent domain.ChatMessage
	ask(t, n, event.PUBLIC_POST_MESSAGE, domain.ChatMessage{ChatId: id, SenderId: ownerId, ReceiverId: otherId, Text: "hello"}, &sent)
	assert.NotEmpty(t, sent.Id)
	assert.Empty(t, inner.calls, "nothing reaches the node, so nothing reaches the other user")

	var chats event.ChatsResponse
	ask(t, n, event.PRIVATE_GET_CHATS, event.GetAllChatsEvent{UserId: ownerId}, &chats)
	require.Len(t, chats.Chats, 1, "the stored chat and the visitors' are one")
	assert.Equal(t, "hello", chats.Chats[0].LastMessage)

	var messages event.ChatMessagesResponse
	ask(t, n, event.PRIVATE_GET_MESSAGES, event.GetAllMessagesEvent{ChatId: id}, &messages)
	require.Len(t, messages.Messages, 2)
	assert.Equal(t, sent.Id, messages.Messages[0].Id)
	assert.Equal(t, "stored", messages.Messages[1].Id)

	var refused event.ResponseError
	ask(t, n, event.PRIVATE_DELETE_MESSAGE, event.DeleteMessageEvent{ChatId: id, Id: "stored"}, &refused)
	assert.Equal(t, 403, refused.Code, "what others sent stays")
	resp, err := n.SelfStream("", "", event.PRIVATE_DELETE_MESSAGE, event.Message{Body: mustJSON(t, event.DeleteMessageEvent{ChatId: id, Id: sent.Id})})
	require.NoError(t, err)
	assert.Equal(t, event.Accepted, string(resp))
}

func TestNode_RefusesInvalidMessages(t *testing.T) {
	n := NewNode(&chatNode{}, ownerId)
	id, _ := chatId(ownerId, otherId)
	for _, m := range []domain.ChatMessage{
		{ChatId: "nocolon", SenderId: ownerId, ReceiverId: otherId, Text: "x"},
		{ChatId: id, SenderId: ownerId, ReceiverId: otherId},
		{ChatId: id, SenderId: ownerId, ReceiverId: otherId, Text: string(make([]rune, messageRuneLimit+1))},
	} {
		var e event.ResponseError
		ask(t, n, event.PUBLIC_POST_MESSAGE, m, &e)
		assert.Equal(t, 400, e.Code)
	}
	assert.Empty(t, n.chats.list())
}

func TestGuestChats_ExpireAfterTheLastMessage(t *testing.T) {
	g := newGuestChats()
	now := time.Now()
	g.now = func() time.Time { return now }
	id, _ := chatId(ownerId, otherId)
	g.add(domain.ChatMessage{ChatId: id, SenderId: ownerId, ReceiverId: otherId, Text: "a"})

	now = now.Add(guestTTL - time.Minute)
	g.add(domain.ChatMessage{ChatId: id, SenderId: ownerId, ReceiverId: otherId, Text: "b"})
	now = now.Add(2 * time.Minute)
	assert.Len(t, g.messages(id), 1)
	assert.Len(t, g.list(), 1, "the chat lives on with its last message")

	now = now.Add(guestTTL)
	assert.Empty(t, g.list())
	assert.Empty(t, g.messages(id))
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	return raw
}
