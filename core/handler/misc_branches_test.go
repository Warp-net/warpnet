//nolint:all
package handler

import (
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStreamTimelineNewTweetHandlerBranches(t *testing.T) {
	const owner, author = "owner-1", "author-1"
	nodeId, s := nodeIdentity(t)

	authorRepo := stubTweetUserRepo{getFn: func(id string) (domain.User, error) {
		return domain.User{Id: id, NodeId: nodeId.String()}, nil
	}}
	newTweet := event.NewTweetEvent{Id: "tweet-1", UserId: author, Text: "hello", Username: "author"}

	handler := func(repo stubTweetRepo, timeline stubTimelineRepo, follows stubFollowChecker) warpnet.WarpHandlerFunc {
		return StreamTimelineNewTweetHandler(newTimeline(repo, timeline, follows), authorRepo, stubPeersRatings{}, &stubImageHashes{})
	}

	t.Run("invalid payload", func(t *testing.T) {
		_, err := handler(stubTweetRepo{}, stubTimelineRepo{}, stubFollowChecker{})([]byte("{"), s)
		require.Error(t, err)
	})

	t.Run("foreign author is rejected", func(t *testing.T) {
		foreign := stubTweetUserRepo{getFn: func(id string) (domain.User, error) {
			return domain.User{Id: id, NodeId: "another-node"}, nil
		}}
		_, err := StreamTimelineNewTweetHandler(newTimeline(stubTweetRepo{}, stubTimelineRepo{}, stubFollowChecker{}), foreign, stubPeersRatings{}, &stubImageHashes{})(
			marshal(t, newTweet), s)
		require.ErrorIs(t, err, warpnet.ErrForeignAuthor)
	})

	t.Run("a moderated tweet is blocklisted instead of stored", func(t *testing.T) {
		blocklisted := ""
		repo := stubTweetRepo{blocklistFn: func(id string) error {
			blocklisted = id
			return nil
		}}
		fail := domain.FAIL
		moderated := newTweet
		moderated.Moderation = &domain.TweetModeration{IsOk: fail}

		_, err := handler(repo, stubTimelineRepo{}, stubFollowChecker{})(marshal(t, moderated), s)
		require.NoError(t, err)
		require.Equal(t, "tweet-1", blocklisted)
	})

	t.Run("an invalid tweet is rejected", func(t *testing.T) {
		empty := newTweet
		empty.Text = ""
		_, err := handler(stubTweetRepo{}, stubTimelineRepo{}, stubFollowChecker{})(marshal(t, empty), s)
		require.Error(t, err)
	})

	t.Run("the owner's own tweet is acknowledged, not re-stored", func(t *testing.T) {
		own := newTweet
		own.UserId = owner

		out, err := handler(stubTweetRepo{}, stubTimelineRepo{}, stubFollowChecker{})(marshal(t, own), s)
		require.NoError(t, err)
		require.Equal(t, event.Accepted, out)
	})

	t.Run("a stranger's tweet is acknowledged, not stored", func(t *testing.T) {
		out, err := handler(stubTweetRepo{}, stubTimelineRepo{}, stubFollowChecker{})(marshal(t, newTweet), s)
		require.NoError(t, err)
		require.Equal(t, event.Accepted, out)
	})

	following := stubFollowChecker{following: true}

	t.Run("a store failure surfaces", func(t *testing.T) {
		repoErr := errors.New("store down")
		repo := stubTweetRepo{createFn: func(string, domain.Tweet) (domain.Tweet, error) {
			return domain.Tweet{}, repoErr
		}}
		_, err := handler(repo, stubTimelineRepo{}, following)(marshal(t, newTweet), s)
		require.ErrorIs(t, err, repoErr)
	})

	t.Run("a tweet stored without an id is rejected", func(t *testing.T) {
		repo := stubTweetRepo{createFn: func(_ string, tw domain.Tweet) (domain.Tweet, error) {
			tw.Id = ""
			return tw, nil
		}}
		_, err := handler(repo, stubTimelineRepo{}, following)(marshal(t, newTweet), s)
		require.Error(t, err)
	})

	t.Run("a timeline failure is tolerated", func(t *testing.T) {
		timeline := stubTimelineRepo{addFn: func(string, domain.Tweet) error {
			return errors.New("timeline down")
		}}
		out, err := handler(stubTweetRepo{}, timeline, following)(marshal(t, newTweet), s)
		require.NoError(t, err)
		require.NotEmpty(t, out.(domain.Tweet).Id)
	})
}

func TestStreamUnsubscribeUserHandlerBranches(t *testing.T) {
	const self, target = "self-1", "target-1"

	t.Run("invalid payload", func(t *testing.T) {
		_, err := StreamUnsubscribeUserHandler(stubSubscriptionRepo{})([]byte("{"), nil)
		require.Error(t, err)
	})

	t.Run("empty ids", func(t *testing.T) {
		h := StreamUnsubscribeUserHandler(stubSubscriptionRepo{})
		_, err := h(marshal(t, event.UnsubscribeUserEvent{TargetId: target}), nil)
		require.Error(t, err)
		_, err = h(marshal(t, event.UnsubscribeUserEvent{SelfId: self}), nil)
		require.Error(t, err)
	})

	t.Run("a store failure surfaces", func(t *testing.T) {
		repoErr := errors.New("store down")
		h := StreamUnsubscribeUserHandler(stubSubscriptionRepo{
			unsubscribeFn: func(string, string) error { return repoErr },
		})
		_, err := h(marshal(t, event.UnsubscribeUserEvent{SelfId: self, TargetId: target}), nil)
		require.ErrorIs(t, err, repoErr)
	})

	t.Run("accepted", func(t *testing.T) {
		out, err := StreamUnsubscribeUserHandler(stubSubscriptionRepo{})(
			marshal(t, event.UnsubscribeUserEvent{SelfId: self, TargetId: target}), nil)
		require.NoError(t, err)
		require.Equal(t, event.Accepted, out)
	})
}

type stubSubscriptionRepo struct {
	subscribeFn   func(selfId, targetId string) error
	unsubscribeFn func(selfId, targetId string) error
}

func (s stubSubscriptionRepo) Subscribe(selfId, targetId string) error {
	if s.subscribeFn != nil {
		return s.subscribeFn(selfId, targetId)
	}
	return nil
}

func (s stubSubscriptionRepo) Unsubscribe(selfId, targetId string) error {
	if s.unsubscribeFn != nil {
		return s.unsubscribeFn(selfId, targetId)
	}
	return nil
}

func TestForwardToOwnerBranches(t *testing.T) {
	nodeId, _ := nodeIdentity(t)
	selfInfo := warpnet.NodeInfo{ID: nodeId, OwnerId: "owner-1"}
	ev := event.GetTweetReactorsEvent{TweetId: "tweet-1", OwnerUserId: "author-1"}

	t.Run("no owner or no streamer stays local", func(t *testing.T) {
		_, ok, err := forwardToOwner("", &fakeEngagementStreamer{}, stubReactedUserFetcher{}, event.PUBLIC_GET_TWEET_REACTORS, ev)
		require.NoError(t, err)
		require.False(t, ok)

		_, ok, err = forwardToOwner("author-1", nil, stubReactedUserFetcher{}, event.PUBLIC_GET_TWEET_REACTORS, ev)
		require.NoError(t, err)
		require.False(t, ok)
	})

	t.Run("the owner is this node", func(t *testing.T) {
		_, ok, err := forwardToOwner(selfInfo.OwnerId, &fakeEngagementStreamer{info: selfInfo},
			stubReactedUserFetcher{}, event.PUBLIC_GET_TWEET_REACTORS, ev)
		require.NoError(t, err)
		require.False(t, ok)
	})

	t.Run("an unknown owner stays local", func(t *testing.T) {
		users := stubReactedUserFetcher{getFn: func(string) (domain.User, error) {
			return domain.User{}, database.ErrUserNotFound
		}}
		_, ok, err := forwardToOwner("author-1", &fakeEngagementStreamer{info: selfInfo},
			users, event.PUBLIC_GET_TWEET_REACTORS, ev)
		require.NoError(t, err)
		require.False(t, ok)
	})

	t.Run("a lookup failure surfaces", func(t *testing.T) {
		lookupErr := errors.New("store down")
		users := stubReactedUserFetcher{getFn: func(string) (domain.User, error) {
			return domain.User{}, lookupErr
		}}
		_, _, err := forwardToOwner("author-1", &fakeEngagementStreamer{info: selfInfo},
			users, event.PUBLIC_GET_TWEET_REACTORS, ev)
		require.ErrorIs(t, err, lookupErr)
	})

	t.Run("an owner hosted here stays local", func(t *testing.T) {
		users := stubReactedUserFetcher{getFn: func(id string) (domain.User, error) {
			return domain.User{Id: id, NodeId: nodeId.String()}, nil
		}}
		_, ok, err := forwardToOwner("author-1", &fakeEngagementStreamer{info: selfInfo},
			users, event.PUBLIC_GET_TWEET_REACTORS, ev)
		require.NoError(t, err)
		require.False(t, ok)
	})

	t.Run("a remote page is used", func(t *testing.T) {
		users := stubReactedUserFetcher{getFn: func(id string) (domain.User, error) {
			return domain.User{Id: id, NodeId: "other-node"}, nil
		}}
		body, err := json.Marshal(event.UsersResponse{Users: []domain.User{{Id: "reactor-1"}}})
		require.NoError(t, err)

		out, ok, err := forwardToOwner("author-1",
			&fakeEngagementStreamer{info: selfInfo, response: body},
			users, event.PUBLIC_GET_TWEET_REACTORS, ev)
		require.NoError(t, err)
		require.True(t, ok)
		require.Len(t, out.Users, 1)
	})
}

func TestEngagementHandlersSurfaceStoreFailures(t *testing.T) {
	repoErr := errors.New("index down")

	_, err := StreamGetTweetReactorsHandler(
		stubReactorsRepo{reactorsFn: func(string, *uint64, *string) ([]string, string, error) {
			return nil, "", repoErr
		}}, stubReactedUserFetcher{}, &fakeEngagementStreamer{},
	)(marshal(t, event.GetTweetReactorsEvent{TweetId: "tweet-1"}), nil)
	require.ErrorIs(t, err, repoErr)

	_, err = StreamGetTweetRetweetersHandler(
		stubRetweetersRepo{retweetersFn: func(string, *uint64, *string) ([]string, string, error) {
			return nil, "", repoErr
		}}, stubReactedUserFetcher{}, &fakeEngagementStreamer{},
	)(marshal(t, event.GetTweetRetweetersEvent{TweetId: "tweet-1"}), nil)
	require.ErrorIs(t, err, repoErr)
}

var _ = stream.WarpRoute("")

func TestReadsServeTheDatabaseBeforeTheAuthor(t *testing.T) {
	const author, authorDelay = "alice", 3 * time.Second
	auth := stubAuth{owner: domain.Owner{UserId: "owner123", NodeId: "node-owner"}}
	users := &mockUserFetcher{GetFunc: func(id string) (domain.User, error) {
		return domain.User{Id: id, NodeId: "node-" + id}, nil
	}}
	followUsers := stubFollowUserRepo{getFn: users.GetFunc}

	tests := map[string]struct {
		handler func(*authorAnswers, *mockStreamer) warpnet.WarpHandlerFunc
		request any
		answer  func(n uint64) any
		read    func(resp any) uint64
	}{
		"stats": {
			handler: func(a *authorAnswers, s *mockStreamer) warpnet.WarpHandlerFunc {
				return StreamGetTweetStatsHandler(stubTweetRepo{answers: a}, auth, stubTweetReactionRepo{}, stubTweetRetweetRepo{}, stubRepliesCounter{}, users, s)
			},
			request: event.GetTweetStatsEvent{TweetId: "t", UserId: author},
			answer:  func(n uint64) any { return event.TweetStatsResponse{TweetId: "t", ReactionsCount: n} },
			read:    func(resp any) uint64 { return resp.(event.TweetStatsResponse).ReactionsCount },
		},
		"user replies": {
			handler: func(a *authorAnswers, s *mockStreamer) warpnet.WarpHandlerFunc {
				return StreamGetUserRepliesHandler(stubUserReplies{answers: a}, users, s)
			},
			request: event.GetAllTweetsEvent{UserId: author},
			answer:  func(n uint64) any { return event.TweetsResponse{Tweets: make([]domain.Tweet, n)} },
			read:    func(resp any) uint64 { return uint64(len(resp.(event.TweetsResponse).Tweets)) },
		},
		"poll": {
			handler: func(a *authorAnswers, s *mockStreamer) warpnet.WarpHandlerFunc {
				votes := stubPollRepo{answers: a, resultsFn: func(string, int) ([]uint64, error) { return []uint64{0, 0}, nil }}
				return StreamGetPollHandler(votes, stubPollTweetRepo{}, stubReactionUserRepo{}, s)
			},
			request: event.GetPollEvent{TweetId: "t", UserId: author, OptionsNum: 2},
			answer:  func(n uint64) any { return event.PollResultsResponse{Votes: []uint64{n, 0}, TotalVotes: n} },
			read:    func(resp any) uint64 { return resp.(event.PollResultsResponse).TotalVotes },
		},
		"followers": {
			handler: func(a *authorAnswers, s *mockStreamer) warpnet.WarpHandlerFunc {
				return StreamGetFollowersHandler(auth, followUsers, stubFollowRepo{answers: a}, s)
			},
			request: event.GetFollowersEvent{UserId: author},
			answer:  func(n uint64) any { return event.FollowersResponse{Followers: make([]string, n)} },
			read:    func(resp any) uint64 { return uint64(len(resp.(event.FollowersResponse).Followers)) },
		},
		"followings": {
			handler: func(a *authorAnswers, s *mockStreamer) warpnet.WarpHandlerFunc {
				return StreamGetFollowingsHandler(auth, followUsers, stubFollowRepo{answers: a}, s)
			},
			request: event.GetFollowingsEvent{UserId: author},
			answer:  func(n uint64) any { return event.FollowingsResponse{Followings: make([]string, n)} },
			read:    func(resp any) uint64 { return uint64(len(resp.(event.FollowingsResponse).Followings)) },
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var asked uint64
				h := tt.handler(&authorAnswers{}, &mockStreamer{GenericStreamFunc: func(string, stream.WarpRoute, any) ([]byte, error) {
					asked++
					n := asked + 1
					time.Sleep(authorDelay)
					return json.Marshal(tt.answer(n))
				}})
				for _, want := range []struct {
					count uint64
					waits time.Duration
				}{{2, authorDelay}, {2, 0}, {3, 0}} {
					start := time.Now()
					resp, err := h(marshal(t, tt.request), nil)
					require.NoError(t, err)
					assert.Equal(t, want.waits, time.Since(start))
					assert.Equal(t, want.count, tt.read(resp))
					time.Sleep(2 * authorDelay)
				}
			})
		})
	}
}

func TestStatsAnsweredForAnotherAuthorAreNotServed(t *testing.T) {
	users := &mockUserFetcher{GetFunc: func(id string) (domain.User, error) {
		return domain.User{Id: id, NodeId: "node-" + id}, nil
	}}
	h := StreamGetTweetStatsHandler(
		stubTweetRepo{answers: &authorAnswers{}}, stubAuth{owner: domain.Owner{UserId: "owner123", NodeId: "node-owner"}},
		stubTweetReactionRepo{}, stubTweetRetweetRepo{}, stubRepliesCounter{}, users,
		&mockStreamer{GenericStreamFunc: func(nodeId string, _ stream.WarpRoute, _ any) ([]byte, error) {
			if nodeId == "node-mallory" {
				return json.Marshal(event.TweetStatsResponse{ReactionsCount: 1_000_000})
			}
			return nil, warpnet.ErrNodeIsOffline
		}},
	)
	_, err := h(marshal(t, event.GetTweetStatsEvent{TweetId: "t", UserId: "mallory"}), nil)
	require.NoError(t, err)

	resp, err := h(marshal(t, event.GetTweetStatsEvent{TweetId: "t", UserId: "alice"}), nil)
	require.NoError(t, err)
	assert.Zero(t, resp.(event.TweetStatsResponse).ReactionsCount)
}
