//nolint:all
package handler

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"math/big"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Warp-net/warpnet/core/media-meta"
	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/wallet"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type authorAnswers struct {
	mu     sync.Mutex
	stored map[string][]byte
}

func (a *authorAnswers) set(key string, answer []byte) error {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.stored == nil {
		a.stored = map[string][]byte{}
	}
	a.stored[key] = answer
	return nil
}

func (a *authorAnswers) get(key string) ([]byte, error) {
	if a == nil {
		return nil, database.ErrTweetNotFound
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	answer, ok := a.stored[key]
	if !ok {
		return nil, database.ErrTweetNotFound
	}
	return answer, nil
}

func pageKey(userId string, cursor *string) string {
	if cursor == nil {
		return userId
	}
	return userId + "/" + *cursor
}

type stubTweetRepo struct {
	answers *authorAnswers

	tweetsCountFn   func(userId string) (uint64, error)
	getViewsCountFn func(tweetId string) (uint64, error)
	isBlocklistedFn func(tweetId string) bool
	blocklistFn     func(tweetId string) error
	getFn           func(userID, tweetID string) (domain.Tweet, error)
	listFn          func(userId string, limit *uint64, cursor *string) ([]domain.Tweet, string, error)
	createFn        func(userId string, tweet domain.Tweet) (domain.Tweet, error)
	deleteFn        func(userID, tweetID string) error
	unRetweetFn     func(retweetedByUserID, tweetId string) error
	createWithTTLFn func(userId string, tweet domain.Tweet, duration time.Duration) (domain.Tweet, error)
	addReplyFn      func(reply domain.Tweet) (domain.Tweet, error)
	getReplyFn      func(rootID, replyID string) (domain.Tweet, error)
	deleteReplyFn   func(rootID, replyID string) (domain.Tweet, error)
	repliesFn       func(parentID string, limit *uint64, cursor *string) ([]domain.Tweet, string, error)
	retweetersFn    func(tweetId string, limit *uint64, cursor *string) ([]string, string, error)
	repliesCountFn  func(tweetId string) (uint64, error)
}

func (s stubTweetRepo) RepliesCount(tweetId string) (uint64, error) {
	if s.repliesCountFn != nil {
		return s.repliesCountFn(tweetId)
	}
	return 0, nil
}

func (s stubTweetRepo) SetAuthorStats(userId, tweetId string, stats []byte) error {
	return s.answers.set(userId+"/"+tweetId, stats)
}
func (s stubTweetRepo) GetAuthorStats(userId, tweetId string) ([]byte, error) {
	return s.answers.get(userId + "/" + tweetId)
}
func (s stubTweetRepo) TweetsCount(userId string) (uint64, error) {
	if s.tweetsCountFn != nil {
		return s.tweetsCountFn(userId)
	}
	return 0, nil
}
func (s stubTweetRepo) GetViewsCount(tweetId string) (uint64, error) {
	if s.getViewsCountFn != nil {
		return s.getViewsCountFn(tweetId)
	}
	return 0, nil
}
func (s stubTweetRepo) IsBlocklisted(tweetId string) bool {
	if s.isBlocklistedFn != nil {
		return s.isBlocklistedFn(tweetId)
	}
	return false
}
func (s stubTweetRepo) Blocklist(tweetId string) error {
	if s.blocklistFn != nil {
		return s.blocklistFn(tweetId)
	}
	return nil
}
func (s stubTweetRepo) Get(userID, tweetID string) (domain.Tweet, error) {
	if s.getFn != nil {
		return s.getFn(userID, tweetID)
	}
	return domain.Tweet{Id: tweetID, UserId: userID, Text: "cached"}, nil
}
func (s stubTweetRepo) List(userId string, limit *uint64, cursor *string) ([]domain.Tweet, string, error) {
	if s.listFn != nil {
		return s.listFn(userId, limit, cursor)
	}
	return nil, "", nil
}
func (s stubTweetRepo) Create(userId string, tweet domain.Tweet) (domain.Tweet, error) {
	if s.createFn != nil {
		return s.createFn(userId, tweet)
	}
	tweet.Id = "tweet-new"
	return tweet, nil
}
func (s stubTweetRepo) Delete(userID, tweetID string) error {
	if s.deleteFn != nil {
		return s.deleteFn(userID, tweetID)
	}
	return nil
}
func (s stubTweetRepo) UnRetweet(retweetedByUserID, tweetId string, _ bool) error {
	if s.unRetweetFn != nil {
		return s.unRetweetFn(retweetedByUserID, tweetId)
	}
	return nil
}
func (s stubTweetRepo) Retweeters(tweetId string, limit *uint64, cursor *string) ([]string, string, error) {
	if s.retweetersFn != nil {
		return s.retweetersFn(tweetId, limit, cursor)
	}
	return nil, "", nil
}
func (s stubTweetRepo) CreateWithTTL(userId string, tweet domain.Tweet, duration time.Duration) (domain.Tweet, error) {
	if s.createWithTTLFn != nil {
		return s.createWithTTLFn(userId, tweet, duration)
	}
	return tweet, nil
}
func (s stubTweetRepo) Update(tweet domain.Tweet) error        { return nil }
func (s stubTweetRepo) UpdateReply(string, domain.Tweet) error { return nil }
func (s stubTweetRepo) Pin(userId, tweetId string) (domain.Tweet, error) {
	return domain.Tweet{Id: tweetId, UserId: userId, Pinned: true}, nil
}
func (s stubTweetRepo) Unpin(userId, tweetId string) (domain.Tweet, error) {
	return domain.Tweet{Id: tweetId, UserId: userId}, nil
}
func (s stubTweetRepo) AppendEdit(edit domain.TweetEdit) (domain.TweetEdit, error) {
	return edit, nil
}
func (s stubTweetRepo) AddReply(reply domain.Tweet, _ bool) (domain.Tweet, error) {
	if s.addReplyFn != nil {
		return s.addReplyFn(reply)
	}
	if reply.Id == "" {
		reply.Id = "reply-1"
	}
	return reply, nil
}
func (s stubTweetRepo) GetReply(rootID, replyID string) (domain.Tweet, error) {
	if s.getReplyFn != nil {
		return s.getReplyFn(rootID, replyID)
	}
	return domain.Tweet{Id: replyID, RootId: rootID}, nil
}
func (s stubTweetRepo) DeleteReply(rootID, replyID string, _ bool) (domain.Tweet, error) {
	if s.deleteReplyFn != nil {
		return s.deleteReplyFn(rootID, replyID)
	}
	return domain.Tweet{Id: replyID, RootId: rootID}, nil
}
func (s stubTweetRepo) GetReplies(parentID string, limit *uint64, cursor *string) ([]domain.Tweet, string, error) {
	if s.repliesFn != nil {
		return s.repliesFn(parentID, limit, cursor)
	}
	return nil, "", nil
}

type stubFollowChecker struct {
	following bool
}

func (s stubFollowChecker) IsFollowing(_, _ string) bool {
	return s.following
}

type stubPeersRatings struct {
	floored warpnet.WarpPeerID
}

func (s stubPeersRatings) IsMediaAllowed(peerID warpnet.WarpPeerID) bool {
	return peerID != s.floored
}

type stubTweetBroadcaster struct {
	publishFn func(ownerId, dest string, bt []byte) error
}

func (s stubTweetBroadcaster) PublishUpdateToFollowers(ownerId, dest string, bt []byte) error {
	if s.publishFn != nil {
		return s.publishFn(ownerId, dest, bt)
	}
	return nil
}

func authorStream(t *testing.T) (stubTweetUserRepo, warpnet.WarpStream) {
	t.Helper()

	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate author key: %v", err)
	}
	nodeId, err := warpnet.IDFromPublicKey(pub)
	if err != nil {
		t.Fatalf("derive author node id: %v", err)
	}

	repo := stubTweetUserRepo{getFn: func(userId string) (domain.User, error) {
		return domain.User{Id: userId, NodeId: nodeId.String()}, nil
	}}
	_, server := stream.NewLoopbackStream(nodeId, nodeId, "/test/route/0.0.0")
	return repo, server
}

type stubTweetUserRepo struct {
	getFn    func(userId string) (domain.User, error)
	createFn func(user domain.User) (domain.User, error)
}

func (s stubTweetUserRepo) Get(userId string) (domain.User, error) {
	if s.getFn != nil {
		return s.getFn(userId)
	}
	return domain.User{Id: userId, NodeId: "node-2"}, nil
}
func (s stubTweetUserRepo) GetByNodeID(string) (domain.User, error) {
	return domain.User{}, database.ErrUserNotFound
}
func (s stubTweetUserRepo) Create(user domain.User) (domain.User, error) {
	if s.createFn != nil {
		return s.createFn(user)
	}
	return user, nil
}

type stubTweetMediaRepo struct {
	deleted *[]string
}

func (s stubTweetMediaRepo) DeleteImage(userId, key string) error {
	if s.deleted != nil {
		*s.deleted = append(*s.deleted, "image:"+userId+":"+key)
	}
	return nil
}

func (s stubTweetMediaRepo) DeleteVideo(userId, key string) error {
	if s.deleted != nil {
		*s.deleted = append(*s.deleted, "video:"+userId+":"+key)
	}
	return nil
}

type stubTweetReactionRepo struct {
	reactFn          func(tweetId, userId string) (uint64, error)
	unreactFn        func(tweetId, userId string) (uint64, error)
	reactionsCountFn func(tweetId string) (uint64, error)
	reactorsFn       func(tweetId string, limit *uint64, cursor *string) ([]string, string, error)
	reactionsFn      func(tweetId string) (map[string]uint64, error)
	reactionFn       func(tweetId, userId string) (string, error)
}

func (s stubTweetReactionRepo) React(tweetId, userId, _ string, _ bool) (uint64, error) {
	if s.reactFn != nil {
		return s.reactFn(tweetId, userId)
	}
	return 0, nil
}
func (s stubTweetReactionRepo) Reactions(tweetId string) (map[string]uint64, error) {
	if s.reactionsFn != nil {
		return s.reactionsFn(tweetId)
	}
	return nil, nil
}
func (s stubTweetReactionRepo) Reaction(tweetId, userId string) (string, error) {
	if s.reactionFn != nil {
		return s.reactionFn(tweetId, userId)
	}
	return "", nil
}
func (s stubTweetReactionRepo) Unreact(tweetId, userId string, _ bool) (uint64, error) {
	if s.unreactFn != nil {
		return s.unreactFn(tweetId, userId)
	}
	return 0, nil
}
func (s stubTweetReactionRepo) ReactionsCount(tweetId string) (uint64, error) {
	if s.reactionsCountFn != nil {
		return s.reactionsCountFn(tweetId)
	}
	return 0, nil
}
func (s stubTweetReactionRepo) Reactors(tweetId string, limit *uint64, cursor *string) ([]string, string, error) {
	if s.reactorsFn != nil {
		return s.reactorsFn(tweetId, limit, cursor)
	}
	return nil, "", nil
}

type stubTweetRetweetRepo struct {
	getFn           func(userID, tweetID string) (domain.Tweet, error)
	newRetweetFn    func(tweet domain.Tweet) (domain.Tweet, error)
	unRetweetFn     func(retweetedByUserID, tweetId string) error
	retweetsCountFn func(tweetId string) (uint64, error)
	retweetersFn    func(tweetId string, limit *uint64, cursor *string) ([]string, string, error)
}

func (s stubTweetRetweetRepo) Get(userID, tweetID string) (domain.Tweet, error) {
	if s.getFn != nil {
		return s.getFn(userID, tweetID)
	}
	return domain.Tweet{Id: tweetID, UserId: userID}, nil
}
func (s stubTweetRetweetRepo) NewRetweet(tweet domain.Tweet, _ bool) (domain.Tweet, error) {
	if s.newRetweetFn != nil {
		return s.newRetweetFn(tweet)
	}
	return tweet, nil
}
func (s stubTweetRetweetRepo) UnRetweet(retweetedByUserID, tweetId string, _ bool) error {
	if s.unRetweetFn != nil {
		return s.unRetweetFn(retweetedByUserID, tweetId)
	}
	return nil
}
func (s stubTweetRetweetRepo) RetweetsCount(tweetId string) (uint64, error) {
	if s.retweetsCountFn != nil {
		return s.retweetsCountFn(tweetId)
	}
	return 0, nil
}
func (s stubTweetRetweetRepo) Retweeters(tweetId string, limit *uint64, cursor *string) ([]string, string, error) {
	if s.retweetersFn != nil {
		return s.retweetersFn(tweetId, limit, cursor)
	}
	return nil, "", nil
}

type stubRepliesCounter struct {
	repliesCountFn func(tweetId string) (uint64, error)
}

func (s stubRepliesCounter) RepliesCount(tweetId string) (uint64, error) {
	if s.repliesCountFn != nil {
		return s.repliesCountFn(tweetId)
	}
	return 0, nil
}

func TestStreamNewTweetHandler(t *testing.T) {
	owner := "owner-1"

	t.Run("invalid payload", func(t *testing.T) {
		h := StreamNewTweetHandler(stubTweetBroadcaster{}, stubAuth{owner: domain.Owner{UserId: owner}}, stubTweetRepo{}, stubTimelineRepo{}, stubFollowChecker{}, stubTweetUserRepo{}, stubModerationNotifier{}, stubStreamer{}, nil)
		_, err := h([]byte("{"), nil)
		if err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("empty user id", func(t *testing.T) {
		h := StreamNewTweetHandler(stubTweetBroadcaster{}, stubAuth{owner: domain.Owner{UserId: owner}}, stubTweetRepo{}, stubTimelineRepo{}, stubFollowChecker{}, stubTweetUserRepo{}, stubModerationNotifier{}, stubStreamer{}, nil)
		_, err := h(marshal(t, event.NewTweetEvent{Text: "hello"}), nil)
		if err == nil || err.Error() != "empty user id" {
			t.Fatalf("unexpected err: %v", err)
		}
	})

	t.Run("empty tweet text", func(t *testing.T) {
		h := StreamNewTweetHandler(stubTweetBroadcaster{}, stubAuth{owner: domain.Owner{UserId: owner}}, stubTweetRepo{}, stubTimelineRepo{}, stubFollowChecker{}, stubTweetUserRepo{}, stubModerationNotifier{}, stubStreamer{}, nil)
		_, err := h(marshal(t, event.NewTweetEvent{UserId: owner}), nil)
		if err == nil || err.Error() != "empty tweet text" {
			t.Fatalf("unexpected err: %v", err)
		}
	})

	t.Run("tweet text too long", func(t *testing.T) {
		h := StreamNewTweetHandler(stubTweetBroadcaster{}, stubAuth{owner: domain.Owner{UserId: owner}}, stubTweetRepo{}, stubTimelineRepo{}, stubFollowChecker{}, stubTweetUserRepo{}, stubModerationNotifier{}, stubStreamer{}, nil)
		longText := make([]byte, tweetByteLimit+1)
		for i := range longText {
			longText[i] = 'a'
		}
		_, err := h(marshal(t, event.NewTweetEvent{UserId: owner, Text: string(longText)}), nil)
		if err == nil || err.Error() != "tweet text is too long" {
			t.Fatalf("unexpected err: %v", err)
		}
	})

	t.Run("poll validation", func(t *testing.T) {
		expires := time.Now().Add(time.Hour)
		longOption := strings.Repeat("a", pollOptionRuneLimit+1)
		for _, tt := range []struct {
			name string
			poll *domain.Poll
			want string
		}{
			{"too few options", &domain.Poll{Options: []string{"only"}, ExpiresAt: expires}, "poll: too few options"},
			{"too many options", &domain.Poll{Options: []string{"a", "b", "c", "d", "e"}, ExpiresAt: expires}, "poll: too many options"},
			{"no expiration", &domain.Poll{Options: []string{"a", "b"}}, "poll: empty expiration time"},
			{"blank option", &domain.Poll{Options: []string{"a", "  "}, ExpiresAt: expires}, "poll: empty option"},
			{"option too long", &domain.Poll{Options: []string{"a", longOption}, ExpiresAt: expires}, "poll: option is too long"},
		} {
			t.Run(tt.name, func(t *testing.T) {
				h := StreamNewTweetHandler(stubTweetBroadcaster{}, stubAuth{owner: domain.Owner{UserId: owner}}, stubTweetRepo{}, stubTimelineRepo{}, stubFollowChecker{}, stubTweetUserRepo{}, stubModerationNotifier{}, stubStreamer{}, nil)
				_, err := h(marshal(t, event.NewTweetEvent{UserId: owner, Text: "vote", Poll: tt.poll}), nil)
				if err == nil || err.Error() != tt.want {
					t.Fatalf("unexpected err: %v", err)
				}
			})
		}
	})

	t.Run("poll is broadcast to followers", func(t *testing.T) {
		poll := &domain.Poll{Options: []string{"yes", "no"}, ExpiresAt: time.Now().Add(time.Hour)}
		var published []byte
		broadcaster := stubTweetBroadcaster{publishFn: func(_, _ string, bt []byte) error {
			published = bt
			return nil
		}}
		repo := stubTweetRepo{createFn: func(_ string, tweet domain.Tweet) (domain.Tweet, error) {
			tweet.Id = "tweet-1"
			return tweet, nil
		}}
		h := StreamNewTweetHandler(broadcaster, stubAuth{owner: domain.Owner{UserId: owner}}, repo, stubTimelineRepo{}, stubFollowChecker{}, stubTweetUserRepo{}, stubModerationNotifier{}, stubStreamer{}, nil)

		if _, err := h(marshal(t, event.NewTweetEvent{UserId: owner, Text: "vote", Poll: poll}), nil); err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		var broadcast domain.Tweet
		if err := json.Unmarshal(published, &broadcast); err != nil {
			t.Fatalf("unmarshal broadcast: %v", err)
		}
		if broadcast.Poll == nil || len(broadcast.Poll.Options) != 2 {
			t.Fatalf("followers must receive the poll, got: %+v", broadcast.Poll)
		}
	})

	t.Run("moderated tweet gets blocklisted", func(t *testing.T) {
		blocklisted := false
		fail := domain.FAIL
		h := StreamNewTweetHandler(stubTweetBroadcaster{}, stubAuth{owner: domain.Owner{UserId: owner}}, stubTweetRepo{blocklistFn: func(tweetId string) error {
			blocklisted = true
			return nil
		}}, stubTimelineRepo{}, stubFollowChecker{}, stubTweetUserRepo{}, stubModerationNotifier{}, stubStreamer{}, nil)
		_, err := h(marshal(t, event.NewTweetEvent{Id: "t1", UserId: owner, Text: "bad", Moderation: &domain.TweetModeration{IsOk: fail}}), nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if !blocklisted {
			t.Fatal("expected tweet to be blocklisted")
		}
	})

	t.Run("create error", func(t *testing.T) {
		repoErr := errors.New("db error")
		h := StreamNewTweetHandler(stubTweetBroadcaster{}, stubAuth{owner: domain.Owner{UserId: owner}}, stubTweetRepo{createFn: func(userId string, tweet domain.Tweet) (domain.Tweet, error) {
			return domain.Tweet{}, repoErr
		}}, stubTimelineRepo{}, stubFollowChecker{}, stubTweetUserRepo{}, stubModerationNotifier{}, stubStreamer{}, nil)
		_, err := h(marshal(t, event.NewTweetEvent{UserId: owner, Text: "hello"}), nil)
		if !errors.Is(err, repoErr) {
			t.Fatalf("expected repo error: %v", err)
		}
	})

	t.Run("own tweet - success with broadcast", func(t *testing.T) {
		published := false
		h := StreamNewTweetHandler(stubTweetBroadcaster{publishFn: func(ownerId, dest string, bt []byte) error {
			published = true
			return nil
		}}, stubAuth{owner: domain.Owner{UserId: owner}}, stubTweetRepo{}, stubTimelineRepo{}, stubFollowChecker{}, stubTweetUserRepo{}, stubModerationNotifier{}, stubStreamer{}, nil)
		resp, err := h(marshal(t, event.NewTweetEvent{UserId: owner, Text: "hello"}), nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if resp.(domain.Tweet).Text != "hello" {
			t.Fatalf("unexpected response: %v", resp)
		}
		if !published {
			t.Fatal("expected broadcast to be called")
		}
	})

	t.Run("followed user tweet - stored, no broadcast", func(t *testing.T) {
		published := false
		h := StreamNewTweetHandler(stubTweetBroadcaster{publishFn: func(ownerId, dest string, bt []byte) error {
			published = true
			return nil
		}}, stubAuth{owner: domain.Owner{UserId: owner}}, stubTweetRepo{}, stubTimelineRepo{}, stubFollowChecker{following: true}, stubTweetUserRepo{}, stubModerationNotifier{}, stubStreamer{}, nil)
		resp, err := h(marshal(t, event.NewTweetEvent{UserId: "other-1", Text: "from friend"}), nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if resp.(domain.Tweet).Text != "from friend" {
			t.Fatalf("unexpected response: %v", resp)
		}
		if published {
			t.Fatal("should not broadcast other user's tweet")
		}
	})

	t.Run("unfollowed user tweet - dropped, not stored", func(t *testing.T) {
		created := false
		added := false
		h := StreamNewTweetHandler(
			stubTweetBroadcaster{},
			stubAuth{owner: domain.Owner{UserId: owner}},
			stubTweetRepo{createFn: func(userId string, tweet domain.Tweet) (domain.Tweet, error) {
				created = true
				return tweet, nil
			}},
			stubTimelineRepo{addFn: func(userId string, tweet domain.Tweet) error {
				added = true
				return nil
			}},
			stubFollowChecker{following: false},
			stubTweetUserRepo{},
			stubModerationNotifier{},
			stubStreamer{}, nil)
		resp, err := h(marshal(t, event.NewTweetEvent{Id: "x1", UserId: "stranger-1", Text: "unsolicited"}), nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if resp != event.Accepted {
			t.Fatalf("expected Accepted ack, got: %v", resp)
		}
		if created {
			t.Fatal("unfollowed author's tweet must not be stored")
		}
		if added {
			t.Fatal("unfollowed author's tweet must not reach the timeline")
		}
	})
}

// TestStreamNewTweetHandler_TweetThenReply exercises both branches of the
// unified handler: a top-level tweet is created and added to the timeline,
// then a reply to it is routed into the thread store (AddReply) and kept out
// of the timeline.
func TestStreamNewTweetHandler_TweetThenReply(t *testing.T) {
	owner := "owner-1"

	var timelineIds []string
	replyStored := false
	repo := stubTweetRepo{
		createFn: func(userId string, tweet domain.Tweet) (domain.Tweet, error) {
			tweet.Id = "tweet-1"
			tweet.RootId = tweet.Id
			return tweet, nil
		},
		addReplyFn: func(reply domain.Tweet) (domain.Tweet, error) {
			replyStored = true
			if reply.Id == "" {
				reply.Id = "reply-1"
			}
			return reply, nil
		},
	}
	timeline := stubTimelineRepo{addFn: func(userId string, tweet domain.Tweet) error {
		timelineIds = append(timelineIds, tweet.Id)
		return nil
	}}
	h := StreamNewTweetHandler(
		stubTweetBroadcaster{},
		stubAuth{owner: domain.Owner{UserId: owner}},
		repo,
		timeline,
		stubFollowChecker{},
		stubTweetUserRepo{},
		stubModerationNotifier{},
		stubStreamer{nodeInfo: warpnet.NodeInfo{OwnerId: owner}}, nil)

	// 1) a top-level tweet: stored and added to the timeline.
	resp, err := h(marshal(t, event.NewTweetEvent{UserId: owner, Text: "hello"}), nil)
	if err != nil {
		t.Fatalf("tweet: unexpected err: %v", err)
	}
	tweet := resp.(domain.Tweet)
	if tweet.IsReply() {
		t.Fatal("top-level tweet must not be a reply")
	}
	if tweet.RootId != tweet.Id {
		t.Fatalf("top-level tweet RootId must equal Id, got root=%q id=%q", tweet.RootId, tweet.Id)
	}
	if len(timelineIds) != 1 || timelineIds[0] != tweet.Id {
		t.Fatalf("tweet must be added to the timeline, got %v", timelineIds)
	}

	// 2) a reply to that tweet: stored in the thread, NOT added to timeline.
	parentUserID := owner
	replyResp, err := h(marshal(t, event.NewTweetEvent{
		UserId:       owner,
		Text:         "a reply",
		ParentId:     &tweet.Id,
		ParentUserId: &parentUserID,
		RootId:       tweet.Id,
	}), nil)
	if err != nil {
		t.Fatalf("reply: unexpected err: %v", err)
	}
	reply := replyResp.(domain.Tweet)
	if !reply.IsReply() {
		t.Fatal("reply must have a parent")
	}
	if reply.RootId != tweet.Id {
		t.Fatalf("reply RootId must be the thread root %q, got %q", tweet.Id, reply.RootId)
	}
	if !replyStored {
		t.Fatal("reply must be stored via AddReply")
	}
	if len(timelineIds) != 1 {
		t.Fatalf("reply must NOT be added to the timeline, ids=%v", timelineIds)
	}
}

func TestStreamGetTweetHandler(t *testing.T) {
	owner := "owner-1"
	notStored := func(string, string) (domain.Tweet, error) {
		return domain.Tweet{}, database.ErrTweetNotFound
	}
	tweetId := "tweet-1"

	t.Run("invalid payload", func(t *testing.T) {
		h := StreamGetTweetHandler(stubTweetRepo{}, stubAuth{owner: domain.Owner{UserId: owner}}, stubTweetUserRepo{}, stubStreamer{})
		_, err := h([]byte("{"), nil)
		if err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("empty user id", func(t *testing.T) {
		h := StreamGetTweetHandler(stubTweetRepo{}, stubAuth{owner: domain.Owner{UserId: owner}}, stubTweetUserRepo{}, stubStreamer{})
		_, err := h(marshal(t, event.GetTweetEvent{TweetId: tweetId}), nil)
		if err == nil || err.Error() != "empty user id" {
			t.Fatalf("unexpected err: %v", err)
		}
	})

	t.Run("empty tweet id", func(t *testing.T) {
		h := StreamGetTweetHandler(stubTweetRepo{}, stubAuth{owner: domain.Owner{UserId: owner}}, stubTweetUserRepo{}, stubStreamer{})
		_, err := h(marshal(t, event.GetTweetEvent{UserId: owner}), nil)
		if err == nil || err.Error() != "empty tweet id" {
			t.Fatalf("unexpected err: %v", err)
		}
	})

	t.Run("blocklisted tweet", func(t *testing.T) {
		h := StreamGetTweetHandler(stubTweetRepo{isBlocklistedFn: func(tweetId string) bool { return true }}, stubAuth{owner: domain.Owner{UserId: owner}}, stubTweetUserRepo{}, stubStreamer{})
		_, err := h(marshal(t, event.GetTweetEvent{UserId: owner, TweetId: tweetId}), nil)
		if err == nil || err.Error() != "tweet is moderated" {
			t.Fatalf("unexpected err: %v", err)
		}
	})

	t.Run("own tweet - local fetch", func(t *testing.T) {
		h := StreamGetTweetHandler(stubTweetRepo{}, stubAuth{owner: domain.Owner{UserId: owner}}, stubTweetUserRepo{}, stubStreamer{})
		resp, err := h(marshal(t, event.GetTweetEvent{UserId: owner, TweetId: tweetId}), nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if resp.(domain.Tweet).Id != tweetId {
			t.Fatalf("unexpected response: %v", resp)
		}
	})

	t.Run("other user tweet - user not found fallback", func(t *testing.T) {
		h := StreamGetTweetHandler(stubTweetRepo{}, stubAuth{owner: domain.Owner{UserId: owner}}, stubTweetUserRepo{getFn: func(userId string) (domain.User, error) {
			return domain.User{}, database.ErrUserNotFound
		}}, stubStreamer{})
		resp, err := h(marshal(t, event.GetTweetEvent{UserId: "other-1", TweetId: tweetId}), nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if resp.(domain.Tweet).Text != "cached" {
			t.Fatalf("expected cached tweet fallback: %v", resp)
		}
	})

	t.Run("other user tweet - node offline fallback", func(t *testing.T) {
		h := StreamGetTweetHandler(stubTweetRepo{}, stubAuth{owner: domain.Owner{UserId: owner}}, stubTweetUserRepo{}, stubStreamer{genericStreamFn: func(nodeId string, path stream.WarpRoute, data any) ([]byte, error) {
			return nil, warpnet.ErrNodeIsOffline
		}})
		resp, err := h(marshal(t, event.GetTweetEvent{UserId: "other-1", TweetId: tweetId}), nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if resp.(domain.Tweet).Text != "cached" {
			t.Fatalf("expected cached tweet fallback: %v", resp)
		}
	})

	t.Run("other user tweet - remote error response falls back to local", func(t *testing.T) {
		errResp, _ := json.Marshal(event.ResponseError{Code: 500, Message: "remote error"})
		h := StreamGetTweetHandler(stubTweetRepo{}, stubAuth{owner: domain.Owner{UserId: owner}}, stubTweetUserRepo{}, stubStreamer{genericStreamFn: func(nodeId string, path stream.WarpRoute, data any) ([]byte, error) {
			return errResp, nil
		}})
		resp, err := h(marshal(t, event.GetTweetEvent{UserId: "other-1", TweetId: tweetId}), nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if resp.(domain.Tweet).Text != "cached" {
			t.Fatalf("expected local fallback on remote error, got: %v", resp)
		}
	})

	t.Run("other user tweet - remote success", func(t *testing.T) {
		remoteTweet, _ := json.Marshal(domain.Tweet{Id: tweetId, UserId: "other-1", Text: "remote tweet"})
		h := StreamGetTweetHandler(stubTweetRepo{getFn: notStored}, stubAuth{owner: domain.Owner{UserId: owner}}, stubTweetUserRepo{}, stubStreamer{genericStreamFn: func(nodeId string, path stream.WarpRoute, data any) ([]byte, error) {
			return remoteTweet, nil
		}})
		resp, err := h(marshal(t, event.GetTweetEvent{UserId: "other-1", TweetId: tweetId}), nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if resp.(domain.Tweet).Text != "remote tweet" {
			t.Fatalf("expected remote tweet: %v", resp)
		}
	})

	t.Run("other user tweet - stream error", func(t *testing.T) {
		streamErr := errors.New("stream broken")
		h := StreamGetTweetHandler(stubTweetRepo{getFn: notStored}, stubAuth{owner: domain.Owner{UserId: owner}}, stubTweetUserRepo{}, stubStreamer{genericStreamFn: func(nodeId string, path stream.WarpRoute, data any) ([]byte, error) {
			return nil, streamErr
		}})
		_, err := h(marshal(t, event.GetTweetEvent{UserId: "other-1", TweetId: tweetId}), nil)
		if !errors.Is(err, streamErr) {
			t.Fatalf("expected stream error: %v", err)
		}
	})
}

func TestStreamGetTweetsHandler(t *testing.T) {
	owner := "owner-1"

	t.Run("invalid payload", func(t *testing.T) {
		h := StreamGetTweetsHandler(stubTweetRepo{}, stubTweetUserRepo{}, stubStreamer{}, &stubImageHashes{})
		_, err := h([]byte("{"), nil)
		if err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("empty user id", func(t *testing.T) {
		h := StreamGetTweetsHandler(stubTweetRepo{}, stubTweetUserRepo{}, stubStreamer{}, &stubImageHashes{})
		_, err := h(marshal(t, event.GetAllTweetsEvent{}), nil)
		if err == nil || err.Error() != "empty user id" {
			t.Fatalf("unexpected err: %v", err)
		}
	})

	t.Run("tweets exist locally - returns immediately", func(t *testing.T) {
		h := StreamGetTweetsHandler(stubTweetRepo{listFn: func(userId string, limit *uint64, cursor *string) ([]domain.Tweet, string, error) {
			return []domain.Tweet{{Id: "t1", UserId: owner, Text: "hello"}}, "end", nil
		}}, stubTweetUserRepo{}, stubStreamer{nodeInfo: warpnet.NodeInfo{OwnerId: owner}}, &stubImageHashes{})
		resp, err := h(marshal(t, event.GetAllTweetsEvent{UserId: owner}), nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		r := resp.(event.TweetsResponse)
		if len(r.Tweets) != 1 {
			t.Fatalf("expected 1 tweet, got %d", len(r.Tweets))
		}
	})

	t.Run("repo error", func(t *testing.T) {
		repoErr := errors.New("db error")
		h := StreamGetTweetsHandler(stubTweetRepo{listFn: func(userId string, limit *uint64, cursor *string) ([]domain.Tweet, string, error) {
			return nil, "", repoErr
		}}, stubTweetUserRepo{}, stubStreamer{}, &stubImageHashes{})
		_, err := h(marshal(t, event.GetAllTweetsEvent{UserId: owner}), nil)
		if !errors.Is(err, repoErr) {
			t.Fatalf("expected repo error: %v", err)
		}
	})
}

func TestStreamDeleteTweetHandler(t *testing.T) {
	owner := "owner-1"
	tweetId := "tweet-1"

	t.Run("invalid payload", func(t *testing.T) {
		h := StreamDeleteTweetHandler(stubTweetBroadcaster{}, stubAuth{owner: domain.Owner{UserId: owner}}, stubTweetRepo{}, stubTimelineRepo{}, stubTweetReactionRepo{}, stubTweetMediaRepo{}, stubStreamer{}, nil)
		_, err := h([]byte("{"), nil)
		if err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("empty user id", func(t *testing.T) {
		h := StreamDeleteTweetHandler(stubTweetBroadcaster{}, stubAuth{owner: domain.Owner{UserId: owner}}, stubTweetRepo{}, stubTimelineRepo{}, stubTweetReactionRepo{}, stubTweetMediaRepo{}, stubStreamer{}, nil)
		_, err := h(marshal(t, event.DeleteTweetEvent{TweetId: tweetId}), nil)
		if err == nil || err.Error() != "empty user id" {
			t.Fatalf("unexpected err: %v", err)
		}
	})

	t.Run("empty tweet id", func(t *testing.T) {
		h := StreamDeleteTweetHandler(stubTweetBroadcaster{}, stubAuth{owner: domain.Owner{UserId: owner}}, stubTweetRepo{}, stubTimelineRepo{}, stubTweetReactionRepo{}, stubTweetMediaRepo{}, stubStreamer{}, nil)
		_, err := h(marshal(t, event.DeleteTweetEvent{UserId: owner}), nil)
		if err == nil || err.Error() != "empty tweet id" {
			t.Fatalf("unexpected err: %v", err)
		}
	})

	t.Run("delete error", func(t *testing.T) {
		repoErr := errors.New("db error")
		h := StreamDeleteTweetHandler(stubTweetBroadcaster{}, stubAuth{owner: domain.Owner{UserId: owner}}, stubTweetRepo{deleteFn: func(userID, tweetID string) error {
			return repoErr
		}}, stubTimelineRepo{}, stubTweetReactionRepo{}, stubTweetMediaRepo{}, stubStreamer{}, nil)
		_, err := h(marshal(t, event.DeleteTweetEvent{UserId: owner, TweetId: tweetId}), nil)
		if !errors.Is(err, repoErr) {
			t.Fatalf("expected repo error: %v", err)
		}
	})

	t.Run("own tweet delete - broadcasts", func(t *testing.T) {
		var route string
		h := StreamDeleteTweetHandler(stubTweetBroadcaster{publishFn: func(ownerId, dest string, bt []byte) error {
			route = dest
			return nil
		}}, stubAuth{owner: domain.Owner{UserId: owner}}, stubTweetRepo{}, stubTimelineRepo{}, stubTweetReactionRepo{}, stubTweetMediaRepo{}, stubStreamer{}, nil)
		resp, err := h(marshal(t, event.DeleteTweetEvent{UserId: owner, TweetId: tweetId}), nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if resp != event.Accepted {
			t.Fatalf("expected accepted, got: %v", resp)
		}
		if route != event.PUBLIC_DELETE_TIMELINE {
			t.Fatalf("expected a broadcast on %s, got %q", event.PUBLIC_DELETE_TIMELINE, route)
		}
	})

	t.Run("other user tweet delete - no broadcast", func(t *testing.T) {
		published := false
		h := StreamDeleteTweetHandler(stubTweetBroadcaster{publishFn: func(ownerId, dest string, bt []byte) error {
			published = true
			return nil
		}}, stubAuth{owner: domain.Owner{UserId: owner}}, stubTweetRepo{}, stubTimelineRepo{}, stubTweetReactionRepo{}, stubTweetMediaRepo{}, stubStreamer{}, nil)
		resp, err := h(marshal(t, event.DeleteTweetEvent{UserId: "other-1", TweetId: tweetId}), nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if resp != event.Accepted {
			t.Fatalf("expected accepted, got: %v", resp)
		}
		if published {
			t.Fatal("should not broadcast other user's tweet delete")
		}
	})

	videoKey := "video-key"
	withMedia := func(tweet domain.Tweet) stubTweetRepo {
		return stubTweetRepo{getFn: func(userID, tweetID string) (domain.Tweet, error) {
			if strings.HasPrefix(tweetID, domain.RetweetPrefix) {
				return domain.Tweet{}, errors.New("not found")
			}
			return tweet, nil
		}}
	}
	ownTweet := domain.Tweet{Id: tweetId, UserId: owner, ImageKeys: []string{"poster-key"}, VideoKey: &videoKey}

	t.Run("own tweet delete - drops its media", func(t *testing.T) {
		var deleted []string
		h := StreamDeleteTweetHandler(stubTweetBroadcaster{}, stubAuth{owner: domain.Owner{UserId: owner}},
			withMedia(ownTweet), stubTimelineRepo{}, stubTweetReactionRepo{}, stubTweetMediaRepo{deleted: &deleted}, stubStreamer{}, nil)
		_, err := h(marshal(t, event.DeleteTweetEvent{UserId: owner, TweetId: tweetId}), nil)
		require.NoError(t, err)
		require.Equal(t, []string{"image:owner-1:poster-key", "video:owner-1:video-key"}, deleted)
	})

	t.Run("media of others is kept", func(t *testing.T) {
		sponsored := ownTweet
		sponsored.Price = &domain.Price{Amount: "1"}
		other := ownTweet
		other.UserId = "other-1"
		cases := map[string]struct {
			tweet domain.Tweet
			ev    event.DeleteTweetEvent
		}{
			"sponsored tweet, buyers' copies are built from it": {sponsored, event.DeleteTweetEvent{UserId: owner, TweetId: tweetId}},
			"other user's tweet": {other, event.DeleteTweetEvent{UserId: "other-1", TweetId: tweetId}},
			"own retweet":        {ownTweet, event.DeleteTweetEvent{UserId: owner, TweetId: domain.RetweetPrefix + tweetId}},
		}
		for name, tc := range cases {
			t.Run(name, func(t *testing.T) {
				var deleted []string
				h := StreamDeleteTweetHandler(stubTweetBroadcaster{}, stubAuth{owner: domain.Owner{UserId: owner}},
					withMedia(tc.tweet), stubTimelineRepo{}, stubTweetReactionRepo{}, stubTweetMediaRepo{deleted: &deleted}, stubStreamer{}, nil)
				_, err := h(marshal(t, tc.ev), nil)
				require.NoError(t, err)
				require.Empty(t, deleted)
			})
		}
	})
}

func TestStreamGetTweetStatsHandler(t *testing.T) {
	owner := "owner-1"
	tweetId := "tweet-1"

	t.Run("invalid payload", func(t *testing.T) {
		h := StreamGetTweetStatsHandler(stubTweetRepo{}, stubAuth{}, stubTweetReactionRepo{}, stubTweetRetweetRepo{}, stubRepliesCounter{}, stubTweetUserRepo{}, stubStreamer{})
		_, err := h([]byte("{"), nil)
		if err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("empty tweet id", func(t *testing.T) {
		h := StreamGetTweetStatsHandler(stubTweetRepo{}, stubAuth{}, stubTweetReactionRepo{}, stubTweetRetweetRepo{}, stubRepliesCounter{}, stubTweetUserRepo{}, stubStreamer{})
		_, err := h(marshal(t, event.GetTweetStatsEvent{UserId: owner}), nil)
		if err == nil || err.Error() != "empty tweet id" {
			t.Fatalf("unexpected err: %v", err)
		}
	})

	t.Run("empty user id", func(t *testing.T) {
		h := StreamGetTweetStatsHandler(stubTweetRepo{}, stubAuth{}, stubTweetReactionRepo{}, stubTweetRetweetRepo{}, stubRepliesCounter{}, stubTweetUserRepo{}, stubStreamer{})
		_, err := h(marshal(t, event.GetTweetStatsEvent{TweetId: tweetId}), nil)
		if err == nil || err.Error() != "empty user id" {
			t.Fatalf("unexpected err: %v", err)
		}
	})

	t.Run("own tweet stats - concurrent gathering", func(t *testing.T) {
		h := StreamGetTweetStatsHandler(
			stubTweetRepo{tweetsCountFn: func(userId string) (uint64, error) { return 10, nil }, getViewsCountFn: func(tweetId string) (uint64, error) { return 100, nil }},
			stubAuth{owner: domain.Owner{UserId: owner}},
			stubTweetReactionRepo{reactionsCountFn: func(tweetId string) (uint64, error) { return 5, nil }},
			stubTweetRetweetRepo{retweetsCountFn: func(tweetId string) (uint64, error) { return 3, nil }},
			stubRepliesCounter{repliesCountFn: func(tweetId string) (uint64, error) { return 2, nil }},
			stubTweetUserRepo{},
			stubStreamer{nodeInfo: warpnet.NodeInfo{OwnerId: owner}},
		)
		resp, err := h(marshal(t, event.GetTweetStatsEvent{TweetId: tweetId, UserId: owner}), nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		stats := resp.(event.TweetStatsResponse)
		if stats.ViewsCount != 100 || stats.ReactionsCount != 5 || stats.RetweetsCount != 3 || stats.RepliesCount != 2 {
			t.Fatalf("unexpected stats: %+v", stats)
		}
	})

	t.Run("other user tweet stats - user not found", func(t *testing.T) {
		h := StreamGetTweetStatsHandler(stubTweetRepo{}, stubAuth{owner: domain.Owner{UserId: owner}}, stubTweetReactionRepo{}, stubTweetRetweetRepo{}, stubRepliesCounter{}, stubTweetUserRepo{getFn: func(userId string) (domain.User, error) {
			return domain.User{}, database.ErrUserNotFound
		}}, stubStreamer{nodeInfo: warpnet.NodeInfo{OwnerId: owner}})
		resp, err := h(marshal(t, event.GetTweetStatsEvent{TweetId: tweetId, UserId: "other-1"}), nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		stats := resp.(event.TweetStatsResponse)
		if stats.TweetId != tweetId {
			t.Fatalf("expected tweet id in response: %v", stats)
		}
	})

	t.Run("other user tweet stats - node offline", func(t *testing.T) {
		h := StreamGetTweetStatsHandler(stubTweetRepo{}, stubAuth{owner: domain.Owner{UserId: owner}}, stubTweetReactionRepo{}, stubTweetRetweetRepo{}, stubRepliesCounter{}, stubTweetUserRepo{}, stubStreamer{
			nodeInfo: warpnet.NodeInfo{OwnerId: owner},
			genericStreamFn: func(nodeId string, path stream.WarpRoute, data any) ([]byte, error) {
				return nil, warpnet.ErrNodeIsOffline
			},
		})
		resp, err := h(marshal(t, event.GetTweetStatsEvent{TweetId: tweetId, UserId: "other-1"}), nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		stats := resp.(event.TweetStatsResponse)
		if stats.TweetId != tweetId {
			t.Fatalf("expected tweet id in response: %v", stats)
		}
	})

	t.Run("other user tweet stats - remote success", func(t *testing.T) {
		remoteStats, _ := json.Marshal(event.TweetStatsResponse{
			TweetId:        tweetId,
			ReactionsCount: 42,
			ViewsCount:     1000,
			RepliesCount:   7,
		})
		h := StreamGetTweetStatsHandler(stubTweetRepo{answers: &authorAnswers{}}, stubAuth{owner: domain.Owner{UserId: owner}}, stubTweetReactionRepo{}, stubTweetRetweetRepo{}, stubRepliesCounter{}, stubTweetUserRepo{}, stubStreamer{
			nodeInfo: warpnet.NodeInfo{OwnerId: owner},
			genericStreamFn: func(nodeId string, path stream.WarpRoute, data any) ([]byte, error) {
				return remoteStats, nil
			},
		})
		resp, err := h(marshal(t, event.GetTweetStatsEvent{TweetId: tweetId, UserId: "other-1"}), nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		stats := resp.(event.TweetStatsResponse)
		if stats.ReactionsCount != 42 {
			t.Fatalf("expected remote stats: %+v", stats)
		}
	})

	t.Run("other user tweet stats - remote error falls back to local counts", func(t *testing.T) {
		// The gateway relays a 404 for a Fediverse post deleted at its origin.
		remoteErr, _ := json.Marshal(event.ResponseError{Code: 500, Message: "status 404: remote returned error status"})
		h := StreamGetTweetStatsHandler(
			stubTweetRepo{},
			stubAuth{owner: domain.Owner{UserId: owner}},
			stubTweetReactionRepo{reactionsCountFn: func(tweetId string) (uint64, error) { return 5, nil }},
			stubTweetRetweetRepo{},
			stubRepliesCounter{},
			stubTweetUserRepo{},
			stubStreamer{
				nodeInfo: warpnet.NodeInfo{OwnerId: owner},
				genericStreamFn: func(nodeId string, path stream.WarpRoute, data any) ([]byte, error) {
					return remoteErr, nil
				},
			},
		)
		resp, err := h(marshal(t, event.GetTweetStatsEvent{TweetId: tweetId, UserId: "other-1"}), nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		stats := resp.(event.TweetStatsResponse)
		if stats.TweetId != tweetId || stats.ReactionsCount != 5 {
			t.Fatalf("expected local stats: %+v", stats)
		}
	})

	t.Run("other user tweet stats - stream error falls back to local counts", func(t *testing.T) {
		streamErr := errors.New("broken")
		h := StreamGetTweetStatsHandler(stubTweetRepo{}, stubAuth{owner: domain.Owner{UserId: owner}}, stubTweetReactionRepo{}, stubTweetRetweetRepo{}, stubRepliesCounter{}, stubTweetUserRepo{}, stubStreamer{
			nodeInfo: warpnet.NodeInfo{OwnerId: owner},
			genericStreamFn: func(nodeId string, path stream.WarpRoute, data any) ([]byte, error) {
				return nil, streamErr
			},
		})
		resp, err := h(marshal(t, event.GetTweetStatsEvent{TweetId: tweetId, UserId: "other-1"}), nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if resp.(event.TweetStatsResponse).TweetId != tweetId {
			t.Fatalf("expected local stats: %+v", resp)
		}
	})

	t.Run("own tweet stats - owner comes from the auth repo", func(t *testing.T) {
		h := StreamGetTweetStatsHandler(
			stubTweetRepo{},
			stubAuth{owner: domain.Owner{UserId: owner}},
			stubTweetReactionRepo{},
			stubTweetRetweetRepo{},
			stubRepliesCounter{},
			stubTweetUserRepo{},
			&mockStreamer{NodeInfoFunc: func() warpnet.NodeInfo {
				t.Fatal("NodeInfo must not be built for every stats request")
				return warpnet.NodeInfo{}
			}},
		)
		if _, err := h(marshal(t, event.GetTweetStatsEvent{TweetId: tweetId, UserId: owner}), nil); err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
	})

	t.Run("own tweet stats - strips retweet prefix", func(t *testing.T) {
		var capturedTweetId string
		h := StreamGetTweetStatsHandler(
			stubTweetRepo{},
			stubAuth{owner: domain.Owner{UserId: owner}},
			stubTweetReactionRepo{reactionsCountFn: func(tweetId string) (uint64, error) {
				capturedTweetId = tweetId
				return 0, nil
			}},
			stubTweetRetweetRepo{},
			stubRepliesCounter{},
			stubTweetUserRepo{},
			stubStreamer{nodeInfo: warpnet.NodeInfo{OwnerId: owner}},
		)
		_, err := h(marshal(t, event.GetTweetStatsEvent{TweetId: domain.RetweetPrefix + tweetId, UserId: owner}), nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if capturedTweetId != tweetId {
			t.Fatalf("expected stripped tweet id %q, got %q", tweetId, capturedTweetId)
		}
	})
}

// ====================================== GROK TESTS =====================================================

var (
	errNotFound          = database.ErrTweetNotFound
	errUserNotFound      = database.ErrUserNotFound
	errReactionsNotFound = database.ErrReactionsNotFound
)

// ==================== УЛУЧШЕННЫЕ МОКИ ====================

type mockTweetsStorer struct {
	CreateFunc        func(string, domain.Tweet) (domain.Tweet, error)
	GetFunc           func(string, string) (domain.Tweet, error)
	ListFunc          func(string, *uint64, *string) ([]domain.Tweet, string, error)
	DeleteFunc        func(string, string) error
	AddReplyFunc      func(domain.Tweet) (domain.Tweet, error)
	GetReplyFunc      func(string, string) (domain.Tweet, error)
	DeleteReplyFunc   func(string, string, bool) (domain.Tweet, error)
	GetRepliesFunc    func(string, *uint64, *string) ([]domain.Tweet, string, error)
	UpdateFunc        func(domain.Tweet) error
	UpdateReplyFunc   func(string, domain.Tweet) error
	AppendEditFunc    func(domain.TweetEdit) (domain.TweetEdit, error)
	PinFunc           func(string, string) (domain.Tweet, error)
	UnpinFunc         func(string, string) (domain.Tweet, error)
	RetweetersFunc    func(string, *uint64, *string) ([]string, string, error)
	UnRetweetFunc     func(string, string) error
	GetViewsCountFunc func(string) (uint64, error)
	IsBlocklistedFunc func(string) bool
	BlocklistFunc     func(string) error
	CreateWithTTLFunc func(string, domain.Tweet, time.Duration) (domain.Tweet, error)
	TweetsCountFunc   func(string) (uint64, error)
}

func (m *mockTweetsStorer) RepliesCount(string) (uint64, error) { return 0, nil }

func (m *mockTweetsStorer) Create(u string, t domain.Tweet) (domain.Tweet, error) {
	if m.CreateFunc != nil {
		return m.CreateFunc(u, t)
	}
	return domain.Tweet{Id: "generated-id"}, nil
}

func (m *mockTweetsStorer) Get(u, id string) (domain.Tweet, error) {
	if m.GetFunc != nil {
		return m.GetFunc(u, id)
	}
	return domain.Tweet{}, errNotFound
}

func (m *mockTweetsStorer) List(u string, l *uint64, c *string) ([]domain.Tweet, string, error) {
	if m.ListFunc != nil {
		return m.ListFunc(u, l, c)
	}
	return nil, "", nil
}

func (m *mockTweetsStorer) Delete(u, id string) error {
	if m.DeleteFunc != nil {
		return m.DeleteFunc(u, id)
	}
	return nil
}

func (m *mockTweetsStorer) AddReply(t domain.Tweet, _ bool) (domain.Tweet, error) {
	if m.AddReplyFunc != nil {
		return m.AddReplyFunc(t)
	}
	return t, nil
}

func (m *mockTweetsStorer) GetReply(p, id string) (domain.Tweet, error) {
	if m.GetReplyFunc != nil {
		return m.GetReplyFunc(p, id)
	}
	return domain.Tweet{}, errNotFound
}

func (m *mockTweetsStorer) DeleteReply(p, id string, isTransitive bool) (domain.Tweet, error) {
	if m.DeleteReplyFunc != nil {
		return m.DeleteReplyFunc(p, id, isTransitive)
	}
	return domain.Tweet{ParentId: &p}, nil
}

func (m *mockTweetsStorer) GetReplies(p string, l *uint64, c *string) ([]domain.Tweet, string, error) {
	if m.GetRepliesFunc != nil {
		return m.GetRepliesFunc(p, l, c)
	}
	return nil, "", nil
}

func (m *mockTweetsStorer) Update(t domain.Tweet) error {
	if m.UpdateFunc != nil {
		return m.UpdateFunc(t)
	}
	return nil
}

func (m *mockTweetsStorer) UpdateReply(parentID string, t domain.Tweet) error {
	if m.UpdateReplyFunc != nil {
		return m.UpdateReplyFunc(parentID, t)
	}
	return nil
}

func (m *mockTweetsStorer) AppendEdit(e domain.TweetEdit) (domain.TweetEdit, error) {
	if m.AppendEditFunc != nil {
		return m.AppendEditFunc(e)
	}
	return e, nil
}

func (m *mockTweetsStorer) Pin(u, id string) (domain.Tweet, error) {
	if m.PinFunc != nil {
		return m.PinFunc(u, id)
	}
	return domain.Tweet{Id: id, Pinned: true}, nil
}

func (m *mockTweetsStorer) Unpin(u, id string) (domain.Tweet, error) {
	if m.UnpinFunc != nil {
		return m.UnpinFunc(u, id)
	}
	return domain.Tweet{Id: id}, nil
}

func (m *mockTweetsStorer) Retweeters(id string, l *uint64, c *string) ([]string, string, error) {
	if m.RetweetersFunc != nil {
		return m.RetweetersFunc(id, l, c)
	}
	return nil, "", nil
}

func (m *mockTweetsStorer) UnRetweet(u, id string, _ bool) error {
	if m.UnRetweetFunc != nil {
		return m.UnRetweetFunc(u, id)
	}
	return nil
}

func (m *mockTweetsStorer) GetViewsCount(id string) (uint64, error) {
	if m.GetViewsCountFunc != nil {
		return m.GetViewsCountFunc(id)
	}
	return 0, nil
}

func (m *mockTweetsStorer) IsBlocklisted(id string) bool {
	if m.IsBlocklistedFunc != nil {
		return m.IsBlocklistedFunc(id)
	}
	return false
}

func (m *mockTweetsStorer) Blocklist(id string) error {
	if m.BlocklistFunc != nil {
		return m.BlocklistFunc(id)
	}
	return nil
}

func (m *mockTweetsStorer) CreateWithTTL(u string, t domain.Tweet, d time.Duration) (domain.Tweet, error) {
	if m.CreateWithTTLFunc != nil {
		return m.CreateWithTTLFunc(u, t, d)
	}
	return t, nil
}

func (m *mockTweetsStorer) SetAuthorStats(string, string, []byte) error { return nil }
func (m *mockTweetsStorer) GetAuthorStats(string, string) ([]byte, error) {
	return nil, database.ErrTweetNotFound
}
func (m *mockTweetsStorer) TweetsCount(u string) (uint64, error) {
	if m.TweetsCountFunc != nil {
		return m.TweetsCountFunc(u)
	}
	return 0, nil
}

// ==================== ОСТАЛЬНЫЕ МОКИ ====================

type mockOwner struct{ owner domain.Owner }

func (m *mockOwner) GetOwner() domain.Owner { return m.owner }

type mockTimeline struct {
	AddFunc    func(string, domain.Tweet) error
	DeleteFunc func(string, string) error
}

func (m *mockTimeline) AddTweetToTimeline(u string, t domain.Tweet) error {
	if m.AddFunc != nil {
		return m.AddFunc(u, t)
	}
	return nil
}
func (m *mockTimeline) DeleteTweetFromTimeline(u, id string) error {
	if m.DeleteFunc != nil {
		return m.DeleteFunc(u, id)
	}
	return nil
}

type mockFollowChecker struct{ IsFollowingFunc func(string, string) bool }

func (m *mockFollowChecker) IsFollowing(o, a string) bool {
	if m.IsFollowingFunc != nil {
		return m.IsFollowingFunc(o, a)
	}
	return false
}

type mockUserFetcher struct {
	GetFunc    func(string) (domain.User, error)
	CreateFunc func(domain.User) (domain.User, error)
}

func (m *mockUserFetcher) Get(id string) (domain.User, error) {
	if m.GetFunc != nil {
		return m.GetFunc(id)
	}
	return domain.User{}, errUserNotFound
}

func (m *mockUserFetcher) Create(user domain.User) (domain.User, error) {
	if m.CreateFunc != nil {
		return m.CreateFunc(user)
	}
	return user, nil
}

type mockBroadcaster struct {
	PublishFunc func(string, string, []byte) error
}

func (m *mockBroadcaster) PublishUpdateToFollowers(o, d string, b []byte) error {
	if m.PublishFunc != nil {
		return m.PublishFunc(o, d, b)
	}
	return nil
}

type mockStreamer struct {
	GenericStreamFunc func(string, stream.WarpRoute, any) ([]byte, error)
	NodeInfoFunc      func() warpnet.NodeInfo
}

func (m *mockStreamer) GenericStream(n string, p stream.WarpRoute, d any) ([]byte, error) {
	if m.GenericStreamFunc != nil {
		return m.GenericStreamFunc(n, p, d)
	}
	return nil, nil
}
func (m *mockStreamer) NodeInfo() warpnet.NodeInfo {
	if m.NodeInfoFunc != nil {
		return m.NodeInfoFunc()
	}
	return warpnet.NodeInfo{OwnerId: "owner123", ID: "node-owner"}
}

type mockReactionStorer struct {
	ReactFunc          func(string, string) (uint64, error)
	UnreactFunc        func(string, string) (uint64, error)
	ReactionsCountFunc func(string) (uint64, error)
	ReactorsFunc       func(string, *uint64, *string) ([]string, string, error)
	ReactionsFunc      func(string) (map[string]uint64, error)
	ReactionFunc       func(string, string) (string, error)
}

func (m *mockReactionStorer) React(tweetId, userId, _ string, _ bool) (uint64, error) {
	if m.ReactFunc != nil {
		return m.ReactFunc(tweetId, userId)
	}
	return 0, nil
}
func (m *mockReactionStorer) Reactions(tweetId string) (map[string]uint64, error) {
	if m.ReactionsFunc != nil {
		return m.ReactionsFunc(tweetId)
	}
	return nil, nil
}
func (m *mockReactionStorer) Reaction(tweetId, userId string) (string, error) {
	if m.ReactionFunc != nil {
		return m.ReactionFunc(tweetId, userId)
	}
	return "", nil
}
func (m *mockReactionStorer) Unreact(tweetId, userId string, _ bool) (uint64, error) {
	if m.UnreactFunc != nil {
		return m.UnreactFunc(tweetId, userId)
	}
	return 0, nil
}
func (m *mockReactionStorer) ReactionsCount(tweetId string) (uint64, error) {
	if m.ReactionsCountFunc != nil {
		return m.ReactionsCountFunc(tweetId)
	}
	return 0, nil
}
func (m *mockReactionStorer) Reactors(tweetId string, l *uint64, c *string) ([]string, string, error) {
	if m.ReactorsFunc != nil {
		return m.ReactorsFunc(tweetId, l, c)
	}
	return nil, "", nil
}

// ==================== ТЕСТЫ ====================

func TestStreamNewTweetHandler_CornerCases(t *testing.T) {
	t.Parallel()

	owner := domain.Owner{UserId: "owner123"}

	tests := []struct {
		name    string
		event   event.NewTweetEvent
		setup   func(*mockTweetsStorer, *mockTimeline, *mockFollowChecker, *mockOwner, *mockBroadcaster)
		wantErr bool
		errMsg  string
	}{
		{
			name:  "moderation blocked -> blocklisted, no error",
			event: event.NewTweetEvent{Id: "t1", UserId: "owner123", Text: "bad", Moderation: &domain.TweetModeration{IsOk: false}},
			setup: func(ts *mockTweetsStorer, tl *mockTimeline, fc *mockFollowChecker, o *mockOwner, b *mockBroadcaster) {
				o.owner = owner
				ts.BlocklistFunc = func(id string) error { return nil }
			},
			// A moderated-out tweet is blocklisted and the handler returns
			// Blocklist's (nil) error — it does not surface a handler error.
			wantErr: false,
		},
		{
			name:    "empty user id",
			event:   event.NewTweetEvent{Text: "hello"},
			setup:   func(*mockTweetsStorer, *mockTimeline, *mockFollowChecker, *mockOwner, *mockBroadcaster) {},
			wantErr: true,
		},
		{
			name:    "empty text",
			event:   event.NewTweetEvent{UserId: "owner123", Text: ""},
			setup:   func(*mockTweetsStorer, *mockTimeline, *mockFollowChecker, *mockOwner, *mockBroadcaster) {},
			wantErr: true,
		},
		{
			name:    "text too long",
			event:   event.NewTweetEvent{UserId: "owner123", Text: string(make([]byte, tweetByteLimit+1))},
			setup:   func(*mockTweetsStorer, *mockTimeline, *mockFollowChecker, *mockOwner, *mockBroadcaster) {},
			wantErr: true,
		},
		{
			name:  "not my tweet and not following -> Accepted without create",
			event: event.NewTweetEvent{UserId: "other123", Text: "hello"},
			setup: func(ts *mockTweetsStorer, tl *mockTimeline, fc *mockFollowChecker, o *mockOwner, b *mockBroadcaster) {
				o.owner = owner
				fc.IsFollowingFunc = func(_, _ string) bool { return false }
			},
		},
		{
			name:  "followed user tweet -> create + timeline",
			event: event.NewTweetEvent{UserId: "other123", Text: "hello", Id: "t2"},
			setup: func(ts *mockTweetsStorer, tl *mockTimeline, fc *mockFollowChecker, o *mockOwner, b *mockBroadcaster) {
				o.owner = owner
				fc.IsFollowingFunc = func(_, _ string) bool { return true }
				ts.CreateFunc = func(u string, t domain.Tweet) (domain.Tweet, error) {
					return domain.Tweet{Id: "t2", UserId: u}, nil
				}
				tl.AddFunc = func(string, domain.Tweet) error { return nil }
			},
		},
		{
			name:  "create returns empty id -> error",
			event: event.NewTweetEvent{UserId: "owner123", Text: "hi"},
			setup: func(ts *mockTweetsStorer, tl *mockTimeline, fc *mockFollowChecker, o *mockOwner, b *mockBroadcaster) {
				o.owner = owner
				ts.CreateFunc = func(string, domain.Tweet) (domain.Tweet, error) {
					return domain.Tweet{}, nil // empty ID
				}
			},
			wantErr: true,
		},
		{
			name:  "timeline add fails (should not return error)",
			event: event.NewTweetEvent{UserId: "owner123", Text: "hi", Id: "t3"},
			setup: func(ts *mockTweetsStorer, tl *mockTimeline, fc *mockFollowChecker, o *mockOwner, b *mockBroadcaster) {
				o.owner = owner
				ts.CreateFunc = func(u string, t domain.Tweet) (domain.Tweet, error) {
					return domain.Tweet{Id: "t3", UserId: u}, nil
				}
				tl.AddFunc = func(string, domain.Tweet) error { return errors.New("timeline error") }
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			tweetRepo := &mockTweetsStorer{}
			timeline := &mockTimeline{}
			follow := &mockFollowChecker{}
			ownerRepo := &mockOwner{}
			broadcaster := &mockBroadcaster{}
			userRepo := &mockUserFetcher{}
			streamer := &mockStreamer{}

			tt.setup(tweetRepo, timeline, follow, ownerRepo, broadcaster)

			handler := StreamNewTweetHandler(broadcaster, ownerRepo, tweetRepo, timeline, follow, userRepo, nil, streamer, nil)

			_, err := handler(marshal(t, tt.event), nil)

			if tt.wantErr {
				require.Error(t, err)
				if tt.errMsg != "" {
					assert.Contains(t, err.Error(), tt.errMsg)
				}
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestStreamEditTweetHandler_CornerCases(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		ev      event.EditTweetEvent
		setup   func(*mockTweetsStorer, *mockTimeline)
		wantErr bool
	}{
		{
			name: "no-op edit (same text)",
			ev:   event.EditTweetEvent{UserId: "u1", TweetId: "t1", Text: "same text"},
			setup: func(ts *mockTweetsStorer, tl *mockTimeline) {
				ts.GetFunc = func(_, _ string) (domain.Tweet, error) {
					return domain.Tweet{Id: "t1", UserId: "u1", Text: "same text"}, nil
				}
			},
		},
		{
			name: "not the author",
			ev:   event.EditTweetEvent{UserId: "u1", TweetId: "t1", Text: "new"},
			setup: func(ts *mockTweetsStorer, tl *mockTimeline) {
				ts.GetFunc = func(_, _ string) (domain.Tweet, error) {
					return domain.Tweet{UserId: "other"}, nil
				}
			},
			wantErr: true,
		},
		{
			name: "append edit + update + cancel retweets",
			ev:   event.EditTweetEvent{UserId: "u1", TweetId: "t1", Text: "updated"},
			setup: func(ts *mockTweetsStorer, tl *mockTimeline) {
				ts.GetFunc = func(u, id string) (domain.Tweet, error) {
					return domain.Tweet{Id: id, UserId: u, Text: "old"}, nil
				}
				ts.AppendEditFunc = func(e domain.TweetEdit) (domain.TweetEdit, error) { return e, nil }
				ts.UpdateFunc = func(domain.Tweet) error { return nil }
				ts.RetweetersFunc = func(string, *uint64, *string) ([]string, string, error) {
					return []string{"retweeter1"}, "", nil
				}
				ts.UnRetweetFunc = func(string, string) error { return nil }
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := &mockTweetsStorer{}
			tl := &mockTimeline{}
			tt.setup(repo, tl)

			handler := StreamEditTweetHandler(repo, tl, nil, nil)
			_, err := handler(marshal(t, tt.ev), nil)

			if tt.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestStreamGetTweetHandler_CornerCases(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		ev      event.GetTweetEvent
		setup   func(*mockTweetsStorer, *mockUserFetcher, *mockStreamer, *mockOwner)
		wantErr bool
	}{
		{
			name: "blocklisted tweet",
			ev:   event.GetTweetEvent{UserId: "u1", TweetId: "blocked"},
			setup: func(ts *mockTweetsStorer, uf *mockUserFetcher, s *mockStreamer, o *mockOwner) {
				ts.IsBlocklistedFunc = func(string) bool { return true }
			},
			wantErr: true,
		},
		{
			name: "reply -> uses GetReply",
			ev:   event.GetTweetEvent{UserId: "u1", TweetId: "r1", ParentId: "p1"},
			setup: func(ts *mockTweetsStorer, uf *mockUserFetcher, s *mockStreamer, o *mockOwner) {
				ts.GetReplyFunc = func(p, id string) (domain.Tweet, error) {
					return domain.Tweet{Id: id, ParentId: &p}, nil
				}
			},
		},
		{
			name: "remote user offline -> fallback to local",
			ev:   event.GetTweetEvent{UserId: "remote", TweetId: "t1"},
			setup: func(ts *mockTweetsStorer, uf *mockUserFetcher, s *mockStreamer, o *mockOwner) {
				uf.GetFunc = func(string) (domain.User, error) {
					return domain.User{NodeId: "remote-node"}, nil
				}
				s.GenericStreamFunc = func(string, stream.WarpRoute, any) ([]byte, error) {
					return nil, warpnet.ErrNodeIsOffline
				}
				ts.GetFunc = func(u, id string) (domain.Tweet, error) {
					return domain.Tweet{Id: id}, nil
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ts := &mockTweetsStorer{}
			uf := &mockUserFetcher{}
			s := &mockStreamer{}
			o := &mockOwner{}
			tt.setup(ts, uf, s, o)

			handler := StreamGetTweetHandler(ts, o, uf, s)
			_, err := handler(marshal(t, tt.ev), nil)

			if tt.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestStreamDeleteTweetHandler_ReplyPath(t *testing.T) {
	t.Parallel()

	const owner = "owner123"
	ownerRoot := domain.Tweet{Id: "root1", UserId: owner}
	errDeleteFailed := errors.New("db failed")

	tests := []struct {
		name           string
		ev             event.DeleteTweetEvent
		stored         domain.Tweet
		storedErr      error
		deleteErr      error
		wantErr        error
		wantDeleted    bool
		wantTransitive bool
	}{
		{
			name:           "own reply in a foreign thread",
			ev:             event.DeleteTweetEvent{UserId: owner, TweetId: "r1", ParentId: "p1", RootId: "foreign-root"},
			stored:         domain.Tweet{Id: "r1", UserId: owner, RootId: "foreign-root"},
			wantDeleted:    true,
			wantTransitive: true,
		},
		{
			name:        "someone else's reply in the owner's thread",
			ev:          event.DeleteTweetEvent{UserId: "u1", TweetId: "r1", ParentId: "root1", RootId: "root1"},
			stored:      domain.Tweet{Id: "r1", UserId: "u1", RootId: "root1"},
			wantDeleted: true,
		},
		{
			name:        "someone else's nested reply in the owner's thread",
			ev:          event.DeleteTweetEvent{UserId: "u1", TweetId: "r2", ParentId: "r1", RootId: "root1"},
			stored:      domain.Tweet{Id: "r2", UserId: "u1", RootId: "root1"},
			wantDeleted: true,
		},
		{
			name:        "the owner as user_id keeps someone else's reply foreign",
			ev:          event.DeleteTweetEvent{UserId: owner, TweetId: "r1", ParentId: "root1"},
			stored:      domain.Tweet{Id: "r1", UserId: "u1", RootId: "root1"},
			wantDeleted: true,
		},
		{
			name:    "someone else's reply in a foreign thread",
			ev:      event.DeleteTweetEvent{UserId: "u1", TweetId: "r1", ParentId: "p1", RootId: "foreign-root"},
			stored:  domain.Tweet{Id: "r1", UserId: "u1", RootId: "foreign-root"},
			wantErr: ErrForeignReply,
		},
		{
			name:    "the owner as user_id in a foreign thread",
			ev:      event.DeleteTweetEvent{UserId: owner, TweetId: "r1", ParentId: "p1"},
			stored:  domain.Tweet{Id: "r1", UserId: "u1", RootId: "foreign-root"},
			wantErr: ErrForeignReply,
		},
		{
			name:    "someone else's reply without a root",
			ev:      event.DeleteTweetEvent{UserId: "u1", TweetId: "r1", ParentId: "p1"},
			stored:  domain.Tweet{Id: "r1", UserId: "u1"},
			wantErr: ErrForeignReply,
		},
		{
			name:      "reply not stored here",
			ev:        event.DeleteTweetEvent{UserId: owner, TweetId: "r1", ParentId: "p1"},
			storedErr: errNotFound,
			wantErr:   errNotFound,
		},
		{
			name:           "delete reply error",
			ev:             event.DeleteTweetEvent{UserId: owner, TweetId: "r1", ParentId: "p1"},
			stored:         domain.Tweet{Id: "r1", UserId: owner},
			deleteErr:      errDeleteFailed,
			wantErr:        errDeleteFailed,
			wantDeleted:    true,
			wantTransitive: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var isDeleted, isTransitive bool
			ts := &mockTweetsStorer{
				GetReplyFunc: func(string, string) (domain.Tweet, error) {
					return tt.stored, tt.storedErr
				},
				GetFunc: func(userId, id string) (domain.Tweet, error) {
					if userId == owner && id == ownerRoot.Id {
						return ownerRoot, nil
					}
					return domain.Tweet{}, errNotFound
				},
				DeleteReplyFunc: func(_, _ string, transitive bool) (domain.Tweet, error) {
					isDeleted, isTransitive = true, transitive
					return tt.stored, tt.deleteErr
				},
			}
			s := &mockStreamer{
				GenericStreamFunc: func(string, stream.WarpRoute, any) ([]byte, error) {
					t.Error("a reply delete must not leave this node")
					return nil, nil
				},
			}

			handler := StreamDeleteTweetHandler(nil, &mockOwner{}, ts, &mockTimeline{}, &mockReactionStorer{}, stubTweetMediaRepo{}, s, nil)
			_, err := handler(marshal(t, tt.ev), nil)

			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
			} else {
				assert.NoError(t, err)
			}
			assert.Equal(t, tt.wantDeleted, isDeleted)
			assert.Equal(t, tt.wantTransitive, isTransitive)
		})
	}
}

// Дополнительно можно добавить тесты на:
// - StreamGetTweetStatsHandler (параллельный сбор + обработка not found)
// - getThreadReplies + refreshRepliesBackground
// - cancelRetweetsForEditedTweet

func TestSetPinnedFromEvent(t *testing.T) {
	t.Parallel()

	repo := &mockTweetsStorer{}
	repo.GetFunc = func(u, id string) (domain.Tweet, error) {
		return domain.Tweet{UserId: u}, nil
	}

	t.Run("only author can pin", func(t *testing.T) {
		repo.GetFunc = func(_, _ string) (domain.Tweet, error) {
			return domain.Tweet{UserId: "other"}, nil
		}
		users, conn := authorStream(t)
		_, err := setPinnedFromEvent([]byte(`{"user_id":"u1","tweet_id":"t1"}`), warpnet.NewObjectPool[event.PinTweetEvent](), repo, users, conn, true)
		assert.ErrorIs(t, err, warpnet.ErrForeignAuthor,
			"pinning someone else's tweet is an authorship offence, not a plain refusal")
	})

	t.Run("sent by another node", func(t *testing.T) {
		users, _ := authorStream(t)
		_, attacker := authorStream(t)
		_, err := setPinnedFromEvent([]byte(`{"user_id":"u1","tweet_id":"t1"}`), warpnet.NewObjectPool[event.PinTweetEvent](), repo, users, attacker, true)
		assert.ErrorIs(t, err, warpnet.ErrForeignAuthor)
	})
}

func sponsoredPrice() *domain.Price {
	return &domain.Price{Amount: "1.5", Units: big.NewInt(1500000)}
}

func newTestPeerID(t *testing.T) warpnet.WarpPeerID {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	id, err := warpnet.IDFromPublicKey(pub)
	require.NoError(t, err)
	return id
}

func TestStreamNewTweetHandler_RejectsPrice(t *testing.T) {
	owner := "owner-1"
	h := StreamNewTweetHandler(stubTweetBroadcaster{}, stubAuth{owner: domain.Owner{UserId: owner}}, stubTweetRepo{}, stubTimelineRepo{}, stubFollowChecker{}, stubTweetUserRepo{}, stubModerationNotifier{}, stubStreamer{}, nil)
	_, err := h(marshal(t, event.NewTweetEvent{UserId: owner, Text: "paid", Price: sponsoredPrice()}), nil)
	assert.EqualError(t, err, "tweet: a priced tweet goes through the sponsored route")
}

type stubSellerWallet struct{ on bool }

func (s stubSellerWallet) IsEnabled() bool { return s.on }

func TestStreamNewSponsoredTweetHandler(t *testing.T) {
	owner := "owner-1"
	photo, _ := imageWithMetadata(t, owner)
	images := stubSponsoredTweetImages{"img-1": domain.Base64Image(photo)}
	hashes := &stubImageHashes{}
	newHandler := func(b TweetBroadcaster, repo TweetsStorer, timeline TimelineUpdater) warpnet.WarpHandlerFunc {
		return StreamNewSponsoredTweetHandler(b, stubAuth{owner: domain.Owner{UserId: owner}}, repo, timeline, images, hashes, stubSellerWallet{on: true})
	}

	t.Run("invalid payload", func(t *testing.T) {
		_, err := newHandler(stubTweetBroadcaster{}, stubTweetRepo{}, stubTimelineRepo{})([]byte("{"), nil)
		assert.Error(t, err)
	})

	t.Run("the wallet is off", func(t *testing.T) {
		created := false
		repo := stubTweetRepo{createFn: func(_ string, tweet domain.Tweet) (domain.Tweet, error) {
			created = true
			return tweet, nil
		}}
		h := StreamNewSponsoredTweetHandler(stubTweetBroadcaster{}, stubAuth{owner: domain.Owner{UserId: owner}}, repo, stubTimelineRepo{}, images, hashes, stubSellerWallet{})
		_, err := h(marshal(t, event.NewTweetEvent{UserId: owner, Text: "paid", Price: sponsoredPrice()}), nil)
		assert.ErrorIs(t, err, wallet.ErrTurnedOff)
		assert.False(t, created)
	})

	parentId := "tweet-0"
	for _, tt := range []struct {
		name string
		ev   event.NewTweetEvent
		want string
	}{
		{"no price", event.NewTweetEvent{UserId: owner, Text: "paid"}, "sponsored tweet: empty price"},
		{"zero price", event.NewTweetEvent{UserId: owner, Text: "paid", Price: &domain.Price{Amount: "0", Units: big.NewInt(0)}}, "sponsored tweet: price must be positive"},
		{"negative price", event.NewTweetEvent{UserId: owner, Text: "paid", Price: &domain.Price{Units: big.NewInt(-5)}}, "sponsored tweet: price must be positive"},
		{"price above the limit", event.NewTweetEvent{UserId: owner, Text: "paid", Price: &domain.Price{Units: big.NewInt(sponsoredPriceLimit + 1)}}, "sponsored tweet: price is above 1000000 USDT"},
		{"price past int64", event.NewTweetEvent{UserId: owner, Text: "paid", Price: &domain.Price{Units: new(big.Int).Lsh(big.NewInt(1), 300)}}, "sponsored tweet: price is above 1000000 USDT"},
		{"empty text", event.NewTweetEvent{UserId: owner, Price: sponsoredPrice()}, "empty tweet text"},
		{"poll", event.NewTweetEvent{UserId: owner, Text: "paid", Price: sponsoredPrice(), Poll: &domain.Poll{Options: []string{"a", "b"}, ExpiresAt: time.Now().Add(time.Hour)}}, "sponsored tweet: poll is not allowed"},
		{"reply", event.NewTweetEvent{UserId: owner, Text: "paid", Price: sponsoredPrice(), ParentId: &parentId}, "sponsored tweet: a reply cannot be sponsored"},
		{"foreign author", event.NewTweetEvent{UserId: "other-1", Text: "paid", Price: sponsoredPrice()}, "sponsored tweet: only the owner publishes one"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			created := false
			repo := stubTweetRepo{createFn: func(_ string, tweet domain.Tweet) (domain.Tweet, error) {
				created = true
				return tweet, nil
			}}
			_, err := newHandler(stubTweetBroadcaster{}, repo, stubTimelineRepo{})(marshal(t, tt.ev), nil)
			assert.EqualError(t, err, tt.want)
			assert.False(t, created)
		})
	}

	for _, price := range []string{`1.5`, `"100"`, `1e3`, `0012`, `0x10`, `1_000`, `{"units":5}`} {
		t.Run("price units of "+price, func(t *testing.T) {
			body := `{"user_id":"` + owner + `","text":"paid","price":{"units":` + price + `}}`
			_, err := newHandler(stubTweetBroadcaster{}, stubTweetRepo{}, stubTimelineRepo{})([]byte(body), nil)
			assert.Error(t, err, "only a whole number of base units is a price")
		})
	}

	t.Run("the limit itself is a price", func(t *testing.T) {
		created := false
		repo := stubTweetRepo{createFn: func(_ string, tweet domain.Tweet) (domain.Tweet, error) {
			created = true
			tweet.Id = "tweet-1"
			return tweet, nil
		}}
		ev := event.NewTweetEvent{UserId: owner, Text: "paid", Price: &domain.Price{Units: big.NewInt(sponsoredPriceLimit)}}
		_, err := newHandler(stubTweetBroadcaster{}, repo, stubTimelineRepo{})(marshal(t, ev), nil)
		require.NoError(t, err)
		assert.True(t, created)
	})

	t.Run("stores the full tweet and broadcasts the teaser", func(t *testing.T) {
		var stored, timelined domain.Tweet
		var published []byte
		repo := stubTweetRepo{createFn: func(_ string, tweet domain.Tweet) (domain.Tweet, error) {
			tweet.Id = "tweet-1"
			stored = tweet
			return tweet, nil
		}}
		timeline := stubTimelineRepo{addFn: func(_ string, tweet domain.Tweet) error {
			timelined = tweet
			return nil
		}}
		broadcaster := stubTweetBroadcaster{publishFn: func(_, dest string, bt []byte) error {
			assert.Equal(t, event.PUBLIC_POST_TIMELINE, dest)
			published = bt
			return nil
		}}
		video := "video-1"
		resp, err := newHandler(broadcaster, repo, timeline)(marshal(t, event.NewTweetEvent{
			UserId:    owner,
			Text:      "paid",
			ImageKeys: []string{"img-1"},
			VideoKey:  &video,
			Price:     &domain.Price{Units: big.NewInt(1500000)},
		}), nil)
		require.NoError(t, err)

		assert.Equal(t, "paid", resp.(domain.Tweet).Text)
		assert.Equal(t, []string{"img-1"}, stored.ImageKeys)
		assert.Equal(t, "1.5", stored.Price.Amount)
		assert.Equal(t, "paid", timelined.Text)

		var teaser domain.Tweet
		require.NoError(t, json.Unmarshal(published, &teaser))
		assert.Equal(t, "tweet-1", teaser.Id)
		assert.Empty(t, teaser.Text)
		assert.Empty(t, teaser.ImageKeys)
		assert.Nil(t, teaser.VideoKey)
		require.NotNil(t, teaser.Price)
		assert.Equal(t, "1.5", teaser.Price.Amount)

		want, _, err := media_meta.HashImage(photo)
		require.NoError(t, err)
		assert.Equal(t, []string{want}, stored.ImageHashes, "the author's node hashes the photo itself")
		assert.Equal(t, []string{want}, teaser.ImageHashes, "followers learn the hash from the teaser")
		assert.Equal(t, []domain.TweetImageHashes{{UserId: owner, TweetId: "tweet-1", Hashes: []string{want}}}, hashes.saved)
	})

	t.Run("a photo the node does not hold is not sold", func(t *testing.T) {
		_, err := newHandler(stubTweetBroadcaster{}, stubTweetRepo{}, stubTimelineRepo{})(marshal(t, event.NewTweetEvent{
			UserId: owner, Text: "paid", ImageKeys: []string{"img-missing"}, Price: &domain.Price{Units: big.NewInt(1500000)},
		}), nil)
		assert.ErrorIs(t, err, database.ErrMediaNotFound)
	})
}

func TestStreamGetTweetHandler_SponsoredTeaser(t *testing.T) {
	owner := "owner-1"
	own, other := newTestPeerID(t), newTestPeerID(t)
	repo := stubTweetRepo{getFn: func(userID, tweetID string) (domain.Tweet, error) {
		return domain.Tweet{Id: tweetID, UserId: userID, Text: "paid", ImageKeys: []string{"img-1"}, Price: sponsoredPrice()}, nil
	}}
	h := StreamGetTweetHandler(repo, stubAuth{owner: domain.Owner{UserId: owner, NodeId: own.String()}}, stubTweetUserRepo{}, stubStreamer{nodeInfo: warpnet.NodeInfo{ID: own, OwnerId: owner}})
	req := marshal(t, event.GetTweetEvent{UserId: owner, TweetId: "tweet-1"})

	_, ownUI := stream.NewLoopbackStream(own, own, event.PUBLIC_GET_TWEET)
	resp, err := h(req, ownUI)
	require.NoError(t, err)
	assert.Equal(t, "paid", resp.(domain.Tweet).Text)

	_, peer := stream.NewLoopbackStream(own, other, event.PUBLIC_GET_TWEET)
	resp, err = h(req, peer)
	require.NoError(t, err)
	teaser := resp.(domain.Tweet)
	assert.Empty(t, teaser.Text)
	assert.Empty(t, teaser.ImageKeys)
	assert.True(t, teaser.IsSponsored())
}

func TestStreamGetTweetsHandler_SponsoredTeaser(t *testing.T) {
	owner := "owner-1"
	own, other := newTestPeerID(t), newTestPeerID(t)
	repo := stubTweetRepo{listFn: func(userId string, _ *uint64, _ *string) ([]domain.Tweet, string, error) {
		return []domain.Tweet{
			{Id: "t1", UserId: userId, Text: "paid", ImageKeys: []string{"img-1"}, Price: sponsoredPrice()},
			{Id: "t2", UserId: userId, Text: "free"},
		}, "end", nil
	}}
	h := StreamGetTweetsHandler(repo, stubTweetUserRepo{}, stubStreamer{nodeInfo: warpnet.NodeInfo{ID: own, OwnerId: owner}}, &stubImageHashes{})
	req := marshal(t, event.GetAllTweetsEvent{UserId: owner})

	_, ownUI := stream.NewLoopbackStream(own, own, event.PUBLIC_GET_TWEETS)
	resp, err := h(req, ownUI)
	require.NoError(t, err)
	assert.Equal(t, "paid", resp.(event.TweetsResponse).Tweets[0].Text)

	_, peer := stream.NewLoopbackStream(own, other, event.PUBLIC_GET_TWEETS)
	resp, err = h(req, peer)
	require.NoError(t, err)
	tweets := resp.(event.TweetsResponse).Tweets
	assert.Empty(t, tweets[0].Text)
	assert.Empty(t, tweets[0].ImageKeys)
	assert.Equal(t, "free", tweets[1].Text)
}

func TestStreamNewTweetHandler_TextOnlyRepliesToSponsoredTweet(t *testing.T) {
	owner := "owner-1"
	parentId := "tweet-1"
	parentUserId := "author-1"
	repo := stubTweetRepo{getFn: func(userID, tweetID string) (domain.Tweet, error) {
		return domain.Tweet{Id: tweetID, UserId: userID, Price: sponsoredPrice()}, nil
	}}
	h := StreamNewTweetHandler(stubTweetBroadcaster{}, stubAuth{owner: domain.Owner{UserId: owner}}, repo, stubTimelineRepo{}, stubFollowChecker{}, stubTweetUserRepo{}, stubModerationNotifier{}, stubStreamer{nodeInfo: warpnet.NodeInfo{OwnerId: owner}}, nil)
	reply := event.NewTweetEvent{UserId: owner, Text: "nice", ParentId: &parentId, ParentUserId: &parentUserId, RootId: parentId, ImageKeys: []string{"img-1"}}

	_, err := h(marshal(t, reply), nil)
	assert.EqualError(t, err, "reply: a sponsored tweet takes text-only replies")

	reply.ImageKeys = nil
	_, err = h(marshal(t, reply), nil)
	assert.NoError(t, err)
}

func TestStreamEditTweetHandler_SponsoredTweetIsFrozen(t *testing.T) {
	repo := stubTweetRepo{getFn: func(userID, tweetID string) (domain.Tweet, error) {
		return domain.Tweet{Id: tweetID, UserId: userID, Text: "paid", Price: sponsoredPrice()}, nil
	}}
	_, err := StreamEditTweetHandler(repo, stubTimelineRepo{}, nil, nil)(marshal(t, event.EditTweetEvent{UserId: "owner-1", TweetId: "tweet-1", Text: "cheaper"}), nil)
	assert.EqualError(t, err, "edit tweet: a sponsored tweet cannot be edited")
}

func TestTweetLimitCountsUTF8Bytes(t *testing.T) {
	tests := []struct {
		name    string
		text    string
		wantErr bool
	}{
		{"2048 bytes of two-byte letters", strings.Repeat("щ", tweetByteLimit/2), false},
		{"one byte over", strings.Repeat("щ", tweetByteLimit/2) + "a", true},
		{"280 four-byte runes still fit", strings.Repeat("𒀀", 280), false},
		{"513 four-byte runes", strings.Repeat("𒀀", 513), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ev := event.NewTweetEvent{UserId: "owner", Text: tt.text}
			if err := validateTweetEvent(ev); (err != nil) != tt.wantErr {
				t.Fatalf("validateTweetEvent: err = %v, wantErr %t", err, tt.wantErr)
			}
			if err := validateTimelineTweet(ev); (err != nil) != tt.wantErr {
				t.Fatalf("validateTimelineTweet: err = %v, wantErr %t", err, tt.wantErr)
			}
		})
	}
}

type stubUserReplies struct {
	answers *authorAnswers
}

func (s stubUserReplies) GetUserReplies(id string, _ *uint64, _ *string) ([]domain.Tweet, string, error) {
	return []domain.Tweet{{Id: "local-" + id, UserId: id}}, "end", nil
}
func (s stubUserReplies) SetAuthorReplies(userId string, cursor *string, page []byte) error {
	return s.answers.set(pageKey(userId, cursor), page)
}
func (s stubUserReplies) GetAuthorReplies(userId string, cursor *string) ([]byte, error) {
	return s.answers.get(pageKey(userId, cursor))
}

func TestStreamGetUserRepliesHandler(t *testing.T) {
	local := stubUserReplies{}
	authors := &mockUserFetcher{GetFunc: func(id string) (domain.User, error) {
		return domain.User{Id: id, NodeId: "node-" + id}, nil
	}}

	t.Run("own replies come from the local index", func(t *testing.T) {
		s := &mockStreamer{GenericStreamFunc: func(string, stream.WarpRoute, any) ([]byte, error) {
			t.Fatal("own replies must not be forwarded")
			return nil, nil
		}}
		resp, err := StreamGetUserRepliesHandler(local, authors, s)(marshal(t, event.GetAllTweetsEvent{UserId: "owner123"}), nil)
		require.NoError(t, err)
		assert.Equal(t, "local-owner123", resp.(event.TweetsResponse).Tweets[0].Id)
	})

	t.Run("another user's replies come from their node", func(t *testing.T) {
		s := &mockStreamer{GenericStreamFunc: func(node string, path stream.WarpRoute, _ any) ([]byte, error) {
			assert.Equal(t, "node-alice", node)
			assert.Equal(t, stream.WarpRoute(event.PUBLIC_GET_REPLIES), path)
			return json.Marshal(event.TweetsResponse{Cursor: "end", Tweets: []domain.Tweet{{Id: "remote"}}, UserId: "alice"})
		}}
		resp, err := StreamGetUserRepliesHandler(stubUserReplies{answers: &authorAnswers{}}, authors, s)(marshal(t, event.GetAllTweetsEvent{UserId: "alice"}), nil)
		require.NoError(t, err)
		assert.Equal(t, "remote", resp.(event.TweetsResponse).Tweets[0].Id)
	})

	t.Run("an offline author falls back to the local index", func(t *testing.T) {
		s := &mockStreamer{GenericStreamFunc: func(string, stream.WarpRoute, any) ([]byte, error) {
			return nil, warpnet.ErrNodeIsOffline
		}}
		resp, err := StreamGetUserRepliesHandler(local, authors, s)(marshal(t, event.GetAllTweetsEvent{UserId: "alice"}), nil)
		require.NoError(t, err)
		assert.Equal(t, "local-alice", resp.(event.TweetsResponse).Tweets[0].Id)
	})

	t.Run("empty user id", func(t *testing.T) {
		_, err := StreamGetUserRepliesHandler(local, authors, &mockStreamer{})(marshal(t, event.GetAllTweetsEvent{}), nil)
		require.Error(t, err)
	})
}
