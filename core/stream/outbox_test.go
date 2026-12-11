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
package stream

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/oklog/ulid/v2"
	"github.com/stretchr/testify/require"
)

const testPeerA = "12D3KooWT37h7ojLbHwwFdzHeRakaP8cyakXYPspK7kVsWYNCY1x"

const testPeerB = "12D3KooWRqJrnUdkzB6YaPaJ5oxtBVsqZ3XpH1FkMkFg2nNYk7ws"

const (
	routeMessage  = WarpRoute("/public/post/message/0.0.0")
	routeReaction = WarpRoute("/public/post/react/0.0.0")
	routeFollow   = WarpRoute("/public/post/follow/0.0.0")
	routeUnfollow = WarpRoute("/public/post/unfollow/0.0.0")
	routeGetUser  = WarpRoute("/public/get/user/0.0.0")
)

type fakeStore struct {
	mu    sync.Mutex
	items map[string][]event.Message
}

func newFakeStore() *fakeStore { return &fakeStore{items: map[string][]event.Message{}} }

func (r *fakeStore) Enqueue(dest, route string, payload []byte) (event.Message, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e := event.Message{MessageId: ulid.Make().String(), Destination: route, Body: payload}
	r.items[dest] = append(r.items[dest], e)
	return e, nil
}

func (r *fakeStore) ListByNode(dest string) ([]event.Message, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]event.Message, len(r.items[dest]))
	copy(out, r.items[dest])
	return out, nil
}

func (r *fakeStore) Delete(dest, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cur := r.items[dest]
	for i, e := range cur {
		if string(e.MessageId) == id {
			r.items[dest] = append(cur[:i], cur[i+1:]...)
			break
		}
	}
	if len(r.items[dest]) == 0 {
		delete(r.items, dest)
	}
	return nil
}

func (r *fakeStore) ListNodes() ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	nodes := make([]string, 0, len(r.items))
	for n := range r.items {
		nodes = append(nodes, n)
	}
	return nodes, nil
}

type fakeSender struct {
	mu        sync.Mutex
	results   []error
	responses [][]byte
	sentTo    []WarpRoute
	calls     int
}

func (s *fakeSender) Send(peerAddr warpnet.WarpAddrInfo, r WarpRoute, data []byte) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	s.sentTo = append(s.sentTo, r)
	var err error
	if len(s.results) > 0 {
		err = s.results[0]
		s.results = s.results[1:]
	}
	var response []byte
	if len(s.responses) > 0 {
		response = s.responses[0]
		s.responses = s.responses[1:]
	}
	return response, err
}

func (s *fakeSender) routes() []WarpRoute {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]WarpRoute(nil), s.sentTo...)
}

func (s *fakeSender) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

func newTestOutbox(t *testing.T, store OutboxStore, sender Sender) *Outbox {
	t.Helper()
	o := NewOutbox(context.Background(), store, nil, nil, nil)
	if sender != nil {
		o.mu.Lock()
		o.sender = sender
		o.mu.Unlock()
	}
	t.Cleanup(o.Close)
	return o
}

func TestEnqueueQueuesWriteAndMarksPending(t *testing.T) {
	store := newFakeStore()
	o := newTestOutbox(t, store, nil)

	require.NoError(t, enqueueErr(o.Enqueue(testPeerA, routeMessage, []byte(`{}`))))

	entries, _ := store.ListByNode(testPeerA)
	require.Len(t, entries, 1)
	require.Equal(t, string(routeMessage), entries[0].Destination)
	require.True(t, o.isPending(testPeerA))
	require.False(t, o.isPending(testPeerB), "only the enqueued peer is pending")
}

func TestEnqueueQueuesFollowAgainAfterUnfollow(t *testing.T) {
	store := newFakeStore()
	o := newTestOutbox(t, store, nil)
	payload := []byte(`{"follower_id":"a","following_id":"b"}`)

	require.NoError(t, enqueueErr(o.Enqueue(testPeerA, routeFollow, payload)))
	require.NoError(t, enqueueErr(o.Enqueue(testPeerA, routeUnfollow, payload)))
	require.NoError(t, enqueueErr(o.Enqueue(testPeerA, routeFollow, payload)))

	entries, _ := store.ListByNode(testPeerA)
	require.Len(t, entries, 3)
	require.Equal(t, string(routeFollow), entries[2].Destination, "the last action wins on delivery")
}

func TestEnqueueDedupesIdenticalPending(t *testing.T) {
	store := newFakeStore()
	o := newTestOutbox(t, store, nil)

	first, _ := o.Enqueue(testPeerA, routeMessage, []byte(`{"n":1}`))
	again, _ := o.Enqueue(testPeerA, routeMessage, []byte(`{"n":1}`))
	o.Enqueue(testPeerA, routeMessage, []byte(`{"n":2}`))

	entries, _ := store.ListByNode(testPeerA)
	require.Len(t, entries, 2, "identical (route, payload) queued once")
	require.Equal(t, first, again, "the repeat gets the queued entry's id")

	require.NoError(t, o.Delete(testPeerA, first))
	entries, _ = store.ListByNode(testPeerA)
	require.Len(t, entries, 1)
}

func TestNotifyOnlineFlushesQueued(t *testing.T) {
	store := newFakeStore()
	sender := &fakeSender{results: []error{nil}}
	o := newTestOutbox(t, store, sender)

	o.Enqueue(testPeerA, routeMessage, []byte(`{}`))
	o.NotifyOnline(testPeerA)

	require.Eventually(t, func() bool {
		entries, _ := store.ListByNode(testPeerA)
		return len(entries) == 0 && sender.callCount() == 1
	}, 3*time.Second, 10*time.Millisecond, "presence announcement drains the queue")
}

func TestEnqueueSkipsReads(t *testing.T) {
	store := newFakeStore()
	o := newTestOutbox(t, store, nil)

	_, err := o.Enqueue(testPeerA, routeGetUser, []byte(`{}`))
	require.Error(t, err)

	entries, _ := store.ListByNode(testPeerA)
	require.Empty(t, entries, "GET reads are never queued")
	require.False(t, o.isPending(testPeerA))
}

func TestRunReplaysQueuedFromPreviousRun(t *testing.T) {
	store := newFakeStore()
	mustEnqueue(store, testPeerA, string(routeMessage))

	sender := &fakeSender{results: []error{nil}}
	o := newTestOutbox(t, store, nil)
	o.Run(sender)

	require.Eventually(t, func() bool {
		entries, _ := store.ListByNode(testPeerA)
		return len(entries) == 0 && sender.callCount() == 1
	}, 3*time.Second, 10*time.Millisecond, "startup flush delivers persisted entries")
}

func TestFlushQueuedNodesDeliversToEveryNode(t *testing.T) {
	store := newFakeStore()
	mustEnqueue(store, testPeerA, string(routeFollow))
	mustEnqueue(store, testPeerB, string(routeMessage))

	sender := &fakeSender{results: []error{nil, nil}}
	o := newTestOutbox(t, store, sender)

	o.flushQueuedNodes()

	require.Eventually(t, func() bool {
		nodes, _ := store.ListNodes()
		return len(nodes) == 0 && sender.callCount() == 2
	}, 3*time.Second, 10*time.Millisecond, "a tick retries every queued node, online event or not")
}

func TestFlushDeliversAllAndClearsPending(t *testing.T) {
	store := newFakeStore()
	mustEnqueue(store, testPeerA, string(routeMessage))
	mustEnqueue(store, testPeerA, string(routeReaction))

	sender := &fakeSender{results: []error{nil, nil}}
	o := newTestOutbox(t, store, sender)
	o.mu.Lock()
	o.pending[testPeerA] = struct{}{}
	o.mu.Unlock()

	o.flushNode(testPeerA)

	entries, _ := store.ListByNode(testPeerA)
	require.Empty(t, entries, "all delivered entries deleted")
	require.False(t, o.isPending(testPeerA), "pending cleared after drain")
	require.Equal(t, 2, sender.callCount())
}

func TestFlushStopsOnOfflinePreservingFIFO(t *testing.T) {
	store := newFakeStore()
	mustEnqueue(store, testPeerA, string(routeMessage))
	mustEnqueue(store, testPeerA, string(routeReaction))
	mustEnqueue(store, testPeerA, string(routeFollow))

	sender := &fakeSender{results: []error{nil, warpnet.ErrNodeIsOffline}}
	o := newTestOutbox(t, store, sender)

	o.flushNode(testPeerA)

	entries, _ := store.ListByNode(testPeerA)
	require.Len(t, entries, 2, "only the first delivered; rest kept")
	require.Equal(t, string(routeReaction), entries[0].Destination, "FIFO order preserved")
	require.Equal(t, 2, sender.callCount(), "stopped after offline, third not attempted")
}

func TestFlushMarksOnlyConfirmedWritesDelivered(t *testing.T) {
	store := newFakeStore()
	_, _ = store.Enqueue(testPeerA, string(routeMessage), []byte(`{"id":"m1","chat_id":"c1"}`))
	_, _ = store.Enqueue(testPeerA, string(routeMessage), []byte(`{"id":"m2","chat_id":"c1"}`))

	sender := &fakeSender{results: []error{nil, warpnet.ErrNodeIsOffline}}
	o := newTestOutbox(t, store, sender)
	chat := &fakeChatStore{statuses: map[string]string{}}
	o.tweetRepo, o.timelineRepo, o.chatRepo = &fakeTweetStore{}, &fakeTimelineStore{}, chat

	o.flushNode(testPeerA)

	require.Equal(t, map[string]string{"c1/m1": domain.StatusDelivered}, chat.statuses)
}

func TestFlushExpiresStaleWritesWithoutSending(t *testing.T) {
	store := newFakeStore()
	store.items[testPeerA] = []event.Message{{
		MessageId:   ulid.Make().String(),
		Destination: string(routeMessage),
		Body:        []byte(`{"id":"old","chat_id":"c1"}`),
		Timestamp:   time.Now().Add(-outboxMessageTTL - time.Hour),
	}}
	_, _ = store.Enqueue(testPeerA, string(routeMessage), []byte(`{"id":"new","chat_id":"c1"}`))

	sender := &fakeSender{results: []error{nil}}
	o := newTestOutbox(t, store, sender)
	chat := &fakeChatStore{statuses: map[string]string{}}
	o.tweetRepo, o.timelineRepo, o.chatRepo = &fakeTweetStore{}, &fakeTimelineStore{}, chat

	o.flushNode(testPeerA)

	entries, _ := store.ListByNode(testPeerA)
	require.Empty(t, entries)
	require.Equal(t, []WarpRoute{routeMessage}, sender.routes(), "an expired write is not sent")
	require.Equal(t, map[string]string{
		"c1/old": domain.StatusExpired,
		"c1/new": domain.StatusDelivered,
	}, chat.statuses)
}

func TestSetStatusOnTweets(t *testing.T) {
	owner, parent := "owner-1", "parent-1"
	tweets := &fakeTweetStore{statuses: map[string]string{}}
	timeline := &fakeTimelineStore{tweets: map[string]domain.Tweet{"owner-1/retweet-1": {Id: "retweet-1"}}}
	o := NewOutbox(context.Background(), newFakeStore(), tweets, timeline, &fakeChatStore{})
	t.Cleanup(o.Close)

	reply, _ := json.Marshal(domain.Tweet{Id: "reply-1", ParentId: &parent})
	o.setStatus(event.PUBLIC_POST_REPLY, reply, domain.StatusDelivered)
	require.Equal(t, domain.StatusDelivered, tweets.statuses["parent-1/reply-1"])

	retweet, _ := json.Marshal(domain.Tweet{Id: "retweet-1", RetweetedBy: &owner})
	o.setStatus(event.PUBLIC_POST_RETWEET, retweet, domain.StatusExpired)
	require.Equal(t, domain.StatusExpired, timeline.tweets["owner-1/retweet-1"].Status)
}

type fakeTweetStore struct {
	statuses map[string]string
}

func (f *fakeTweetStore) SetStatus(rootId, tweetId, status string) (domain.Tweet, error) {
	f.statuses[rootId+"/"+tweetId] = status
	return domain.Tweet{Id: tweetId, Status: status}, nil
}

type fakeTimelineStore struct {
	tweets map[string]domain.Tweet
}

func (f *fakeTimelineStore) Exists(userId, tweetId string) (bool, error) {
	_, ok := f.tweets[userId+"/"+tweetId]
	return ok, nil
}

func (f *fakeTimelineStore) AddTweetToTimeline(userId string, tweet domain.Tweet) error {
	f.tweets[userId+"/"+tweet.Id] = tweet
	return nil
}

type fakeChatStore struct {
	statuses map[string]string
}

func (f *fakeChatStore) SetMessageStatus(chatId, id, status string) error {
	f.statuses[chatId+"/"+id] = status
	return nil
}

func TestFlushKeepsResponseReadQueued(t *testing.T) {
	store := newFakeStore()
	mustEnqueue(store, testPeerA, string(routeMessage))

	sender := &fakeSender{results: []error{ErrResponseRead}}
	o := newTestOutbox(t, store, sender)

	o.flushNode(testPeerA)

	entries, _ := store.ListByNode(testPeerA)
	require.Len(t, entries, 1, "a lost response does not confirm delivery")
}

func TestFlushKeepsRejectedForTTL(t *testing.T) {
	store := newFakeStore()
	mustEnqueue(store, testPeerA, string(routeMessage))
	mustEnqueue(store, testPeerA, string(routeReaction))

	sender := &fakeSender{results: []error{warpnet.WarpError("rejected"), nil}}
	o := newTestOutbox(t, store, sender)

	o.flushNode(testPeerA)

	entries, _ := store.ListByNode(testPeerA)
	require.Len(t, entries, 1, "rejected message stays queued")
	require.Equal(t, string(routeMessage), entries[0].Destination)
	require.Equal(t, 2, sender.callCount(), "failure doesn't block later messages")
}

func TestFlushKeepsRateLimitedQueued(t *testing.T) {
	store := newFakeStore()
	mustEnqueue(store, testPeerA, string(routeMessage))
	mustEnqueue(store, testPeerA, string(routeMessage))
	mustEnqueue(store, testPeerA, string(routeReaction))

	limited, _ := json.Marshal(event.ResponseError{
		Code: event.RateLimitErrorCode, Message: "too many requests for this route",
	})
	sender := &fakeSender{
		results:   []error{nil, nil},
		responses: [][]byte{limited, nil},
	}
	o := newTestOutbox(t, store, sender)
	o.mu.Lock()
	o.pending[testPeerA] = struct{}{}
	o.mu.Unlock()

	o.flushNode(testPeerA)

	entries, _ := store.ListByNode(testPeerA)
	require.Len(t, entries, 2, "rate limited messages stay queued")
	for _, e := range entries {
		require.Equal(t, string(routeMessage), e.Destination)
	}
	require.Equal(
		t, []WarpRoute{routeMessage, routeReaction}, sender.routes(),
		"the limited route is skipped for the rest of the pass, other routes still flush",
	)
	require.True(t, o.hasQueued(testPeerA), "peer still has work for the next flush")
}

func TestIsRateLimitedResponse(t *testing.T) {
	limited, err := json.Marshal(event.ResponseError{
		Code: event.RateLimitErrorCode, Message: "too many requests",
	})
	require.NoError(t, err)
	require.True(t, IsRateLimited(limited))

	internal, err := json.Marshal(event.ResponseError{Code: 5000, Message: "internal node error"})
	require.NoError(t, err)
	require.False(t, IsRateLimited(internal))

	require.False(t, IsRateLimited([]byte(event.Accepted)))
	require.False(t, IsRateLimited([]byte(`{"tweet_id":"tweet-1"}`)))
	require.False(t, IsRateLimited([]byte("not json")))
	require.False(t, IsRateLimited(nil))
}

func TestFlushNoSenderKeepsEntries(t *testing.T) {
	store := newFakeStore()
	mustEnqueue(store, testPeerA, string(routeMessage))

	o := newTestOutbox(t, store, nil)
	o.flushNode(testPeerA)

	entries, _ := store.ListByNode(testPeerA)
	require.Len(t, entries, 1, "nothing delivered without a sender")
}

func mustEnqueue(store OutboxStore, node, route string) {
	_, _ = store.Enqueue(node, route, []byte(`{}`))
}

func enqueueErr(_ string, err error) error { return err }
