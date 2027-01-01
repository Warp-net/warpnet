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

// Package mention finds the users a tweet mentions.
package mention

import (
	"regexp"
	"strings"

	"github.com/Warp-net/warpnet/core/bridge"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	log "github.com/sirupsen/logrus"
)

// The last group tells a bridged handle (@name@host) from a Warpnet mention.
var mentionRe = regexp.MustCompile(`(?:^|[^\p{L}\p{N}_@/])@([\p{L}\p{N}_-]+)(@?)`)

// what the storage says
const userNotFound = "user not found"

type UsersReader interface {
	Get(userId string) (user domain.User, err error)
	Search(query string, limit *uint64, cursor *string) ([]domain.User, string, error)
}

// ListRecipients returns the users to tell that the owner's tweet mentions them. notifiedId is a user the
// tweet notifies anyway: the author it replies to or quotes.
func ListRecipients(
	userRepo UsersReader, tweet domain.Tweet, ownNodeInfo warpnet.NodeInfo, notifiedId string,
) (recipients []domain.User) {
	for _, user := range listMentioned(userRepo, tweet.Text) {
		if user.Id == ownNodeInfo.OwnerId || user.Id == notifiedId {
			continue
		}
		if user.NodeId == "" || user.NodeId == ownNodeInfo.ID.String() {
			continue
		}
		if bridge.IsBridged(user.Network) || user.NodeId == bridge.GatewayNodeID() {
			continue
		}
		recipients = append(recipients, user)
	}
	return recipients
}

func NewEvent(tweet domain.Tweet) event.MentionEvent {
	ev := event.MentionEvent{UserId: tweet.UserId, TweetId: tweet.Id}
	if tweet.ParentId != nil {
		ev.ParentId = *tweet.ParentId
	}
	return ev
}

// listMentioned resolves what follows an @: a user id, which the mobile
// clients insert, or a username. Usernames are not unique, so one may stand
// for several users.
func listMentioned(userRepo UsersReader, text string) []domain.User {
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

func findMentioned(userRepo UsersReader, name string) ([]domain.User, error) {
	user, err := userRepo.Get(name)
	if err == nil {
		return []domain.User{user}, nil
	}
	if err.Error() != userNotFound {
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
