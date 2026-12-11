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

//nolint:all
package database

import (
	"testing"

	local_store "github.com/Warp-net/warpnet/database/local-store"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/oklog/ulid/v2"
	"github.com/stretchr/testify/suite"
)

type OutboxRepoSuite struct {
	suite.Suite

	repo *OutboxRepo
	db   *local_store.DB
}

func (s *OutboxRepoSuite) SetupTest() {
	db, err := local_store.New("", local_store.DefaultOptions().WithInMemory(true))
	s.Require().NoError(err)
	s.Require().NoError(NewAuthRepo(db, "test").Authenticate("test", "test"))
	s.db = db
	s.repo = NewOutboxRepo(db, nil, nil, nil)
}

func (s *OutboxRepoSuite) TearDownTest() {
	s.db.Close()
}

func (s *OutboxRepoSuite) TestEnqueueAndListFIFO() {
	node := ulid.Make().String()

	first, err := s.repo.Enqueue(node, "/public/post/message/0.0.0", []byte(`{"n":1}`))
	s.Require().NoError(err)
	second, err := s.repo.Enqueue(node, "/public/post/react/0.0.0", []byte(`{"n":2}`))
	s.Require().NoError(err)

	entries, err := s.repo.ListByNode(node)
	s.Require().NoError(err)
	s.Require().Len(entries, 2)
	s.Equal(first.MessageId, entries[0].MessageId)
	s.Equal(second.MessageId, entries[1].MessageId)
	s.Equal([]byte(`{"n":1}`), []byte(entries[0].Body))
	s.Equal("/public/post/react/0.0.0", entries[1].Destination)
}

func (s *OutboxRepoSuite) TestDelete() {
	node := ulid.Make().String()
	entry, err := s.repo.Enqueue(node, "/public/post/message/0.0.0", []byte(`{}`))
	s.Require().NoError(err)

	s.Require().NoError(s.repo.Delete(node, entry.MessageId))

	entries, err := s.repo.ListByNode(node)
	s.Require().NoError(err)
	s.Empty(entries)
}

func (s *OutboxRepoSuite) TestListNodesDistinct() {
	nodeA := ulid.Make().String()
	nodeB := ulid.Make().String()

	_, err := s.repo.Enqueue(nodeA, "/public/post/message/0.0.0", []byte(`{}`))
	s.Require().NoError(err)
	_, err = s.repo.Enqueue(nodeA, "/public/post/react/0.0.0", []byte(`{}`))
	s.Require().NoError(err)
	_, err = s.repo.Enqueue(nodeB, "/public/post/message/0.0.0", []byte(`{}`))
	s.Require().NoError(err)

	nodes, err := s.repo.ListNodes()
	s.Require().NoError(err)
	s.ElementsMatch([]string{nodeA, nodeB}, nodes)
}

func (s *OutboxRepoSuite) TestListByNodeBeyondDefaultPage() {
	node := ulid.Make().String()
	const total = 45

	for i := 0; i < total; i++ {
		_, err := s.repo.Enqueue(node, "/public/post/message/0.0.0", []byte(`{}`))
		s.Require().NoError(err)
	}

	entries, err := s.repo.ListByNode(node)
	s.Require().NoError(err)
	s.Len(entries, total, "pagination returns every queued entry")
}

func (s *OutboxRepoSuite) TestListNodesBeyondDefaultPage() {
	nodeA := "A" + ulid.Make().String()
	nodeB := "Z" + ulid.Make().String()
	for i := 0; i < 25; i++ {
		_, err := s.repo.Enqueue(nodeA, "/public/post/message/0.0.0", []byte(`{}`))
		s.Require().NoError(err)
	}
	_, err := s.repo.Enqueue(nodeB, "/public/post/message/0.0.0", []byte(`{}`))
	s.Require().NoError(err)

	nodes, err := s.repo.ListNodes()
	s.Require().NoError(err)
	s.ElementsMatch([]string{nodeA, nodeB}, nodes)
}

func (s *OutboxRepoSuite) TestListByNodeEmpty() {
	entries, err := s.repo.ListByNode(ulid.Make().String())
	s.Require().NoError(err)
	s.Empty(entries)
}

func (s *OutboxRepoSuite) TestDeleteAndExpireSetStatus() {
	tweetRepo := NewTweetRepo(s.db, nil)
	chatRepo := NewChatRepo(s.db)
	repo := NewOutboxRepo(s.db, tweetRepo, NewTimelineRepo(s.db), chatRepo)
	node := ulid.Make().String()

	parentId := ulid.Make().String()
	reply, err := tweetRepo.AddReply(domain.Tweet{
		Id: ulid.Make().String(), ParentId: &parentId, RootId: parentId, UserId: "owner", Text: "hi",
		Status: domain.StatusPending,
	}, true)
	s.Require().NoError(err)
	body, _ := json.Marshal(reply)
	queued, err := repo.Enqueue(node, event.PUBLIC_POST_REPLY, body)
	s.Require().NoError(err)

	s.Require().NoError(repo.Delete(node, string(queued.MessageId)))
	got, err := tweetRepo.GetReply(parentId, reply.Id)
	s.Require().NoError(err)
	s.Equal(domain.StatusDelivered, got.Status)

	chat, err := chatRepo.CreateChat(nil, testUserID, ulid.Make().String())
	s.Require().NoError(err)
	msg, err := chatRepo.CreateMessage(domain.ChatMessage{ChatId: chat.Id, Text: "hi", Status: domain.StatusPending})
	s.Require().NoError(err)
	body, _ = json.Marshal(msg)
	queued, err = repo.Enqueue(node, event.PUBLIC_POST_MESSAGE, body)
	s.Require().NoError(err)

	s.Require().NoError(repo.Expire(node, string(queued.MessageId)))
	gotMsg, err := chatRepo.GetMessage(chat.Id, msg.Id)
	s.Require().NoError(err)
	s.Equal(domain.StatusExpired, gotMsg.Status)

	left, err := repo.ListByNode(node)
	s.Require().NoError(err)
	s.Empty(left)
}

func TestOutboxRepoSuite(t *testing.T) {
	suite.Run(t, new(OutboxRepoSuite))
}
