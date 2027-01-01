//nolint:all
package handler

import (
	"errors"
	"math/big"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/voice"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
)

// threadCache is an in-memory thread partition behind stubTweetRepo.
type threadCache struct {
	mu      sync.Mutex
	replies []domain.Tweet
	network uint64
}

func (c *threadCache) ids() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]string, 0, len(c.replies))
	for _, r := range c.replies {
		out = append(out, r.Id)
	}
	return out
}

func (c *threadCache) repo() stubTweetRepo {
	return stubTweetRepo{
		repliesFn: func(string, *uint64, *string) ([]domain.Tweet, string, error) {
			c.mu.Lock()
			defer c.mu.Unlock()
			return append([]domain.Tweet(nil), c.replies...), "end", nil
		},
		tweetsCountFn: func(string) (uint64, error) {
			c.mu.Lock()
			defer c.mu.Unlock()
			return uint64(len(c.replies)), nil
		},
		repliesCountFn: func(string) (uint64, error) {
			c.mu.Lock()
			defer c.mu.Unlock()
			return max(uint64(len(c.replies)), c.network), nil
		},
		addReplyFn: func(r domain.Tweet) (domain.Tweet, error) {
			c.mu.Lock()
			defer c.mu.Unlock()
			for _, have := range c.replies {
				if have.Id == r.Id {
					return r, nil
				}
			}
			c.replies = append(c.replies, r)
			return r, nil
		},
	}
}

type stubReplyUserRepo struct {
	getFn    func(userId string) (domain.User, error)
	createFn func(user domain.User) (domain.User, error)
}

func (s stubReplyUserRepo) Get(userId string) (domain.User, error) {
	if s.getFn != nil {
		return s.getFn(userId)
	}
	return domain.User{Id: userId, NodeId: "node-2"}, nil
}
func (s stubReplyUserRepo) Search(string, *uint64, *string) ([]domain.User, string, error) {
	return nil, "", nil
}
func (s stubReplyUserRepo) Create(user domain.User) (domain.User, error) {
	if s.createFn != nil {
		return s.createFn(user)
	}
	return user, nil
}

// Replies are created through StreamNewTweetHandler: a tweet with a parent
// (ParentId set) is routed into the thread store instead of the timeline.
func TestStreamNewReplyHandler(t *testing.T) {
	owner := "owner-1"
	parentUser := "parent-user"
	rootId := "root-1"
	parentId := "parent-1"

	makeEvent := func() event.NewTweetEvent {
		pu := parentUser
		return event.NewTweetEvent{
			CreatedAt:    time.Now(),
			Id:           "reply-1",
			ParentId:     &parentId,
			ParentUserId: &pu,
			RootId:       rootId,
			Text:         "a reply",
			UserId:       owner,
			Username:     "testuser",
		}
	}

	build := func(repo stubTweetRepo, userRepo stubReplyUserRepo, notifier stubModerationNotifier, streamer stubStreamer) warpnet.WarpHandlerFunc {
		return StreamNewTweetHandler(
			stubTweetBroadcaster{},
			stubAuth{owner: domain.Owner{UserId: owner}},
			repo,
			stubTimelineRepo{},
			stubFollowChecker{},
			userRepo,
			notifier,
			streamer, nil, &voice.Voices{})
	}

	t.Run("invalid payload", func(t *testing.T) {
		h := build(stubTweetRepo{}, stubReplyUserRepo{}, stubModerationNotifier{}, stubStreamer{})
		_, err := h([]byte("{"), nil)
		if err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("empty text", func(t *testing.T) {
		h := build(stubTweetRepo{}, stubReplyUserRepo{}, stubModerationNotifier{}, stubStreamer{})
		ev := makeEvent()
		ev.Text = ""
		_, err := h(marshal(t, ev), nil)
		if err == nil || err.Error() != "empty tweet text" {
			t.Fatalf("unexpected err: %v", err)
		}
	})

	t.Run("add reply error", func(t *testing.T) {
		repoErr := errors.New("db failed")
		h := build(stubTweetRepo{addReplyFn: func(reply domain.Tweet) (domain.Tweet, error) {
			return domain.Tweet{}, repoErr
		}}, stubReplyUserRepo{}, stubModerationNotifier{}, stubStreamer{})
		_, err := h(marshal(t, makeEvent()), nil)
		if !errors.Is(err, repoErr) {
			t.Fatalf("expected repo error: %v", err)
		}
	})

	t.Run("parent user not found", func(t *testing.T) {
		h := build(stubTweetRepo{}, stubReplyUserRepo{getFn: func(userId string) (domain.User, error) {
			return domain.User{}, database.ErrUserNotFound
		}}, stubModerationNotifier{}, stubStreamer{nodeInfo: warpnet.NodeInfo{OwnerId: owner}})
		resp, err := h(marshal(t, makeEvent()), nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if resp.(domain.Tweet).Id == "" {
			t.Fatal("expected reply in response")
		}
	})

	t.Run("someone replied to my tweet - adds notification", func(t *testing.T) {
		notified := false
		nodeID := warpnet.WarpPeerID("my-node")
		h := build(stubTweetRepo{}, stubReplyUserRepo{getFn: func(userId string) (domain.User, error) {
			return domain.User{Id: userId, NodeId: nodeID.String()}, nil
		}}, stubModerationNotifier{addFn: func(not domain.Notification) error {
			notified = true
			if not.Type != domain.NotificationReplyType {
				t.Fatalf("expected reply type, got: %v", not.Type)
			}
			if not.RecepientId != parentUser {
				t.Fatalf("expected notification for parent user, got: %v", not.RecepientId)
			}
			return nil
		}}, stubStreamer{nodeInfo: warpnet.NodeInfo{OwnerId: parentUser, ID: nodeID}})
		resp, err := h(marshal(t, makeEvent()), nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if resp.(domain.Tweet).Id == "" {
			t.Fatal("expected reply in response")
		}
		if !notified {
			t.Fatal("expected notification to be added")
		}
	})

	t.Run("user repo error", func(t *testing.T) {
		repoErr := errors.New("user repo err")
		h := build(stubTweetRepo{}, stubReplyUserRepo{getFn: func(userId string) (domain.User, error) {
			return domain.User{}, repoErr
		}}, stubModerationNotifier{}, stubStreamer{nodeInfo: warpnet.NodeInfo{OwnerId: owner}})
		_, err := h(marshal(t, makeEvent()), nil)
		if !errors.Is(err, repoErr) {
			t.Fatalf("expected user repo error: %v", err)
		}
	})

	t.Run("successful stream response", func(t *testing.T) {
		h := build(stubTweetRepo{}, stubReplyUserRepo{}, stubModerationNotifier{}, stubStreamer{
			nodeInfo: warpnet.NodeInfo{OwnerId: owner},
			genericStreamFn: func(nodeId string, path stream.WarpRoute, data any) ([]byte, error) {
				return []byte("{}"), nil
			},
		})
		resp, err := h(marshal(t, makeEvent()), nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if resp.(domain.Tweet).Text != "a reply" {
			t.Fatalf("unexpected response: %v", resp)
		}
	})

	t.Run("stream node offline", func(t *testing.T) {
		h := build(stubTweetRepo{}, stubReplyUserRepo{}, stubModerationNotifier{}, stubStreamer{
			nodeInfo: warpnet.NodeInfo{OwnerId: owner},
			genericStreamFn: func(nodeId string, path stream.WarpRoute, data any) ([]byte, error) {
				return nil, warpnet.ErrNodeIsOffline
			},
		})
		resp, err := h(marshal(t, makeEvent()), nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if resp.(domain.Tweet).Id == "" {
			t.Fatal("expected reply in response")
		}
	})

	t.Run("stream error", func(t *testing.T) {
		streamErr := errors.New("broken")
		h := build(stubTweetRepo{}, stubReplyUserRepo{}, stubModerationNotifier{}, stubStreamer{
			nodeInfo: warpnet.NodeInfo{OwnerId: owner},
			genericStreamFn: func(nodeId string, path stream.WarpRoute, data any) ([]byte, error) {
				return nil, streamErr
			},
		})
		_, err := h(marshal(t, makeEvent()), nil)
		if err != nil {
			t.Fatalf("a failed forward must not fail the local change: %v", err)
		}
	})

	t.Run("remote response with error payload", func(t *testing.T) {
		respErr, _ := json.Marshal(event.ResponseError{Code: 500, Message: "oops"})
		h := build(stubTweetRepo{}, stubReplyUserRepo{}, stubModerationNotifier{}, stubStreamer{
			nodeInfo: warpnet.NodeInfo{OwnerId: owner},
			genericStreamFn: func(nodeId string, path stream.WarpRoute, data any) ([]byte, error) {
				return respErr, nil
			},
		})
		resp, err := h(marshal(t, makeEvent()), nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if resp.(domain.Tweet).Id == "" {
			t.Fatal("expected reply")
		}
	})

	t.Run("strips retweet prefix from rootId and parentId", func(t *testing.T) {
		var capturedRootId string
		h := build(stubTweetRepo{addReplyFn: func(reply domain.Tweet) (domain.Tweet, error) {
			capturedRootId = reply.RootId
			reply.Id = "reply-1"
			return reply, nil
		}}, stubReplyUserRepo{getFn: func(userId string) (domain.User, error) {
			return domain.User{}, database.ErrUserNotFound
		}}, stubModerationNotifier{}, stubStreamer{nodeInfo: warpnet.NodeInfo{OwnerId: owner}})
		ev := makeEvent()
		ev.RootId = domain.RetweetPrefix + rootId
		rtParent := domain.RetweetPrefix + parentId
		ev.ParentId = &rtParent
		_, err := h(marshal(t, ev), nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if capturedRootId != rootId {
			t.Fatalf("expected stripped rootId %q, got %q", rootId, capturedRootId)
		}
	})
}

// Fetching a thread's replies goes through StreamGetTweetsHandler: a RootId
// in the request selects the thread branch, which returns the replies as a
// flat TweetsResponse (replies are tweets).
func TestStreamGetRepliesHandler(t *testing.T) {
	rootId := "root-1"
	parentId := "parent-1"

	t.Run("invalid payload", func(t *testing.T) {
		h := StreamGetTweetsHandler(stubTweetRepo{}, stubTweetUserRepo{}, stubStreamer{}, &stubImageHashes{}, stubAuth{})
		_, err := h([]byte("{"), nil)
		if err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("only root id falls back to it as the parent partition", func(t *testing.T) {
		// A request that names only the root tweet (no explicit parent_id)
		// must scan that tweet's partition — its direct replies.
		var seenParent string
		h := StreamGetTweetsHandler(
			stubTweetRepo{repliesFn: func(parentID string, _ *uint64, _ *string) ([]domain.Tweet, string, error) {
				seenParent = parentID
				return nil, "", nil
			}},
			stubTweetUserRepo{}, stubStreamer{}, &stubImageHashes{},
			stubAuth{},
		)
		_, err := h(marshal(t, event.GetAllTweetsEvent{RootId: rootId}), nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if seenParent != rootId {
			t.Fatalf("expected parent partition %q from root fallback, got %q", rootId, seenParent)
		}
	})

	t.Run("serves replies from local repo", func(t *testing.T) {
		replies := []domain.Tweet{{Id: "r1", Text: "reply"}}
		h := StreamGetTweetsHandler(stubTweetRepo{repliesFn: func(parentID string, limit *uint64, cursor *string) ([]domain.Tweet, string, error) {
			return replies, "end", nil
		}}, stubTweetUserRepo{}, stubStreamer{}, &stubImageHashes{}, stubAuth{})
		resp, err := h(marshal(t, event.GetAllTweetsEvent{RootId: rootId, ParentId: parentId}), nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		r := resp.(event.TweetsResponse)
		if len(r.Tweets) != 1 {
			t.Fatalf("expected 1 reply, got %d", len(r.Tweets))
		}
		if r.Cursor != "end" {
			t.Fatalf("expected cursor 'end', got %q", r.Cursor)
		}
	})

	t.Run("propagates repo error", func(t *testing.T) {
		boom := errors.New("db down")
		h := StreamGetTweetsHandler(stubTweetRepo{repliesFn: func(string, *uint64, *string) ([]domain.Tweet, string, error) {
			return nil, "", boom
		}}, stubTweetUserRepo{}, stubStreamer{}, &stubImageHashes{}, stubAuth{})
		_, err := h(marshal(t, event.GetAllTweetsEvent{RootId: rootId, ParentId: parentId}), nil)
		if !errors.Is(err, boom) {
			t.Fatalf("expected db error, got %v", err)
		}
	})

	remoteAuthor := stubTweetUserRepo{getFn: func(userId string) (domain.User, error) {
		return domain.User{Id: userId, NodeId: "remote-node"}, nil
	}}
	answering := func(resp event.TweetsResponse) stubStreamer {
		return stubStreamer{genericStreamFn: func(nodeId string, _ stream.WarpRoute, _ any) ([]byte, error) {
			if nodeId != "remote-node" {
				t.Errorf("expected forward to remote-node, got %q", nodeId)
			}
			return marshal(t, resp), nil
		}}
	}
	ids := func(tweets []domain.Tweet) []string {
		out := make([]string, 0, len(tweets))
		for _, tw := range tweets {
			out = append(out, tw.Id)
		}
		return out
	}
	parent := rootId

	t.Run("waits for the root author's home node when nothing is cached", func(t *testing.T) {
		cache := &threadCache{}
		h := StreamGetTweetsHandler(cache.repo(), remoteAuthor,
			answering(event.TweetsResponse{Cursor: "end", Tweets: []domain.Tweet{{Id: "m1", ParentId: &parent}}}), &stubImageHashes{}, stubAuth{})
		resp, err := h(marshal(t, event.GetAllTweetsEvent{RootId: rootId, RootUserId: "author-1"}), nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if got := ids(resp.(event.TweetsResponse).Tweets); len(got) != 1 || got[0] != "m1" {
			t.Fatalf("expected the home node's reply m1, got %v", got)
		}
		if got := cache.ids(); len(got) != 1 || got[0] != "m1" {
			t.Fatalf("expected m1 cached, got %v", got)
		}
	})

	t.Run("waits for the home node while the network counts more replies than the cache", func(t *testing.T) {
		// One own reply cached must not shadow the rest of the thread.
		cache := &threadCache{replies: []domain.Tweet{{Id: "01LOCAL", ParentId: &parent}}, network: 3}
		forwarded := event.TweetsResponse{Cursor: "end", Tweets: []domain.Tweet{
			{Id: "01LOCAL", ParentId: &parent}, {Id: "r2", ParentId: &parent}, {Id: "r3", ParentId: &parent},
		}}
		h := StreamGetTweetsHandler(cache.repo(), remoteAuthor, answering(forwarded), &stubImageHashes{}, stubAuth{})
		resp, err := h(marshal(t, event.GetAllTweetsEvent{RootId: rootId, RootUserId: "author-1"}), nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if got := resp.(event.TweetsResponse).Tweets; len(got) != 3 {
			t.Fatalf("expected the home node's thread, got %v", ids(got))
		}
	})

	t.Run("serves the cache without waiting for the home node", func(t *testing.T) {
		cache := &threadCache{replies: []domain.Tweet{{Id: "r1", ParentId: &parent}}, network: 1}
		release := make(chan struct{})
		defer close(release)
		streamer := stubStreamer{genericStreamFn: func(string, stream.WarpRoute, any) ([]byte, error) {
			<-release
			return nil, warpnet.ErrNodeIsOffline
		}}
		h := StreamGetTweetsHandler(cache.repo(), remoteAuthor, streamer, &stubImageHashes{}, stubAuth{})
		resp, err := h(marshal(t, event.GetAllTweetsEvent{RootId: rootId, RootUserId: "author-1"}), nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if got := ids(resp.(event.TweetsResponse).Tweets); len(got) != 1 || got[0] != "r1" {
			t.Fatalf("expected the cached reply r1, got %v", got)
		}
	})

	t.Run("falls back to the local index when the home node is unreachable", func(t *testing.T) {
		local := []domain.Tweet{{Id: "01LOCAL"}}
		userRepo := stubTweetUserRepo{getFn: func(userId string) (domain.User, error) {
			return domain.User{Id: userId, NodeId: "remote-node"}, nil
		}}
		streamer := stubStreamer{genericStreamFn: func(nodeId string, _ stream.WarpRoute, _ any) ([]byte, error) {
			return nil, warpnet.ErrNodeIsOffline
		}}
		h := StreamGetTweetsHandler(stubTweetRepo{repliesFn: func(string, *uint64, *string) ([]domain.Tweet, string, error) {
			return local, "", nil
		}}, userRepo, streamer, &stubImageHashes{}, stubAuth{})
		resp, err := h(marshal(t, event.GetAllTweetsEvent{RootId: rootId, RootUserId: "author-1"}), nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		r := resp.(event.TweetsResponse)
		if len(r.Tweets) != 1 || r.Tweets[0].Id != "01LOCAL" {
			t.Fatalf("expected the local fallback, got %+v", r.Tweets)
		}
	})
}

func TestStreamNewReplyHandler_Public(t *testing.T) {
	const (
		owner      = "owner-1"
		nodeID     = warpnet.WarpPeerID("my-node")
		parentUser = "parent-user"
		parentId   = "parent-1"
	)

	makeReply := func() event.NewTweetEvent {
		pu := parentUser
		pid := parentId
		return event.NewTweetEvent{
			CreatedAt:    time.Now(),
			Id:           "reply-1",
			ParentId:     &pid,
			ParentUserId: &pu,
			RootId:       parentId,
			Text:         "a reply from elsewhere",
			UserId:       "stranger",
			Username:     "stranger",
		}
	}

	build := func(userRepo stubReplyUserRepo, notifier stubModerationNotifier) warpnet.WarpHandlerFunc {
		return StreamNewReplyHandler(
			stubTweetRepo{},
			userRepo,
			notifier,
			stubStreamer{nodeInfo: warpnet.NodeInfo{OwnerId: owner, ID: nodeID}},
			stubPeersRatings{}, &voice.Voices{},
		)
	}

	localParent := stubReplyUserRepo{getFn: func(userId string) (domain.User, error) {
		return domain.User{Id: userId, NodeId: nodeID.String()}, nil
	}}

	_, conn := stream.NewLoopbackStream(nodeID, nodeID, "/test/route/0.0.0")

	t.Run("stores a reply whose parent lives here", func(t *testing.T) {
		h := build(localParent, stubModerationNotifier{})
		resp, err := h(marshal(t, makeReply()), conn)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if resp.(domain.Tweet).Text != "a reply from elsewhere" {
			t.Fatalf("unexpected response: %v", resp)
		}
	})

	t.Run("notifies when the parent tweet is the owner's", func(t *testing.T) {
		notified := false
		pu := owner
		h := build(localParent, stubModerationNotifier{addFn: func(not domain.Notification) error {
			notified = true
			if not.RecepientId != owner {
				t.Fatalf("expected notification for the owner, got %v", not.RecepientId)
			}
			return nil
		}})
		ev := makeReply()
		ev.ParentUserId = &pu
		if _, err := h(marshal(t, ev), conn); err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if !notified {
			t.Error("expected the owner to be notified")
		}
	})

	t.Run("rejects a priced reply", func(t *testing.T) {
		h := build(localParent, stubModerationNotifier{})
		ev := makeReply()
		ev.Price = &domain.Price{Amount: "1", Units: big.NewInt(1000000)}
		if _, err := h(marshal(t, ev), conn); err == nil || !strings.Contains(err.Error(), "a reply cannot be sponsored") {
			t.Fatalf("expected a sponsored reply to be refused, got %v", err)
		}
	})

	t.Run("rejects a tweet with no parent", func(t *testing.T) {
		h := build(localParent, stubModerationNotifier{})
		ev := makeReply()
		ev.ParentId = nil
		ev.ParentUserId = nil
		if _, err := h(marshal(t, ev), conn); !errors.Is(err, ErrNotAReply) {
			t.Fatalf("expected ErrNotAReply, got %v", err)
		}
	})

	t.Run("rejects a thread that lives on another node", func(t *testing.T) {
		h := build(stubReplyUserRepo{getFn: func(userId string) (domain.User, error) {
			if userId == "stranger" {
				return domain.User{Id: userId, NodeId: nodeID.String()}, nil
			}
			return domain.User{Id: userId, NodeId: "someone-else"}, nil
		}}, stubModerationNotifier{})
		if _, err := h(marshal(t, makeReply()), conn); !errors.Is(err, ErrForeignThread) {
			t.Fatalf("expected ErrForeignThread, got %v", err)
		}
	})

	t.Run("rejects an unknown parent author", func(t *testing.T) {
		h := build(stubReplyUserRepo{getFn: func(userId string) (domain.User, error) {
			if userId == "stranger" {
				return domain.User{Id: userId, NodeId: nodeID.String()}, nil
			}
			return domain.User{}, database.ErrUserNotFound
		}}, stubModerationNotifier{})
		if _, err := h(marshal(t, makeReply()), conn); !errors.Is(err, ErrForeignThread) {
			t.Fatalf("expected ErrForeignThread, got %v", err)
		}
	})

	t.Run("rejects a reply delivered by a foreign node", func(t *testing.T) {
		_, attacker := stream.NewLoopbackStream("attacker-node", "attacker-node", "/test/route/0.0.0")
		h := build(localParent, stubModerationNotifier{})
		if _, err := h(marshal(t, makeReply()), attacker); !errors.Is(err, warpnet.ErrForeignAuthor) {
			t.Fatalf("expected ErrForeignAuthor, got %v", err)
		}
	})

	t.Run("applies the compose limits", func(t *testing.T) {
		h := build(localParent, stubModerationNotifier{})
		ev := makeReply()
		ev.Text = strings.Repeat("a", tweetByteLimit+1)
		if _, err := h(marshal(t, ev), conn); err == nil {
			t.Fatal("expected an oversized reply to be rejected")
		}
	})

	t.Run("stores a floored peer's reply without media", func(t *testing.T) {
		var stored domain.Tweet
		h := StreamNewReplyHandler(
			stubTweetRepo{addReplyFn: func(reply domain.Tweet) (domain.Tweet, error) {
				stored = reply
				return reply, nil
			}},
			localParent,
			stubModerationNotifier{},
			stubStreamer{nodeInfo: warpnet.NodeInfo{OwnerId: owner, ID: nodeID}},
			stubPeersRatings{floored: nodeID}, &voice.Voices{},
		)
		video := "video-1"
		ev := makeReply()
		ev.ImageKeys = []string{"image-1"}
		ev.VideoKey = &video
		if _, err := h(marshal(t, ev), conn); err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if stored.Text != "a reply from elsewhere" || len(stored.ImageKeys) != 0 || stored.VideoKey != nil {
			t.Fatalf("expected the text without media, got %+v", stored)
		}
	})

	t.Run("tells a floored peer why a reply of voices alone is refused", func(t *testing.T) {
		h := StreamNewReplyHandler(
			stubTweetRepo{},
			localParent,
			stubModerationNotifier{},
			stubStreamer{nodeInfo: warpnet.NodeInfo{OwnerId: owner, ID: nodeID}},
			stubPeersRatings{floored: nodeID}, &voice.Voices{},
		)
		ev := makeReply()
		ev.Text = ""
		ev.Voices = []domain.Voice{newAttachedVoice(ev.UserId)}
		_, err := h(marshal(t, ev), conn)
		if err == nil || !strings.Contains(err.Error(), "low rating") {
			t.Fatalf("expected the rating as the reason, got %v", err)
		}
	})

	t.Run("keeps the media of a peer above the floor", func(t *testing.T) {
		var stored domain.Tweet
		h := StreamNewReplyHandler(
			stubTweetRepo{addReplyFn: func(reply domain.Tweet) (domain.Tweet, error) {
				stored = reply
				return reply, nil
			}},
			localParent,
			stubModerationNotifier{},
			stubStreamer{nodeInfo: warpnet.NodeInfo{OwnerId: owner, ID: nodeID}},
			stubPeersRatings{floored: "another-node"}, &voice.Voices{},
		)
		video := "video-1"
		ev := makeReply()
		ev.ImageKeys = []string{"image-1"}
		ev.VideoKey = &video
		if _, err := h(marshal(t, ev), conn); err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if len(stored.ImageKeys) != 1 || stored.VideoKey == nil || *stored.VideoKey != video {
			t.Fatalf("expected the media to be kept, got %+v", stored)
		}
	})
}

func TestHandleNewReply_ForwardRoute(t *testing.T) {
	owner := "owner-1"
	pu := "parent-user"
	parentId := "parent-1"

	ev := event.NewTweetEvent{
		CreatedAt:    time.Now(),
		Id:           "reply-1",
		ParentId:     &parentId,
		ParentUserId: &pu,
		RootId:       parentId,
		Text:         "a reply",
		UserId:       owner,
		Username:     "testuser",
	}

	build := func(streamer stubStreamer) warpnet.WarpHandlerFunc {
		return StreamNewTweetHandler(
			stubTweetBroadcaster{},
			stubAuth{owner: domain.Owner{UserId: owner}},
			stubTweetRepo{},
			stubTimelineRepo{},
			stubFollowChecker{},
			stubReplyUserRepo{},
			stubModerationNotifier{},
			streamer, nil, &voice.Voices{})
	}

	t.Run("uses the public reply route", func(t *testing.T) {
		used := make(chan stream.WarpRoute, 2)
		h := build(stubStreamer{
			nodeInfo: warpnet.NodeInfo{OwnerId: owner},
			genericStreamFn: func(nodeId string, path stream.WarpRoute, data any) ([]byte, error) {
				used <- path
				return []byte("{}"), nil
			},
		})
		if _, err := h(marshal(t, ev), nil); err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		select {
		case path := <-used:
			if path != event.PUBLIC_POST_REPLY {
				t.Fatalf("expected %s, got %s", event.PUBLIC_POST_REPLY, path)
			}
		case <-time.After(time.Second):
			t.Fatalf("expected a %s call", event.PUBLIC_POST_REPLY)
		}
	})

}
