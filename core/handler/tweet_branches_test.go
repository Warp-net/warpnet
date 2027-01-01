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

func TestRepliesRefreshBackground(t *testing.T) {
	nodeId, _ := nodeIdentity(t)
	selfInfo := warpnet.NodeInfo{ID: nodeId, OwnerId: "owner-1"}
	ev := event.GetAllTweetsEvent{RootUserId: "u"}
	remoteAuthor := stubTweetUserRepo{getFn: func(id string) (domain.User, error) {
		return domain.User{Id: id, NodeId: "other-node"}, nil
	}}
	streamerOf := func(data []byte, err error) stubStreamer {
		return stubStreamer{nodeInfo: selfInfo, genericStreamFn: func(string, stream.WarpRoute, any) ([]byte, error) {
			return data, err
		}}
	}
	answering := func(resp any) stubStreamer {
		data, err := json.Marshal(resp)
		require.NoError(t, err)
		return streamerOf(data, nil)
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
	cached := []domain.Tweet{{Id: "kept", UserId: "a"}, {Id: "gone", UserId: "b"}, {Id: "mine", UserId: "owner-1"}}

	t.Run("stays local", func(t *testing.T) {
		local := stubTweetUserRepo{getFn: func(id string) (domain.User, error) {
			return domain.User{Id: id, NodeId: nodeId.String()}, nil
		}}
		unknown := stubTweetUserRepo{getFn: func(string) (domain.User, error) {
			return domain.User{}, database.ErrUserNotFound
		}}
		noStream := stubStreamer{nodeInfo: selfInfo, genericStreamFn: func(string, stream.WarpRoute, any) ([]byte, error) {
			t.Fatal("must not reach the network")
			return nil, nil
		}}
		refreshRepliesBackground(stubTweetRepo{}, remoteAuthor, noStream, event.GetAllTweetsEvent{}, "p", nil)
		refreshRepliesBackground(stubTweetRepo{}, unknown, noStream, ev, "p", nil)
		refreshRepliesBackground(stubTweetRepo{}, local, noStream, ev, "p", nil)
	})

	for name, streamer := range map[string]stubStreamer{
		"stream failure":   streamerOf(nil, warpnet.ErrNodeIsOffline),
		"garbage response": streamerOf([]byte("{"), nil),
		"error response":   answering(event.ResponseError{Code: 500, Message: "boom"}),
	} {
		t.Run(name+" leaves the cache as is", func(t *testing.T) {
			var added, deleted []string
			refreshRepliesBackground(recording(&added, &deleted), remoteAuthor, streamer, ev, "p", cached)
			require.Empty(t, added)
			require.Empty(t, deleted)
		})
	}

	t.Run("whole thread is cached and drops the replies it no longer serves", func(t *testing.T) {
		var added, deleted []string
		resp := event.TweetsResponse{Cursor: "end", Tweets: []domain.Tweet{{Id: "kept"}, {Id: "banned"}}}
		refreshRepliesBackground(recording(&added, &deleted), remoteAuthor, answering(resp), ev, "p", cached)
		require.Equal(t, []string{"kept"}, added)
		require.Equal(t, []string{"gone"}, deleted)
	})

	t.Run("a page drops nothing", func(t *testing.T) {
		var added, deleted []string
		cursor := "k"
		pageEv := event.GetAllTweetsEvent{RootUserId: "u", Cursor: &cursor}
		refreshRepliesBackground(recording(&added, &deleted), remoteAuthor, answering(event.TweetsResponse{Cursor: "end"}), pageEv, "p", cached)
		refreshRepliesBackground(recording(&added, &deleted), remoteAuthor, answering(event.TweetsResponse{Cursor: "next"}), ev, "p", cached)
		require.Empty(t, deleted)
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
		refreshTweetsBackground(stubTweetRepo{}, repo, ev, stubStreamer{nodeInfo: selfInfo}, &stubImageHashes{})
	})

	t.Run("lookup failure is skipped", func(t *testing.T) {
		repo := stubTweetUserRepo{getFn: func(string) (domain.User, error) {
			return domain.User{}, errors.New("down")
		}}
		refreshTweetsBackground(stubTweetRepo{}, repo, ev, stubStreamer{nodeInfo: selfInfo}, &stubImageHashes{})
	})

	t.Run("own node is skipped", func(t *testing.T) {
		repo := stubTweetUserRepo{getFn: func(id string) (domain.User, error) {
			return domain.User{Id: id, NodeId: nodeId.String()}, nil
		}}
		refreshTweetsBackground(stubTweetRepo{}, repo, ev, stubStreamer{nodeInfo: selfInfo}, &stubImageHashes{})
	})

	otherNodeRepo := stubTweetUserRepo{getFn: func(id string) (domain.User, error) {
		return domain.User{Id: id, NodeId: "other-node"}, nil
	}}

	t.Run("stream failure is skipped", func(t *testing.T) {
		streamer := stubStreamer{nodeInfo: selfInfo, genericStreamFn: func(string, stream.WarpRoute, any) ([]byte, error) {
			return nil, errors.New("offline")
		}}
		refreshTweetsBackground(stubTweetRepo{}, otherNodeRepo, ev, streamer, &stubImageHashes{})
	})

	t.Run("error response is skipped", func(t *testing.T) {
		streamer := stubStreamer{nodeInfo: selfInfo, genericStreamFn: func(string, stream.WarpRoute, any) ([]byte, error) {
			return json.Marshal(event.ResponseError{Message: "boom"})
		}}
		refreshTweetsBackground(stubTweetRepo{}, otherNodeRepo, ev, streamer, &stubImageHashes{})
	})

	t.Run("garbage response is skipped", func(t *testing.T) {
		streamer := stubStreamer{nodeInfo: selfInfo, genericStreamFn: func(string, stream.WarpRoute, any) ([]byte, error) {
			return []byte("{"), nil
		}}
		refreshTweetsBackground(stubTweetRepo{}, otherNodeRepo, ev, streamer, &stubImageHashes{})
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
				{Id: domain.RetweetPrefix + "blocked", UserId: "author-1"},
			}})
		}}
		refreshTweetsBackground(repo, otherNodeRepo, ev, streamer, &stubImageHashes{})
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
		refreshTweetsBackground(repo, otherNodeRepo, ev, streamer, &stubImageHashes{})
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
		refreshTweetsBackground(stubTweetRepo{}, otherNodeRepo, ev, streamer, hashes)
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

	out, err := StreamGetTweetsHandler(repo, userRepo, streamer, &stubImageHashes{}, stubAuth{})(
		marshal(t, event.GetAllTweetsEvent{UserId: "other-user"}), nil)
	require.NoError(t, err)

	resp := out.(event.TweetsResponse)
	require.Len(t, resp.Tweets, 1)
	require.Equal(t, "cursor-1", resp.Cursor)
}

func TestStreamGetTweetsHandlerServesNoModeratedCopyToPeers(t *testing.T) {
	nodeId, ownStream := nodeIdentity(t)
	const owner = "owner-1"
	hate, csam := "Hate", "Child Exploitation"
	hidden := func(reason *string) *domain.TweetModeration {
		return &domain.TweetModeration{IsOk: domain.FAIL, Reason: reason}
	}
	repo := stubTweetRepo{
		isBlocklistedFn: func(id string) bool { return id != "ok" },
		listFn: func(string, *uint64, *string) ([]domain.Tweet, string, error) {
			return []domain.Tweet{
				{Id: "ok", UserId: owner},
				{Id: "hate", UserId: "author-1", Moderation: hidden(&hate)},
				{Id: "csam", UserId: "author-1", Moderation: hidden(&csam)},
				{Id: "unnamed", UserId: "author-1", Moderation: hidden(nil)},
				{Id: domain.RetweetPrefix + "hate", UserId: "author-1"},
			}, "", nil
		},
	}
	h := StreamGetTweetsHandler(repo, stubTweetUserRepo{},
		stubStreamer{nodeInfo: warpnet.NodeInfo{ID: nodeId, OwnerId: owner}}, &stubImageHashes{}, stubAuth{owner: domain.Owner{UserId: owner}})
	ids := func(s warpnet.WarpStream) []string {
		out, err := h(marshal(t, event.GetAllTweetsEvent{UserId: owner}), s)
		require.NoError(t, err)
		var got []string
		for _, tw := range out.(event.TweetsResponse).Tweets {
			got = append(got, tw.Id)
		}
		return got
	}

	require.Equal(t, []string{"ok"}, ids(nil), "another node gets no moderated copy")
	require.Equal(t, []string{"ok", "hate"}, ids(ownStream), "the owner gets only a copy marked revealable")
}

func TestStreamGetTweetHandlerOpensAHiddenTweetToTheOwnerOnly(t *testing.T) {
	nodeId, ownStream := nodeIdentity(t)
	_, peerStream := nodeIdentity(t)
	hate, csam := "Hate", "Child Exploitation"
	auth := stubAuth{owner: domain.Owner{UserId: "owner-1", NodeId: nodeId.String()}}
	noNetwork := stubStreamer{genericStreamFn: func(string, stream.WarpRoute, any) ([]byte, error) {
		t.Error("a hidden tweet is never requested")
		return nil, errors.New("no network")
	}}

	for name, tc := range map[string]struct {
		stream     warpnet.WarpStream
		moderation *domain.TweetModeration
		isOpened   bool
	}{
		"owner":                {ownStream, &domain.TweetModeration{Reason: &hate}, true},
		"another node":         {peerStream, &domain.TweetModeration{Reason: &hate}, false},
		"class never opened":   {ownStream, &domain.TweetModeration{Reason: &csam}, false},
		"copy with no verdict": {ownStream, nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			repo := stubTweetRepo{
				isBlocklistedFn: func(string) bool { return true },
				getFn: func(userId, tweetId string) (domain.Tweet, error) {
					return domain.Tweet{Id: tweetId, UserId: userId, Text: "text", Moderation: tc.moderation}, nil
				},
			}
			h := StreamGetTweetHandler(repo, auth, stubTweetUserRepo{}, noNetwork)
			out, err := h(marshal(t, event.GetTweetEvent{UserId: "author-1", TweetId: "t1"}), tc.stream)
			if !tc.isOpened {
				require.EqualError(t, err, "tweet is moderated")
				return
			}
			require.NoError(t, err)
			require.Equal(t, "text", out.(domain.Tweet).Text)
		})
	}
}

func TestStreamGetTweetHandlerFallsBackToLocal(t *testing.T) {
	const owner, other = "owner-1", "other-user"
	auth := stubAuth{owner: domain.Owner{UserId: owner}}
	otherNodeRepo := stubTweetUserRepo{getFn: func(id string) (domain.User, error) {
		return domain.User{Id: id, NodeId: "other-node"}, nil
	}}
	ev := event.GetTweetEvent{UserId: other, TweetId: "t1"}
	emptyRepo := stubTweetRepo{getFn: func(string, string) (domain.Tweet, error) {
		return domain.Tweet{}, database.ErrTweetNotFound
	}}

	t.Run("user lookup failure", func(t *testing.T) {
		repo := stubTweetUserRepo{getFn: func(string) (domain.User, error) {
			return domain.User{}, errors.New("down")
		}}
		_, err := StreamGetTweetHandler(emptyRepo, auth, repo, stubStreamer{})(marshal(t, ev), nil)
		require.Error(t, err)
	})

	t.Run("stream failure", func(t *testing.T) {
		streamer := stubStreamer{genericStreamFn: func(string, stream.WarpRoute, any) ([]byte, error) {
			return nil, errors.New("boom")
		}}
		_, err := StreamGetTweetHandler(emptyRepo, auth, otherNodeRepo, streamer)(marshal(t, ev), nil)
		require.Error(t, err)
	})

	t.Run("offline author of a tweet not stored here", func(t *testing.T) {
		streamer := stubStreamer{genericStreamFn: func(string, stream.WarpRoute, any) ([]byte, error) {
			return nil, warpnet.ErrNodeIsOffline
		}}
		_, err := StreamGetTweetHandler(emptyRepo, auth, otherNodeRepo, streamer)(marshal(t, ev), nil)
		require.ErrorIs(t, err, database.ErrTweetNotFound)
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
	db := newTestDB(t)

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
	db := newTestDB(t)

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
