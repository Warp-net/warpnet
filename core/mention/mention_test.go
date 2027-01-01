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
package mention

import (
	"errors"
	"testing"

	"github.com/Warp-net/warpnet/core/bridge"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/stretchr/testify/require"
)

const bob = "01J00000000000000000000002"

type users []domain.User

func newUsers(all ...domain.User) users { return all }

func (u users) Get(id string) (domain.User, error) {
	for _, user := range u {
		if user.Id == id {
			return user, nil
		}
	}
	return domain.User{}, errors.New("user not found")
}

func (u users) Search(_ string, _ *uint64, cursor *string) ([]domain.User, string, error) {
	i := len(*cursor)
	if i >= len(u) {
		return nil, event.EndCursor, nil
	}
	return u[i : i+1], *cursor + "x", nil
}

func TestMentionedUsers(t *testing.T) {
	repo := newUsers(
		domain.User{Id: bob, Username: "Bob"},
		domain.User{Id: "alice-1", Username: "alice"},
		domain.User{Id: "alice-2", Username: "Alice"},
		domain.User{Id: "alice-3", Username: "alice_cooper"},
		domain.User{Id: "ivan", Username: "Иван"},
	)
	for name, tc := range map[string]struct {
		text string
		want []string
	}{
		"no mention":                    {"hello world", nil},
		"a user id":                     {"hi @" + bob, []string{bob}},
		"a username in any case":        {"@bob, hi", []string{bob}},
		"a sentence end":                {"ask @bob.", []string{bob}},
		"the same user twice":           {"@bob @BOB @" + bob, []string{bob}},
		"everyone sharing the username": {"@alice", []string{"alice-1", "alice-2"}},
		"several mentions":              {"@bob @ivan (@Иван)", []string{bob, "ivan"}},
		"an email":                      {"bob@bob", nil},
		"a bridged handle":              {"@bob@mastodon.social", nil},
		"a link":                        {"https://medium.com/@bob", nil},
		"nobody known":                  {"@nobody", nil},
	} {
		t.Run(name, func(t *testing.T) {
			var got []string
			for _, u := range listMentioned(repo, tc.text) {
				got = append(got, u.Id)
			}
			require.Equal(t, tc.want, got)
		})
	}
}

func TestListRecipients(t *testing.T) {
	ownNodeInfo := warpnet.NodeInfo{OwnerId: "owner"}
	repo := newUsers(
		domain.User{Id: "owner", Username: "owner", NodeId: "own-node"},
		domain.User{Id: bob, Username: "bob", NodeId: "node-of-bob"},
		domain.User{Id: "carol", Username: "carol", NodeId: "node-of-carol"},
		domain.User{Id: "masto", Username: "masto", NodeId: "gw", Network: bridge.MastodonNetwork},
		domain.User{Id: "homeless", Username: "homeless"},
	)
	tweet := domain.Tweet{Id: "t", UserId: "owner", Text: "@owner @bob @carol @masto @homeless"}
	recipients := ListRecipients(repo, tweet, ownNodeInfo, "carol")
	require.Len(t, recipients, 1)
	require.Equal(t, bob, recipients[0].Id)

	parentId := "p"
	tweet.ParentId = &parentId
	require.Equal(t, event.MentionEvent{UserId: "owner", TweetId: "t", ParentId: "p"}, NewEvent(tweet))
}
