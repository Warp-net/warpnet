// Copyright 2025 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package timeline

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

const (
	owner      = "owner"
	friend     = "friend"
	friend2    = "friend-2"
	stranger   = "stranger"
	authorNode = "author-node"
)

type fakeStore struct {
	mx     sync.Mutex
	tweets map[string]domain.Tweet
}

func (f *fakeStore) AddTweetToTimeline(_ string, t domain.Tweet) error {
	f.mx.Lock()
	defer f.mx.Unlock()
	if f.tweets == nil {
		f.tweets = map[string]domain.Tweet{}
	}
	f.tweets[t.Id] = t
	return nil
}

func (f *fakeStore) DeleteTweetFromTimeline(_, id string) error {
	f.mx.Lock()
	defer f.mx.Unlock()
	delete(f.tweets, id)
	return nil
}

func (f *fakeStore) GetTimeline(string, *uint64, *string) ([]domain.Tweet, string, error) {
	return nil, "", nil
}

func (f *fakeStore) IsInTimeline(_, id string) (bool, error) {
	f.mx.Lock()
	defer f.mx.Unlock()
	_, ok := f.tweets[id]
	return ok, nil
}

func (f *fakeStore) get(id string) (domain.Tweet, bool) {
	f.mx.Lock()
	defer f.mx.Unlock()
	t, ok := f.tweets[id]
	return t, ok
}

type fakeTweets struct {
	blocklisted map[string]bool
	deleteErr   error
}

func (f *fakeTweets) Create(_ string, t domain.Tweet) (domain.Tweet, error) { return t, nil }
func (f *fakeTweets) Delete(string, string) error                           { return f.deleteErr }
func (f *fakeTweets) Blocklist(id string) error {
	if f.blocklisted == nil {
		f.blocklisted = map[string]bool{}
	}
	f.blocklisted[id] = true
	return nil
}
func (f *fakeTweets) IsBlocklisted(id string) bool { return f.blocklisted[id] }

type fakeOwner struct{}

func (fakeOwner) GetOwner() domain.Owner { return domain.Owner{UserId: owner} }

type fakeFollows map[string]bool

func (f fakeFollows) IsFollowing(_, userId string) bool { return f[userId] }

type fakeUsers map[string]domain.User

func (f fakeUsers) Get(id string) (domain.User, error) {
	u, ok := f[id]
	if !ok {
		return domain.User{}, errors.New("user not found")
	}
	return u, nil
}

type fakeShun map[string]bool

func (f fakeShun) IsBlocked(_, id string) (bool, error) { return f[id], nil }
func (f fakeShun) IsMuted(_, id string) (bool, error)   { return f[id], nil }

// fakeNetwork serves the author's tweets from the author's node only.
type fakeNetwork struct {
	mx      sync.Mutex
	tweets  map[string]domain.Tweet
	fetches []string
}

func (f *fakeNetwork) GenericStream(nodeId string, path stream.WarpRoute, data any) ([]byte, error) {
	f.mx.Lock()
	defer f.mx.Unlock()
	f.fetches = append(f.fetches, nodeId)
	if nodeId != authorNode || path != event.PUBLIC_GET_TWEET {
		return json.Marshal(event.ResponseError{Code: 404, Message: "not here"})
	}
	ev := data.(event.GetTweetEvent)
	t, ok := f.tweets[ev.TweetId]
	if !ok {
		return json.Marshal(event.ResponseError{Code: 404, Message: "tweet not found"})
	}
	return json.Marshal(t)
}

func (f *fakeNetwork) fetchCount() int {
	f.mx.Lock()
	defer f.mx.Unlock()
	return len(f.fetches)
}

type published struct {
	ownerId, dest string
	ev            event.TimelineRecommendEvent
}

type fakePublisher struct{ sent []published }

func (f *fakePublisher) PublishUpdateToFollowers(ownerId, dest string, bt []byte) error {
	var ev event.TimelineRecommendEvent
	if err := json.Unmarshal(bt, &ev); err != nil {
		return err
	}
	f.sent = append(f.sent, published{ownerId: ownerId, dest: dest, ev: ev})
	return nil
}

type env struct {
	svc     *Service
	store   *fakeStore
	tweets  *fakeTweets
	follows fakeFollows
	shun    fakeShun
	net     *fakeNetwork
	pub     *fakePublisher
}

func newEnv(t *testing.T, limits Limits) *env {
	t.Helper()
	e := &env{
		store:   &fakeStore{},
		tweets:  &fakeTweets{},
		follows: fakeFollows{friend: true, friend2: true},
		shun:    fakeShun{},
		net:     &fakeNetwork{tweets: map[string]domain.Tweet{}},
		pub:     &fakePublisher{},
	}
	e.svc = New(Deps{
		Store:   e.store,
		Tweets:  e.tweets,
		Owner:   fakeOwner{},
		Follows: e.follows,
		Users: fakeUsers{
			stranger: {Id: stranger, NodeId: authorNode},
		},
		Blocks:    e.shun,
		Mutes:     e.shun,
		Streamer:  e.net,
		Publisher: e.pub,
		Limits:    limits,
	})
	t.Cleanup(e.svc.Close)
	return e
}

func (e *env) publish(id string) {
	e.net.tweets[id] = domain.Tweet{Id: id, UserId: stranger, Text: "worth a look", CreatedAt: time.Now()}
}

func recommendation(id string) event.TimelineRecommendEvent {
	return event.TimelineRecommendEvent{AuthorId: stranger, TweetId: id, Reason: domain.RecommendationLike}
}

func TestDeliver(t *testing.T) {
	t.Parallel()

	t.Run("a followee's tweet enters the feed", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, Limits{})
		forged := &domain.TweetRecommendation{Reason: domain.RecommendationLike}

		_, ok, err := e.svc.Deliver(domain.Tweet{Id: "t1", UserId: friend, Text: "hi", Recommendation: forged}, true)

		require.NoError(t, err)
		assert.True(t, ok)
		stored, present := e.store.get("t1")
		require.True(t, present)
		assert.Nil(t, stored.Recommendation, "a followee cannot label its own tweet a recommendation")
	})

	t.Run("an author the owner does not follow", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, Limits{})

		_, ok, err := e.svc.Deliver(domain.Tweet{Id: "t1", UserId: stranger, Text: "hi"}, true)

		require.NoError(t, err)
		assert.False(t, ok)
		_, present := e.store.get("t1")
		assert.False(t, present)
	})

	t.Run("the owner's own echo", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, Limits{})

		_, ok, err := e.svc.Deliver(domain.Tweet{Id: "t1", UserId: owner, Text: "hi"}, true)

		require.NoError(t, err)
		assert.False(t, ok)
	})
}

func TestBlock(t *testing.T) {
	t.Parallel()
	e := newEnv(t, Limits{})
	require.NoError(t, e.store.AddTweetToTimeline(owner, domain.Tweet{Id: "t1", UserId: friend}))

	require.NoError(t, e.svc.Block("t1"))

	assert.True(t, e.tweets.IsBlocklisted("t1"))
	_, present := e.store.get("t1")
	assert.False(t, present, "a blocked tweet leaves the feed")
}

func TestRemove(t *testing.T) {
	t.Parallel()

	t.Run("the author deleted it", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, Limits{})
		require.NoError(t, e.store.AddTweetToTimeline(owner, domain.Tweet{Id: "t1", UserId: friend}))

		require.NoError(t, e.svc.Remove(friend, "t1"))

		_, present := e.store.get("t1")
		assert.False(t, present)
	})

	t.Run("a tweet this node does not hold stays", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, Limits{})
		e.tweets.deleteErr = errors.New("tweet not found")
		require.NoError(t, e.store.AddTweetToTimeline(owner, domain.Tweet{Id: "t1", UserId: friend}))

		require.Error(t, e.svc.Remove(friend, "t1"))

		_, present := e.store.get("t1")
		assert.True(t, present)
	})
}

func TestRecommend(t *testing.T) {
	t.Parallel()

	t.Run("points the owner's followers to a liked tweet", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, Limits{})

		e.svc.Recommend(domain.RecommendationLike, stranger, domain.RetweetPrefix+"t1")

		require.Len(t, e.pub.sent, 1)
		assert.Equal(t, owner, e.pub.sent[0].ownerId)
		assert.Equal(t, event.PUBLIC_POST_TIMELINE_RECOMMEND, e.pub.sent[0].dest)
		assert.Equal(t, recommendation("t1"), e.pub.sent[0].ev)
	})

	t.Run("a tweet is recommended once", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, Limits{})

		e.svc.Recommend(domain.RecommendationLike, stranger, "t1")
		e.svc.Recommend(domain.RecommendationReply, stranger, "t1")

		assert.Len(t, e.pub.sent, 1)
	})

	t.Run("the owner's own tweet is not recommended", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, Limits{})

		e.svc.Recommend(domain.RecommendationLike, owner, "t1")

		assert.Empty(t, e.pub.sent)
	})

	t.Run("recommendations are capped", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, Limits{OutgoingPerDay: 2})

		for _, id := range []string{"t1", "t2", "t3"} {
			e.svc.Recommend(domain.RecommendationLike, stranger, id)
		}

		assert.Len(t, e.pub.sent, 2)
	})
}

func TestAcceptRecommendation(t *testing.T) {
	t.Parallel()

	t.Run("the tweet comes from its author's node, the recommender stays unnamed", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, Limits{})
		e.publish("t1")

		require.NoError(t, e.svc.AcceptRecommendation(friend, recommendation("t1")))

		stored, present := e.store.get("t1")
		require.True(t, present)
		assert.Equal(t, "worth a look", stored.Text)
		require.NotNil(t, stored.Recommendation)
		assert.Equal(t, domain.RecommendationLike, stored.Recommendation.Reason)
		bt, err := json.Marshal(stored)
		require.NoError(t, err)
		assert.NotContains(t, string(bt), friend, "the feed must not keep who recommended")
		assert.Equal(t, []string{authorNode}, e.net.fetches)
	})

	t.Run("a label the author's node sent is replaced", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, Limits{})
		e.publish("t1")
		tweet := e.net.tweets["t1"]
		tweet.Recommendation = &domain.TweetRecommendation{Reason: domain.RecommendationReply}
		e.net.tweets["t1"] = tweet

		require.NoError(t, e.svc.AcceptRecommendation(friend, recommendation("t1")))

		stored, _ := e.store.get("t1")
		require.NotNil(t, stored.Recommendation)
		assert.Equal(t, domain.RecommendationLike, stored.Recommendation.Reason)
	})

	t.Run("malformed", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, Limits{})
		bad := recommendation("t1")
		bad.Reason = "retweet"

		require.ErrorIs(t, e.svc.AcceptRecommendation(friend, bad), ErrMalformedRecommendation)
	})

	unwanted := map[string]func(e *env) (string, event.TimelineRecommendEvent){
		"from someone the owner does not follow": func(*env) (string, event.TimelineRecommendEvent) {
			return stranger, recommendation("t1")
		},
		"of an author the owner follows": func(e *env) (string, event.TimelineRecommendEvent) {
			e.follows[stranger] = true
			return friend, recommendation("t1")
		},
		"of a blocked or muted author": func(e *env) (string, event.TimelineRecommendEvent) {
			e.shun[stranger] = true
			return friend, recommendation("t1")
		},
		"of a tweet moderation blocked": func(e *env) (string, event.TimelineRecommendEvent) {
			_ = e.tweets.Blocklist("t1")
			return friend, recommendation("t1")
		},
		"of a tweet already in the feed": func(e *env) (string, event.TimelineRecommendEvent) {
			_ = e.store.AddTweetToTimeline(owner, domain.Tweet{Id: "t1", UserId: stranger, Text: "earlier"})
			return friend, recommendation("t1")
		},
		"of the owner's own tweet": func(*env) (string, event.TimelineRecommendEvent) {
			ev := recommendation("t1")
			ev.AuthorId = owner
			return friend, ev
		},
	}
	for name, setup := range unwanted {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, Limits{})
			e.publish("t1")
			by, ev := setup(e)

			require.NoError(t, e.svc.AcceptRecommendation(by, ev))

			assert.Zero(t, e.net.fetchCount(), "an unwanted recommendation costs no fetch")
			stored, _ := e.store.get("t1")
			assert.Nil(t, stored.Recommendation)
		})
	}

	unfit := map[string]func(t *domain.Tweet){
		"another author's tweet": func(t *domain.Tweet) { t.UserId = friend },
		"a reply":                func(t *domain.Tweet) { p := "root"; t.ParentId = &p },
		"a sponsored tweet":      func(t *domain.Tweet) { t.Price = &domain.Price{Amount: "1"} },
		"a retweet":              func(t *domain.Tweet) { by := friend; t.RetweetedBy = &by },
		"a moderated tweet":      func(t *domain.Tweet) { t.Moderation = &domain.TweetModeration{IsOk: domain.FAIL} },
		"an old tweet":           func(t *domain.Tweet) { t.CreatedAt = time.Now().Add(-DefaultMaxTweetAge - time.Hour) },
	}
	for name, spoil := range unfit {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, Limits{})
			e.publish("t1")
			tweet := e.net.tweets["t1"]
			spoil(&tweet)
			e.net.tweets["t1"] = tweet

			require.NoError(t, e.svc.AcceptRecommendation(friend, recommendation("t1")))

			_, present := e.store.get("t1")
			assert.False(t, present)
		})
	}
}

func TestAcceptRecommendation_Limits(t *testing.T) {
	t.Parallel()

	t.Run("one followee cannot flood the feed", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, Limits{PerRecommenderPerDay: 2})
		for _, id := range []string{"t1", "t2", "t3", "t4"} {
			e.publish(id)
			require.NoError(t, e.svc.AcceptRecommendation(friend, recommendation(id)))
		}
		e.publish("t5")
		require.NoError(t, e.svc.AcceptRecommendation(friend2, recommendation("t5")))

		for _, id := range []string{"t1", "t2", "t5"} {
			_, present := e.store.get(id)
			assert.True(t, present, id)
		}
		for _, id := range []string{"t3", "t4"} {
			_, present := e.store.get(id)
			assert.False(t, present, id)
		}
		assert.Equal(t, 3, e.net.fetchCount(), "a recommendation over the quota costs the author's node nothing")
	})

	t.Run("all followees together are capped", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, Limits{IncomingPerDay: 2})
		for i, id := range []string{"t1", "t2", "t3"} {
			by := friend
			if i%2 == 1 {
				by = friend2
			}
			e.publish(id)
			require.NoError(t, e.svc.AcceptRecommendation(by, recommendation(id)))
		}

		_, present := e.store.get("t3")
		assert.False(t, present)
		assert.Equal(t, 2, e.net.fetchCount())
	})

	t.Run("a tweet several followees recommend is fetched once", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t, Limits{})
		e.publish("t1")

		require.NoError(t, e.svc.AcceptRecommendation(friend, recommendation("t1")))
		require.NoError(t, e.store.DeleteTweetFromTimeline(owner, "t1")) // the owner hid it
		require.NoError(t, e.svc.AcceptRecommendation(friend2, recommendation("t1")))

		assert.Equal(t, 1, e.net.fetchCount())
		_, present := e.store.get("t1")
		assert.False(t, present, "a tweet the owner took out does not come back")
	})
}
