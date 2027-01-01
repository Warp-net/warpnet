//nolint:all
package handler

import (
	"errors"
	"math/big"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/voice"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/database/local-store"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/Warp-net/warpnet/security"
	"github.com/stretchr/testify/require"
)

type stubRetweetUserRepo struct {
	getBatchFn func(ids ...string) ([]domain.User, error)
	getFn      func(userId string) (domain.User, error)
	createFn   func(user domain.User) (domain.User, error)
}

func (s stubRetweetUserRepo) Search(string, *uint64, *string) ([]domain.User, string, error) {
	return nil, "", nil
}
func (s stubRetweetUserRepo) Create(user domain.User) (domain.User, error) {
	if s.createFn != nil {
		return s.createFn(user)
	}
	return user, nil
}

func (s stubRetweetUserRepo) GetBatch(ids ...string) ([]domain.User, error) {
	if s.getBatchFn != nil {
		return s.getBatchFn(ids...)
	}
	return nil, nil
}
func (s stubRetweetUserRepo) Get(userId string) (domain.User, error) {
	if s.getFn != nil {
		return s.getFn(userId)
	}
	return domain.User{Id: userId, NodeId: "node-2"}, nil
}

type stubReTweetRepo struct {
	getFn           func(userID, tweetID string) (domain.Tweet, error)
	newRetweetFn    func(tweet domain.Tweet) (domain.Tweet, error)
	unRetweetFn     func(retweetedByUserID, tweetId string) error
	retweetsCountFn func(tweetId string) (uint64, error)
	retweetersFn    func(tweetId string, limit *uint64, cursor *string) ([]string, string, error)
	blocklisted     map[string]bool
}

func (s stubReTweetRepo) IsBlocklisted(tweetId string) bool { return s.blocklisted[tweetId] }

func (s stubReTweetRepo) Get(userID, tweetID string) (domain.Tweet, error) {
	if s.getFn != nil {
		return s.getFn(userID, tweetID)
	}
	return domain.Tweet{Id: tweetID, UserId: userID}, nil
}
func (s stubReTweetRepo) NewRetweet(tweet domain.Tweet, _ bool) (domain.Tweet, error) {
	if s.newRetweetFn != nil {
		return s.newRetweetFn(tweet)
	}
	return tweet, nil
}
func (s stubReTweetRepo) UnRetweet(retweetedByUserID, tweetId string, _ bool) error {
	if s.unRetweetFn != nil {
		return s.unRetweetFn(retweetedByUserID, tweetId)
	}
	return nil
}
func (s stubReTweetRepo) RetweetsCount(tweetId string) (uint64, error) {
	if s.retweetsCountFn != nil {
		return s.retweetsCountFn(tweetId)
	}
	return 0, nil
}
func (s stubReTweetRepo) Retweeters(tweetId string, limit *uint64, cursor *string) ([]string, string, error) {
	if s.retweetersFn != nil {
		return s.retweetersFn(tweetId, limit, cursor)
	}
	return nil, "", nil
}

type stubTimelineRepo struct {
	addFn    func(userId string, tweet domain.Tweet) error
	deleteFn func(userID, tweetID string) error
}

func (s stubTimelineRepo) DeleteTweetFromTimeline(userID, tweetID string) error {
	if s.deleteFn != nil {
		return s.deleteFn(userID, tweetID)
	}
	return nil
}

func (s stubTimelineRepo) AddTweetToTimeline(userId string, tweet domain.Tweet) error {
	if s.addFn != nil {
		return s.addFn(userId, tweet)
	}
	return nil
}

func (s stubTimelineRepo) Exists(string, string) (bool, error) {
	return false, nil
}

func TestStreamNewReTweetHandler(t *testing.T) {
	owner := "owner-1"
	tweetOwner := "tweet-owner"
	retweeter := owner
	tweetId := "tweet-1"

	_, actorConn := authorStream(t)
	actorNode := actorConn.Conn().RemotePeer().String()
	actorUsers := func(actorId string, otherFn func(userId string) (domain.User, error)) stubRetweetUserRepo {
		return stubRetweetUserRepo{getFn: func(userId string) (domain.User, error) {
			if userId == actorId {
				return domain.User{Id: userId, Username: "retweeter-user", NodeId: actorNode}, nil
			}
			if otherFn != nil {
				return otherFn(userId)
			}
			return domain.User{Id: userId, NodeId: "node-2"}, nil
		}}
	}

	makeTweet := func() event.NewRetweetEvent {
		rt := retweeter
		return domain.Tweet{
			Id:          tweetId,
			UserId:      tweetOwner,
			Text:        "original",
			RetweetedBy: &rt,
			CreatedAt:   time.Now(),
		}
	}

	t.Run("invalid payload", func(t *testing.T) {
		h := StreamNewReTweetHandler(stubRetweetUserRepo{}, stubReTweetRepo{}, stubTimelineRepo{}, stubModerationNotifier{}, stubStreamer{}, &voice.Voices{})
		_, err := h([]byte("{"), nil)
		if err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("missing retweeted by", func(t *testing.T) {
		h := StreamNewReTweetHandler(stubRetweetUserRepo{}, stubReTweetRepo{}, stubTimelineRepo{}, stubModerationNotifier{}, stubStreamer{}, &voice.Voices{})
		tw := domain.Tweet{Id: tweetId, UserId: tweetOwner}
		_, err := h(marshal(t, event.NewRetweetEvent(tw)), nil)
		if err == nil || err.Error() != "retweeted by unknown" {
			t.Fatalf("unexpected err: %v", err)
		}
	})

	t.Run("missing tweet id", func(t *testing.T) {
		h := StreamNewReTweetHandler(stubRetweetUserRepo{}, stubReTweetRepo{}, stubTimelineRepo{}, stubModerationNotifier{}, stubStreamer{}, &voice.Voices{})
		rt := retweeter
		tw := domain.Tweet{UserId: tweetOwner, RetweetedBy: &rt}
		_, err := h(marshal(t, event.NewRetweetEvent(tw)), nil)
		if err == nil || err.Error() != "empty retweet id" {
			t.Fatalf("unexpected err: %v", err)
		}
	})

	t.Run("repo error", func(t *testing.T) {
		repoErr := errors.New("db failed")
		h := StreamNewReTweetHandler(actorUsers(retweeter, nil), stubReTweetRepo{
			newRetweetFn: func(tweet domain.Tweet) (domain.Tweet, error) { return domain.Tweet{}, repoErr },
		}, stubTimelineRepo{}, stubModerationNotifier{}, stubStreamer{}, &voice.Voices{})
		_, err := h(marshal(t, makeTweet()), actorConn)
		if !errors.Is(err, repoErr) {
			t.Fatalf("expected repo error: %v", err)
		}
	})

	t.Run("own tweet retweet", func(t *testing.T) {
		h := StreamNewReTweetHandler(actorUsers(tweetOwner, nil), stubReTweetRepo{}, stubTimelineRepo{}, stubModerationNotifier{}, stubStreamer{
			nodeInfo: warpnet.NodeInfo{OwnerId: tweetOwner},
		}, &voice.Voices{})
		rt := tweetOwner
		tw := domain.Tweet{Id: tweetId, UserId: tweetOwner, RetweetedBy: &rt, CreatedAt: time.Now()}
		resp, err := h(marshal(t, event.NewRetweetEvent(tw)), actorConn)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if resp.(domain.Tweet).Id == "" {
			t.Fatalf("expected tweet in response")
		}
	})

	t.Run("someone retweeted my tweet - adds notification", func(t *testing.T) {
		notified := false
		h := StreamNewReTweetHandler(actorUsers(retweeter, nil), stubReTweetRepo{}, stubTimelineRepo{}, stubModerationNotifier{addFn: func(not domain.Notification) error {
			notified = true
			if not.Type != domain.NotificationRetweetType {
				t.Fatalf("expected retweet type, got: %v", not.Type)
			}
			if not.RecepientId != tweetOwner {
				t.Fatalf("expected notification for tweet owner, got: %v", not.RecepientId)
			}
			return nil
		}}, stubStreamer{
			nodeInfo: warpnet.NodeInfo{OwnerId: tweetOwner},
		}, &voice.Voices{})
		resp, err := h(marshal(t, makeTweet()), actorConn)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if resp.(domain.Tweet).Id == "" {
			t.Fatalf("expected tweet in response")
		}
		if !notified {
			t.Fatal("expected notification to be added")
		}
	})

	t.Run("boost without text stores the source text", func(t *testing.T) {
		var stored domain.Tweet
		h := StreamNewReTweetHandler(actorUsers(retweeter, nil), stubReTweetRepo{
			getFn: func(userID, tweetID string) (domain.Tweet, error) {
				return domain.Tweet{Id: tweetID, UserId: userID, Username: "author", Text: "original"}, nil
			},
			newRetweetFn: func(tweet domain.Tweet) (domain.Tweet, error) {
				stored = tweet
				return tweet, nil
			},
		}, stubTimelineRepo{}, stubModerationNotifier{}, stubStreamer{nodeInfo: warpnet.NodeInfo{OwnerId: tweetOwner}}, &voice.Voices{})
		boost := makeTweet()
		boost.Text = ""
		if _, err := h(marshal(t, boost), actorConn); err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if stored.Text != "original" || stored.Username != "author" {
			t.Fatalf("expected source text and username, got %q %q", stored.Text, stored.Username)
		}
	})

	t.Run("owner retweeter adds to timeline", func(t *testing.T) {
		timelineAdded := false
		h := StreamNewReTweetHandler(actorUsers(retweeter, nil), stubReTweetRepo{}, stubTimelineRepo{
			addFn: func(userId string, tweet domain.Tweet) error {
				timelineAdded = true
				return nil
			},
		}, stubModerationNotifier{}, stubStreamer{nodeInfo: warpnet.NodeInfo{OwnerId: owner}}, &voice.Voices{})
		resp, err := h(marshal(t, makeTweet()), actorConn)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if !timelineAdded {
			t.Fatal("expected timeline to be updated")
		}
		_ = resp
	})

	t.Run("tweet owner user not found", func(t *testing.T) {
		h := StreamNewReTweetHandler(actorUsers(retweeter, func(userId string) (domain.User, error) {
			return domain.User{}, database.ErrUserNotFound
		}), stubReTweetRepo{}, stubTimelineRepo{}, stubModerationNotifier{}, stubStreamer{nodeInfo: warpnet.NodeInfo{OwnerId: owner}}, &voice.Voices{})
		resp, err := h(marshal(t, makeTweet()), actorConn)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if resp.(domain.Tweet).Id == "" {
			t.Fatal("expected tweet response")
		}
	})

	t.Run("stream node offline", func(t *testing.T) {
		h := StreamNewReTweetHandler(actorUsers(retweeter, nil), stubReTweetRepo{}, stubTimelineRepo{}, stubModerationNotifier{}, stubStreamer{
			nodeInfo: warpnet.NodeInfo{OwnerId: owner},
			genericStreamFn: func(nodeId string, path stream.WarpRoute, data any) ([]byte, error) {
				return nil, warpnet.ErrNodeIsOffline
			},
		}, &voice.Voices{})
		_, err := h(marshal(t, makeTweet()), actorConn)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
	})

	t.Run("stream error", func(t *testing.T) {
		streamErr := errors.New("broken")
		h := StreamNewReTweetHandler(actorUsers(retweeter, nil), stubReTweetRepo{}, stubTimelineRepo{}, stubModerationNotifier{}, stubStreamer{
			nodeInfo: warpnet.NodeInfo{OwnerId: owner},
			genericStreamFn: func(nodeId string, path stream.WarpRoute, data any) ([]byte, error) {
				return nil, streamErr
			},
		}, &voice.Voices{})
		_, err := h(marshal(t, makeTweet()), actorConn)
		if err != nil {
			t.Fatalf("a failed forward must not fail the local change: %v", err)
		}
	})

	t.Run("remote response with error payload", func(t *testing.T) {
		respErr, _ := json.Marshal(event.ResponseError{Code: 500, Message: "oops"})
		h := StreamNewReTweetHandler(actorUsers(retweeter, nil), stubReTweetRepo{}, stubTimelineRepo{}, stubModerationNotifier{}, stubStreamer{
			nodeInfo: warpnet.NodeInfo{OwnerId: owner},
			genericStreamFn: func(nodeId string, path stream.WarpRoute, data any) ([]byte, error) {
				return respErr, nil
			},
		}, &voice.Voices{})
		_, err := h(marshal(t, makeTweet()), actorConn)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
	})
}

func TestStreamUnretweetHandler(t *testing.T) {
	owner := "owner-1"
	tweetOwner := "tweet-owner"
	tweetId := "tweet-1"

	_, actorConn := authorStream(t)
	actorNode := actorConn.Conn().RemotePeer().String()
	actorUsers := func(otherFn func(userId string) (domain.User, error)) stubRetweetUserRepo {
		return stubRetweetUserRepo{getFn: func(userId string) (domain.User, error) {
			if userId == owner {
				return domain.User{Id: userId, NodeId: actorNode}, nil
			}
			if otherFn != nil {
				return otherFn(userId)
			}
			return domain.User{Id: userId, NodeId: "node-2"}, nil
		}}
	}

	t.Run("invalid payload", func(t *testing.T) {
		h := StreamUnretweetHandler(stubReTweetRepo{}, stubRetweetUserRepo{}, stubTimelineRepo{}, stubStreamer{}, stubFollowChecker{})
		_, err := h([]byte("{"), nil)
		if err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("empty retweeter id", func(t *testing.T) {
		h := StreamUnretweetHandler(stubReTweetRepo{}, stubRetweetUserRepo{}, stubTimelineRepo{}, stubStreamer{}, stubFollowChecker{})
		_, err := h(marshal(t, event.UnretweetEvent{TweetId: tweetId}), nil)
		if err == nil || err.Error() != "empty retweeter id" {
			t.Fatalf("unexpected err: %v", err)
		}
	})

	t.Run("empty tweet id", func(t *testing.T) {
		h := StreamUnretweetHandler(stubReTweetRepo{}, stubRetweetUserRepo{}, stubTimelineRepo{}, stubStreamer{}, stubFollowChecker{})
		_, err := h(marshal(t, event.UnretweetEvent{RetweeterId: owner}), nil)
		if err == nil || err.Error() != "empty tweet id" {
			t.Fatalf("unexpected err: %v", err)
		}
	})

	t.Run("get tweet error", func(t *testing.T) {
		repoErr := errors.New("not found")
		h := StreamUnretweetHandler(stubReTweetRepo{getFn: func(userID, tweetID string) (domain.Tweet, error) {
			return domain.Tweet{}, repoErr
		}}, actorUsers(nil), stubTimelineRepo{}, stubStreamer{}, stubFollowChecker{})
		_, err := h(marshal(t, event.UnretweetEvent{TweetId: tweetId, RetweeterId: owner}), actorConn)
		if !errors.Is(err, repoErr) {
			t.Fatalf("expected repo error: %v", err)
		}
	})

	t.Run("unretweet error", func(t *testing.T) {
		repoErr := errors.New("db failed")
		h := StreamUnretweetHandler(stubReTweetRepo{
			unRetweetFn: func(retweetedByUserID, tweetId string) error { return repoErr },
		}, actorUsers(nil), stubTimelineRepo{}, stubStreamer{}, stubFollowChecker{})
		_, err := h(marshal(t, event.UnretweetEvent{TweetId: tweetId, RetweeterId: owner}), actorConn)
		if !errors.Is(err, repoErr) {
			t.Fatalf("expected unretweet error: %v", err)
		}
	})

	t.Run("own tweet unretweet", func(t *testing.T) {
		h := StreamUnretweetHandler(stubReTweetRepo{getFn: func(userID, tweetID string) (domain.Tweet, error) {
			return domain.Tweet{Id: tweetID, UserId: owner}, nil
		}}, actorUsers(nil), stubTimelineRepo{}, stubStreamer{nodeInfo: warpnet.NodeInfo{OwnerId: owner}}, stubFollowChecker{})
		resp, err := h(marshal(t, event.UnretweetEvent{TweetId: tweetId, RetweeterId: owner}), actorConn)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if resp != event.Accepted {
			t.Fatalf("expected accepted: %v", resp)
		}
	})

	t.Run("tweet owner not found", func(t *testing.T) {
		h := StreamUnretweetHandler(stubReTweetRepo{getFn: func(userID, tweetID string) (domain.Tweet, error) {
			return domain.Tweet{Id: tweetID, UserId: tweetOwner}, nil
		}}, actorUsers(func(userId string) (domain.User, error) {
			return domain.User{}, database.ErrUserNotFound
		}), stubTimelineRepo{}, stubStreamer{nodeInfo: warpnet.NodeInfo{OwnerId: owner}}, stubFollowChecker{})
		resp, err := h(marshal(t, event.UnretweetEvent{TweetId: tweetId, RetweeterId: owner}), actorConn)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if resp != event.Accepted {
			t.Fatalf("expected accepted: %v", resp)
		}
	})

	t.Run("stream node offline", func(t *testing.T) {
		h := StreamUnretweetHandler(stubReTweetRepo{getFn: func(userID, tweetID string) (domain.Tweet, error) {
			return domain.Tweet{Id: tweetID, UserId: tweetOwner}, nil
		}}, actorUsers(nil), stubTimelineRepo{}, stubStreamer{
			nodeInfo: warpnet.NodeInfo{OwnerId: owner},
			genericStreamFn: func(nodeId string, path stream.WarpRoute, data any) ([]byte, error) {
				return nil, warpnet.ErrNodeIsOffline
			},
		}, stubFollowChecker{})
		resp, err := h(marshal(t, event.UnretweetEvent{TweetId: tweetId, RetweeterId: owner}), actorConn)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if resp != event.Accepted {
			t.Fatalf("expected accepted: %v", resp)
		}
	})

	t.Run("stream error", func(t *testing.T) {
		streamErr := errors.New("broken")
		h := StreamUnretweetHandler(stubReTweetRepo{getFn: func(userID, tweetID string) (domain.Tweet, error) {
			return domain.Tweet{Id: tweetID, UserId: tweetOwner}, nil
		}}, actorUsers(nil), stubTimelineRepo{}, stubStreamer{
			nodeInfo: warpnet.NodeInfo{OwnerId: owner},
			genericStreamFn: func(nodeId string, path stream.WarpRoute, data any) ([]byte, error) {
				return nil, streamErr
			},
		}, stubFollowChecker{})
		_, err := h(marshal(t, event.UnretweetEvent{TweetId: tweetId, RetweeterId: owner}), actorConn)
		if err != nil {
			t.Fatalf("a failed forward must not fail the local change: %v", err)
		}
	})

	for _, tc := range []struct {
		name          string
		eventTweetId  string
		author        string
		wantTimeline  string
		wantForwarded bool
	}{
		{"foreign tweet", tweetId, tweetOwner, tweetId, true},
		{"own tweet by its id", tweetId, owner, domain.RetweetPrefix + tweetId, false},
		{"own tweet by its RT: id", domain.RetweetPrefix + tweetId, owner, domain.RetweetPrefix + tweetId, false},
	} {
		t.Run("owner unretweet of "+tc.name, func(t *testing.T) {
			var gotGet, gotUnretweet, gotTimeline string
			forwardCh := make(chan struct{}, 1)
			h := StreamUnretweetHandler(stubReTweetRepo{
				getFn: func(userID, tweetID string) (domain.Tweet, error) {
					gotGet = tweetID
					return domain.Tweet{Id: tweetID, UserId: tc.author}, nil
				},
				unRetweetFn: func(_, tweetID string) error {
					gotUnretweet = tweetID
					return nil
				},
			}, actorUsers(nil), stubTimelineRepo{deleteFn: func(userID, tweetID string) error {
				if userID != owner {
					t.Fatalf("timeline of %q touched, want %q", userID, owner)
				}
				gotTimeline = tweetID
				return nil
			}}, stubStreamer{
				nodeInfo: warpnet.NodeInfo{OwnerId: owner},
				genericStreamFn: func(nodeId string, path stream.WarpRoute, data any) ([]byte, error) {
					forwardCh <- struct{}{}
					return nil, nil
				},
			}, stubFollowChecker{})

			resp, err := h(marshal(t, event.UnretweetEvent{TweetId: tc.eventTweetId, RetweeterId: owner}), actorConn)
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if resp != event.Accepted {
				t.Fatalf("expected accepted: %v", resp)
			}
			if gotGet != tweetId || gotUnretweet != tweetId {
				t.Fatalf("expected source id %q, got get=%q unretweet=%q", tweetId, gotGet, gotUnretweet)
			}
			if gotTimeline != tc.wantTimeline {
				t.Fatalf("expected timeline delete of %q, got %q", tc.wantTimeline, gotTimeline)
			}
			wait := 100 * time.Millisecond
			if tc.wantForwarded {
				wait = time.Second
			}
			forwarded := false
			select {
			case <-forwardCh:
				forwarded = true
			case <-time.After(wait):
			}
			if forwarded != tc.wantForwarded {
				t.Fatalf("forwarded=%v, want %v", forwarded, tc.wantForwarded)
			}
		})
	}

	t.Run("forwarded unretweet leaves the author's timeline alone", func(t *testing.T) {
		h := StreamUnretweetHandler(stubReTweetRepo{getFn: func(userID, tweetID string) (domain.Tweet, error) {
			return domain.Tweet{Id: tweetID, UserId: tweetOwner}, nil
		}}, actorUsers(nil), stubTimelineRepo{deleteFn: func(userID, tweetID string) error {
			t.Fatalf("unexpected timeline delete %s/%s", userID, tweetID)
			return nil
		}}, stubStreamer{nodeInfo: warpnet.NodeInfo{OwnerId: tweetOwner}, genericStreamFn: failOnStream(t)}, stubFollowChecker{})
		resp, err := h(marshal(t, event.UnretweetEvent{TweetId: tweetId, RetweeterId: owner}), actorConn)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if resp != event.Accepted {
			t.Fatalf("expected accepted: %v", resp)
		}
	})

	t.Run("timeline failure does not fail the unretweet", func(t *testing.T) {
		h := StreamUnretweetHandler(stubReTweetRepo{getFn: func(userID, tweetID string) (domain.Tweet, error) {
			return domain.Tweet{Id: tweetID, UserId: owner}, nil
		}}, actorUsers(nil), stubTimelineRepo{deleteFn: func(userID, tweetID string) error {
			return errors.New("timeline down")
		}}, stubStreamer{nodeInfo: warpnet.NodeInfo{OwnerId: owner}}, stubFollowChecker{})
		resp, err := h(marshal(t, event.UnretweetEvent{TweetId: tweetId, RetweeterId: owner}), actorConn)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if resp != event.Accepted {
			t.Fatalf("expected accepted: %v", resp)
		}
	})

	t.Run("failed unretweet leaves the timeline alone", func(t *testing.T) {
		repoErr := errors.New("db failed")
		h := StreamUnretweetHandler(stubReTweetRepo{
			unRetweetFn: func(retweetedByUserID, tweetId string) error { return repoErr },
		}, actorUsers(nil), stubTimelineRepo{deleteFn: func(userID, tweetID string) error {
			t.Fatalf("unexpected timeline delete %s/%s", userID, tweetID)
			return nil
		}}, stubStreamer{nodeInfo: warpnet.NodeInfo{OwnerId: owner}}, stubFollowChecker{})
		_, err := h(marshal(t, event.UnretweetEvent{TweetId: tweetId, RetweeterId: owner}), actorConn)
		if !errors.Is(err, repoErr) {
			t.Fatalf("expected unretweet error: %v", err)
		}
	})
}

func newTestDB(t *testing.T) *local_store.DB {
	t.Helper()
	db, err := local_store.New("", local_store.DefaultOptions().WithInMemory(true))
	require.NoError(t, err)
	key, err := security.DeriveSimpleDatabaseKey("test", "test")
	require.NoError(t, err)
	require.NoError(t, db.Run(key))
	t.Cleanup(db.Close)
	return db
}

func newRetweetRepos(t *testing.T) (*database.TweetRepo, *database.TimelineRepo) {
	t.Helper()
	db := newTestDB(t)
	return database.NewTweetRepo(db, nil), database.NewTimelineRepo(db)
}

func timelineIds(t *testing.T, repo *database.TimelineRepo, userId string) []string {
	t.Helper()
	tweets, _, err := repo.GetTimeline(userId, nil, nil)
	if err != nil {
		t.Fatalf("timeline: %v", err)
	}
	ids := make([]string, 0, len(tweets))
	for _, tw := range tweets {
		ids = append(ids, tw.Id)
	}
	return ids
}

func TestUnretweetRemovesRetweetFromTimeline(t *testing.T) {
	tweetRepo, timelineRepo := newRetweetRepos(t)

	retweeter := "bob"
	_, conn := authorStream(t)
	actorNode := conn.Conn().RemotePeer().String()
	users := stubRetweetUserRepo{getFn: func(userId string) (domain.User, error) {
		if userId == retweeter {
			return domain.User{Id: userId, NodeId: actorNode}, nil
		}
		return domain.User{}, database.ErrUserNotFound
	}}
	streamer := stubStreamer{nodeInfo: warpnet.NodeInfo{OwnerId: retweeter}}

	rt := retweeter
	source := domain.Tweet{Id: "tweet-1", UserId: "alice", Text: "original", RetweetedBy: &rt, CreatedAt: time.Now()}
	retweet := StreamNewReTweetHandler(users, tweetRepo, timelineRepo, stubModerationNotifier{}, streamer, &voice.Voices{})
	unretweet := StreamUnretweetHandler(tweetRepo, users, timelineRepo, streamer, stubFollowChecker{})

	for round := 1; round <= 2; round++ {
		if _, err := retweet(marshal(t, event.NewRetweetEvent(source)), conn); err != nil {
			t.Fatalf("round %d retweet: %v", round, err)
		}
		if ids := timelineIds(t, timelineRepo, retweeter); len(ids) != 1 || ids[0] != source.Id {
			t.Fatalf("round %d: expected the retweet in timeline, got %v", round, ids)
		}
		if count, err := tweetRepo.RetweetsCount(source.Id); err != nil || count != 1 {
			t.Fatalf("round %d: expected 1 retweet, got %d (%v)", round, count, err)
		}

		if _, err := unretweet(marshal(t, event.UnretweetEvent{TweetId: source.Id, RetweeterId: retweeter}), conn); err != nil {
			t.Fatalf("round %d unretweet: %v", round, err)
		}
		if ids := timelineIds(t, timelineRepo, retweeter); len(ids) != 0 {
			t.Fatalf("round %d: expected empty timeline after unretweet, got %v", round, ids)
		}
		if _, err := tweetRepo.Get(retweeter, source.Id); !errors.Is(err, database.ErrTweetNotFound) {
			t.Fatalf("round %d: expected the retweet gone from the profile, got %v", round, err)
		}
		if count, err := tweetRepo.RetweetsCount(source.Id); err != nil || count != 0 {
			t.Fatalf("round %d: expected 0 retweets, got %d (%v)", round, count, err)
		}
	}
}

func TestUnretweetOfOwnTweetKeepsTheOriginal(t *testing.T) {
	tweetRepo, timelineRepo := newRetweetRepos(t)

	owner := "alice"
	_, conn := authorStream(t)
	actorNode := conn.Conn().RemotePeer().String()
	users := stubRetweetUserRepo{getFn: func(userId string) (domain.User, error) {
		return domain.User{Id: userId, NodeId: actorNode}, nil
	}}
	streamer := stubStreamer{nodeInfo: warpnet.NodeInfo{OwnerId: owner}, genericStreamFn: failOnStream(t)}

	original, err := tweetRepo.Create(owner, domain.Tweet{UserId: owner, Text: "original", CreatedAt: time.Now()})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := timelineRepo.AddTweetToTimeline(owner, original); err != nil {
		t.Fatalf("timeline: %v", err)
	}
	retweetId := domain.RetweetPrefix + original.Id

	for _, unretweetId := range []string{original.Id, retweetId} {
		rt := owner
		source := original
		source.RetweetedBy = &rt
		retweet := StreamNewReTweetHandler(users, tweetRepo, timelineRepo, stubModerationNotifier{}, streamer, &voice.Voices{})
		if _, err := retweet(marshal(t, event.NewRetweetEvent(source)), conn); err != nil {
			t.Fatalf("retweet: %v", err)
		}
		if ids := timelineIds(t, timelineRepo, owner); len(ids) != 2 {
			t.Fatalf("expected the original and the retweet in timeline, got %v", ids)
		}

		unretweet := StreamUnretweetHandler(tweetRepo, users, timelineRepo, streamer, stubFollowChecker{})
		if _, err := unretweet(marshal(t, event.UnretweetEvent{TweetId: unretweetId, RetweeterId: owner}), conn); err != nil {
			t.Fatalf("unretweet %q: %v", unretweetId, err)
		}

		if _, err := tweetRepo.Get(owner, original.Id); err != nil {
			t.Fatalf("unretweet %q deleted the original: %v", unretweetId, err)
		}
		if _, err := tweetRepo.Get(owner, retweetId); !errors.Is(err, database.ErrTweetNotFound) {
			t.Fatalf("unretweet %q left the retweet: %v", unretweetId, err)
		}
		if ids := timelineIds(t, timelineRepo, owner); len(ids) != 1 || ids[0] != original.Id {
			t.Fatalf("unretweet %q: expected only the original in timeline, got %v", unretweetId, ids)
		}
		if count, err := tweetRepo.RetweetsCount(original.Id); err != nil || count != 0 {
			t.Fatalf("unretweet %q: expected 0 retweets, got %d (%v)", unretweetId, count, err)
		}
	}
}

func TestUnretweetKeepsFollowedAuthorsTweetInTimeline(t *testing.T) {
	tweetRepo, timelineRepo := newRetweetRepos(t)

	retweeter := "bob"
	_, conn := authorStream(t)
	actorNode := conn.Conn().RemotePeer().String()
	users := stubRetweetUserRepo{getFn: func(userId string) (domain.User, error) {
		if userId == retweeter {
			return domain.User{Id: userId, NodeId: actorNode}, nil
		}
		return domain.User{}, database.ErrUserNotFound
	}}
	streamer := stubStreamer{nodeInfo: warpnet.NodeInfo{OwnerId: retweeter}}

	followed, err := tweetRepo.Create("alice", domain.Tweet{
		Id: "tweet-1", UserId: "alice", Text: "original", CreatedAt: time.Now().Add(-time.Hour),
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := timelineRepo.AddTweetToTimeline(retweeter, followed); err != nil {
		t.Fatalf("timeline: %v", err)
	}

	rt := retweeter
	source := followed
	source.RetweetedBy = &rt
	source.CreatedAt = time.Now()
	retweet := StreamNewReTweetHandler(users, tweetRepo, timelineRepo, stubModerationNotifier{}, streamer, &voice.Voices{})
	if _, err := retweet(marshal(t, event.NewRetweetEvent(source)), conn); err != nil {
		t.Fatalf("retweet: %v", err)
	}

	feed, _, err := timelineRepo.GetTimeline(retweeter, nil, nil)
	if err != nil {
		t.Fatalf("timeline: %v", err)
	}
	if len(feed) != 1 || feed[0].RetweetedBy == nil {
		t.Fatalf("expected only the retweet in timeline, got %+v", feed)
	}

	unretweet := StreamUnretweetHandler(tweetRepo, users, timelineRepo, streamer, stubFollowChecker{following: true})
	if _, err := unretweet(marshal(t, event.UnretweetEvent{TweetId: source.Id, RetweeterId: retweeter}), conn); err != nil {
		t.Fatalf("unretweet: %v", err)
	}

	tweets, _, err := timelineRepo.GetTimeline(retweeter, nil, nil)
	if err != nil {
		t.Fatalf("timeline: %v", err)
	}
	if len(tweets) != 1 || tweets[0].Id != followed.Id || tweets[0].RetweetedBy != nil {
		t.Fatalf("expected only alice's own tweet in timeline, got %+v", tweets)
	}

	if _, err := retweet(marshal(t, event.NewRetweetEvent(source)), conn); err != nil {
		t.Fatalf("retweet: %v", err)
	}
	unretweet = StreamUnretweetHandler(tweetRepo, users, timelineRepo, streamer, stubFollowChecker{})
	if _, err := unretweet(marshal(t, event.UnretweetEvent{TweetId: source.Id, RetweeterId: retweeter}), conn); err != nil {
		t.Fatalf("unretweet: %v", err)
	}
	if tweets, _, _ = timelineRepo.GetTimeline(retweeter, nil, nil); len(tweets) != 0 {
		t.Fatalf("a tweet of an author the owner does not follow came back: %+v", tweets)
	}
}

func TestEditOfSelfRetweetedTweetKeepsTheTweet(t *testing.T) {
	tweetRepo, timelineRepo := newRetweetRepos(t)

	owner := "alice"
	original, err := tweetRepo.Create(owner, domain.Tweet{UserId: owner, Text: "original", CreatedAt: time.Now()})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	rt := owner
	source := original
	source.RetweetedBy = &rt
	retweet, err := tweetRepo.NewRetweet(source, true)
	if err != nil {
		t.Fatalf("retweet: %v", err)
	}
	if err := timelineRepo.AddTweetToTimeline(owner, retweet); err != nil {
		t.Fatalf("timeline: %v", err)
	}

	edit := StreamEditTweetHandler(tweetRepo, timelineRepo, nil, nil)
	if _, err := edit(marshal(t, event.EditTweetEvent{UserId: owner, TweetId: original.Id, Text: "edited"}), nil); err != nil {
		t.Fatalf("edit: %v", err)
	}

	edited, err := tweetRepo.Get(owner, original.Id)
	if err != nil {
		t.Fatalf("edit deleted the tweet: %v", err)
	}
	if edited.Text != "edited" {
		t.Fatalf("expected edited text, got %q", edited.Text)
	}
	if _, err := tweetRepo.Get(owner, domain.RetweetPrefix+original.Id); !errors.Is(err, database.ErrTweetNotFound) {
		t.Fatalf("expected the self-retweet cancelled, got %v", err)
	}
	if ids := timelineIds(t, timelineRepo, owner); slices.Contains(ids, retweet.Id) {
		t.Fatalf("expected the cancelled retweet gone from the timeline, got %v", ids)
	}
	if count, err := tweetRepo.RetweetsCount(original.Id); err != nil || count != 0 {
		t.Fatalf("expected 0 retweets, got %d (%v)", count, err)
	}
}

func TestStreamNewReTweetHandler_SponsoredSourceKeepsOnlyTheTeaser(t *testing.T) {
	retweeter := "owner-1"
	_, actorConn := authorStream(t)
	users := stubRetweetUserRepo{getFn: func(userId string) (domain.User, error) {
		return domain.User{Id: userId, NodeId: actorConn.Conn().RemotePeer().String()}, nil
	}}
	var stored domain.Tweet
	repo := stubReTweetRepo{
		getFn: func(userID, tweetID string) (domain.Tweet, error) {
			return domain.Tweet{Id: tweetID, UserId: userID, Price: &domain.Price{Amount: "1.5", Units: big.NewInt(1500000)}}, nil
		},
		newRetweetFn: func(tweet domain.Tweet) (domain.Tweet, error) {
			stored = tweet
			return tweet, nil
		},
	}
	h := StreamNewReTweetHandler(users, repo, stubTimelineRepo{}, stubModerationNotifier{}, stubStreamer{nodeInfo: warpnet.NodeInfo{OwnerId: retweeter}}, &voice.Voices{})

	video := "video-1"
	_, err := h(marshal(t, event.NewRetweetEvent{
		Id: "tweet-1", UserId: "author-1", Text: "unlocked text", ImageKeys: []string{"img-1"}, VideoKey: &video,
		RetweetedBy: &retweeter, CreatedAt: time.Now(),
	}), actorConn)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if stored.Text != "" || len(stored.ImageKeys) != 0 || stored.VideoKey != nil || !stored.IsSponsored() {
		t.Fatalf("a retweet of a sponsored tweet must carry only the teaser, got %+v", stored)
	}
}

func TestStreamNewReTweetHandler_ModeratedSourceIsRefused(t *testing.T) {
	retweeter := "owner-1"
	_, actorConn := authorStream(t)
	users := stubRetweetUserRepo{getFn: func(userId string) (domain.User, error) {
		return domain.User{Id: userId, NodeId: actorConn.Conn().RemotePeer().String()}, nil
	}}
	repo := stubReTweetRepo{
		blocklisted: map[string]bool{"tweet-1": true},
		newRetweetFn: func(domain.Tweet) (domain.Tweet, error) {
			t.Fatal("a moderated tweet must not be passed on")
			return domain.Tweet{}, nil
		},
	}
	h := StreamNewReTweetHandler(users, repo, stubTimelineRepo{}, stubModerationNotifier{}, stubStreamer{nodeInfo: warpnet.NodeInfo{OwnerId: retweeter}}, &voice.Voices{})

	quoted, quotedAuthor := "tweet-1", "author-1"
	for name, ev := range map[string]event.NewRetweetEvent{
		"retweet": {Id: domain.RetweetPrefix + "tweet-1", UserId: "author-1", Text: "banned", RetweetedBy: &retweeter, CreatedAt: time.Now()},
		"quote": {Id: "quote-1", UserId: retweeter, Text: "look", QuotedTweetId: &quoted, QuotedUserId: &quotedAuthor,
			RetweetedBy: &retweeter, CreatedAt: time.Now()},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := h(marshal(t, ev), actorConn)
			if err == nil || err.Error() != "tweet is moderated" {
				t.Fatalf("expected the moderated tweet to be refused, got: %v", err)
			}
		})
	}
}

// deleteBeforeRetweetRepo runs beforeRetweet right before the retweet is stored,
// the window in which a delete from another device can land.
type deleteBeforeRetweetRepo struct {
	*database.TweetRepo
	beforeRetweet func()
}

func (r deleteBeforeRetweetRepo) NewRetweet(tweet domain.Tweet, isTransitive bool) (domain.Tweet, error) {
	r.beforeRetweet()
	return r.TweetRepo.NewRetweet(tweet, isTransitive)
}

type ownRetweetFixture struct {
	owner     string
	tweetRepo *database.TweetRepo
	timeline  *database.TimelineRepo
	users     stubRetweetUserRepo
	streamer  stubStreamer
	conn      warpnet.WarpStream
	tweet     domain.Tweet
	remove    warpnet.WarpHandlerFunc
}

func newOwnRetweetFixture(t *testing.T) ownRetweetFixture {
	t.Helper()
	return newOwnRetweetFixtureOn(t, newTestDB(t))
}

func newOwnRetweetFixtureOn(t *testing.T, db *local_store.DB) ownRetweetFixture {
	t.Helper()
	const owner = "alice"
	tweetRepo, timeline := database.NewTweetRepo(db, nil), database.NewTimelineRepo(db)
	_, conn := authorStream(t)
	tweet, err := tweetRepo.Create(owner, domain.Tweet{UserId: owner, Text: "original", CreatedAt: time.Now()})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := timeline.AddTweetToTimeline(owner, tweet); err != nil {
		t.Fatalf("timeline: %v", err)
	}
	return ownRetweetFixture{
		owner:     owner,
		tweetRepo: tweetRepo,
		timeline:  timeline,
		users: stubRetweetUserRepo{getFn: func(userId string) (domain.User, error) {
			return domain.User{Id: userId, NodeId: conn.Conn().RemotePeer().String()}, nil
		}},
		streamer: stubStreamer{nodeInfo: warpnet.NodeInfo{OwnerId: owner}},
		conn:     conn,
		tweet:    tweet,
		remove: StreamDeleteTweetHandler(
			stubTweetBroadcaster{}, stubAuth{owner: domain.Owner{UserId: owner}},
			tweetRepo, timeline, stubTweetReactionRepo{}, stubTweetMediaRepo{}, stubStreamer{}, nil,
		),
	}
}

func (f ownRetweetFixture) retweetEvent() event.NewRetweetEvent {
	by := f.owner
	source := f.tweet
	source.RetweetedBy = &by
	return event.NewRetweetEvent(source)
}

func (f ownRetweetFixture) deleteSource(t *testing.T) {
	t.Helper()
	if _, err := f.remove(marshal(t, event.DeleteTweetEvent{UserId: f.owner, TweetId: f.tweet.Id}), nil); err != nil {
		t.Fatalf("delete: %v", err)
	}
}

func (f ownRetweetFixture) requireNoRetweetLeft(t *testing.T) {
	t.Helper()
	if ids := timelineIds(t, f.timeline, f.owner); len(ids) != 0 {
		t.Fatalf("expected an empty timeline, got %v", ids)
	}
	if _, err := f.tweetRepo.Get(f.owner, domain.RetweetPrefix+f.tweet.Id); !errors.Is(err, database.ErrTweetNotFound) {
		t.Fatalf("expected the retweet gone, got %v", err)
	}
	if count, err := f.tweetRepo.RetweetsCount(f.tweet.Id); err == nil && count != 0 {
		t.Fatalf("expected no retweets, got %d", count)
	}
}

func TestRetweetOfDeletedOwnTweetIsRefused(t *testing.T) {
	f := newOwnRetweetFixture(t)
	f.deleteSource(t)

	h := StreamNewReTweetHandler(f.users, f.tweetRepo, f.timeline, stubModerationNotifier{}, f.streamer, &voice.Voices{})
	if _, err := h(marshal(t, f.retweetEvent()), f.conn); !errors.Is(err, database.ErrTweetNotFound) {
		t.Fatalf("expected tweet not found, got %v", err)
	}
	f.requireNoRetweetLeft(t)
}

func TestRetweetOfOwnReplyIsAccepted(t *testing.T) {
	f := newOwnRetweetFixture(t)
	parent := f.tweet.Id
	reply, err := f.tweetRepo.AddReply(domain.Tweet{UserId: f.owner, Text: "reply", ParentId: &parent}, true)
	if err != nil {
		t.Fatalf("reply: %v", err)
	}
	by := f.owner

	h := StreamNewReTweetHandler(f.users, f.tweetRepo, f.timeline, stubModerationNotifier{}, f.streamer, &voice.Voices{})
	payload := event.NewRetweetEvent{
		Id: reply.Id, UserId: f.owner, Text: reply.Text, ParentId: &parent, RetweetedBy: &by, CreatedAt: time.Now(),
	}
	if _, err := h(marshal(t, payload), f.conn); err != nil {
		t.Fatalf("a reply is stored under its parent and must stay retweetable: %v", err)
	}
	stored, err := f.tweetRepo.Get(f.owner, domain.RetweetPrefix+reply.Id)
	if err != nil {
		t.Fatalf("expected the retweet stored: %v", err)
	}
	if stored.ParentId != nil {
		t.Fatalf("the retweet itself must not read as a reply, got parent %q", *stored.ParentId)
	}
	if count, err := f.tweetRepo.RetweetsCount(reply.Id); err != nil || count != 1 {
		t.Fatalf("expected one retweet, got %d (%v)", count, err)
	}
}

func TestQuoteOfDeletedTweetIsStillPosted(t *testing.T) {
	f := newOwnRetweetFixture(t)
	f.deleteSource(t)

	by, source, author := f.owner, f.tweet.Id, f.owner
	h := StreamNewReTweetHandler(f.users, f.tweetRepo, f.timeline, stubModerationNotifier{}, f.streamer, &voice.Voices{})
	payload := event.NewRetweetEvent{
		Id: source, UserId: f.owner, Text: "my take", RetweetedBy: &by,
		QuotedTweetId: &source, QuotedUserId: &author, CreatedAt: time.Now(),
	}
	if _, err := h(marshal(t, payload), f.conn); err != nil {
		t.Fatalf("a quote is the retweeter's own tweet: %v", err)
	}
}

func TestRepeatRetweetKeepsOneFeedEntry(t *testing.T) {
	f := newOwnRetweetFixture(t)
	h := StreamNewReTweetHandler(f.users, f.tweetRepo, f.timeline, stubModerationNotifier{}, f.streamer, &voice.Voices{})

	for range 3 {
		ev := f.retweetEvent()
		ev.CreatedAt = time.Now()
		if _, err := h(marshal(t, ev), f.conn); err != nil {
			t.Fatalf("retweet: %v", err)
		}
	}

	if ids := timelineIds(t, f.timeline, f.owner); len(ids) != 2 {
		t.Fatalf("expected the tweet and one retweet in the feed, got %v", ids)
	}
	if count, err := f.tweetRepo.RetweetsCount(f.tweet.Id); err != nil || count != 1 {
		t.Fatalf("expected one retweet, got %d (%v)", count, err)
	}
}

func TestRetweetAgainAfterUnretweetReturnsToTheFeed(t *testing.T) {
	f := newOwnRetweetFixture(t)
	retweet := StreamNewReTweetHandler(f.users, f.tweetRepo, f.timeline, stubModerationNotifier{}, f.streamer, &voice.Voices{})
	unretweet := StreamUnretweetHandler(f.tweetRepo, f.users, f.timeline, f.streamer, stubFollowChecker{})

	for _, step := range []warpnet.WarpHandlerFunc{retweet, nil, retweet} {
		var err error
		if step == nil {
			_, err = unretweet(marshal(t, event.UnretweetEvent{TweetId: f.tweet.Id, RetweeterId: f.owner}), f.conn)
		} else {
			_, err = step(marshal(t, f.retweetEvent()), f.conn)
		}
		if err != nil {
			t.Fatalf("step: %v", err)
		}
	}

	if ids := timelineIds(t, f.timeline, f.owner); len(ids) != 2 {
		t.Fatalf("expected the tweet and its retweet in the feed, got %v", ids)
	}
}

func TestDeleteOfReplyWithoutParentChangesNothing(t *testing.T) {
	f := newOwnRetweetFixture(t)
	parent := f.tweet.Id
	reply, err := f.tweetRepo.AddReply(domain.Tweet{UserId: f.owner, Text: "reply", ParentId: &parent}, true)
	if err != nil {
		t.Fatalf("reply: %v", err)
	}
	by := f.owner
	h := StreamNewReTweetHandler(f.users, f.tweetRepo, f.timeline, stubModerationNotifier{}, f.streamer, &voice.Voices{})
	payload := event.NewRetweetEvent{
		Id: reply.Id, UserId: f.owner, Text: reply.Text, ParentId: &parent, RetweetedBy: &by, CreatedAt: time.Now(),
	}
	if _, err := h(marshal(t, payload), f.conn); err != nil {
		t.Fatalf("retweet: %v", err)
	}

	_, err = f.remove(marshal(t, event.DeleteTweetEvent{UserId: f.owner, TweetId: reply.Id}), nil)
	if !errors.Is(err, database.ErrTweetNotFound) {
		t.Fatalf("the caller must learn that nothing was deleted, got %v", err)
	}
	if _, err := f.tweetRepo.GetReply(parent, reply.Id); err != nil {
		t.Fatalf("the reply must stay: %v", err)
	}
	if _, err := f.tweetRepo.Get(f.owner, domain.RetweetPrefix+reply.Id); err != nil {
		t.Fatalf("its retweet must stay: %v", err)
	}
	if ids := timelineIds(t, f.timeline, f.owner); len(ids) != 2 {
		t.Fatalf("expected the feed untouched, got %v", ids)
	}
}

func TestDeleteRemovesOwnRetweetFromTimeline(t *testing.T) {
	f := newOwnRetweetFixture(t)
	h := StreamNewReTweetHandler(f.users, f.tweetRepo, f.timeline, stubModerationNotifier{}, f.streamer, &voice.Voices{})
	if _, err := h(marshal(t, f.retweetEvent()), f.conn); err != nil {
		t.Fatalf("retweet: %v", err)
	}

	f.deleteSource(t)
	f.requireNoRetweetLeft(t)
}

func TestRetweetRacingDeleteLeavesNothing(t *testing.T) {
	t.Run("delete lands before the retweet is stored", func(t *testing.T) {
		f := newOwnRetweetFixture(t)
		repo := deleteBeforeRetweetRepo{TweetRepo: f.tweetRepo, beforeRetweet: func() { f.deleteSource(t) }}
		h := StreamNewReTweetHandler(f.users, repo, f.timeline, stubModerationNotifier{}, f.streamer, &voice.Voices{})
		if _, err := h(marshal(t, f.retweetEvent()), f.conn); !errors.Is(err, database.ErrTweetNotFound) {
			t.Fatalf("expected tweet not found, got %v", err)
		}
		f.requireNoRetweetLeft(t)
	})

	t.Run("delete lands before the timeline entry is added", func(t *testing.T) {
		f := newOwnRetweetFixture(t)
		timeline := deleteBeforeRefreshTimeline{TimelineRepo: f.timeline, beforeAdd: func() { f.deleteSource(t) }}
		h := StreamNewReTweetHandler(f.users, f.tweetRepo, timeline, stubModerationNotifier{}, f.streamer, &voice.Voices{})
		if _, err := h(marshal(t, f.retweetEvent()), f.conn); !errors.Is(err, database.ErrTweetNotFound) {
			t.Fatalf("expected tweet not found, got %v", err)
		}
		f.requireNoRetweetLeft(t)
	})
}

func TestRetweetAgainstDeleteNeverLeavesARetweetBehind(t *testing.T) {
	db := newTestDB(t)
	for round := range 40 {
		f := newOwnRetweetFixtureOn(t, db)
		h := StreamNewReTweetHandler(f.users, f.tweetRepo, f.timeline, stubModerationNotifier{}, f.streamer, &voice.Voices{})

		var wg sync.WaitGroup
		wg.Go(func() {
			_, _ = h(marshal(t, f.retweetEvent()), f.conn) // refused or accepted, both are fine
		})
		wg.Go(func() {
			for {
				_, err := f.remove(marshal(t, event.DeleteTweetEvent{UserId: f.owner, TweetId: f.tweet.Id}), nil)
				if !errors.Is(err, local_store.ErrConflict) {
					return
				}
			}
		})
		wg.Wait()

		require.Empty(t, timelineIds(t, f.timeline, f.owner), "round %d", round)
		_, err := f.tweetRepo.Get(f.owner, domain.RetweetPrefix+f.tweet.Id)
		require.ErrorIs(t, err, database.ErrTweetNotFound, "round %d: the retweet must be gone", round)
	}
}

func TestRetweetOfForeignReplyIsForwardedWithItsParent(t *testing.T) {
	f := newOwnRetweetFixture(t)
	by, parent := f.owner, "bobs-root"

	forwardCh := make(chan event.NewRetweetEvent, 1)
	streamer := stubStreamer{
		nodeInfo: warpnet.NodeInfo{OwnerId: f.owner},
		genericStreamFn: func(_ string, _ stream.WarpRoute, data any) ([]byte, error) {
			forwardCh <- data.(event.NewRetweetEvent)
			return nil, nil
		},
	}
	h := StreamNewReTweetHandler(f.users, f.tweetRepo, f.timeline, stubModerationNotifier{}, streamer, &voice.Voices{})
	payload := event.NewRetweetEvent{
		Id: "bobs-reply", UserId: "bob", Text: "reply", ParentId: &parent, RetweetedBy: &by, CreatedAt: time.Now(),
	}
	if _, err := h(marshal(t, payload), f.conn); err != nil {
		t.Fatalf("retweet: %v", err)
	}
	var forwarded event.NewRetweetEvent
	select {
	case forwarded = <-forwardCh:
	case <-time.After(time.Second):
		t.Fatal("retweet not forwarded to the author's node")
	}
	if forwarded.ParentId == nil || *forwarded.ParentId != parent {
		t.Fatalf("the author's node needs the parent to find its reply, got %+v", forwarded.ParentId)
	}
}

func TestForwardedRetweetOfOwnReplyIsAccepted(t *testing.T) {
	f := newOwnRetweetFixture(t)
	parent := f.tweet.Id
	reply, err := f.tweetRepo.AddReply(domain.Tweet{UserId: f.owner, Text: "reply", ParentId: &parent}, true)
	if err != nil {
		t.Fatalf("reply: %v", err)
	}

	by := "bob"
	h := StreamNewReTweetHandler(f.users, f.tweetRepo, f.timeline, stubModerationNotifier{}, f.streamer, &voice.Voices{})
	payload := event.NewRetweetEvent{
		Id: reply.Id, UserId: f.owner, Text: reply.Text, ParentId: &parent, RetweetedBy: &by, CreatedAt: time.Now(),
	}
	if _, err := h(marshal(t, payload), f.conn); err != nil {
		t.Fatalf("a remote retweet of the owner's reply must be accepted: %v", err)
	}
	if count, err := f.tweetRepo.RetweetsCount(reply.Id); err != nil || count != 1 {
		t.Fatalf("expected one retweet, got %d (%v)", count, err)
	}
}

func TestRetweetOfRootTweetWithItsOwnIdAsParentIsChecked(t *testing.T) {
	f := newOwnRetweetFixture(t)
	f.deleteSource(t)

	ev := f.retweetEvent()
	ev.ParentId = &ev.Id
	h := StreamNewReTweetHandler(f.users, f.tweetRepo, f.timeline, stubModerationNotifier{}, f.streamer, &voice.Voices{})
	if _, err := h(marshal(t, ev), f.conn); !errors.Is(err, database.ErrTweetNotFound) {
		t.Fatalf("a root tweet naming itself as parent is not a reply, got %v", err)
	}
}

func TestRetweetKeepsTheSourceMedia(t *testing.T) {
	f := newOwnRetweetFixture(t)
	video := "vid-1"
	source, err := f.tweetRepo.Create("bob", domain.Tweet{
		UserId: "bob", Text: "look", ImageKeys: []string{"img-1"}, VideoKey: &video, CreatedAt: time.Now(),
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	by := f.owner
	h := StreamNewReTweetHandler(f.users, f.tweetRepo, f.timeline, stubModerationNotifier{}, f.streamer, &voice.Voices{})
	payload := event.NewRetweetEvent{Id: source.Id, UserId: "bob", Text: source.Text, RetweetedBy: &by, CreatedAt: time.Now()}
	if _, err := h(marshal(t, payload), f.conn); err != nil {
		t.Fatalf("retweet: %v", err)
	}

	feed, _, err := f.timeline.GetTimeline(f.owner, nil, nil)
	if err != nil {
		t.Fatalf("timeline: %v", err)
	}
	for _, tweet := range feed {
		if tweet.Id != source.Id {
			continue
		}
		if len(tweet.ImageKeys) != 1 || tweet.ImageKeys[0] != "img-1" || tweet.VideoKey == nil || *tweet.VideoKey != video {
			t.Fatalf("the retweet lost the media: %+v", tweet)
		}
		return
	}
	t.Fatal("the retweet is not in the feed")
}

func TestRetweetedTweetOpensWhenItsAuthorCannotServeIt(t *testing.T) {
	parent := "carols-root"
	notFound := marshal(t, event.ResponseError{Code: 500, Message: database.ErrTweetNotFound.Error()})
	tests := []struct {
		name     string
		parentId *string
		resp     []byte
		err      error
	}{
		{name: "author is offline", err: warpnet.ErrNodeIsOffline},
		{name: "a reply is asked for without its parent", parentId: &parent, resp: notFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newOwnRetweetFixture(t)
			by := f.owner
			h := StreamNewReTweetHandler(f.users, f.tweetRepo, f.timeline, stubModerationNotifier{}, f.streamer, &voice.Voices{})
			payload := event.NewRetweetEvent{
				Id: "bobs-tweet", UserId: "bob", Text: "look", ImageKeys: []string{"img-1"},
				ParentId: tt.parentId, RetweetedBy: &by, CreatedAt: time.Now(),
			}
			if _, err := h(marshal(t, payload), f.conn); err != nil {
				t.Fatalf("retweet: %v", err)
			}

			get := StreamGetTweetHandler(f.tweetRepo, stubAuth{owner: domain.Owner{UserId: f.owner}}, stubTweetUserRepo{}, stubStreamer{
				genericStreamFn: func(string, stream.WarpRoute, any) ([]byte, error) { return tt.resp, tt.err },
			})
			resp, err := get(marshal(t, event.GetTweetEvent{UserId: "bob", TweetId: "bobs-tweet"}), nil)
			if err != nil {
				t.Fatalf("a retweeted tweet must open: %v", err)
			}
			if tweet := resp.(domain.Tweet); tweet.Text != "look" || len(tweet.ImageKeys) != 1 {
				t.Fatalf("unexpected tweet: %+v", tweet)
			}
		})
	}
}

func TestSponsoredTweetAskedForUnderAnotherAuthorStaysATeaser(t *testing.T) {
	f := newOwnRetweetFixture(t)
	source, err := f.tweetRepo.Create(f.owner, domain.Tweet{
		UserId: f.owner, Text: "paid", ImageKeys: []string{"paid-img"}, Price: &domain.Price{Amount: "1"}, CreatedAt: time.Now(),
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	get := StreamGetTweetHandler(f.tweetRepo, stubAuth{owner: domain.Owner{UserId: f.owner}}, stubTweetUserRepo{}, stubStreamer{
		genericStreamFn: func(string, stream.WarpRoute, any) ([]byte, error) { return nil, warpnet.ErrNodeIsOffline },
	})
	resp, err := get(marshal(t, event.GetTweetEvent{UserId: "bob", TweetId: source.Id}), f.conn)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if tweet := resp.(domain.Tweet); len(tweet.ImageKeys) != 0 {
		t.Fatalf("the paid media leaked: %+v", tweet)
	}
}

func TestStoredTweetIsServedFirstAndRefreshedFromItsAuthor(t *testing.T) {
	const owner, author = "alice", "bob"
	created := time.Now().Add(-time.Hour).UTC()
	edited := created.Add(time.Minute)
	by, parent := owner, "root-1"

	tests := []struct {
		name  string
		store func(t *testing.T, f ownRetweetFixture)
		ev    event.GetTweetEvent
		fresh domain.Tweet
		want  string
		asked string
	}{
		{
			name: "an edited tweet",
			store: func(t *testing.T, f ownRetweetFixture) {
				_, err := f.tweetRepo.Create(author, domain.Tweet{Id: "t1", UserId: author, Text: "old", CreatedAt: created})
				require.NoError(t, err)
			},
			ev:    event.GetTweetEvent{UserId: author, TweetId: "t1"},
			fresh: domain.Tweet{Id: "t1", UserId: author, Text: "new", CreatedAt: created, UpdatedAt: &edited},
			want:  "new", asked: author,
		},
		{
			name: "an unedited tweet is not written again",
			store: func(t *testing.T, f ownRetweetFixture) {
				_, err := f.tweetRepo.Create(author, domain.Tweet{Id: "t1", UserId: author, Text: "old", CreatedAt: created})
				require.NoError(t, err)
			},
			ev:    event.GetTweetEvent{UserId: author, TweetId: "t1"},
			fresh: domain.Tweet{Id: "t1", UserId: author, Text: "other", CreatedAt: created},
			want:  "old", asked: author,
		},
		{
			name: "the owner's retweet",
			store: func(t *testing.T, f ownRetweetFixture) {
				_, err := f.tweetRepo.NewRetweet(domain.Tweet{Id: "t1", UserId: author, Text: "old", RetweetedBy: &by, CreatedAt: created}, true)
				require.NoError(t, err)
			},
			ev:    event.GetTweetEvent{UserId: author, TweetId: "t1"},
			fresh: domain.Tweet{Id: "t1", UserId: author, Text: "new", CreatedAt: created.Add(-time.Hour), UpdatedAt: &edited},
			want:  "new", asked: author,
		},
		{
			name: "a reply",
			store: func(t *testing.T, f ownRetweetFixture) {
				_, err := f.tweetRepo.AddReply(domain.Tweet{Id: "t1", UserId: author, Text: "old", ParentId: &parent, RootId: parent, CreatedAt: created}, false)
				require.NoError(t, err)
			},
			ev:    event.GetTweetEvent{UserId: author, TweetId: "t1", ParentId: parent},
			fresh: domain.Tweet{Id: "t1", UserId: author, Text: "new", ParentId: &parent, RootId: parent, CreatedAt: created, UpdatedAt: &edited},
			want:  "new", asked: author,
		},
		{
			name: "the author a request names is not the one asked",
			store: func(t *testing.T, f ownRetweetFixture) {
				_, err := f.tweetRepo.AddReply(domain.Tweet{Id: "t1", UserId: author, Text: "old", ParentId: &parent, RootId: parent, CreatedAt: created}, false)
				require.NoError(t, err)
			},
			ev:    event.GetTweetEvent{UserId: "mallory", TweetId: "t1", ParentId: parent},
			fresh: domain.Tweet{Id: "t1", UserId: author, Text: "new", ParentId: &parent, RootId: parent, CreatedAt: created, UpdatedAt: &edited},
			want:  "new", asked: author,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newOwnRetweetFixture(t)
			tt.store(t, f)
			answer, asked := make(chan struct{}), make(chan string, 1)
			get := StreamGetTweetHandler(f.tweetRepo, stubAuth{owner: domain.Owner{UserId: owner}}, stubTweetUserRepo{
				getFn: func(id string) (domain.User, error) { return domain.User{Id: id, NodeId: id}, nil },
			}, stubStreamer{genericStreamFn: func(nodeId string, _ stream.WarpRoute, _ any) ([]byte, error) {
				<-answer
				asked <- nodeId
				return marshal(t, tt.fresh), nil
			}})

			resp, err := get(marshal(t, tt.ev), nil)
			require.NoError(t, err)
			before := resp.(domain.Tweet)
			require.Equal(t, "old", before.Text)

			close(answer)
			require.Equal(t, tt.asked, <-asked)
			partitionId := before.UserId
			if before.IsReply() {
				partitionId = parent
			} else if before.RetweetedBy != nil {
				partitionId = owner
			}
			if tt.want == "old" {
				time.Sleep(100 * time.Millisecond)
			}
			require.Eventually(t, func() bool {
				after, err := f.tweetRepo.Get(partitionId, "t1")
				return err == nil && after.Text == tt.want
			}, 3*time.Second, 10*time.Millisecond)

			after, err := f.tweetRepo.Get(partitionId, "t1")
			require.NoError(t, err)
			require.Equal(t, before.RetweetedBy, after.RetweetedBy)
			require.Equal(t, before.ParentId, after.ParentId)
			require.True(t, before.CreatedAt.Equal(after.CreatedAt))
			if tt.want == "new" {
				require.True(t, edited.Equal(*after.UpdatedAt))
			} else {
				require.Nil(t, after.UpdatedAt)
			}
		})
	}
}
