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
	"testing"
	"testing/synctest"
	"time"

	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// slowAuthor answers after the delay, the way an unreachable node holds a
// stream until its timeout.
func slowAuthor(delay time.Duration, answer func() (any, error)) *mockStreamer {
	return &mockStreamer{GenericStreamFunc: func(string, stream.WarpRoute, any) ([]byte, error) {
		time.Sleep(delay)
		resp, err := answer()
		if err != nil {
			return nil, err
		}
		return json.Marshal(resp)
	}}
}

func offlineAuthor() *mockStreamer {
	return slowAuthor(10*time.Second, func() (any, error) { return nil, warpnet.ErrNodeIsOffline })
}

func TestReadsDoNotWaitOutAnUnreachableAuthor(t *testing.T) {
	const author = "alice"
	var (
		auth    = stubAuth{owner: domain.Owner{UserId: "owner123", NodeId: "node-owner"}}
		users   = &mockUserFetcher{GetFunc: func(id string) (domain.User, error) { return domain.User{Id: id, NodeId: "node-" + id}, nil }}
		follows = stubFollowRepo{
			getFollowersFn:  func(string, *uint64, *string) ([]string, string, error) { return []string{"local"}, "end", nil },
			getFollowingsFn: func(string, *uint64, *string) ([]string, string, error) { return []string{"local"}, "end", nil },
		}
		followUsers = stubFollowUserRepo{getFn: users.GetFunc}
	)

	tests := map[string]struct {
		handler func(*mockStreamer) warpnet.WarpHandlerFunc
		request any
		isLocal func(resp any) bool
	}{
		"stats": {
			handler: func(s *mockStreamer) warpnet.WarpHandlerFunc {
				reactions := stubTweetReactionRepo{reactionsCountFn: func(string) (uint64, error) { return 5, nil }}
				return StreamGetTweetStatsHandler(stubTweetRepo{}, auth, reactions, stubTweetRetweetRepo{}, stubRepliesCounter{}, users, s)
			},
			request: event.GetTweetStatsEvent{TweetId: "t", UserId: author},
			isLocal: func(resp any) bool { return resp.(event.TweetStatsResponse).ReactionsCount == 5 },
		},
		"user replies": {
			handler: func(s *mockStreamer) warpnet.WarpHandlerFunc {
				local := userRepliesFunc(func(string, *uint64, *string) ([]domain.Tweet, string, error) {
					return []domain.Tweet{{Id: "local"}}, "end", nil
				})
				return StreamGetUserRepliesHandler(local, users, s)
			},
			request: event.GetAllTweetsEvent{UserId: author},
			isLocal: func(resp any) bool { return resp.(event.TweetsResponse).Tweets[0].Id == "local" },
		},
		"poll": {
			handler: func(s *mockStreamer) warpnet.WarpHandlerFunc {
				votes := stubPollRepo{resultsFn: func(string, int) ([]uint64, error) { return []uint64{0, 1}, nil }}
				return StreamGetPollHandler(votes, stubPollTweetRepo{}, stubReactionUserRepo{}, s)
			},
			request: event.GetPollEvent{TweetId: "t", UserId: author, OptionsNum: 2},
			isLocal: func(resp any) bool { return resp.(event.PollResultsResponse).TotalVotes == 1 },
		},
		"followers": {
			handler: func(s *mockStreamer) warpnet.WarpHandlerFunc {
				return StreamGetFollowersHandler(auth, followUsers, follows, s)
			},
			request: event.GetFollowersEvent{UserId: author},
			isLocal: func(resp any) bool { return resp.(event.FollowersResponse).Followers[0] == "local" },
		},
		"followings": {
			handler: func(s *mockStreamer) warpnet.WarpHandlerFunc {
				return StreamGetFollowingsHandler(auth, followUsers, follows, s)
			},
			request: event.GetFollowingsEvent{UserId: author},
			isLocal: func(resp any) bool { return resp.(event.FollowingsResponse).Followings[0] == "local" },
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				resp, err := tt.handler(offlineAuthor())(marshal(t, tt.request), nil)
				require.NoError(t, err)
				assert.Equal(t, authorAnswerWait, time.Since(start))
				assert.True(t, tt.isLocal(resp), "%+v", resp)
				time.Sleep(10 * time.Second) // the request goes on in the background
			})
		})
	}
}

func TestAuthorReader(t *testing.T) {
	t.Run("a late answer serves the next read", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			reader := newAuthorReader(slowAuthor(3*time.Second, func() (any, error) { return "late", nil }), "route")

			_, err := reader.Ask("node", []byte("q"))
			require.ErrorIs(t, err, warpnet.ErrNodeIsOffline)
			time.Sleep(3 * time.Second)

			answer, err := reader.Ask("node", []byte("q"))
			require.NoError(t, err)
			assert.JSONEq(t, `"late"`, string(answer))

			_, err = reader.Ask("node", []byte("another question"))
			require.ErrorIs(t, err, warpnet.ErrNodeIsOffline)
			time.Sleep(3 * time.Second)
		})
	})

	t.Run("a prompt answer is never the previous one", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			count := 0
			reader := newAuthorReader(slowAuthor(authorAnswerWait/2, func() (any, error) { count++; return count, nil }), "route")

			for _, want := range []string{"1", "2"} {
				answer, err := reader.Ask("node", []byte("q"))
				require.NoError(t, err)
				assert.Equal(t, want, string(answer))
			}
		})
	})

	t.Run("a failed request drops the previous answer", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			delay, failure := time.Duration(0), error(nil)
			reader := newAuthorReader(&mockStreamer{GenericStreamFunc: func(string, stream.WarpRoute, any) ([]byte, error) {
				time.Sleep(delay)
				return []byte("answer"), failure
			}}, "route")

			_, err := reader.Ask("node", []byte("q"))
			require.NoError(t, err)

			delay, failure = 10*time.Second, warpnet.ErrNodeIsOffline
			answer, err := reader.Ask("node", []byte("q"))
			require.NoError(t, err)
			assert.Equal(t, "answer", string(answer))
			time.Sleep(delay)

			_, err = reader.Ask("node", []byte("q"))
			require.ErrorIs(t, err, warpnet.ErrNodeIsOffline)
			time.Sleep(delay)
		})
	})
}
