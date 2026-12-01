// Copyright 2025 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package handler

import (
	"errors"
	"testing"

	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type recommended struct {
	reason            domain.RecommendationReason
	authorId, tweetId string
}

type stubRecommender struct{ calls []recommended }

func (s *stubRecommender) Recommend(reason domain.RecommendationReason, authorId, tweetId string) {
	s.calls = append(s.calls, recommended{reason, authorId, tweetId})
}

type stubTimelineStorer struct {
	accepted     []event.TimelineRecommendEvent
	recommenders []string
	acceptErr    error
}

func (s *stubTimelineStorer) Deliver(t domain.Tweet, _ bool) (domain.Tweet, bool, error) {
	return t, true, nil
}
func (s *stubTimelineStorer) Remove(string, string) error { return nil }
func (s *stubTimelineStorer) Block(string) error          { return nil }
func (s *stubTimelineStorer) AcceptRecommendation(recommenderId string, ev event.TimelineRecommendEvent, _ bool) error {
	s.recommenders = append(s.recommenders, recommenderId)
	s.accepted = append(s.accepted, ev)
	return s.acceptErr
}

// stubNodeUsers binds users to their nodes.
type stubNodeUsers map[string]domain.User

func (s stubNodeUsers) GetByNodeID(nodeId string) (domain.User, error) {
	u, ok := s[nodeId]
	if !ok {
		return domain.User{}, database.ErrUserNotFound
	}
	return u, nil
}

func TestStreamTimelineRecommendHandler(t *testing.T) {
	t.Parallel()

	ev := event.TimelineRecommendEvent{AuthorId: "stranger", TweetId: "t1", Reason: domain.RecommendationLike}

	t.Run("the recommender is the publisher's user", func(t *testing.T) {
		t.Parallel()
		nodeId, conn := nodeIdentity(t)
		timelineRepo := &stubTimelineStorer{}
		users := stubNodeUsers{nodeId.String(): {Id: "friend-1"}}

		resp, err := StreamTimelineRecommendHandler(timelineRepo, users, stubPeersRatings{})(marshal(t, ev), conn)

		require.NoError(t, err)
		assert.Equal(t, event.Accepted, resp)
		assert.Equal(t, []event.TimelineRecommendEvent{ev}, timelineRepo.accepted)
		assert.Equal(t, []string{"friend-1"}, timelineRepo.recommenders)
	})

	t.Run("the body cannot name another recommender", func(t *testing.T) {
		t.Parallel()
		nodeId, conn := nodeIdentity(t)
		timelineRepo := &stubTimelineStorer{}
		users := stubNodeUsers{nodeId.String(): {Id: "friend-1"}}
		body := []byte(`{"author_id":"stranger","tweet_id":"t1","reason":"like","recommender_id":"friend-2"}`)

		_, err := StreamTimelineRecommendHandler(timelineRepo, users, stubPeersRatings{})(body, conn)

		require.NoError(t, err)
		assert.Equal(t, []string{"friend-1"}, timelineRepo.recommenders)
	})

	t.Run("a publisher bound to no user", func(t *testing.T) {
		t.Parallel()
		_, conn := nodeIdentity(t)
		timelineRepo := &stubTimelineStorer{}

		_, err := StreamTimelineRecommendHandler(timelineRepo, stubNodeUsers{}, stubPeersRatings{})(marshal(t, ev), conn)

		require.ErrorIs(t, err, warpnet.ErrForeignAuthor)
		assert.Empty(t, timelineRepo.accepted)
	})

	t.Run("no sender", func(t *testing.T) {
		t.Parallel()
		timelineRepo := &stubTimelineStorer{}

		_, err := StreamTimelineRecommendHandler(timelineRepo, stubNodeUsers{}, stubPeersRatings{})(marshal(t, ev), nil)

		require.ErrorIs(t, err, warpnet.ErrForeignAuthor)
	})

	t.Run("a malformed recommendation", func(t *testing.T) {
		t.Parallel()
		nodeId, conn := nodeIdentity(t)
		malformed := errors.New("malformed")
		users := stubNodeUsers{nodeId.String(): {Id: "friend-1"}}

		_, err := StreamTimelineRecommendHandler(&stubTimelineStorer{acceptErr: malformed}, users, stubPeersRatings{})(marshal(t, ev), conn)

		require.ErrorIs(t, err, malformed)
	})
}

func TestStreamReactionHandler_Recommends(t *testing.T) {
	t.Parallel()

	const owner, author, tweetId = "owner-1", "author-1", "tweet-1"
	offline := func(string, stream.WarpRoute, any) ([]byte, error) { return nil, warpnet.ErrNodeIsOffline }

	react := func(t *testing.T, nodeOwner string, ev event.ReactionEvent) []recommended {
		t.Helper()
		users, conn := actorStream(t, ev.OwnerId, nil)
		rec := &stubRecommender{}
		h := StreamReactionHandler(stubReactionRepo{}, users, stubModerationNotifier{}, stubStreamer{
			nodeInfo:        warpnet.NodeInfo{OwnerId: nodeOwner},
			genericStreamFn: offline,
		}, rec)
		_, err := h(marshal(t, ev), conn)
		require.NoError(t, err)
		return rec.calls
	}

	t.Run("the owner likes someone's tweet", func(t *testing.T) {
		t.Parallel()
		calls := react(t, owner, event.ReactionEvent{TweetId: domain.RetweetPrefix + tweetId, OwnerId: owner, UserId: author})
		assert.Equal(t, []recommended{{domain.RecommendationLike, author, tweetId}}, calls)
	})

	t.Run("someone likes the owner's tweet", func(t *testing.T) {
		t.Parallel()
		calls := react(t, owner, event.ReactionEvent{TweetId: tweetId, OwnerId: author, UserId: owner})
		assert.Empty(t, calls, "another user's like is announced by that user's node")
	})

	t.Run("the owner likes an own tweet", func(t *testing.T) {
		t.Parallel()
		calls := react(t, owner, event.ReactionEvent{TweetId: tweetId, OwnerId: owner, UserId: owner})
		assert.Empty(t, calls)
	})
}

func TestStreamNewTweetHandler_RecommendsRepliedThread(t *testing.T) {
	t.Parallel()

	const owner, parentUser = "owner-1", "parent-user"

	reply := func(t *testing.T, parentId, rootId string, repo stubTweetRepo) []recommended {
		t.Helper()
		pu := parentUser
		ev := event.NewTweetEvent{Id: "reply-1", ParentId: &parentId, ParentUserId: &pu, RootId: rootId, Text: "a reply", UserId: owner}
		rec := &stubRecommender{}
		h := StreamNewTweetHandler(
			stubTweetBroadcaster{},
			stubAuth{owner: domain.Owner{UserId: owner}},
			repo,
			stubTimelineRepo{},
			stubFollowChecker{},
			stubReplyUserRepo{getFn: func(string) (domain.User, error) { return domain.User{}, database.ErrUserNotFound }},
			stubModerationNotifier{},
			stubStreamer{nodeInfo: warpnet.NodeInfo{OwnerId: owner}},
			rec,
		)
		_, _ = h(marshal(t, ev), nil)
		return rec.calls
	}

	t.Run("a reply to a thread root", func(t *testing.T) {
		t.Parallel()
		calls := reply(t, "root-1", "root-1", stubTweetRepo{})
		assert.Equal(t, []recommended{{domain.RecommendationReply, parentUser, "root-1"}}, calls)
	})

	t.Run("a reply deeper in a thread", func(t *testing.T) {
		t.Parallel()
		calls := reply(t, "reply-0", "root-1", stubTweetRepo{})
		assert.Empty(t, calls, "a reply out of its thread makes no sense in a feed")
	})

	t.Run("a reply that was not stored", func(t *testing.T) {
		t.Parallel()
		calls := reply(t, "root-1", "root-1", stubTweetRepo{addReplyFn: func(domain.Tweet) (domain.Tweet, error) {
			return domain.Tweet{}, errors.New("db failed")
		}})
		assert.Empty(t, calls)
	})
}
