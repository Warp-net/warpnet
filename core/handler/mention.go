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

package handler

import (
	"errors"
	"regexp"
	"strings"

	"github.com/Warp-net/warpnet/core/authorship"
	"github.com/Warp-net/warpnet/core/bridge"
	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	log "github.com/sirupsen/logrus"
)

// The last group tells a bridged handle (@name@host) from a Warpnet mention.
var mentionRe = regexp.MustCompile(`(?:^|[^\p{L}\p{N}_@/])@([\p{L}\p{N}_-]+)(@?)`)

type MentionUserFetcher interface {
	Get(userId string) (user domain.User, err error)
	Search(query string, limit *uint64, cursor *string) ([]domain.User, string, error)
}

type MentionActorFetcher interface {
	Get(userId string) (user domain.User, err error)
	Create(user domain.User) (domain.User, error)
}

type MentionStreamer interface {
	GenericStream(nodeId string, path stream.WarpRoute, data any) (_ []byte, err error)
	NodeInfo() warpnet.NodeInfo
}

type MentionNotifier interface {
	Add(not domain.Notification) error
}

func StreamMentionHandler(
	userRepo MentionActorFetcher,
	notifyRepo MentionNotifier,
	streamer MentionStreamer,
) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[event.MentionEvent]()
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		ev := pool.Get()
		defer pool.Release(ev)
		if err := json.Unmarshal(buf, ev); err != nil {
			return nil, err
		}
		if ev.UserId == "" {
			return nil, warpnet.WarpError("mention: empty user id")
		}
		if ev.TweetId == "" {
			return nil, warpnet.WarpError("mention: empty tweet id")
		}

		author, err := authorship.VerifyActor(userRepo, streamer, s, ev.UserId)
		if err != nil {
			return nil, err
		}
		ownerId := streamer.NodeInfo().OwnerId
		if ev.UserId == ownerId {
			return event.Accepted, nil
		}

		if err := notifyRepo.Add(domain.Notification{
			Type:        domain.NotificationMentionType,
			Text:        author.Username + " mentioned you",
			RecepientId: ownerId,
			ActorId:     ev.UserId,
			TweetId:     ev.TweetId,
			ParentId:    ev.ParentId,
		}); err != nil {
			return nil, err
		}
		return event.Accepted, nil
	}
}

// notifyMentioned tells the nodes of the users the owner's tweet mentions.
// notifiedId is a user the tweet notifies anyway: the author it replies to or
// quotes. The outbox redelivers to an offline node.
func notifyMentioned(userRepo MentionUserFetcher, streamer MentionStreamer, tweet domain.Tweet, notifiedId string) {
	ownNodeInfo := streamer.NodeInfo()
	ev := event.MentionEvent{UserId: tweet.UserId, TweetId: tweet.Id}
	if tweet.ParentId != nil {
		ev.ParentId = *tweet.ParentId
	}

	for _, user := range mentionedUsers(userRepo, tweet.Text) {
		if user.Id == ownNodeInfo.OwnerId || user.Id == notifiedId {
			continue
		}
		if user.NodeId == "" || user.NodeId == ownNodeInfo.ID.String() {
			continue
		}
		if bridge.IsBridged(user.Network) || user.NodeId == bridge.GatewayNodeID() {
			continue
		}

		resp, err := streamer.GenericStream(user.NodeId, event.PUBLIC_POST_MENTION, ev)
		if errors.Is(err, warpnet.ErrNodeIsOffline) {
			continue
		}
		if err != nil {
			log.Errorf("mention: notifying %s: %v", user.NodeId, err)
			continue
		}
		var possibleError event.ResponseError
		if _ = json.Unmarshal(resp, &possibleError); possibleError.Code != 0 {
			log.Errorf("mention: notifying %s: %s", user.NodeId, possibleError.Message)
		}
	}
}

// mentionedUsers resolves what follows an @: a user id, which the mobile
// clients insert, or a username. Usernames are not unique, so one may stand
// for several users.
func mentionedUsers(userRepo MentionUserFetcher, text string) []domain.User {
	var (
		users []domain.User
		seen  = make(map[string]struct{})
	)
	for _, match := range mentionRe.FindAllStringSubmatch(text, -1) {
		name, isBridgedHandle := match[1], match[2] != ""
		if _, ok := seen[strings.ToLower(name)]; ok || isBridgedHandle {
			continue
		}
		seen[strings.ToLower(name)] = struct{}{}

		found, err := findMentioned(userRepo, name)
		if err != nil {
			log.Errorf("mention: looking %s up: %v", name, err)
			continue
		}
		for _, user := range found {
			key := "id:" + user.Id
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			users = append(users, user)
		}
	}
	return users
}

func findMentioned(userRepo MentionUserFetcher, name string) ([]domain.User, error) {
	user, err := userRepo.Get(name)
	if err == nil {
		return []domain.User{user}, nil
	}
	if !errors.Is(err, database.ErrUserNotFound) {
		return nil, err
	}

	var (
		found  []domain.User
		cursor string
	)
	for {
		page, next, err := userRepo.Search(name, nil, &cursor)
		if err != nil {
			return nil, err
		}
		for _, user := range page {
			if strings.EqualFold(user.Username, name) {
				found = append(found, user)
			}
		}
		if len(page) == 0 || next == "" || next == event.EndCursor {
			return found, nil
		}
		cursor = next
	}
}
