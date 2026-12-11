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

package stream

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"time"

	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	log "github.com/sirupsen/logrus"
	"golang.org/x/sync/singleflight"
)

const (
	outboxTriggerBuffer = 256
	outboxFlushInterval = 5 * time.Minute
	outboxMessageTTL    = 30 * 24 * time.Hour
)

const (
	ErrQueuedInOutbox = warpnet.WarpError("queued in outbox")
	errNotQueued      = warpnet.WarpError("outbox: not queued")
)

type OutboxStore interface {
	Enqueue(destNodeId, route string, payload []byte) (event.Message, error)
	ListByNode(destNodeId string) ([]event.Message, error)
	Delete(destNodeId, messageId string) error
	ListNodes() ([]string, error)
}

type Sender interface {
	Send(peerAddr warpnet.WarpAddrInfo, r WarpRoute, data []byte) ([]byte, error)
}

type OutboxTweetStore interface {
	SetStatus(rootId, tweetId, status string) (domain.Tweet, error)
}

type OutboxTimelineStore interface {
	AddTweetToTimeline(userId string, tweet domain.Tweet) error
	Exists(userID, tweetID string) (bool, error)
}

type OutboxChatStore interface {
	SetMessageStatus(chatId, id, status string) error
}

type Outbox struct {
	ctx          context.Context
	store        OutboxStore
	tweetRepo    OutboxTweetStore
	timelineRepo OutboxTimelineStore
	chatRepo     OutboxChatStore
	sf           singleflight.Group
	trigger      chan string
	stop         chan struct{}
	stopped      sync.Once

	mu      sync.RWMutex
	sender  Sender
	pending map[string]struct{}
}

func NewOutbox(
	ctx context.Context,
	store OutboxStore,
	tweetRepo OutboxTweetStore,
	timelineRepo OutboxTimelineStore,
	chatRepo OutboxChatStore,
) *Outbox {
	o := &Outbox{
		ctx:          ctx,
		store:        store,
		tweetRepo:    tweetRepo,
		timelineRepo: timelineRepo,
		chatRepo:     chatRepo,
		trigger:      make(chan string, outboxTriggerBuffer),
		stop:         make(chan struct{}),
		pending:      make(map[string]struct{}),
	}
	go o.run()
	return o
}

func (o *Outbox) Run(sender Sender) {
	o.mu.Lock()
	o.sender = sender
	o.mu.Unlock()

	nodes, err := o.store.ListNodes()
	if err != nil {
		log.Errorf("outbox: list queued nodes: %v", err)
		return
	}
	for _, nodeId := range nodes {
		select {
		case o.trigger <- nodeId:
		default:
		}
	}
}

// Delivered reports a write the peer confirmed.
func (o *Outbox) Delivered(route WarpRoute, payload []byte) {
	o.setStatus(route, payload, domain.StatusDelivered)
}

func (o *Outbox) getSender() Sender {
	o.mu.RLock()
	defer o.mu.RUnlock()
	return o.sender
}

// Enqueue stores a write for redelivery and returns its outbox id. A write
// identical to the last queued one is not stored twice: its id is returned.
func (o *Outbox) Enqueue(nodeIdStr string, route WarpRoute, payload []byte) (string, error) {
	if o == nil || nodeIdStr == "" || route.IsGet() {
		return "", errNotQueued
	}
	o.mu.Lock()
	defer o.mu.Unlock()

	queued, err := o.store.ListByNode(nodeIdStr)
	if err != nil {
		log.Warnf("outbox: enqueue: list queued for %s: %v", nodeIdStr, err)
		return "", err
	}
	if n := len(queued); n > 0 {
		last := queued[n-1]
		if last.Destination == string(route) && bytes.Equal(last.Body, payload) {
			return last.MessageId, nil
		}
	}

	msg, err := o.store.Enqueue(nodeIdStr, string(route), payload)
	if err != nil {
		log.Warnf("outbox: enqueue for %s: %v", nodeIdStr, err)
		return "", err
	}
	o.pending[nodeIdStr] = struct{}{}
	return msg.MessageId, nil
}

// Delete removes a write the peer confirmed.
func (o *Outbox) Delete(nodeIdStr, messageId string) error {
	if o == nil {
		return nil
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.store.Delete(nodeIdStr, messageId)
}

func (o *Outbox) NotifyOnline(nodeId string) {
	if nodeId == "" {
		return
	}
	select {
	case o.trigger <- nodeId:
	default:
	}
}

func (o *Outbox) Close() {
	o.stopped.Do(func() { close(o.stop) })
}

func (o *Outbox) run() {
	ticker := time.NewTicker(outboxFlushInterval)
	defer ticker.Stop()

	for {
		select {
		case <-o.ctx.Done():
			return
		case <-o.stop:
			return
		case <-ticker.C:
			o.flushQueuedNodes()
		case nodeId := <-o.trigger:
			if !o.hasQueued(nodeId) {
				continue
			}
			go o.flushNode(nodeId)
		}
	}
}

func (o *Outbox) flushQueuedNodes() {
	nodes, err := o.store.ListNodes()
	if err != nil {
		log.Errorf("outbox: list queued nodes: %v", err)
		return
	}
	for _, nodeId := range nodes {
		go o.flushNode(nodeId)
	}
}

func (o *Outbox) hasQueued(nodeId string) bool {
	o.mu.RLock()
	_, ok := o.pending[nodeId]
	o.mu.RUnlock()
	if ok {
		return true
	}

	messages, err := o.store.ListByNode(nodeId)
	if err != nil || len(messages) == 0 {
		return false
	}
	o.mu.Lock()
	o.pending[nodeId] = struct{}{}
	o.mu.Unlock()
	return true
}

func (o *Outbox) flushNode(nodeId string) {
	if nodeId == "" {
		return
	}
	_, _, _ = o.sf.Do(nodeId, func() (any, error) {
		o.flush(nodeId)
		return nil, nil
	})
}

func (o *Outbox) flush(nodeId string) {
	sender := o.getSender()
	if sender == nil {
		return
	}
	peerID := warpnet.FromStringToPeerID(nodeId)
	if peerID == "" {
		log.Errorf("outbox: malformed queued node id: %s", nodeId)
		return
	}

	messages, err := o.store.ListByNode(nodeId)
	if err != nil {
		log.Errorf("outbox: list queued for %s: %v", nodeId, err)
		return
	}

	limitedRoutes := make(map[string]struct{})

	for _, msg := range messages {
		select {
		case <-o.stop:
			return
		default:
		}
		if o.ctx.Err() != nil {
			return
		}
		if !msg.Timestamp.IsZero() && time.Since(msg.Timestamp) > outboxMessageTTL {
			if delErr := o.store.Delete(nodeId, msg.MessageId); delErr != nil {
				log.Errorf("outbox: delete expired %s/%s: %v", nodeId, msg.MessageId, delErr)
			}
			o.setStatus(WarpRoute(msg.Destination), msg.Body, domain.StatusExpired)
			continue
		}
		if _, ok := limitedRoutes[msg.Destination]; ok {
			continue
		}

		response, err := sender.Send(warpnet.WarpAddrInfo{ID: peerID}, WarpRoute(msg.Destination), msg.Body)
		switch {
		case err == nil:
			if IsRateLimited(response) {
				log.Infof("outbox: %s rate limited %s, keeping it queued", nodeId, msg.Destination)
				limitedRoutes[msg.Destination] = struct{}{}
				continue
			}
			if delErr := o.store.Delete(nodeId, msg.MessageId); delErr != nil {
				log.Errorf("outbox: delete delivered %s/%s: %v", nodeId, msg.MessageId, delErr)
			}
			o.Delivered(WarpRoute(msg.Destination), msg.Body)
		case errors.Is(err, warpnet.ErrNodeIsOffline):
			return
		default: // ErrResponseRead too: the request may never have reached the peer's handler
			log.Warnf("outbox: redeliver %s/%s: %v", nodeId, msg.MessageId, err)
		}
	}

	o.clearIfDrained(nodeId)
}

// IsRateLimited reports whether a peer answered with a rate limit error.
func IsRateLimited(response []byte) bool {
	if len(response) == 0 {
		return false
	}
	var respErr event.ResponseError
	if err := json.Unmarshal(response, &respErr); err != nil {
		return false
	}
	return respErr.Code == event.RateLimitErrorCode
}

func (o *Outbox) clearIfDrained(nodeId string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	messages, err := o.store.ListByNode(nodeId)
	if err == nil && len(messages) == 0 {
		delete(o.pending, nodeId)
	}
}

func (o *Outbox) setStatus(route WarpRoute, payload []byte, status string) {
	if o == nil || o.tweetRepo == nil || o.timelineRepo == nil || o.chatRepo == nil {
		return
	}
	var err error
	switch route {
	case event.PUBLIC_POST_REPLY:
		var reply domain.Tweet
		if err = json.Unmarshal(payload, &reply); err != nil || reply.ParentId == nil {
			break
		}
		_, err = o.tweetRepo.SetStatus(*reply.ParentId, reply.Id, status)
	case event.PUBLIC_POST_RETWEET:
		var retweet domain.Tweet
		if err = json.Unmarshal(payload, &retweet); err != nil || retweet.RetweetedBy == nil {
			break
		}
		userId := *retweet.RetweetedBy
		if retweet, err = o.tweetRepo.SetStatus(userId, retweet.Id, status); err != nil {
			break
		}
		var isInTimeline bool
		if isInTimeline, err = o.timelineRepo.Exists(userId, retweet.Id); err == nil && isInTimeline {
			err = o.timelineRepo.AddTweetToTimeline(userId, retweet)
		}
	case event.PUBLIC_POST_MESSAGE:
		var msg domain.ChatMessage
		if err = json.Unmarshal(payload, &msg); err != nil {
			break
		}
		err = o.chatRepo.SetMessageStatus(msg.ChatId, msg.Id, status)
	}
	if err != nil {
		log.Warnf("outbox: set %s status %s: %v", route, status, err)
	}
}

func (o *Outbox) isPending(nodeId string) bool {
	o.mu.RLock()
	defer o.mu.RUnlock()
	_, ok := o.pending[nodeId]
	return ok
}
