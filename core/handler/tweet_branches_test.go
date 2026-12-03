//nolint:all
package handler

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"math/big"
	"testing"
	"time"

	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	local_store "github.com/Warp-net/warpnet/database/local-store"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/stretchr/testify/require"
)

// nodeIdentity mints a real libp2p peer id plus a loopback stream whose remote
// peer is that id, so handlers guarded by VerifyAuthorship accept the caller.
func nodeIdentity(t *testing.T) (warpnet.WarpPeerID, warpnet.WarpStream) {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	id, err := warpnet.IDFromPublicKey(pub)
	require.NoError(t, err)
	_, server := stream.NewLoopbackStream(id, id, "/test/route/0.0.0")
	return id, server
}

func TestStreamPinUnpinTweetHandler(t *testing.T) {
	nodeId, s := nodeIdentity(t)
	const userId, tweetId = "user-1", "tweet-1"

	authorRepo := stubTweetUserRepo{getFn: func(id string) (domain.User, error) {
		return domain.User{Id: id, NodeId: nodeId.String()}, nil
	}}

	t.Run("pins", func(t *testing.T) {
		out, err := StreamPinTweetHandler(stubTweetRepo{}, authorRepo)(
			marshal(t, event.PinTweetEvent{UserId: userId, TweetId: tweetId}), s)
		require.NoError(t, err)
		require.True(t, out.(domain.Tweet).Pinned)
	})

	t.Run("unpins", func(t *testing.T) {
		out, err := StreamUnpinTweetHandler(stubTweetRepo{}, authorRepo)(
			marshal(t, event.PinTweetEvent{UserId: userId, TweetId: tweetId}), s)
		require.NoError(t, err)
		require.False(t, out.(domain.Tweet).Pinned)
	})

	t.Run("invalid payload", func(t *testing.T) {
		_, err := StreamPinTweetHandler(stubTweetRepo{}, authorRepo)([]byte("{"), s)
		require.Error(t, err)
	})

	t.Run("empty ids", func(t *testing.T) {
		_, err := StreamPinTweetHandler(stubTweetRepo{}, authorRepo)(
			marshal(t, event.PinTweetEvent{TweetId: tweetId}), s)
		require.Error(t, err)

		_, err = StreamUnpinTweetHandler(stubTweetRepo{}, authorRepo)(
			marshal(t, event.PinTweetEvent{UserId: userId}), s)
		require.Error(t, err)
	})

	t.Run("foreign author is rejected", func(t *testing.T) {
		foreign := stubTweetUserRepo{getFn: func(id string) (domain.User, error) {
			return domain.User{Id: id, NodeId: "somebody-else"}, nil
		}}
		_, err := StreamPinTweetHandler(stubTweetRepo{}, foreign)(
			marshal(t, event.PinTweetEvent{UserId: userId, TweetId: tweetId}), s)
		require.ErrorIs(t, err, warpnet.ErrForeignAuthor)
	})

	t.Run("missing tweet", func(t *testing.T) {
		repoErr := errors.New("gone")
		_, err := StreamPinTweetHandler(stubTweetRepo{getFn: func(_, _ string) (domain.Tweet, error) {
			return domain.Tweet{}, repoErr
		}}, authorRepo)(marshal(t, event.PinTweetEvent{UserId: userId, TweetId: tweetId}), s)
		require.ErrorIs(t, err, repoErr)
	})

	t.Run("someone else's tweet", func(t *testing.T) {
		_, err := StreamPinTweetHandler(stubTweetRepo{getFn: func(_, id string) (domain.Tweet, error) {
			return domain.Tweet{Id: id, UserId: "another-user"}, nil
		}}, authorRepo)(marshal(t, event.PinTweetEvent{UserId: userId, TweetId: tweetId}), s)
		require.Error(t, err)
	})
}

func TestStreamEditTweetHandlerBranches(t *testing.T) {
	const userId, tweetId = "user-1", "tweet-1"

	t.Run("no-op edit skips the revision", func(t *testing.T) {
		repo := stubTweetRepo{getFn: func(u, id string) (domain.Tweet, error) {
			return domain.Tweet{Id: id, UserId: u, Text: "same"}, nil
		}}
		out, err := StreamEditTweetHandler(repo, stubTimelineRepo{}, nil, nil)(
			marshal(t, event.EditTweetEvent{UserId: userId, TweetId: tweetId, Text: "same"}), nil)
		require.NoError(t, err)
		require.Equal(t, "same", domain.Tweet(out.(event.EditTweetResponse)).Text)
	})

	t.Run("a failing recheck does not fail the edit", func(t *testing.T) {
		gets := 0
		repo := stubTweetRepo{getFn: func(u, id string) (domain.Tweet, error) {
			gets++
			if gets > 2 {
				return domain.Tweet{}, errors.New("down")
			}
			return domain.Tweet{Id: id, UserId: u, Text: "old"}, nil
		}}
		var removed bool
		timeline := stubTimelineRepo{deleteFn: func(_, _ string) error {
			removed = true
			return nil
		}}
		_, err := StreamEditTweetHandler(repo, timeline, nil, nil)(
			marshal(t, event.EditTweetEvent{UserId: userId, TweetId: tweetId, Text: "new"}), nil)
		require.NoError(t, err)
		require.False(t, removed, "only a tweet known to be gone leaves the timeline")
	})

	t.Run("only the author may edit", func(t *testing.T) {
		repo := stubTweetRepo{getFn: func(_, id string) (domain.Tweet, error) {
			return domain.Tweet{Id: id, UserId: "another-user", Text: "old"}, nil
		}}
		_, err := StreamEditTweetHandler(repo, stubTimelineRepo{}, nil, nil)(
			marshal(t, event.EditTweetEvent{UserId: userId, TweetId: tweetId, Text: "new"}), nil)
		require.Error(t, err)
	})

	t.Run("missing tweet", func(t *testing.T) {
		repoErr := errors.New("gone")
		repo := stubTweetRepo{getFn: func(_, _ string) (domain.Tweet, error) {
			return domain.Tweet{}, repoErr
		}}
		_, err := StreamEditTweetHandler(repo, stubTimelineRepo{}, nil, nil)(
			marshal(t, event.EditTweetEvent{UserId: userId, TweetId: tweetId, Text: "new"}), nil)
		require.ErrorIs(t, err, repoErr)
	})

	t.Run("timeline refresh failure is tolerated", func(t *testing.T) {
		repo := stubTweetRepo{getFn: func(u, id string) (domain.Tweet, error) {
			return domain.Tweet{Id: id, UserId: u, Text: "old"}, nil
		}}
		timeline := stubTimelineRepo{addFn: func(_ string, _ domain.Tweet) error {
			return errors.New("timeline down")
		}}
		_, err := StreamEditTweetHandler(repo, timeline, nil, nil)(
			marshal(t, event.EditTweetEvent{UserId: userId, TweetId: tweetId, Text: "new"}), nil)
		require.NoError(t, err)
	})

	t.Run("a reply is edited in its thread under the parent", func(t *testing.T) {
		var looked []string
		var updatedUnder string
		repo := &mockTweetsStorer{
			GetFunc: func(ns, id string) (domain.Tweet, error) {
				looked = append(looked, ns)
				if ns != "parent-1" {
					return domain.Tweet{}, errNotFound
				}
				return domain.Tweet{Id: id, UserId: userId, Text: "old"}, nil
			},
			UpdateFunc: func(domain.Tweet) error {
				t.Fatal("a reply is not among its author's tweets")
				return nil
			},
			UpdateReplyFunc: func(parent string, tw domain.Tweet) error {
				updatedUnder = parent
				require.Equal(t, "new", tw.Text)
				return nil
			},
		}
		timeline := stubTimelineRepo{addFn: func(string, domain.Tweet) error {
			t.Fatal("a reply is not in the timeline")
			return nil
		}}
		_, err := StreamEditTweetHandler(repo, timeline, nil, nil)(marshal(t, event.EditTweetEvent{
			UserId: userId, TweetId: tweetId, ParentId: "parent-1", RootId: "root-1", Text: "new",
		}), nil)
		require.NoError(t, err)
		require.Equal(t, "parent-1", updatedUnder)
		require.Equal(t, []string{"parent-1", "parent-1"}, looked)
	})

	t.Run("nil timeline repo", func(t *testing.T) {
		repo := stubTweetRepo{getFn: func(u, id string) (domain.Tweet, error) {
			return domain.Tweet{Id: id, UserId: u, Text: "old"}, nil
		}}
		_, err := StreamEditTweetHandler(repo, nil, nil, nil)(
			marshal(t, event.EditTweetEvent{UserId: userId, TweetId: tweetId, Text: "new"}), nil)
		require.NoError(t, err)
	})

	t.Run("cancels retweets of the edited tweet", func(t *testing.T) {
		var cancelled []string
		repo := stubTweetRepo{
			getFn: func(u, id string) (domain.Tweet, error) {
				return domain.Tweet{Id: id, UserId: u, Text: "old"}, nil
			},
			unRetweetFn: func(by, id string) error {
				cancelled = append(cancelled, by)
				return nil
			},
			retweetersFn: func(_ string, _ *uint64, _ *string) ([]string, string, error) {
				return []string{"rt-1", "rt-2"}, "", nil
			},
		}
		_, err := StreamEditTweetHandler(repo, stubTimelineRepo{}, nil, nil)(
			marshal(t, event.EditTweetEvent{UserId: userId, TweetId: tweetId, Text: "new"}), nil)
		require.NoError(t, err)
		require.Equal(t, []string{"rt-1", "rt-2"}, cancelled)
	})

	t.Run("retweeter listing failure is tolerated", func(t *testing.T) {
		repo := stubTweetRepo{
			getFn: func(u, id string) (domain.Tweet, error) {
				return domain.Tweet{Id: id, UserId: u, Text: "old"}, nil
			},
			retweetersFn: func(_ string, _ *uint64, _ *string) ([]string, string, error) {
				return nil, "", errors.New("index down")
			},
		}
		_, err := StreamEditTweetHandler(repo, stubTimelineRepo{}, nil, nil)(
			marshal(t, event.EditTweetEvent{UserId: userId, TweetId: tweetId, Text: "new"}), nil)
		require.NoError(t, err)
	})

	t.Run("unretweet failure is tolerated", func(t *testing.T) {
		repo := stubTweetRepo{
			getFn: func(u, id string) (domain.Tweet, error) {
				return domain.Tweet{Id: id, UserId: u, Text: "old"}, nil
			},
			unRetweetFn: func(_, _ string) error { return errors.New("stuck") },
			retweetersFn: func(_ string, _ *uint64, _ *string) ([]string, string, error) {
				return []string{"rt-1"}, "", nil
			},
		}
		_, err := StreamEditTweetHandler(repo, stubTimelineRepo{}, nil, nil)(
			marshal(t, event.EditTweetEvent{UserId: userId, TweetId: tweetId, Text: "new"}), nil)
		require.NoError(t, err)
	})
}

func TestOwnReaction(t *testing.T) {
	t.Run("no owner", func(t *testing.T) {
		require.Empty(t, ownReaction(stubTweetReactionRepo{}, "tweet-1", ""))
	})

	t.Run("lookup failure is empty", func(t *testing.T) {
		repo := stubTweetReactionRepo{reactionFn: func(_, _ string) (string, error) {
			return "", errors.New("down")
		}}
		require.Empty(t, ownReaction(repo, "tweet-1", "owner-1"))
	})

	t.Run("returns the emoji", func(t *testing.T) {
		repo := stubTweetReactionRepo{reactionFn: func(_, _ string) (string, error) {
			return "👍", nil
		}}
		require.Equal(t, "👍", ownReaction(repo, "tweet-1", "owner-1"))
	})
}

func TestRefreshThreadReplies(t *testing.T) {
	nodeId, _ := nodeIdentity(t)
	selfInfo := warpnet.NodeInfo{ID: nodeId, OwnerId: "owner-1"}
	parent := "parent-1"
	remoteAuthor := stubTweetUserRepo{getFn: func(id string) (domain.User, error) {
		return domain.User{Id: id, NodeId: "other-node"}, nil
	}}
	answering := func(resp any) stubStreamer {
		return stubStreamer{nodeInfo: selfInfo, genericStreamFn: func(string, stream.WarpRoute, any) ([]byte, error) {
			return json.Marshal(resp)
		}}
	}
	recording := func(added, deleted *[]string) stubTweetRepo {
		return stubTweetRepo{
			addReplyFn: func(r domain.Tweet) (domain.Tweet, error) {
				*added = append(*added, r.Id)
				return r, nil
			},
			deleteReplyFn: func(_, id string) (domain.Tweet, error) {
				*deleted = append(*deleted, id)
				return domain.Tweet{}, nil
			},
			isBlocklistedFn: func(id string) bool { return id == "banned" },
		}
	}
	at := func(sec int) time.Time { return time.Unix(int64(1_700_000_000+sec), 0) }

	noStream := stubStreamer{nodeInfo: selfInfo, genericStreamFn: func(string, stream.WarpRoute, any) ([]byte, error) {
		t.Fatal("must not reach the network")
		return nil, nil
	}}
	t.Run("no root user stays local", func(t *testing.T) {
		refreshThreadReplies(stubTweetRepo{}, remoteAuthor, noStream, event.GetAllTweetsEvent{}, parent, nil)
	})
	t.Run("unknown author stays local", func(t *testing.T) {
		users := stubTweetUserRepo{getFn: func(string) (domain.User, error) {
			return domain.User{}, database.ErrUserNotFound
		}}
		refreshThreadReplies(stubTweetRepo{}, users, noStream, event.GetAllTweetsEvent{RootUserId: "u"}, parent, nil)
	})
	t.Run("author on this node stays local", func(t *testing.T) {
		users := stubTweetUserRepo{getFn: func(id string) (domain.User, error) {
			return domain.User{Id: id, NodeId: nodeId.String()}, nil
		}}
		refreshThreadReplies(stubTweetRepo{}, users, noStream, event.GetAllTweetsEvent{RootUserId: "u"}, parent, nil)
	})

	cached := []domain.Tweet{{Id: "c1", UserId: "someone"}}
	for name, streamer := range map[string]stubStreamer{
		"stream failure": {nodeInfo: selfInfo, genericStreamFn: func(string, stream.WarpRoute, any) ([]byte, error) {
			return nil, errors.New("boom")
		}},
		"offline": {nodeInfo: selfInfo, genericStreamFn: func(string, stream.WarpRoute, any) ([]byte, error) {
			return nil, warpnet.ErrNodeIsOffline
		}},
		"garbage response": {nodeInfo: selfInfo, genericStreamFn: func(string, stream.WarpRoute, any) ([]byte, error) {
			return []byte("{"), nil
		}},
		"error response": answering(event.ResponseError{Code: 500, Message: "boom"}),
	} {
		t.Run(name+" leaves the cache as is", func(t *testing.T) {
			var added, deleted []string
			refreshThreadReplies(recording(&added, &deleted), remoteAuthor, streamer, event.GetAllTweetsEvent{RootUserId: "u"}, parent, cached)
			require.Empty(t, added)
			require.Empty(t, deleted)
		})
	}

	t.Run("caches replies, skipping blocklisted and parentless", func(t *testing.T) {
		var added, deleted []string
		resp := event.TweetsResponse{Cursor: "end", Tweets: []domain.Tweet{
			{Id: "r1", ParentId: &parent}, {Id: "banned", ParentId: &parent}, {Id: "orphan"},
		}}
		refreshThreadReplies(recording(&added, &deleted), remoteAuthor, answering(resp), event.GetAllTweetsEvent{RootUserId: "u"}, parent, nil)
		require.Equal(t, []string{"r1"}, added)
	})

	t.Run("whole thread drops the replies it no longer serves, keeps own", func(t *testing.T) {
		var added, deleted []string
		cached := []domain.Tweet{{Id: "kept", UserId: "a"}, {Id: "gone", UserId: "b"}, {Id: "mine", UserId: "owner-1"}}
		resp := event.TweetsResponse{Cursor: "end", Tweets: []domain.Tweet{{Id: "kept", ParentId: &parent}}}
		refreshThreadReplies(recording(&added, &deleted), remoteAuthor, answering(resp), event.GetAllTweetsEvent{RootUserId: "u"}, parent, cached)
		require.Equal(t, []string{"gone"}, deleted)
	})

	t.Run("an empty whole thread drops every foreign reply", func(t *testing.T) {
		var added, deleted []string
		refreshThreadReplies(recording(&added, &deleted), remoteAuthor, answering(event.TweetsResponse{Cursor: "end"}),
			event.GetAllTweetsEvent{RootUserId: "u"}, parent, []domain.Tweet{{Id: "gone", UserId: "b"}})
		require.Equal(t, []string{"gone"}, deleted)
	})

	t.Run("an empty middle page drops nothing", func(t *testing.T) {
		var added, deleted []string
		cursor := "k"
		refreshThreadReplies(recording(&added, &deleted), remoteAuthor, answering(event.TweetsResponse{Cursor: "end"}),
			event.GetAllTweetsEvent{RootUserId: "u", Cursor: &cursor}, parent, []domain.Tweet{{Id: "gone", UserId: "b"}})
		require.Empty(t, deleted)
	})

	t.Run("a page drops only the replies within its span", func(t *testing.T) {
		var added, deleted []string
		cursor := "k"
		resp := event.TweetsResponse{Cursor: "next", Tweets: []domain.Tweet{
			{Id: "r1", ParentId: &parent, CreatedAt: at(30)}, {Id: "r2", ParentId: &parent, CreatedAt: at(10)},
		}}
		cached := []domain.Tweet{
			{Id: "newer", UserId: "b", CreatedAt: at(40)},
			{Id: "inside", UserId: "b", CreatedAt: at(20)},
			{Id: "older", UserId: "b", CreatedAt: at(5)},
		}
		refreshThreadReplies(recording(&added, &deleted), remoteAuthor, answering(resp),
			event.GetAllTweetsEvent{RootUserId: "u", Cursor: &cursor}, parent, cached)
		require.Equal(t, []string{"inside"}, deleted)
	})
}

func TestTweetsRefreshBackground(t *testing.T) {
	nodeId, _ := nodeIdentity(t)
	selfInfo := warpnet.NodeInfo{ID: nodeId, OwnerId: "owner-1"}
	ev := event.GetAllTweetsEvent{UserId: "other-user"}

	t.Run("unknown user is skipped", func(t *testing.T) {
		repo := stubTweetUserRepo{getFn: func(string) (domain.User, error) {
			return domain.User{}, database.ErrUserNotFound
		}}
		tweetsRefreshBackground(stubTweetRepo{}, repo, ev, stubStreamer{nodeInfo: selfInfo}, &stubImageHashes{})
	})

	t.Run("lookup failure is skipped", func(t *testing.T) {
		repo := stubTweetUserRepo{getFn: func(string) (domain.User, error) {
			return domain.User{}, errors.New("down")
		}}
		tweetsRefreshBackground(stubTweetRepo{}, repo, ev, stubStreamer{nodeInfo: selfInfo}, &stubImageHashes{})
	})

	t.Run("own node is skipped", func(t *testing.T) {
		repo := stubTweetUserRepo{getFn: func(id string) (domain.User, error) {
			return domain.User{Id: id, NodeId: nodeId.String()}, nil
		}}
		tweetsRefreshBackground(stubTweetRepo{}, repo, ev, stubStreamer{nodeInfo: selfInfo}, &stubImageHashes{})
	})

	otherNodeRepo := stubTweetUserRepo{getFn: func(id string) (domain.User, error) {
		return domain.User{Id: id, NodeId: "other-node"}, nil
	}}

	t.Run("stream failure is skipped", func(t *testing.T) {
		streamer := stubStreamer{nodeInfo: selfInfo, genericStreamFn: func(string, stream.WarpRoute, any) ([]byte, error) {
			return nil, errors.New("offline")
		}}
		tweetsRefreshBackground(stubTweetRepo{}, otherNodeRepo, ev, streamer, &stubImageHashes{})
	})

	t.Run("error response is skipped", func(t *testing.T) {
		streamer := stubStreamer{nodeInfo: selfInfo, genericStreamFn: func(string, stream.WarpRoute, any) ([]byte, error) {
			return json.Marshal(event.ResponseError{Message: "boom"})
		}}
		tweetsRefreshBackground(stubTweetRepo{}, otherNodeRepo, ev, streamer, &stubImageHashes{})
	})

	t.Run("garbage response is skipped", func(t *testing.T) {
		streamer := stubStreamer{nodeInfo: selfInfo, genericStreamFn: func(string, stream.WarpRoute, any) ([]byte, error) {
			return []byte("{"), nil
		}}
		tweetsRefreshBackground(stubTweetRepo{}, otherNodeRepo, ev, streamer, &stubImageHashes{})
	})

	t.Run("caches fetched tweets and skips blocklisted ones", func(t *testing.T) {
		var cached []string
		repo := stubTweetRepo{
			isBlocklistedFn: func(id string) bool { return id == "blocked" },
			createWithTTLFn: func(_ string, tw domain.Tweet, _ time.Duration) (domain.Tweet, error) {
				cached = append(cached, tw.Id)
				return tw, nil
			},
		}
		streamer := stubStreamer{nodeInfo: selfInfo, genericStreamFn: func(string, stream.WarpRoute, any) ([]byte, error) {
			return json.Marshal(event.TweetsResponse{Tweets: []domain.Tweet{
				{Id: "ok", UserId: "other-user"},
				{Id: "blocked", UserId: "other-user"},
			}})
		}}
		tweetsRefreshBackground(repo, otherNodeRepo, ev, streamer, &stubImageHashes{})
		require.Equal(t, []string{"ok"}, cached)
	})

	t.Run("caches a retweet under the profile owner, not the source author", func(t *testing.T) {
		var namespaces []string
		repo := stubTweetRepo{createWithTTLFn: func(ns string, tw domain.Tweet, _ time.Duration) (domain.Tweet, error) {
			namespaces = append(namespaces, ns)
			return tw, nil
		}}
		by := "other-user"
		streamer := stubStreamer{nodeInfo: selfInfo, genericStreamFn: func(string, stream.WarpRoute, any) ([]byte, error) {
			return json.Marshal(event.TweetsResponse{Tweets: []domain.Tweet{
				{Id: "own", UserId: "other-user"},
				{Id: "retweeted", UserId: "owner-1", RetweetedBy: &by},
			}})
		}}
		tweetsRefreshBackground(repo, otherNodeRepo, ev, streamer, &stubImageHashes{})
		require.Equal(t, []string{"other-user", "other-user"}, namespaces)
	})

	t.Run("keeps the image hashes of the profile owner's sponsored teasers", func(t *testing.T) {
		price := &domain.Price{Amount: "1.5", Units: big.NewInt(1500000)}
		streamer := stubStreamer{nodeInfo: selfInfo, genericStreamFn: func(string, stream.WarpRoute, any) ([]byte, error) {
			return json.Marshal(event.TweetsResponse{Tweets: []domain.Tweet{
				{Id: "sponsored", UserId: "other-user", ImageHashes: []string{"d854389628e79c33"}, Price: price},
				{Id: "free", UserId: "other-user", ImageHashes: []string{"0f0f0f0f0f0f0f0f"}},
				{Id: "foreign", UserId: "third-user", ImageHashes: []string{"00ff00ff00ff00ff"}, Price: price},
			}})
		}}
		hashes := &stubImageHashes{}
		tweetsRefreshBackground(stubTweetRepo{}, otherNodeRepo, ev, streamer, hashes)
		require.Equal(t, []domain.TweetImageHashes{
			{UserId: "other-user", TweetId: "sponsored", Hashes: []string{"d854389628e79c33"}},
		}, hashes.saved)
	})
}

func TestStreamGetTweetsHandlerRefreshesWhenEmpty(t *testing.T) {
	nodeId, _ := nodeIdentity(t)
	selfInfo := warpnet.NodeInfo{ID: nodeId, OwnerId: "owner-1"}

	calls := 0
	repo := stubTweetRepo{listFn: func(userId string, _ *uint64, _ *string) ([]domain.Tweet, string, error) {
		calls++
		if calls == 1 {
			return nil, "", nil // cold cache forces the synchronous refresh
		}
		return []domain.Tweet{{Id: "t1", UserId: userId}}, "cursor-1", nil
	}}
	userRepo := stubTweetUserRepo{getFn: func(id string) (domain.User, error) {
		return domain.User{Id: id, NodeId: "other-node"}, nil
	}}
	streamer := stubStreamer{nodeInfo: selfInfo, genericStreamFn: func(string, stream.WarpRoute, any) ([]byte, error) {
		return json.Marshal(event.TweetsResponse{Tweets: []domain.Tweet{{Id: "t1", UserId: "other-user"}}})
	}}

	out, err := StreamGetTweetsHandler(repo, userRepo, streamer, &stubImageHashes{})(
		marshal(t, event.GetAllTweetsEvent{UserId: "other-user"}), nil)
	require.NoError(t, err)

	resp := out.(event.TweetsResponse)
	require.Len(t, resp.Tweets, 1)
	require.Equal(t, "cursor-1", resp.Cursor)
}

func TestStreamGetTweetHandlerFallsBackToLocal(t *testing.T) {
	const owner, other = "owner-1", "other-user"
	auth := stubAuth{owner: domain.Owner{UserId: owner}}
	otherNodeRepo := stubTweetUserRepo{getFn: func(id string) (domain.User, error) {
		return domain.User{Id: id, NodeId: "other-node"}, nil
	}}
	ev := event.GetTweetEvent{UserId: other, TweetId: "t1"}

	t.Run("user lookup failure", func(t *testing.T) {
		repo := stubTweetUserRepo{getFn: func(string) (domain.User, error) {
			return domain.User{}, errors.New("down")
		}}
		_, err := StreamGetTweetHandler(stubTweetRepo{}, auth, repo, stubStreamer{})(marshal(t, ev), nil)
		require.Error(t, err)
	})

	t.Run("stream failure", func(t *testing.T) {
		streamer := stubStreamer{genericStreamFn: func(string, stream.WarpRoute, any) ([]byte, error) {
			return nil, errors.New("boom")
		}}
		_, err := StreamGetTweetHandler(stubTweetRepo{}, auth, otherNodeRepo, streamer)(marshal(t, ev), nil)
		require.Error(t, err)
	})

	t.Run("garbage response falls back to the local copy", func(t *testing.T) {
		streamer := stubStreamer{genericStreamFn: func(string, stream.WarpRoute, any) ([]byte, error) {
			return []byte("{"), nil
		}}
		out, err := StreamGetTweetHandler(stubTweetRepo{}, auth, otherNodeRepo, streamer)(marshal(t, ev), nil)
		require.NoError(t, err)
		require.Equal(t, "cached", out.(domain.Tweet).Text)
	})
}

func TestStreamDeleteTweetHandlerBranches(t *testing.T) {
	const owner, tweetId = "owner-1", "tweet-1"

	t.Run("unreact failure is tolerated", func(t *testing.T) {
		reactions := stubTweetReactionRepo{unreactFn: func(_, _ string) (uint64, error) {
			return 0, errors.New("down")
		}}
		out, err := StreamDeleteTweetHandler(
			stubTweetBroadcaster{}, stubAuth{owner: domain.Owner{UserId: owner}},
			stubTweetRepo{}, stubTimelineRepo{}, reactions, stubTweetMediaRepo{}, stubStreamer{}, nil,
		)(marshal(t, event.DeleteTweetEvent{UserId: owner, TweetId: tweetId}), nil)
		require.NoError(t, err)
		require.Equal(t, event.Accepted, out)
	})

	t.Run("the author's own reaction is taken back from the tweet", func(t *testing.T) {
		var gotTweet, gotUser string
		reactions := stubTweetReactionRepo{unreactFn: func(tweet, user string) (uint64, error) {
			gotTweet, gotUser = tweet, user
			return 0, nil
		}}
		_, err := StreamDeleteTweetHandler(
			stubTweetBroadcaster{}, stubAuth{owner: domain.Owner{UserId: owner}},
			stubTweetRepo{}, stubTimelineRepo{}, reactions, stubTweetMediaRepo{}, stubStreamer{}, nil,
		)(marshal(t, event.DeleteTweetEvent{UserId: owner, TweetId: domain.RetweetPrefix + tweetId}), nil)
		require.NoError(t, err)
		require.Equal(t, tweetId, gotTweet)
		require.Equal(t, owner, gotUser)
	})

	t.Run("retweet record is unwound", func(t *testing.T) {
		by := "retweeter-1"
		var unretweeted string
		repo := stubTweetRepo{
			getFn: func(_, id string) (domain.Tweet, error) {
				return domain.Tweet{Id: id, RetweetedBy: &by}, nil
			},
			unRetweetFn: func(byUser, _ string) error {
				unretweeted = byUser
				return nil
			},
		}
		_, err := StreamDeleteTweetHandler(
			stubTweetBroadcaster{}, stubAuth{owner: domain.Owner{UserId: owner}},
			repo, stubTimelineRepo{}, stubTweetReactionRepo{}, stubTweetMediaRepo{}, stubStreamer{}, nil,
		)(marshal(t, event.DeleteTweetEvent{UserId: owner, TweetId: tweetId}), nil)
		require.NoError(t, err)
		require.Equal(t, by, unretweeted)
	})

	t.Run("timeline delete failure is tolerated", func(t *testing.T) {
		timeline := stubTimelineRepo{deleteFn: func(_, _ string) error { return errors.New("down") }}
		_, err := StreamDeleteTweetHandler(
			stubTweetBroadcaster{}, stubAuth{owner: domain.Owner{UserId: owner}},
			stubTweetRepo{}, timeline, stubTweetReactionRepo{}, stubTweetMediaRepo{}, stubStreamer{}, nil,
		)(marshal(t, event.DeleteTweetEvent{UserId: owner, TweetId: tweetId}), nil)
		require.NoError(t, err)
	})

	t.Run("broadcast failure is tolerated", func(t *testing.T) {
		broadcaster := stubTweetBroadcaster{publishFn: func(_, _ string, _ []byte) error {
			return errors.New("no followers channel")
		}}
		_, err := StreamDeleteTweetHandler(
			broadcaster, stubAuth{owner: domain.Owner{UserId: owner}},
			stubTweetRepo{}, stubTimelineRepo{}, stubTweetReactionRepo{}, stubTweetMediaRepo{}, stubStreamer{}, nil,
		)(marshal(t, event.DeleteTweetEvent{UserId: owner, TweetId: tweetId}), nil)
		require.NoError(t, err)
	})
}

// deleteBeforeRefreshTimeline runs beforeAdd right before the timeline refresh
// of an edit, the window in which a delete from another device can land.
type deleteBeforeRefreshTimeline struct {
	*database.TimelineRepo
	beforeAdd func()
}

func (r deleteBeforeRefreshTimeline) AddTweetToTimeline(userId string, tweet domain.Tweet) error {
	r.beforeAdd()
	return r.TimelineRepo.AddTweetToTimeline(userId, tweet)
}

func TestEditRacingDeleteLeavesNoTweetInTimeline(t *testing.T) {
	const owner = "owner-1"
	tweetRepo, timelineRepo := newRetweetRepos(t)
	tweet, err := tweetRepo.Create(owner, domain.Tweet{UserId: owner, Text: "original", CreatedAt: time.Now()})
	require.NoError(t, err)
	require.NoError(t, timelineRepo.AddTweetToTimeline(owner, tweet))

	remove := StreamDeleteTweetHandler(
		stubTweetBroadcaster{}, stubAuth{owner: domain.Owner{UserId: owner}},
		tweetRepo, timelineRepo, stubTweetReactionRepo{}, stubTweetMediaRepo{}, stubStreamer{}, nil,
	)
	timeline := deleteBeforeRefreshTimeline{TimelineRepo: timelineRepo, beforeAdd: func() {
		_, err := remove(marshal(t, event.DeleteTweetEvent{UserId: owner, TweetId: tweet.Id}), nil)
		require.NoError(t, err)
	}}

	_, err = StreamEditTweetHandler(tweetRepo, timeline, nil, nil)(
		marshal(t, event.EditTweetEvent{UserId: owner, TweetId: tweet.Id, Text: "edited"}), nil,
	)
	require.ErrorIs(t, err, database.ErrTweetNotFound)
	require.Empty(t, timelineIds(t, timelineRepo, owner))
}

func TestRepeatedDeleteRemovesTimelineLeftover(t *testing.T) {
	const owner = "owner-1"
	tweetRepo, timelineRepo := newRetweetRepos(t)
	tweet, err := tweetRepo.Create(owner, domain.Tweet{UserId: owner, Text: "gone", CreatedAt: time.Now()})
	require.NoError(t, err)
	require.NoError(t, timelineRepo.AddTweetToTimeline(owner, tweet))
	require.NoError(t, tweetRepo.Delete(owner, tweet.Id))

	_, err = StreamDeleteTweetHandler(
		stubTweetBroadcaster{}, stubAuth{owner: domain.Owner{UserId: owner}},
		tweetRepo, timelineRepo, stubTweetReactionRepo{}, stubTweetMediaRepo{}, stubStreamer{}, nil,
	)(marshal(t, event.DeleteTweetEvent{UserId: owner, TweetId: tweet.Id}), nil)
	require.ErrorIs(t, err, database.ErrTweetNotFound)
	require.Empty(t, timelineIds(t, timelineRepo, owner))
}

func TestDeleteTakesBackOnlyTheAuthorsReaction(t *testing.T) {
	const owner, fan = "owner-1", "fan-1"
	db, err := local_store.New("", local_store.DefaultOptions().WithInMemory(true))
	require.NoError(t, err)
	t.Cleanup(db.Close)
	require.NoError(t, database.NewAuthRepo(db, "test").Authenticate("test", "test"))

	tweetRepo, timelineRepo := database.NewTweetRepo(db, nil), database.NewTimelineRepo(db)
	reactionRepo := database.NewReactionRepo(db, nil)
	tweet, err := tweetRepo.Create(owner, domain.Tweet{UserId: owner, Text: "liked", CreatedAt: time.Now()})
	require.NoError(t, err)
	_, err = reactionRepo.React(tweet.Id, owner, defaultReaction, false)
	require.NoError(t, err)
	_, err = reactionRepo.React(tweet.Id, fan, defaultReaction, false)
	require.NoError(t, err)

	_, err = StreamDeleteTweetHandler(
		stubTweetBroadcaster{}, stubAuth{owner: domain.Owner{UserId: owner}},
		tweetRepo, timelineRepo, reactionRepo, stubTweetMediaRepo{}, stubStreamer{}, nil,
	)(marshal(t, event.DeleteTweetEvent{UserId: owner, TweetId: tweet.Id}), nil)
	require.NoError(t, err)

	reactors, _, err := reactionRepo.Reactors(tweet.Id, nil, nil)
	require.NoError(t, err)
	require.Equal(t, []string{fan}, reactors)
}

func TestDeleteOfATweetWithoutReactionsSucceeds(t *testing.T) {
	const owner = "owner-1"
	db, err := local_store.New("", local_store.DefaultOptions().WithInMemory(true))
	require.NoError(t, err)
	t.Cleanup(db.Close)
	require.NoError(t, database.NewAuthRepo(db, "test").Authenticate("test", "test"))

	tweetRepo := database.NewTweetRepo(db, nil)
	tweet, err := tweetRepo.Create(owner, domain.Tweet{UserId: owner, Text: "quiet", CreatedAt: time.Now()})
	require.NoError(t, err)

	out, err := StreamDeleteTweetHandler(
		stubTweetBroadcaster{}, stubAuth{owner: domain.Owner{UserId: owner}},
		tweetRepo, database.NewTimelineRepo(db), database.NewReactionRepo(db, nil), stubTweetMediaRepo{}, stubStreamer{}, nil,
	)(marshal(t, event.DeleteTweetEvent{UserId: owner, TweetId: tweet.Id}), nil)
	require.NoError(t, err)
	require.Equal(t, event.Accepted, out)
}
