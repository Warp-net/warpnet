//nolint:all
package handler

import (
	"errors"
	"math/big"
	"testing"

	"github.com/Warp-net/warpnet/core/voice"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubTimelineFetcher struct {
	getTimelineFn func(userId string, limit *uint64, cursor *string) ([]domain.Tweet, string, error)
}

func (s stubTimelineFetcher) GetTimeline(userId string, limit *uint64, cursor *string) ([]domain.Tweet, string, error) {
	if s.getTimelineFn != nil {
		return s.getTimelineFn(userId, limit, cursor)
	}
	return nil, "", nil
}

type stubTimelineMutes struct {
	muted map[string]bool
	err   error
}

func (s stubTimelineMutes) IsMuted(muteeId string) (bool, error) { return s.muted[muteeId], s.err }

func TestStreamTimelineHandler(t *testing.T) {
	owner := "owner-1"

	t.Run("invalid payload", func(t *testing.T) {
		h := StreamTimelineHandler(stubTimelineFetcher{}, stubTimelineMutes{})
		_, err := h([]byte("{"), nil)
		if err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("empty user id", func(t *testing.T) {
		h := StreamTimelineHandler(stubTimelineFetcher{}, stubTimelineMutes{})
		_, err := h(marshal(t, event.GetTimelineEvent{}), nil)
		if err == nil || err.Error() != "empty user id" {
			t.Fatalf("unexpected err: %v", err)
		}
	})

	t.Run("empty timeline returns empty array not nil", func(t *testing.T) {
		h := StreamTimelineHandler(stubTimelineFetcher{getTimelineFn: func(userId string, limit *uint64, cursor *string) ([]domain.Tweet, string, error) {
			return nil, "end", nil
		}}, stubTimelineMutes{})
		resp, err := h(marshal(t, event.GetTimelineEvent{UserId: owner}), nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		r := resp.(event.TweetsResponse)
		if r.Tweets == nil {
			t.Fatal("expected non-nil empty tweets slice")
		}
		if len(r.Tweets) != 0 {
			t.Fatalf("expected 0 tweets, got %d", len(r.Tweets))
		}
	})

	t.Run("with tweets", func(t *testing.T) {
		h := StreamTimelineHandler(stubTimelineFetcher{getTimelineFn: func(userId string, limit *uint64, cursor *string) ([]domain.Tweet, string, error) {
			return []domain.Tweet{{Id: "t1", Text: "hello"}}, "end", nil
		}}, stubTimelineMutes{})
		resp, err := h(marshal(t, event.GetTimelineEvent{UserId: owner}), nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		r := resp.(event.TweetsResponse)
		if len(r.Tweets) != 1 {
			t.Fatalf("expected 1 tweet, got %d", len(r.Tweets))
		}
		if r.UserId != owner {
			t.Fatalf("expected user id %q, got %q", owner, r.UserId)
		}
		if r.Cursor != "end" {
			t.Fatalf("expected cursor 'end', got %q", r.Cursor)
		}
	})

	t.Run("repo error", func(t *testing.T) {
		repoErr := errors.New("db error")
		h := StreamTimelineHandler(stubTimelineFetcher{getTimelineFn: func(userId string, limit *uint64, cursor *string) ([]domain.Tweet, string, error) {
			return nil, "", repoErr
		}}, stubTimelineMutes{})
		_, err := h(marshal(t, event.GetTimelineEvent{UserId: owner}), nil)
		if !errors.Is(err, repoErr) {
			t.Fatalf("expected repo error: %v", err)
		}
	})

	t.Run("with pagination", func(t *testing.T) {
		var capturedLimit *uint64
		var capturedCursor *string
		h := StreamTimelineHandler(stubTimelineFetcher{getTimelineFn: func(userId string, limit *uint64, cursor *string) ([]domain.Tweet, string, error) {
			capturedLimit = limit
			capturedCursor = cursor
			return []domain.Tweet{}, "next", nil
		}}, stubTimelineMutes{})
		limit := uint64(10)
		cursor := "some-cursor"
		_, err := h(marshal(t, event.GetTimelineEvent{UserId: owner, Limit: &limit, Cursor: &cursor}), nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if capturedLimit == nil || *capturedLimit != 10 {
			t.Fatalf("expected limit 10, got %v", capturedLimit)
		}
		if capturedCursor == nil || *capturedCursor != "some-cursor" {
			t.Fatalf("expected cursor 'some-cursor', got %v", capturedCursor)
		}
	})
}

func TestStreamTimelineHandler_HidesMuted(t *testing.T) {
	t.Parallel()

	const owner, muted, friend = "owner-1", "muted-1", "friend-1"
	mutes := stubTimelineMutes{muted: map[string]bool{muted: true}}
	retweeter := muted

	type page struct {
		tweets []domain.Tweet
		next   string
	}
	read := func(t *testing.T, pages map[string]page) event.TweetsResponse {
		t.Helper()
		h := StreamTimelineHandler(stubTimelineFetcher{getTimelineFn: func(_ string, _ *uint64, cursor *string) ([]domain.Tweet, string, error) {
			at := ""
			if cursor != nil {
				at = *cursor
			}
			p, ok := pages[at]
			require.True(t, ok, "unexpected cursor %q", at)
			return p.tweets, p.next, nil
		}}, mutes)
		resp, err := h(marshal(t, event.GetTimelineEvent{UserId: owner}), nil)
		require.NoError(t, err)
		return resp.(event.TweetsResponse)
	}

	t.Run("a muted author's tweets, recommended or not, and a muted user's retweets", func(t *testing.T) {
		t.Parallel()
		resp := read(t, map[string]page{"": {next: "p2", tweets: []domain.Tweet{
			{Id: "t1", UserId: muted},
			{Id: "t2", UserId: friend},
			{Id: "t3", UserId: muted, Recommendation: &domain.TweetRecommendation{Reason: domain.RecommendationLike}},
			{Id: "t4", UserId: friend, RetweetedBy: &retweeter},
			{Id: "t5", UserId: owner},
		}}})

		require.Len(t, resp.Tweets, 2)
		assert.Equal(t, "t2", resp.Tweets[0].Id)
		assert.Equal(t, "t5", resp.Tweets[1].Id)
		assert.Equal(t, "p2", resp.Cursor)
	})

	t.Run("a page of muted tweets only is skipped", func(t *testing.T) {
		t.Parallel()
		resp := read(t, map[string]page{
			"":   {next: "p2", tweets: []domain.Tweet{{Id: "t1", UserId: muted}}},
			"p2": {next: "p3", tweets: []domain.Tweet{{Id: "t2", UserId: muted}}},
			"p3": {next: "p4", tweets: []domain.Tweet{{Id: "t3", UserId: friend}}},
		})

		require.Len(t, resp.Tweets, 1)
		assert.Equal(t, "t3", resp.Tweets[0].Id)
		assert.Equal(t, "p4", resp.Cursor)
	})

	t.Run("nothing but muted tweets", func(t *testing.T) {
		t.Parallel()
		resp := read(t, map[string]page{"": {next: event.EndCursor, tweets: []domain.Tweet{{Id: "t1", UserId: muted}}}})

		assert.NotNil(t, resp.Tweets)
		assert.Empty(t, resp.Tweets)
		assert.Equal(t, event.EndCursor, resp.Cursor)
	})

	t.Run("the mute list is unreadable", func(t *testing.T) {
		t.Parallel()
		dbErr := errors.New("db failed")
		h := StreamTimelineHandler(stubTimelineFetcher{getTimelineFn: func(string, *uint64, *string) ([]domain.Tweet, string, error) {
			return []domain.Tweet{{Id: "t1", UserId: friend}}, event.EndCursor, nil
		}}, stubTimelineMutes{err: dbErr})

		_, err := h(marshal(t, event.GetTimelineEvent{UserId: owner}), nil)

		require.ErrorIs(t, err, dbErr)
	})
}

func TestStreamTimelineNewTweetHandler_AcceptsTeaser(t *testing.T) {
	userRepo, s := authorStream(t)
	var stored domain.Tweet
	h := StreamTimelineNewTweetHandler(
		newTimeline(stubTweetRepo{createFn: func(_ string, tweet domain.Tweet) (domain.Tweet, error) {
			stored = tweet
			return tweet, nil
		}},
			stubTimelineRepo{},
			stubFollowChecker{following: true}),
		userRepo,
		stubPeersRatings{},
		&stubImageHashes{}, &voice.Voices{},
	)
	_, err := h(marshal(t, event.NewTweetEvent{Id: "t1", UserId: "author-1", Price: &domain.Price{Amount: "1.5", Units: big.NewInt(1500000)}}), s)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if stored.Id != "t1" || !stored.IsSponsored() {
		t.Fatalf("the teaser must be stored, got %+v", stored)
	}
}

func TestStreamTimelineNewTweetHandler_KeepsTheTeasersImageHashes(t *testing.T) {
	userRepo, s := authorStream(t)
	hashes := &stubImageHashes{}
	h := StreamTimelineNewTweetHandler(
		newTimeline(stubTweetRepo{createFn: func(_ string, tweet domain.Tweet) (domain.Tweet, error) { return tweet, nil }},
			stubTimelineRepo{},
			stubFollowChecker{following: true}),
		userRepo,
		stubPeersRatings{},
		hashes, &voice.Voices{},
	)
	teaser := event.NewTweetEvent{Id: "t1", UserId: "author-1", ImageHashes: []string{"d854389628e79c33"}, Price: &domain.Price{Amount: "1.5", Units: big.NewInt(1500000)}}
	if _, err := h(marshal(t, teaser), s); err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	want := []domain.TweetImageHashes{{UserId: "author-1", TweetId: "t1", Hashes: []string{"d854389628e79c33"}}}
	if len(hashes.saved) != 1 || hashes.saved[0].TweetId != want[0].TweetId || hashes.saved[0].UserId != want[0].UserId || hashes.saved[0].Hashes[0] != want[0].Hashes[0] {
		t.Fatalf("saved = %+v, want %+v", hashes.saved, want)
	}

	free := event.NewTweetEvent{Id: "t2", UserId: "author-1", Text: "free", ImageHashes: []string{"d854389628e79c33"}}
	if _, err := h(marshal(t, free), s); err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if len(hashes.saved) != 1 {
		t.Fatalf("a free tweet's hashes claim nothing, saved = %+v", hashes.saved)
	}
}
